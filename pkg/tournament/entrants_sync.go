package tournament

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/entrants"
	ipc "github.com/woogles-io/liwords/rpc/api/proto/ipc"
	pb "github.com/woogles-io/liwords/rpc/api/proto/tournament_service"
)

// EntrantsFetcher reads another site's entrants lists (entrants.Client).
type EntrantsFetcher interface {
	Fetch(ctx context.Context, source string, only []string) (*entrants.Event, error)
}

// entrantsSiteError: another site's lists could not be read.
type entrantsSiteError struct{ err error }

func (e *entrantsSiteError) Error() string {
	return "could not read the entrants list: " + e.err.Error()
}
func (e *entrantsSiteError) Unwrap() error { return e.err }

// SyncEntrants makes an IRL tournament's players and divisions match its
// entrants lists on another site or in a CSV file, or without a fingerprint,
// says what that would do.
//
// The lists win for the players that came from them. Players added by hand are
// never removed.
func SyncEntrants(ctx context.Context, ts TournamentStore, f EntrantsFetcher, req *pb.SyncEntrantsRequest,
) (*pb.SyncEntrantsResponse, error) {
	h, err := ts.GetHeader(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	// Online, a player is a Woogles user, whom these lists don't name.
	if h.ExtraMeta == nil || !h.ExtraMeta.IRLMode {
		return nil, errors.New("entrants can only be synced to IRL tournaments")
	}

	want := syncRequest{source: strings.TrimSpace(req.Source), lists: req.ListUrls, names: req.DivisionNames}
	if req.Csv == "" && want.source == "" {
		link := h.ExtraMeta.EntrantsSync
		if link == nil {
			return &pb.SyncEntrantsResponse{}, nil
		}
		if link.Source == entrants.CSVSource {
			return &pb.SyncEntrantsResponse{Source: link.Source, LastSynced: timestamppb.New(link.LastSynced)}, nil
		}
		want = syncRequest{source: link.Source, names: link.Divisions}
		for _, l := range link.Lists {
			want.lists = append(want.lists, l.URL)
		}
	}
	var ev *entrants.Event
	if req.Csv != "" {
		if ev, err = entrants.ParseCSV(req.Csv); err != nil {
			return nil, err
		}
	} else {
		// Read the other site before taking the lock: it can be slow.
		ev, err = f.Fetch(ctx, want.source, want.lists)
		if errors.Is(err, entrants.ErrUnrecognized) {
			return nil, err
		}
		if err != nil {
			return nil, &entrantsSiteError{err}
		}
	}

	if req.Fingerprint == "" {
		t, err := ts.Get(ctx, req.Id)
		if err != nil {
			return nil, err
		}
		p, err := planSync(t, ev, want)
		if err != nil {
			return nil, err
		}
		return p.resp, nil
	}

	t, lk, err := ts.LockForChange(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	defer lk.Release()
	p, err := planSync(t, ev, want)
	if err != nil {
		return nil, err
	}
	if p.resp.Fingerprint != req.Fingerprint {
		return p.resp, nil
	}
	if err := p.apply(t); err != nil {
		return nil, err
	}
	p.link.LastSynced = time.Now()
	t.ExtraMeta.EntrantsSync = p.link
	if err := lk.Save(ctx); err != nil {
		return nil, err
	}
	p.resp.Applied = true
	p.resp.LastSynced = timestamppb.New(p.link.LastSynced)

	for _, d := range p.resp.DivisionsDeleted {
		evt := &ipc.TournamentDivisionDeletedResponse{Id: req.Id, Division: d}
		if err := SendTournamentMessage(ctx, ts, req.Id, entity.WrapEvent(evt, ipc.MessageType_TOURNAMENT_DIVISION_DELETED_MESSAGE)); err != nil {
			return nil, err
		}
	}
	for _, d := range p.changed {
		// Send the whole division: a re-seed can change every pairing.
		evt, err := t.Divisions[d].DivisionManager.GetXHRResponse()
		if err != nil {
			return nil, err
		}
		evt.Id, evt.Division = req.Id, d
		if err := SendTournamentMessage(ctx, ts, req.Id, entity.WrapEvent(evt, ipc.MessageType_TOURNAMENT_DIVISION_MESSAGE)); err != nil {
			return nil, err
		}
		notifyDirectors(ts, t, autoPairingWarnings(t, d))
	}
	return p.resp, nil
}

type syncRequest struct {
	source string
	// The URLs of the lists to sync; empty for the suggested ones.
	lists []string
	// Divisions' names here, as entity.EntrantsSync.Divisions.
	names map[string]string
}

// syncPlan is what a sync does.
type syncPlan struct {
	resp *pb.SyncEntrantsResponse
	// The tournament's link once it's done.
	link *entity.EntrantsSync
	// Players to take out of and put in divisions, by division. Those who
	// move are in both.
	remove, add map[string][]*ipc.TournamentPerson
	// Ratings of players who stay in their division, by division and ID.
	ratings map[string]map[string]int32
	// Ratings of those who move, by ID.
	movedRatings map[string]int32
	// The divisions to send to everyone: created or changed ones, sorted.
	changed []string
}

func irlPlayerToken(id string) string {
	token, _, _ := strings.Cut(id, ":")
	return token
}

// planSync plans a sync of the lists read into the tournament. It changes
// neither.
func planSync(t *entity.Tournament, ev *entrants.Event, want syncRequest) (*syncPlan, error) {
	if t.IsFinished {
		return nil, entity.NewWooglesError(ipc.WooglesError_TOURNAMENT_FINISHED, t.Name, "")
	}
	if t.IsStarted {
		return nil, errors.New("entrants can't be synced after the tournament has started")
	}
	old := &entity.EntrantsSync{}
	if t.ExtraMeta.EntrantsSync != nil {
		old = t.ExtraMeta.EntrantsSync
	}

	p := &syncPlan{
		resp:         &pb.SyncEntrantsResponse{Source: ev.Source, EventName: ev.Name},
		remove:       map[string][]*ipc.TournamentPerson{},
		add:          map[string][]*ipc.TournamentPerson{},
		ratings:      map[string]map[string]int32{},
		movedRatings: map[string]int32{},
		link: &entity.EntrantsSync{
			Source: ev.Source, Event: ev.Name, Divisions: map[string]string{}, Players: map[string]string{},
		},
	}
	if !old.LastSynced.IsZero() {
		p.resp.LastSynced = timestamppb.New(old.LastSynced)
	}

	// The lists. What a site no longer says of one is as it was.
	selected := []entrants.List{}
	for _, l := range ev.Lists {
		for _, o := range old.Lists {
			if o.URL == l.URL && l.Title == "" && l.Lexicon == "" {
				l.Title, l.Lexicon = o.Title, o.Lexicon
			}
		}
		n := 0
		for _, d := range l.Divisions {
			n += len(d.Players)
		}
		sel := len(want.lists) > 0 || l.Suggested
		p.resp.Lists = append(p.resp.Lists, &pb.EntrantsList{Url: l.URL, Label: listLabel(l), Selected: sel, Entrants: int32(n)})
		if sel {
			selected = append(selected, l)
			p.link.Lists = append(p.link.Lists, entity.EntrantsSyncList{URL: l.URL, Title: l.Title, Lexicon: l.Lexicon})
		}
	}

	divs, err := p.planDivisions(t, old, selected, want.names)
	if err != nil {
		return nil, err
	}
	// A site can answer with an empty list for one it doesn't have, which
	// would otherwise remove everyone.
	if len(divs) == 0 && len(old.Players) > 0 {
		return nil, errors.New("the entrants list is empty, so nothing was synced; remove the players by hand if this is right")
	}
	p.planPlayers(t, old, divs)
	p.planDeletions(t, old)

	p.resp.Fingerprint, err = p.fingerprint()
	return p, err
}

// targetDivision is a division read, and the one here it goes into.
type targetDivision struct {
	entrants.Division
	name string
}

func (p *syncPlan) planDivisions(t *entity.Tournament, old *entity.EntrantsSync, lists []entrants.List, names map[string]string,
) ([]targetDivision, error) {
	divs := []targetDivision{}
	// The names taken, in lower case: names that differ only in capitals are
	// one division's.
	used := map[string]bool{}
	for _, l := range lists {
		for _, d := range l.Divisions {
			if n := strings.TrimSpace(names[l.URL+"#"+d.Name]); n != "" {
				used[strings.ToLower(n)] = true
			}
		}
	}
	for _, l := range lists {
		for i, d := range l.Divisions {
			key := l.URL + "#" + d.Name
			name, given := names[key]
			if !given {
				name, given = old.Divisions[key]
				if used[strings.ToLower(name)] {
					given = false
				}
			}
			name = strings.TrimSpace(name)
			if given && name == "" {
				return nil, errors.New("every division needs a name")
			}
			if len(name) > MaxDivisionNameLength {
				return nil, fmt.Errorf("the division name %q is too long", name)
			}
			if !given {
				base := defaultDivisionName(l, i, lists)
				name = base
				for n := 2; used[strings.ToLower(name)]; n++ {
					suffix := fmt.Sprintf(" (%d)", n)
					name = truncate(base, MaxDivisionNameLength-len(suffix)) + suffix
				}
			}
			name = existingDivisionName(t, name)
			used[strings.ToLower(name)] = true
			p.link.Divisions[key] = name
			divs = append(divs, targetDivision{d, name})

			label := listLabel(l) + " " + d.Name
			if d.Range != "" {
				label += " (" + d.Range + ")"
			}
			p.resp.Divisions = append(p.resp.Divisions, &pb.SyncedDivision{
				Key: key, Label: label, Name: name, Entrants: int32(len(d.Players))})
		}
	}
	return divs, nil
}

func (p *syncPlan) planPlayers(t *entity.Tournament, old *entity.EntrantsSync, divs []targetDivision) {
	type here struct {
		person   *ipc.TournamentPerson
		division string
		taken    bool // matched with an entrant
	}
	people := []*here{}
	byKey, byName := map[string]*here{}, map[string]*here{}
	for _, dname := range slices.Sorted(maps.Keys(t.Divisions)) {
		for _, person := range t.Divisions[dname].DivisionManager.GetPlayers().GetPersons() {
			h := &here{person: person, division: dname}
			people = append(people, h)
			byName[strings.ToLower(irlPlayerName(person.Id))] = h
			if key, ok := old.Players[irlPlayerToken(person.Id)]; ok {
				byKey[key] = h
			}
		}
	}

	type entrant struct {
		entrants.Player
		division string
		here     *here
	}
	es := []*entrant{}
	seen := map[string]string{}
	for _, d := range divs {
		for _, pl := range d.Players {
			if first, dup := seen[pl.Key]; dup {
				p.note("%s is listed more than once, and goes in %s.", pl.Name, first)
				continue
			}
			seen[pl.Key] = d.name
			e := &entrant{Player: pl, division: d.name, here: byKey[pl.Key]}
			if e.here != nil {
				e.here.taken = true
			}
			es = append(es, e)
		}
	}
	// Those not synced before are matched by name with players here, whether
	// added by hand or synced from somewhere that keyed them otherwise.
	names := map[string]bool{}
	for _, h := range people {
		if h.taken {
			names[strings.ToLower(irlPlayerName(h.person.Id))] = true
		}
	}
	newIDs := []string{}
	for _, e := range es {
		if e.here == nil {
			lower := strings.ToLower(e.Name)
			if names[lower] {
				p.note("%s was skipped: another player has the same name. Add them by hand, with their name told apart.", e.Name)
				continue
			}
			names[lower] = true
			if h := byName[lower]; h != nil {
				h.taken = true
				e.here = h
			}
		}
		if e.here == nil {
			id := newIRLPlayerID(t, newIDs, e.Name)
			newIDs = append(newIDs, id)
			p.link.Players[irlPlayerToken(id)] = e.Key
			p.add[e.division] = append(p.add[e.division], &ipc.TournamentPerson{Id: id, Rating: int32(e.Rating)})
			p.resp.PlayersAdded = append(p.resp.PlayersAdded, &pb.SyncedPlayer{
				Name: e.Name, Division: e.division, Rating: int32(e.Rating)})
			continue
		}
		person := e.here.person
		p.link.Players[irlPlayerToken(person.Id)] = e.Key
		sp := &pb.SyncedPlayer{Name: irlPlayerName(person.Id), Division: e.division, Rating: int32(e.Rating),
			OldDivision: e.here.division, OldRating: person.Rating}
		// A director may have given an unrated player a rating to seed by.
		if e.Rating == 0 {
			sp.Rating = person.Rating
		}
		switch {
		case sp.Division != sp.OldDivision:
			p.remove[sp.OldDivision] = append(p.remove[sp.OldDivision], person)
			p.add[sp.Division] = append(p.add[sp.Division], person)
			p.movedRatings[person.Id] = sp.Rating
			p.resp.PlayersMoved = append(p.resp.PlayersMoved, sp)
		case sp.Rating != sp.OldRating:
			if p.ratings[sp.Division] == nil {
				p.ratings[sp.Division] = map[string]int32{}
			}
			p.ratings[sp.Division][person.Id] = sp.Rating
			p.resp.RatingsChanged = append(p.resp.RatingsChanged, sp)
		}
	}
	for _, h := range people {
		if h.taken {
			continue
		}
		sp := &pb.SyncedPlayer{Name: irlPlayerName(h.person.Id), Division: h.division, Rating: h.person.Rating,
			OldDivision: h.division, OldRating: h.person.Rating}
		if _, synced := old.Players[irlPlayerToken(h.person.Id)]; synced {
			p.remove[h.division] = append(p.remove[h.division], h.person)
			p.resp.PlayersRemoved = append(p.resp.PlayersRemoved, sp)
		} else {
			p.resp.PlayersKept = append(p.resp.PlayersKept, sp)
		}
	}
}

// planDeletions finds the divisions to create, delete and warn of, once the
// players are planned.
func (p *syncPlan) planDeletions(t *entity.Tournament, old *entity.EntrantsSync) {
	targets := map[string]bool{}
	for _, name := range p.link.Divisions {
		targets[name] = true
	}
	changed := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(targets)) {
		if _, ok := t.Divisions[name]; !ok {
			p.resp.DivisionsCreated = append(p.resp.DivisionsCreated, name)
			p.link.Created = append(p.link.Created, name)
			changed[name] = true
		}
	}
	for _, name := range slices.Sorted(maps.Keys(t.Divisions)) {
		dm := t.Divisions[name].DivisionManager
		created := slices.Contains(old.Created, name)
		left := len(dm.GetPlayers().GetPersons()) - len(p.remove[name]) + len(p.add[name])
		// Whoever made it: a new tournament starts with an empty Division 1.
		if left == 0 && !targets[name] && len(targets) > 0 {
			p.resp.DivisionsDeleted = append(p.resp.DivisionsDeleted, name)
			if len(dm.GetRoundControls()) > 0 {
				p.note("Deleting %s loses its round settings.", name)
			}
			continue
		}
		if left > 0 && created && !targets[name] {
			p.note("%s is not in the entrants lists any more, but stays for the players added to it by hand.", name)
		}
		if created {
			p.link.Created = append(p.link.Created, name)
		}
		if len(p.remove[name])+len(p.add[name])+len(p.ratings[name]) > 0 {
			changed[name] = true
			if x, err := dm.GetXHRResponse(); err == nil && len(x.PairingMap) > 0 {
				p.resp.DivisionsRepaired = append(p.resp.DivisionsRepaired, name)
			}
		}
	}
	slices.Sort(p.link.Created)
	p.changed = slices.Sorted(maps.Keys(changed))
}

func (p *syncPlan) note(format string, args ...any) {
	p.resp.Notes = append(p.resp.Notes, fmt.Sprintf(format, args...))
}

// fingerprint is the same only for a plan that does the same.
func (p *syncPlan) fingerprint() (string, error) {
	b, err := json.Marshal([]any{p.resp, p.link})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// apply makes the plan's changes to the tournament it was made for. If it
// fails, the tournament must not be saved.
func (p *syncPlan) apply(t *entity.Tournament) error {
	for _, name := range p.resp.DivisionsCreated {
		if len(name) == 0 || len(name) > MaxDivisionNameLength {
			return entity.NewWooglesError(ipc.WooglesError_TOURNAMENT_INVALID_DIVISION_NAME, t.Name, name)
		}
		t.Divisions[name] = &entity.TournamentDivision{DivisionManager: NewClassicDivision(t.Name, name)}
	}
	for _, name := range slices.Sorted(maps.Keys(p.remove)) {
		if _, err := t.Divisions[name].DivisionManager.RemovePlayers(&ipc.TournamentPersons{Persons: p.remove[name]}); err != nil {
			return err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(p.add)) {
		for _, person := range p.add[name] {
			if rating, ok := p.movedRatings[person.Id]; ok {
				person.Rating = rating
			}
		}
		if _, err := t.Divisions[name].DivisionManager.AddPlayers(&ipc.TournamentPersons{Persons: p.add[name]}); err != nil {
			return err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(p.ratings)) {
		if err := t.Divisions[name].DivisionManager.SetPlayerRatings(p.ratings[name]); err != nil {
			return err
		}
	}
	for _, name := range p.resp.DivisionsDeleted {
		delete(t.Divisions, name)
	}
	return nil
}

func listLabel(l entrants.List) string {
	if s := strings.TrimSpace(l.Title + " " + l.Lexicon); s != "" {
		return s
	}
	return "Entrants"
}

// existingDivisionName is the name of the division here that name is for, which
// may have other capitals, or name itself if there is none.
func existingDivisionName(t *entity.Tournament, name string) string {
	if _, ok := t.Divisions[name]; ok {
		return name
	}
	for _, d := range slices.Sorted(maps.Keys(t.Divisions)) {
		if strings.EqualFold(d, name) {
			return d
		}
	}
	return name
}

// defaultDivisionName names a list's division. A single list's keep the names
// they have there. Several lists' would clash, so they go by their list:
// "NWL 1", or just "CSW" if it has one.
func defaultDivisionName(l entrants.List, i int, selected []entrants.List) string {
	name := strings.TrimSpace(l.Divisions[i].Name)
	if len(selected) <= 1 {
		if name == "" {
			name = fmt.Sprintf("Division %d", i+1)
		}
		return truncate(name, MaxDivisionNameLength)
	}
	if name == "" {
		name = fmt.Sprint(i + 1)
	}
	prefix := l.Lexicon
	for _, o := range selected {
		if o.URL != l.URL && o.Lexicon == l.Lexicon {
			prefix = ""
		}
	}
	if prefix == "" {
		prefix = listLabel(l)
	}
	if len(l.Divisions) > 1 {
		prefix += " " + name
	}
	return truncate(prefix, MaxDivisionNameLength)
}

// truncate cuts s to at most n bytes, between characters.
func truncate(s string, n int) string {
	for len(s) > n {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	return strings.TrimSpace(s)
}

// renameSyncedDivision and forgetSyncedDivision keep a tournament's link to
// its entrants lists right when a director changes its divisions.
func renameSyncedDivision(t *entity.Tournament, from, to string) {
	if t.ExtraMeta == nil || t.ExtraMeta.EntrantsSync == nil {
		return
	}
	link := t.ExtraMeta.EntrantsSync
	for key, name := range link.Divisions {
		if name == from {
			link.Divisions[key] = to
		}
	}
	for i, name := range link.Created {
		if name == from {
			link.Created[i] = to
		}
	}
}

// A division a director removed is made again by the next sync if the lists
// still have it. One they make themselves by that name is not a sync's.
func forgetSyncedDivision(t *entity.Tournament, division string) {
	if t.ExtraMeta == nil || t.ExtraMeta.EntrantsSync == nil {
		return
	}
	link := t.ExtraMeta.EntrantsSync
	link.Created = slices.DeleteFunc(link.Created, func(name string) bool { return name == division })
}
