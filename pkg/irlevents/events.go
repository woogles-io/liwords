// Package irlevents is Woogles' real-life events: tournaments, club nights
// and casual matches, which annotated games, broadcasts and collections
// belong to.
//
// An event with a primary source is synced: that source, another site's
// listing or a Woogles tournament, owns its name, dates, location and
// lexicon, and only a sync writes them (applyPrimary). One without is
// handmade, and whoever made it can edit it, until it is matched to a source.
package irlevents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/rs/zerolog/log"
	"golang.org/x/text/unicode/norm"

	"github.com/woogles-io/liwords/pkg/irlevents/sources"
	"github.com/woogles-io/liwords/pkg/stores/models"
)

const (
	kindTournament = "tournament"

	// searchDays is how many days either side of a date are searched.
	searchDays = 3
	// maxSearchSpan caps the days of a long event that are searched.
	maxSearchSpan = 7
	// maxEventDays is the longest an event made by hand can be: a year's
	// league.
	maxEventDays = 400
	maxNameLen   = 120

	// eventKey starts the key of an event that is here already.
	eventKey = "event:"
)

var (
	errNoEvent       = errors.New("event not found")
	errSynced        = errors.New("this event's details come from another site, so they can't be edited here")
	errTwoBroadcasts = errors.New("both events have a broadcast, and an event can have only one: delete one of the broadcasts first")
	// Those played online aren't real-life events.
	errNotInPerson = errors.New("there is no in-person tournament on Woogles at that link")
)

// Sites reads other sites' tournaments (sources.Client).
type Sites interface {
	Fetch(ctx context.Context, source, id string) (*sources.Listing, error)
	ByLink(ctx context.Context, link string) (*sources.Listing, error)
	XTFinished(ctx context.Context, from, until time.Time) ([]sources.Listing, error)
	XTComing(ctx context.Context, from, until time.Time) ([]sources.Listing, error)
	WESPAFinished(ctx context.Context, from, until time.Time) ([]sources.Listing, error)
	Results(ctx context.Context, source, id string) (*sources.Results, error)
}

// sourceRank decides which of an event's sources owns it: results over a
// calendar's announcement, and a rating site over a tournament here.
var sourceRank = map[string]int{
	sources.WooglesTournament: 1,
	sources.XTUpcoming:        2,
	sources.WESPA:             3,
	sources.XTTourney:         3,
}

// candidate is something an event can be picked from.
type candidate struct {
	key string
	sources.Listing
	eventSlug string
}

func pgDate(s string) pgtype.Date {
	t, err := time.Parse(sources.DateLayout, s)
	return pgtype.Date{Time: t, Valid: err == nil}
}

func dateStr(d pgtype.Date) string { return d.Time.Format(sources.DateLayout) }

func int8(n uint) pgtype.Int8     { return pgtype.Int8{Int64: int64(n), Valid: true} }
func eventID(n int64) pgtype.Int8 { return pgtype.Int8{Int64: n, Valid: true} }

// normalName is a name without its case, accents aside, and punctuation, to
// tell if two are the same.
func normalName(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r)
	}), " ")
}

var (
	notSlug = regexp.MustCompile(`[^a-z0-9]+`)
	// What is dropped from a slug, or has no accent to take off.
	plainLetters = strings.NewReplacer("'", "", "’", "", "ß", "ss", "æ", "ae", "œ", "oe", "ø", "o", "ł", "l", "đ", "d", "ı", "i")
)

// slugFor is a slug for an event: its name in plain letters, and the year and
// month it began (YYYY-MM-DD), as many events are named just for their city.
func slugFor(name, start string) string {
	s := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, norm.NFD.String(plainLetters.Replace(strings.ToLower(name))))
	s = strings.Trim(notSlug.ReplaceAllString(s, "-"), "-")
	if len(s) > 80 {
		s = strings.Trim(s[:80], "-")
	}
	if s == "" {
		s = "event"
	}
	yearMonth := start[:len("2006-01")]
	return strings.TrimSuffix(s, "-"+yearMonth[:4]) + "-" + yearMonth
}

// inTx runs f in a transaction.
func (s *Service) inTx(ctx context.Context, f func(q *models.Queries) error) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error { return f(s.queries.WithTx(tx)) })
}

func insertEvent(ctx context.Context, q *models.Queries, p models.InsertIRLEventParams) (models.InsertIRLEventRow, error) {
	base := p.Slug
	for n := 2; n < 100; n++ {
		row, err := q.InsertIRLEvent(ctx, p)
		if !errors.Is(err, pgx.ErrNoRows) {
			return row, err
		}
		p.Slug = fmt.Sprintf("%s-%d", base, n)
	}
	return models.InsertIRLEventRow{}, fmt.Errorf("no free slug for %q", base)
}

func wooglesListing(uuid, name, slug pgtype.Text, starts, ends pgtype.Timestamptz) sources.Listing {
	start := starts.Time.UTC().Format(sources.DateLayout)
	return sources.Listing{Source: sources.WooglesTournament, ID: uuid.String, Name: name.String,
		Start: start, End: max(start, ends.Time.UTC().Format(sources.DateLayout)), URL: slug.String}
}

// fetch reads a listing from its source.
func (s *Service) fetch(ctx context.Context, source, id string) (*sources.Listing, error) {
	if source != sources.WooglesTournament {
		return s.sites.Fetch(ctx, source, id)
	}
	t, err := s.queries.GetIRLTournamentListing(ctx, pgtype.Text{String: id, Valid: true})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, sources.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	l := wooglesListing(t.Uuid, t.Name, t.Slug, t.Starts, t.Ends)
	return &l, nil
}

// byLink is what a link leads to: a tournament here or of another site, or
// the event it has already.
func (s *Service) byLink(ctx context.Context, link string) (c candidate, err error) {
	var l *sources.Listing
	if slug := sources.WooglesSlug(link); slug != "" {
		id, err := s.queries.GetIRLTournamentUUIDBySlug(ctx, slug)
		if errors.Is(err, pgx.ErrNoRows) {
			return c, errNotInPerson
		}
		if err != nil {
			return c, err
		}
		l, err = s.fetch(ctx, sources.WooglesTournament, id.String)
		if err != nil {
			return c, err
		}
	} else if l, err = s.sites.ByLink(ctx, link); err != nil {
		return c, err
	}
	c = candidate{key: l.Key(), Listing: *l}
	id, err := s.queries.GetIRLEventIDBySource(ctx, models.GetIRLEventIDBySourceParams{Source: l.Source, ExternalID: l.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	e, err := s.queries.GetIRLEvent(ctx, id)
	c.key, c.eventSlug = eventKey+e.Uuid.String(), e.Slug
	return c, err
}

// importListing makes the event of a listing, or finds the one it has.
func (s *Service) importListing(ctx context.Context, l sources.Listing, by uint) (int64, error) {
	data, err := json.Marshal(l)
	if err != nil {
		return 0, err
	}
	var id int64
	var slug string
	taken := errors.New("taken")
	err = s.inTx(ctx, func(q *models.Queries) error {
		row, err := insertEvent(ctx, q, models.InsertIRLEventParams{Slug: slugFor(l.Name, l.Start), Name: l.Name,
			Kind: kindTournament, StartDate: pgDate(l.Start), EndDate: pgDate(l.End),
			Location: l.Location, Lexicon: l.Lexicon, AddedBy: int8(by)})
		if err != nil {
			return err
		}
		id, slug = row.ID, row.Slug
		n, err := q.InsertIRLEventSource(ctx, models.InsertIRLEventSourceParams{EventID: row.ID,
			Source: l.Source, ExternalID: l.ID, Url: l.URL, IsPrimary: true, Data: data})
		if err == nil && n == 0 {
			return taken
		}
		return err
	})
	if errors.Is(err, taken) { // somebody else picked it first
		return s.queries.GetIRLEventIDBySource(ctx, models.GetIRLEventIDBySourceParams{Source: l.Source, ExternalID: l.ID})
	}
	if err == nil {
		log.Ctx(ctx).Info().Str("event", slug).Uint("by-id", by).Str("source", l.Source).Msg("irl-event-created")
	}
	return id, err
}

// applyPrimary writes the details of a locked event's primary source to it, if
// it has one.
func applyPrimary(ctx context.Context, q *models.Queries, id int64) error {
	ss, err := q.GetIRLEventSources(ctx, id)
	if err != nil || len(ss) == 0 || !ss[0].IsPrimary { // the primary one comes first
		return err
	}
	ls := make([]sources.Listing, len(ss))
	for i, src := range ss {
		if err := json.Unmarshal(src.Data, &ls[i]); err != nil {
			return err
		}
	}
	e, err := q.GetIRLEvent(ctx, id)
	if err != nil {
		return err
	}
	l := ls[0]
	start, end := eventDays(l, ls[1:], dateStr(e.StartDate), dateStr(e.EndDate))
	return q.SetIRLEventDetails(ctx, models.SetIRLEventDetailsParams{ID: id, Name: l.Name, Kind: kindTournament,
		StartDate: pgDate(start), EndDate: pgDate(end), Location: l.Location, Lexicon: l.Lexicon})
}

// eventDays are the first and last days of an event with this primary source.
// cross-tables gives only the first day of a finished tournament, and WESPA
// only the last. The other comes from the event's other sources, or if it has
// none, from the days it had, if they can be right.
func eventDays(l sources.Listing, others []sources.Listing, hadStart, hadEnd string) (start, end string) {
	start, end = l.Start, l.End
	day, err := time.Parse(sources.DateLayout, l.Start)
	if err != nil || start != end {
		return start, end
	}
	if len(others) == 0 {
		others = []sources.Listing{{Start: hadStart, End: hadEnd}}
	}
	switch l.Source {
	case sources.XTTourney:
		latest := day.AddDate(0, 0, twinDays).Format(sources.DateLayout)
		for _, o := range others {
			if o.End > end && o.End <= latest {
				end = o.End
			}
		}
	case sources.WESPA:
		earliest := day.AddDate(0, 0, -twinDays).Format(sources.DateLayout)
		for _, o := range others {
			if o.Start < start && o.Start >= earliest {
				start = o.Start
			}
		}
	}
	return start, end
}

// primarySource is an event's primary source, or nil if it is handmade.
func primarySource(ctx context.Context, q *models.Queries, id int64) (*models.IrlEventSource, error) {
	ss, err := q.GetIRLEventSources(ctx, id)
	if err != nil || len(ss) == 0 || !ss[0].IsPrimary { // the primary one comes first
		return nil, err
	}
	return &ss[0], nil
}

// addSource adds a listing to a locked event. It becomes the primary source,
// and its details the event's, if it outranks the one there is. If not, it can
// still tell on which days the event was.
//
// If the listing has an event of its own, that one is returned instead, and
// nothing is changed: the caller merges the two.
func addSource(ctx context.Context, q *models.Queries, id int64, l sources.Listing) (other int64, err error) {
	data, err := json.Marshal(l)
	if err != nil {
		return 0, err
	}
	n, err := q.InsertIRLEventSource(ctx, models.InsertIRLEventSourceParams{EventID: id,
		Source: l.Source, ExternalID: l.ID, Url: l.URL, Data: data})
	if err != nil {
		return 0, err
	}
	if n == 0 {
		has, err := q.GetIRLEventIDBySource(ctx, models.GetIRLEventIDBySourceParams{Source: l.Source, ExternalID: l.ID})
		if err != nil || has == id {
			return 0, err
		}
		return has, nil
	}
	old, err := primarySource(ctx, q, id)
	if err != nil {
		return 0, err
	}
	if old != nil && sourceRank[old.Source] >= sourceRank[l.Source] {
		return 0, applyPrimary(ctx, q, id)
	}
	if err := q.ClearIRLEventPrimarySource(ctx, id); err != nil {
		return 0, err
	}
	if err := q.SetIRLEventPrimarySource(ctx, models.SetIRLEventPrimarySourceParams{
		EventID: id, Source: l.Source, ExternalID: l.ID}); err != nil {
		return 0, err
	}
	return 0, applyPrimary(ctx, q, id)
}

// merge moves everything of one event into another, whose slug its own then
// leads to. The better primary source of the two owns the result. It refuses if
// both have a broadcast.
func merge(ctx context.Context, q *models.Queries, from, into int64) error {
	if from == into {
		return errors.New("that is this same event: pick another one")
	}
	for _, id := range []int64{min(from, into), max(from, into)} { // one order, so two merges can't deadlock
		e, err := q.LockIRLEvent(ctx, id)
		if err != nil {
			return err
		}
		if e.MergedInto.Valid {
			return errNoEvent
		}
	}
	fp, err := primarySource(ctx, q, from)
	if err != nil {
		return err
	}
	ip, err := primarySource(ctx, q, into)
	if err != nil {
		return err
	}
	keep := fp != nil && (ip == nil || sourceRank[fp.Source] > sourceRank[ip.Source])
	if keep {
		if err := q.ClearIRLEventPrimarySource(ctx, into); err != nil {
			return err
		}
	}
	if err := q.MoveIRLEventSources(ctx, models.MoveIRLEventSourcesParams{FromID: from, ToID: into, KeepPrimary: keep}); err != nil {
		return err
	}
	if err := applyPrimary(ctx, q, into); err != nil {
		return err
	}
	if err := q.MoveIRLEventGames(ctx, models.MoveIRLEventGamesParams{FromID: from, ToID: into}); err != nil {
		return err
	}
	if err := moveBroadcast(ctx, q, from, into); err != nil {
		return err
	}
	if err := q.MoveIRLEventCollections(ctx, models.MoveIRLEventCollectionsParams{FromID: eventID(from), ToID: eventID(into)}); err != nil {
		return err
	}
	return q.MarkIRLEventMerged(ctx, models.MarkIRLEventMergedParams{FromID: from, ToID: eventID(into)})
}

// moveBroadcast gives the broadcast of one event, if any, to another. An event
// has one at most, so somebody has to choose between two.
func moveBroadcast(ctx context.Context, q *models.Queries, from, into int64) error {
	theirs, err := q.GetBroadcastIDOfEvent(ctx, from)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := q.GetBroadcastIDOfEvent(ctx, into); err == nil {
		return errTwoBroadcasts
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	return q.SetBroadcastEvent(ctx, models.SetBroadcastEventParams{ID: theirs, EventID: into})
}

// find lists what an event of these dates can be picked from: events here,
// Woogles' in-person tournaments, and other sites'. unavailable are the sites
// that couldn't be read.
func (s *Service) find(ctx context.Context, start, end time.Time) (found []candidate, unavailable []string, err error) {
	if last := start.AddDate(0, 0, maxSearchSpan); end.After(last) {
		end = last
	}
	from, until := start.AddDate(0, 0, -searchDays), end.AddDate(0, 0, searchDays)
	pg := func(t time.Time) pgtype.Date { return pgtype.Date{Time: t, Valid: true} }

	events, err := s.queries.FindIRLEventsByDate(ctx, models.FindIRLEventsByDateParams{FromDate: pg(from), UntilDate: pg(until)})
	if err != nil {
		return nil, nil, err
	}
	shown := map[int64]bool{}
	for _, e := range events {
		shown[e.ID] = true
		found = append(found, candidate{key: eventKey + e.Uuid.String(), eventSlug: e.Slug, Listing: sources.Listing{
			Source: e.Source, Name: e.Name, Start: dateStr(e.StartDate), End: dateStr(e.EndDate),
			Location: e.Location, Lexicon: e.Lexicon}})
	}

	ls := []sources.Listing{}
	ts, err := s.queries.FindIRLTournamentsByDate(ctx, models.FindIRLTournamentsByDateParams{
		FromDate: pg(from), BeforeDate: pg(until.AddDate(0, 0, 1))})
	if err != nil {
		return nil, nil, err
	}
	for _, t := range ts {
		ls = append(ls, wooglesListing(t.Uuid, t.Name, t.Slug, t.Starts, t.Ends))
	}
	xt, xtErr := s.sites.XTFinished(ctx, from, until)
	// Those just over stay in the calendar until their results are in.
	if xtErr == nil && until.After(s.now().AddDate(0, 0, -14)) {
		var coming []sources.Listing
		coming, xtErr = s.sites.XTComing(ctx, from, until)
		xt = append(xt, coming...)
	}
	if xtErr != nil {
		s.log(ctx, xtErr, "cross-tables")
		unavailable = append(unavailable, "cross-tables")
	}
	wespa, wErr := s.sites.WESPAFinished(ctx, from, until)
	if wErr != nil {
		s.log(ctx, wErr, "WESPA")
		unavailable = append(unavailable, "WESPA")
	}
	ls = append(append(ls, xt...), wespa...)

	// Those that have an event are picked by it.
	keys := make([]string, len(ls))
	for i, l := range ls {
		keys[i] = l.Key()
	}
	rows, err := s.queries.GetIRLEventIDsBySources(ctx, keys)
	if err != nil {
		return nil, nil, err
	}
	has := map[string]int64{}
	for _, r := range rows {
		has[r.Key] = r.EventID
	}
	for _, l := range ls {
		c := candidate{key: l.Key(), Listing: l}
		if id, ok := has[l.Key()]; ok {
			if shown[id] {
				continue
			}
			shown[id] = true
			e, err := s.queries.GetIRLEvent(ctx, id)
			if err != nil {
				return nil, nil, err
			}
			c.key, c.eventSlug = eventKey+e.Uuid.String(), e.Slug
		}
		found = append(found, c)
	}
	return found, unavailable, nil
}

// pick is the event of a candidate's key, made now if it has none.
func (s *Service) pick(ctx context.Context, key string, by uint) (int64, error) {
	if id, ok := strings.CutPrefix(key, eventKey); ok {
		u, err := uuid.Parse(id)
		if err != nil {
			return 0, errNoEvent
		}
		e, err := s.queries.LockIRLEventByUUID(ctx, u)
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, errNoEvent
		}
		return e.ID, err
	}
	source, id, _ := strings.Cut(key, ":")
	has, err := s.queries.GetIRLEventIDBySource(ctx, models.GetIRLEventIDBySourceParams{Source: source, ExternalID: id})
	if !errors.Is(err, pgx.ErrNoRows) {
		return has, err
	}
	l, err := s.fetch(ctx, source, id)
	if err != nil {
		return 0, err
	}
	made, err := s.importListing(ctx, *l, by)
	if err != nil {
		return 0, err
	}
	return s.pickedTwin(ctx, made, *l), nil
}
