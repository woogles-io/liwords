package broadcasts

// Broadcasts of in-person tournaments that are run on Woogles.
//
// Such a broadcast's feed is made from the tournament here instead of being
// fetched from a site: broadcast_url holds the tournament's ID. From there on
// it is a feed like any other, stored and served the same way.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/zerolog/log"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/auth/rbac"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores/models"
	pb "github.com/woogles-io/liwords/rpc/api/proto/broadcast_service"
	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

const formatWooglesTournament = "woogles_tournament"

// tournamentPollSeconds is how often the feed is made again. Saving the
// tournament also makes its broadcast due (PollBroadcastsOfTournament), so this
// is only a fallback.
const tournamentPollSeconds = 300

// TournamentGetter is the part of the tournament store broadcasts need.
type TournamentGetter interface {
	Get(ctx context.Context, id string) (*entity.Tournament, error)
}

func (bs *BroadcastService) SetTournamentStore(ts TournamentGetter) {
	bs.tournaments = ts
}

// tournamentFeed makes the feed of a tournament. prev is the broadcast's
// stored feed, if any, whose tables it keeps to.
func (bs *BroadcastService) tournamentFeed(ctx context.Context, id string, prev *parsedFeed) ([]byte, error) {
	if bs.tournaments == nil {
		return nil, errors.New("no tournament store")
	}
	t, err := bs.tournaments.Get(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("load tournament: %w", err)
	}
	divs := make(map[string]*FeedData, len(t.Divisions))
	for name, d := range t.Divisions {
		if d.DivisionManager == nil {
			continue
		}
		x, err := d.DivisionManager.GetXHRResponse()
		if err != nil {
			return nil, err
		}
		var before *FeedData
		if prev != nil {
			before = prev.divisions[name]
		}
		divs[name] = divisionFeed(name, x, before)
	}
	return json.Marshal(divs)
}

// roundPairings are a round's pairings by the indexes of their players.
type roundPairings map[int32]*ipc.Pairing

func hasResult(p *ipc.Pairing) bool {
	return p != nil && len(p.Outcomes) == 2 &&
		p.Outcomes[0] != ipc.TournamentGameResult_NO_RESULT &&
		p.Outcomes[1] != ipc.TournamentGameResult_NO_RESULT
}

// games are the pairings of a round between two players, leaving out byes,
// forfeits and rounds not played, which pair a player with no one else.
func (r roundPairings) games() []*ipc.Pairing {
	var out []*ipc.Pairing
	for _, idx := range slices.Sorted(maps.Keys(r)) {
		if p := r[idx]; p.Players[0] != p.Players[1] && idx == min(p.Players[0], p.Players[1]) {
			out = append(out, p)
		}
	}
	return out
}

func pairingsByRound(x *ipc.TournamentDivisionDataResponse) []roundPairings {
	rounds := make([]roundPairings, len(x.RoundControls))
	for i := range rounds {
		rounds[i] = roundPairings{}
	}
	for _, key := range slices.Sorted(maps.Keys(x.PairingMap)) {
		p := x.PairingMap[key]
		if p == nil || len(p.Players) != 2 || int(p.Round) < 0 || int(p.Round) >= len(rounds) ||
			slices.ContainsFunc(p.Players, func(i int32) bool { return i < 0 || int(i) >= len(x.Players.GetPersons()) }) {
			continue
		}
		rounds[p.Round][p.Players[0]] = p
		rounds[p.Round][p.Players[1]] = p
	}
	return rounds
}

// tableOrder gives a round's games in the order of their tables, 1 first, or
// false if the standings that decide it aren't final yet.
//
// It must number tables as the tournament's page does: see tableNumbers in
// liwords-ui/src/tournament/tables.ts, which says why it goes by these
// standings. Both are tested on testdata/table_numbers.json.
func tableOrder(x *ipc.TournamentDivisionDataResponse, rounds []roundPairings, round int) ([]*ipc.Pairing, bool) {
	persons := x.Players.GetPersons()
	basis := round - 1 - int(x.RoundControls[round].GetPairingLag())
	for r := 0; r <= basis; r++ {
		for i := range persons {
			if !hasResult(rounds[r][int32(i)]) {
				return nil, false
			}
		}
	}
	places := map[string]int{}
	if basis >= 0 {
		for i, s := range x.Standings[int32(basis)].GetStandings() {
			places[s.PlayerId] = i
		}
	}
	// Anyone those standings leave out places after everyone in them, by seed.
	place := func(i int32) int {
		if int(i) < len(persons) {
			if at, ok := places[persons[i].Id]; ok {
				return at
			}
		}
		return len(places) + int(i)
	}
	best := func(p *ipc.Pairing) int { return min(place(p.Players[0]), place(p.Players[1])) }
	games := rounds[round].games()
	slices.SortStableFunc(games, func(a, b *ipc.Pairing) int { return cmp.Compare(best(a), best(b)) })
	return games, true
}

// tables numbers the tables of a round's games. before has the numbers the
// stored feed gave them.
//
// Claims and annotations are by table, and players sit at them, so a number
// must not change once the round is under way, even if an earlier score is
// corrected and the standings it came from change.
func tables(x *ipc.TournamentDivisionDataResponse, rounds []roundPairings, round int,
	before func(*ipc.Pairing) int) map[*ipc.Pairing]int {

	games := rounds[round].games()
	kept, taken := map[*ipc.Pairing]int{}, map[int]bool{}
	started := false
	for _, g := range games {
		started = started || hasResult(g)
		if n := before(g); n > 0 && !taken[n] {
			kept[g], taken[n] = n, true
		}
	}
	if len(kept) == len(games) {
		return kept
	}
	order, final := tableOrder(x, rounds, round)
	if !started {
		// It was paired again before anyone had played.
		kept, taken = map[*ipc.Pairing]int{}, map[int]bool{}
	}
	if !final {
		return kept
	}
	next := 1
	for _, g := range order {
		if kept[g] != 0 {
			continue
		}
		for taken[next] {
			next++
		}
		kept[g], taken[next] = next, true
	}
	return kept
}

// gameScores gives the scores of a game that has its result in.
func gameScores(p *ipc.Pairing) (int, int) {
	if !hasResult(p) {
		return 0, 0
	}
	var s1, s2 int
	if len(p.Games) > 0 && len(p.Games[0].Scores) == 2 {
		s1, s2 = int(p.Games[0].Scores[0]), int(p.Games[0].Scores[1])
	}
	forfeited := func(r ipc.TournamentGameResult) bool {
		return r == ipc.TournamentGameResult_FORFEIT_WIN || r == ipc.TournamentGameResult_FORFEIT_LOSS
	}
	if forfeited(p.Outcomes[0]) || forfeited(p.Outcomes[1]) {
		// A forfeited game's scores can be 0 and -50. Feeds have them as
		// 50 and 0.
		low := min(s1, s2, 0)
		s1, s2 = s1-low, s2-low
	}
	return s1, s2
}

// divisionFeed makes a division's part of the feed.
func divisionFeed(name string, x *ipc.TournamentDivisionDataResponse, before *FeedData) *FeedData {
	rounds := pairingsByRound(x)
	fd := &FeedData{DivisionName: name, TotalRounds: len(rounds), CurrentRound: max(int(x.CurrentRound)+1, 0)}

	standings := map[string]*FeedRecord{}
	for _, s := range x.Standings[x.CurrentRound].GetStandings() {
		standings[s.PlayerId] = &FeedRecord{
			Wins:   float64(s.Wins) + float64(s.Draws)/2,
			Losses: float64(s.Losses) + float64(s.Draws)/2,
			Spread: int(s.Spread),
			Played: int(s.Wins + s.Losses + s.Draws),
		}
	}
	for i, p := range x.Players.GetPersons() {
		// In person, players needn't have accounts: the ID is one the
		// tournament made and the name the director gave.
		key, playerName, _ := strings.Cut(p.Id, ":")
		record := standings[p.Id]
		if record == nil {
			record = &FeedRecord{}
		}
		fd.Players = append(fd.Players, FeedPlayer{
			ID: i + 1, Key: key, Name: normalizePlayerName(playerName), Rating: int(p.Rating), Record: record,
			Scores: make([]int, len(rounds)), Pairings: make([]int, len(rounds)),
			Boards: make([]int, len(rounds)), P12: make([]int, len(rounds)),
		})
	}

	for r := range rounds {
		numbers := tables(x, rounds, r, func(p *ipc.Pairing) int {
			return before.tableOf(r, fd.Players[p.Players[0]].Key, fd.Players[p.Players[1]].Key)
		})
		for _, g := range rounds[r].games() {
			s1, s2 := gameScores(g)
			// The first of a pairing goes first.
			for i, score := range []int{s1, s2} {
				p := &fd.Players[g.Players[i]]
				p.Pairings[r] = int(g.Players[1-i]) + 1
				p.Scores[r] = score
				p.Boards[r] = numbers[g]
				p.P12[r] = i + 1
			}
		}
	}
	return fd
}

// tableOf is the table two players had in a round (from 0) of this feed, or 0.
func (fd *FeedData) tableOf(round int, key1, key2 string) int {
	if fd == nil {
		return 0
	}
	for _, p := range fd.Players {
		if p.Key != key1 || round >= len(p.Pairings) || round >= len(p.Boards) {
			continue
		}
		if opp := findPlayer(fd.Players, p.Pairings[round]); opp != nil && opp.Key == key2 {
			return p.Boards[round]
		}
	}
	return 0
}

// tournamentToBroadcast loads an in-person tournament that the user directs.
func (bs *BroadcastService) tournamentToBroadcast(ctx context.Context, u *entity.User, id string) (*entity.Tournament, error) {
	t, err := bs.tournaments.Get(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apiserver.NotFound("tournament not found")
	}
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if t.ExtraMeta == nil || !t.ExtraMeta.IRLMode {
		return nil, apiserver.InvalidArg("only in-person tournaments can be broadcast")
	}
	allowed, err := rbac.HasPermission(ctx, bs.queries, u.ID, rbac.CanManageTournaments)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if !allowed && !slices.Contains(fullDirectors(t), u.UUID) {
		return nil, apiserver.PermissionDenied("not a director of this tournament")
	}
	return t, nil
}

// fullDirectors are the user IDs of a tournament's directors, without those who
// can only look (whose rating is -1).
func fullDirectors(t *entity.Tournament) (ids []string) {
	for _, d := range t.Directors.GetPersons() {
		if d.Rating != -1 {
			id, _, _ := strings.Cut(d.Id, ":")
			ids = append(ids, id)
		}
	}
	return ids
}

// broadcastOfTournament gives a tournament's broadcast, with an empty slug if
// it has none.
func (bs *BroadcastService) broadcastOfTournament(ctx context.Context, id string) (models.GetBroadcastOfTournamentRow, error) {
	row, err := bs.queries.GetBroadcastOfTournament(ctx, id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return row, apiserver.InternalErr(err)
	}
	return row, nil
}

func (bs *BroadcastService) GetTournamentLinks(ctx context.Context, req *connect.Request[pb.GetTournamentLinksRequest]) (
	*connect.Response[pb.GetTournamentLinksResponse], error) {

	b, err := bs.broadcastOfTournament(ctx, req.Msg.TournamentId)
	if err != nil {
		return nil, err
	}
	resp := &pb.GetTournamentLinksResponse{BroadcastSlug: b.Slug}
	if b.Slug != "" {
		if resp.BroadcastEnded, err = bs.queries.BroadcastEnded(ctx, b.ID); err != nil {
			return nil, apiserver.InternalErr(err)
		}
	}
	e, err := bs.queries.GetEventOfTournament(ctx, req.Msg.TournamentId)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, apiserver.InternalErr(err)
	}
	resp.EventSlug, resp.EventGames = e.Slug, e.Games
	return connect.NewResponse(resp), nil
}

func (bs *BroadcastService) BroadcastTournament(ctx context.Context, req *connect.Request[pb.BroadcastTournamentRequest]) (
	*connect.Response[pb.BroadcastTournamentResponse], error) {

	u, err := apiserver.AuthUser(ctx, bs.userStore)
	if err != nil {
		return nil, err
	}
	allowed, err := rbac.HasPermission(ctx, bs.queries, u.ID, rbac.CanCreateBroadcasts)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	if !allowed {
		return nil, apiserver.PermissionDenied("not permitted to create broadcasts")
	}
	m := req.Msg
	if m.Lexicon == "" || m.LetterDistribution == "" {
		return nil, apiserver.InvalidArg("lexicon and letter_distribution are required")
	}
	t, err := bs.tournamentToBroadcast(ctx, u, m.TournamentId)
	if err != nil {
		return nil, err
	}

	// "/tournament/bethel" is broadcast at "bethel", or "bethel-2" if another
	// broadcast is there.
	base := t.Slug[strings.LastIndex(t.Slug, "/")+1:]
	if base == "" {
		base = t.UUID
	}
	var made models.CreateBroadcastRow
	slug := ""
	for n := 1; slug == ""; n++ {
		// Also after losing a slug, maybe to the same request sent twice.
		if b, err := bs.broadcastOfTournament(ctx, t.UUID); err != nil {
			return nil, err
		} else if b.Slug != "" {
			return connect.NewResponse(&pb.BroadcastTournamentResponse{Slug: b.Slug}), nil
		}
		try := base
		if n > 1 {
			try = fmt.Sprintf("%s-%d", base, n)
		}
		made, err = bs.queries.CreateBroadcast(ctx, models.CreateBroadcastParams{
			Uuid: uuid.New(), Slug: try, Name: t.Name,
			BroadcastUrl: t.UUID, BroadcastUrlFormat: formatWooglesTournament,
			PollIntervalSeconds: tournamentPollSeconds,
			Lexicon:             m.Lexicon, BoardLayout: "CrosswordGame", LetterDistribution: m.LetterDistribution,
			ChallengeRule: m.ChallengeRule, CreatorID: int32(u.ID),
		})
		if pgErr := (*pgconn.PgError)(nil); errors.As(err, &pgErr) && pgErr.Code == "23505" && n < 20 {
			continue
		}
		if err != nil {
			return nil, apiserver.InternalErr(err)
		}
		slug = try
	}

	directors := []uint{u.ID}
	for _, id := range fullDirectors(t) {
		d, err := bs.userStore.GetByUUID(ctx, id)
		if err != nil {
			log.Err(err).Str("user", id).Msg("broadcast-tournament-director")
			continue
		}
		directors = append(directors, d.ID)
	}
	for _, id := range directors {
		if err := bs.queries.AddBroadcastDirector(ctx, models.AddBroadcastDirectorParams{
			BroadcastID: made.ID, UserID: int32(id)}); err != nil {
			log.Err(err).Msg("add-broadcast-director-failed")
		}
	}
	// So that its page has the pairings when they get there. If this fails, the
	// poller does it.
	if _, err := bs.pollBroadcast(ctx, made.ID, made.Uuid.String(), slug, t.UUID, formatWooglesTournament); err != nil {
		log.Err(err).Str("slug", slug).Msg("broadcast-poll-failed")
	}
	return connect.NewResponse(&pb.BroadcastTournamentResponse{Slug: slug}), nil
}
