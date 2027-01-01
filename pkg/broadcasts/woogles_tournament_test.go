package broadcasts

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/irlevents"
	omgstores "github.com/woogles-io/liwords/pkg/omgwords/stores"
	tstore "github.com/woogles-io/liwords/pkg/stores/tournament"
	"github.com/woogles-io/liwords/pkg/stores/user"
	tl "github.com/woogles-io/liwords/pkg/tournament"
	pb "github.com/woogles-io/liwords/rpc/api/proto/broadcast_service"
	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// The cases are also liwords-ui/src/tournament/tables.test.ts's.
func TestTableNumbersAsOnThePage(t *testing.T) {
	raw, err := os.ReadFile("testdata/table_numbers.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name      string
		Standings []string
		Lags      []uint32
		Complete  int
		Round     int
		Pairings  []string
		Want      []string
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	const seeds = "abcde"
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			is := is.New(t)
			x := &ipc.TournamentDivisionDataResponse{Players: &ipc.TournamentPersons{},
				Standings: map[int32]*ipc.RoundStandings{}, PairingMap: map[string]*ipc.Pairing{}}
			for _, s := range seeds {
				x.Players.Persons = append(x.Players.Persons, &ipc.TournamentPerson{Id: string(s)})
			}
			for r, order := range c.Standings {
				x.Standings[int32(r)] = &ipc.RoundStandings{}
				for _, s := range order {
					x.Standings[int32(r)].Standings = append(x.Standings[int32(r)].Standings, &ipc.PlayerStanding{PlayerId: string(s)})
				}
			}
			for r, lag := range c.Lags {
				x.RoundControls = append(x.RoundControls, &ipc.RoundControl{PairingLag: lag})
				if r > c.Complete || r == c.Round {
					continue
				}
				for i := range seeds {
					x.PairingMap[fmt.Sprint(r, i)] = &ipc.Pairing{Round: int32(r), Players: []int32{int32(i), int32(i)},
						Outcomes: []ipc.TournamentGameResult{ipc.TournamentGameResult_BYE, ipc.TournamentGameResult_BYE}}
				}
			}
			for _, p := range c.Pairings {
				x.PairingMap[p] = &ipc.Pairing{Round: int32(c.Round), Outcomes: make([]ipc.TournamentGameResult, 2),
					Players: []int32{int32(strings.IndexByte(seeds, p[0])), int32(strings.IndexByte(seeds, p[2]))}}
			}
			order, ok := tableOrder(x, pairingsByRound(x), c.Round)
			is.Equal(ok, c.Want != nil)
			var got []string
			for i, g := range order {
				got = append(got, fmt.Sprintf("%d:%c-%c", i+1, seeds[g.Players[0]], seeds[g.Players[1]]))
			}
			is.Equal(got, c.Want)
		})
	}
}

func TestForfeitedGameScores(t *testing.T) {
	is := is.New(t)
	scores := func(r1, r2 ipc.TournamentGameResult, s1, s2 int32) [2]int {
		a, b := gameScores(&ipc.Pairing{Players: []int32{0, 1}, Outcomes: []ipc.TournamentGameResult{r1, r2},
			Games: []*ipc.TournamentGame{{Scores: []int32{s1, s2}}}})
		return [2]int{a, b}
	}
	win, loss := ipc.TournamentGameResult_FORFEIT_WIN, ipc.TournamentGameResult_FORFEIT_LOSS
	is.Equal(scores(loss, win, -50, 0), [2]int{0, 50})
	is.Equal(scores(win, loss, 50, 0), [2]int{50, 0})
	is.Equal(scores(ipc.TournamentGameResult_WIN, ipc.TournamentGameResult_LOSS, 400, -12), [2]int{400, -12})
	is.Equal(scores(ipc.TournamentGameResult_NO_RESULT, ipc.TournamentGameResult_NO_RESULT, 3, 4), [2]int{0, 0})
}

func TestBroadcastTournament(t *testing.T) {
	is := is.New(t)
	ctx := context.Background()
	pool, q := setupFeedDB(t)
	us, err := user.NewDBStore(pool)
	is.NoErr(err)
	ts, err := tstore.NewDBStore(pool, nil)
	is.NoErr(err)
	docs, err := omgstores.NewGameDocumentStore(nil, pool)
	is.NoErr(err)
	meta, err := omgstores.NewDBStore(pool)
	is.NoErr(err)
	svc := NewBroadcastService(us, q, nil, docs, meta)
	svc.SetTournamentStore(ts)
	svc.SetTournamentEvents(irlevents.NewService(us, q, pool, noSites{}))
	exec := func(sql string, args ...any) {
		t.Helper()
		_, err := pool.Exec(ctx, sql, args...)
		is.NoErr(err)
	}
	for _, name := range []string{"dir", "codir", "looker", "other"} {
		is.NoErr(us.New(ctx, &entity.User{Username: name, Email: name + "@example.com", UUID: name}))
	}
	exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r
		WHERE u.username IN ('looker', 'other') AND r.name = 'Broadcast Creator'`)

	// Four players with no accounts, two rounds.
	div := tl.NewClassicDivision("Bethel", "A")
	_, err = div.AddPlayers(&ipc.TournamentPersons{Persons: []*ipc.TournamentPerson{
		{Id: "p1:Ann Ash", Rating: 1800}, {Id: "p2:Bob Bell", Rating: 1700},
		{Id: "p3:Cy Cole", Rating: 1600}, {Id: "p4:Di Dow", Rating: 1500}}})
	is.NoErr(err)
	_, _, err = div.SetRoundControls([]*ipc.RoundControl{
		{PairingMethod: ipc.PairingMethod_MANUAL, FirstMethod: ipc.FirstMethod_MANUAL_FIRST, GamesPerRound: 1, Round: 0},
		{PairingMethod: ipc.PairingMethod_MANUAL, FirstMethod: ipc.FirstMethod_MANUAL_FIRST, GamesPerRound: 1, Round: 1}})
	is.NoErr(err)
	pair := func(d *tl.ClassicDivision, r int, p1, p2 string) {
		t.Helper()
		_, err := d.SetPairing(p1, p2, r, ipc.TournamentGameResult_NO_RESULT)
		is.NoErr(err)
	}
	const ann, bob, cy, di = "p1:Ann Ash", "p2:Bob Bell", "p3:Cy Cole", "p4:Di Dow"
	pair(div, 0, di, bob)
	pair(div, 0, cy, ann)
	is.NoErr(div.StartRound(true))
	tm := &entity.Tournament{UUID: "tid", Name: "Bethel", Slug: "/tournament/bethel", Type: entity.TypeStandard,
		Directors: &ipc.TournamentPersons{Persons: []*ipc.TournamentPerson{
			{Id: "dir:dir"}, {Id: "codir:codir"}, {Id: "looker:looker", Rating: -1}}},
		Divisions: map[string]*entity.TournamentDivision{"A": {DivisionManager: div, ManagerType: entity.ClassicTournamentType}},
		ExtraMeta: &entity.TournamentMeta{IRLMode: true}}
	is.NoErr(ts.Create(ctx, tm))
	exec(`INSERT INTO tournament_directors (tournament_id, user_id, role)
		SELECT t.id, u.id, (CASE u.username WHEN 'looker' THEN 'readonly_director' ELSE 'director' END)::tournament_director_role
		FROM tournaments t, users u WHERE t.uuid = 'tid' AND u.username IN ('dir', 'codir', 'looker')`)

	broadcast := func(who string) (string, error) {
		r, err := svc.BroadcastTournament(asUser(who), connect.NewRequest(&pb.BroadcastTournamentRequest{
			TournamentId: "tid", Lexicon: "NWL23", LetterDistribution: "english", ChallengeRule: 2}))
		if err != nil {
			return "", err
		}
		return r.Msg.Slug, nil
	}
	for _, who := range []string{"looker", "other"} { // no director of it
		_, err := broadcast(who)
		is.Equal(connect.CodeOf(err), connect.CodePermissionDenied)
	}
	slug, err := broadcast("dir") // who needs no permission to make broadcasts
	is.NoErr(err)
	again, err := broadcast("dir")
	is.NoErr(err)
	is.Equal(again, slug)
	links := func() *pb.GetTournamentLinksResponse {
		t.Helper()
		r, err := svc.GetTournamentLinks(ctx, connect.NewRequest(&pb.GetTournamentLinksRequest{TournamentId: "tid"}))
		is.NoErr(err)
		return r.Msg
	}
	is.Equal(links().BroadcastSlug, slug)
	// Its event was made with it, once.
	own := links().EventSlug
	is.True(strings.HasPrefix(own, "bethel-"))
	is.Equal(slug, own)
	exec(`INSERT INTO irl_event_games (game_uuid, event_id) SELECT 'g', id FROM irl_events WHERE slug = $1`, own)
	is.Equal(links().EventGames, int32(1))
	// If it isn't an event's source, it goes by its broadcast's event.
	exec(`UPDATE irl_event_sources SET external_id = 'other'`)
	is.Equal(links().EventSlug, own)
	exec(`UPDATE irl_event_sources SET external_id = 'tid'`)

	get := func() *pb.GetBroadcastResponse {
		t.Helper()
		r, err := svc.GetBroadcast(ctx, connect.NewRequest(&pb.GetBroadcastRequest{Slug: slug}))
		is.NoErr(err)
		return r.Msg
	}
	b := get()
	// Its tournament's directors direct it, though only its maker is on its own
	// list.
	is.Equal(b.DirectorUsernames, []string{"codir", "dir"})
	is.Equal(b.TournamentDirectorUsernames, []string{"codir", "dir"})
	for who, want := range map[string]bool{"dir": true, "codir": true, "looker": false, "other": false} {
		u, err := us.Get(ctx, who)
		is.NoErr(err)
		can, err := svc.canDirect(ctx, u, func() (id int32) {
			is.NoErr(pool.QueryRow(ctx, `SELECT id FROM broadcasts WHERE slug = $1`, slug).Scan(&id))
			return id
		}())
		is.NoErr(err)
		is.Equal(can, want)
	}
	is.Equal(b.Divisions, []string{"A"})
	is.Equal(b.Broadcast.CurrentRound, int32(1))
	is.Equal(b.TotalRounds, int32(2))

	var feedID int32
	is.NoErr(pool.QueryRow(ctx, `SELECT id FROM broadcast_feeds`).Scan(&feedID))
	games := func(round int) (out []string) {
		for _, p := range GetRoundPairings(svc.feed(ctx, feedID).division("A"), round) {
			out = append(out, fmt.Sprintf("%d %s %d-%d %s", p.TableNumber, p.Player1Name, p.Player1Score, p.Player2Score, p.Player2Name))
		}
		return out
	}
	is.Equal(games(1), []string{"1 Cy Cole 0-0 Ann Ash", "2 Di Dow 0-0 Bob Bell"})

	// Each change makes the broadcast due at once.
	change := func(f func(d *tl.ClassicDivision)) {
		t.Helper()
		exec(`UPDATE broadcast_feeds SET next_poll_at = NOW() + INTERVAL '1 hour'`)
		got, lk, err := ts.LockForChange(ctx, "tid")
		is.NoErr(err)
		defer lk.Release()
		f(got.Divisions["A"].DivisionManager.(*tl.ClassicDivision))
		is.NoErr(lk.Save(ctx))
		is.NoErr(svc.PollDue(ctx))
	}
	result := func(d *tl.ClassicDivision, r int, p1, p2 string, s1, s2 int, amend bool) {
		t.Helper()
		r1, r2 := ipc.TournamentGameResult_WIN, ipc.TournamentGameResult_LOSS
		if s1 < s2 {
			r1, r2 = r2, r1
		}
		_, err := d.SubmitResult(r, p1, p2, s1, s2, r1, r2, ipc.GameEndReason_STANDARD, amend, 0, "")
		is.NoErr(err)
	}
	change(func(d *tl.ClassicDivision) {
		result(d, 0, cy, ann, 350, 450, false)
		result(d, 0, di, bob, 420, 400, false)
		pair(d, 1, di, cy)
		pair(d, 1, ann, bob)
	})
	is.Equal(games(1), []string{"1 Cy Cole 350-450 Ann Ash", "2 Di Dow 420-400 Bob Bell"})
	is.Equal(games(2), []string{"1 Ann Ash 0-0 Bob Bell", "2 Di Dow 0-0 Cy Cole"})
	is.Equal(get().Players[0].Name, "Ann Ash")
	is.Equal(get().Players[0].Spread, int32(100))

	// A corrected score puts Di first, but nobody changes tables.
	change(func(d *tl.ClassicDivision) { result(d, 0, di, bob, 600, 400, true) })
	is.Equal(get().Players[0].Name, "Di Dow")
	is.Equal(games(2), []string{"1 Ann Ash 0-0 Bob Bell", "2 Di Dow 0-0 Cy Cole"})

	// Pairing the round again before it is played numbers it afresh.
	change(func(d *tl.ClassicDivision) {
		pair(d, 1, bob, di)
		pair(d, 1, cy, ann)
	})
	is.Equal(games(2), []string{"1 Bob Bell 0-0 Di Dow", "2 Cy Cole 0-0 Ann Ash"})

	// Editing the broadcast can't point it elsewhere.
	_, err = svc.UpdateBroadcast(asUser("codir"), connect.NewRequest(&pb.UpdateBroadcastRequest{Slug: slug, Name: "New name",
		BroadcastUrl: "http://example.com", BroadcastUrlFormat: "tsh_newt_json", PollIntervalSeconds: 60, Active: true, ChallengeRule: 2}))
	is.NoErr(err)
	is.Equal(get().Broadcast.Name, "New name")
	is.Equal(get().Broadcast.BroadcastUrl, "tid")
	is.Equal(get().Broadcast.BroadcastUrlFormat, formatWooglesTournament)

	// It ends with its tournament, when its time is up, or by hand.
	ended := func(want bool) {
		t.Helper()
		is.Equal(get().Ended, want)
		is.Equal(links().BroadcastEnded, want)
	}
	ended(false)
	exec(`UPDATE tournaments SET is_finished = true`)
	ended(true)
	exec(`UPDATE tournaments SET is_finished = false`)
	exec(`UPDATE broadcast_feeds SET poll_end_time = NOW() - INTERVAL '1 minute'`)
	ended(true)
	exec(`UPDATE broadcast_feeds SET poll_end_time = NOW() + INTERVAL '1 hour'`)
	ended(false)
	// Not while another of its feeds goes on.
	exec(`INSERT INTO broadcast_feeds (broadcast_id, label, url) SELECT broadcast_id, 'B', 'http://x' FROM broadcast_feeds`)
	exec(`UPDATE tournaments SET is_finished = true`)
	ended(false)
	exec(`UPDATE broadcasts SET active = false`)
	ended(true)
}

// noSites is no other sites to look for events on.
type noSites struct{ irlevents.Sites }
