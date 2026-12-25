package statsservice

import (
	"cmp"
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lithammer/shortuuid/v4"
	"github.com/matryer/is"
	"google.golang.org/protobuf/proto"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/finishedgames"
	"github.com/woogles-io/liwords/pkg/gamestats"
	"github.com/woogles-io/liwords/pkg/stores/clickhouse"
	commondb "github.com/woogles-io/liwords/pkg/stores/common"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/pkg/stores/user"
	pb "github.com/woogles-io/liwords/rpc/api/proto/stats_service"
)

const (
	pool  = "CSW19.classic.regular"
	blitz = "CSW19.classic.blitz"
)

var now = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

type setting int

func (s setting) StatsMinOpponentScore(context.Context, int) (int, error) { return int(s), nil }

type env struct {
	t    *testing.T
	s    *Service
	pg   *pgxpool.Pool
	ch   *clickhouse.DB
	ids  map[string]uint32
	n    int
	anon context.Context
	ctx  context.Context // alice, logged in
}

func setup(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	if err := commondb.RecreateTestDB("statsservice"); err != nil {
		t.Fatal(err)
	}
	pg, err := commondb.OpenTestingDB("statsservice")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	us, err := user.NewDBStore(pg)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, pg: pg, ch: testClickHouse(t), ids: map[string]uint32{}, anon: ctx}
	for _, u := range []string{"alice", "bob", "carol", "HastyBot"} {
		if err := us.New(ctx, &entity.User{Username: u, Email: u + "@woogles.io", UUID: u + "-uuid", IsBot: u == "HastyBot"}); err != nil {
			t.Fatal(err)
		}
		e.exec(`UPDATE users SET internal_bot = $1 WHERE username = $2`, u == "HastyBot", u)
		var id int32
		if err := pg.QueryRow(ctx, `SELECT id FROM users WHERE username = $1`, u).Scan(&id); err != nil {
			t.Fatal(err)
		}
		e.ids[u] = uint32(id)
	}
	e.ctx = apiserver.PlaceInContext(ctx, &entity.Session{Username: "alice", UserUUID: "alice-uuid"})
	e.s = New(us, models.New(pg), e.ch, setting(200))
	e.s.now = func() time.Time { return now }
	return e
}

func testClickHouse(t *testing.T) *clickhouse.DB {
	t.Helper()
	addr := os.Getenv("TEST_CLICKHOUSE_ADDR")
	if addr == "" {
		t.Fatal("TEST_CLICKHOUSE_ADDR is not set (docker compose up -d clickhouse; localhost:19000)")
	}
	ctx := context.Background()
	admin, err := clickhouse.Open(ctx, clickhouse.Config{Addr: addr, Database: "default", User: "default"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	name := "statsservice_test_" + shortuuid.New()[:10]
	if err := admin.Exec(ctx, fmt.Sprintf("CREATE DATABASE `%s`", name)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Exec(context.Background(), fmt.Sprintf("DROP DATABASE `%s` SYNC", name)) })
	db, err := clickhouse.Open(ctx, clickhouse.Config{Addr: addr, Database: name, User: "default"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := clickhouse.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	return db
}

func (e *env) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.pg.Exec(context.Background(), q, args...); err != nil {
		e.t.Fatal(err)
	}
}

// game records a finished game of a against b, and returns its id. change
// may edit the rows first: a's, then b's.
func (e *env) game(a, b string, score, opp int16, ended time.Time, change func(a, b *gamestats.PlayerGame)) string {
	e.t.Helper()
	e.n++
	id := fmt.Sprintf("game%04d", e.n)
	mk := func(me, them string, mine, theirs int16, first bool) gamestats.PlayerGame {
		result := "draw"
		if mine > theirs {
			result = "win"
		} else if mine < theirs {
			result = "loss"
		}
		return gamestats.PlayerGame{UserID: e.ids[me], EndedAt: ended, GameUUID: id, StartedAt: ended.Add(-20 * time.Minute),
			IsBot: me == "HastyBot", OpponentID: e.ids[them], OpponentIsBot: them == "HastyBot", WentFirst: first,
			Score: mine, OppScore: theirs, Result: result, EndReason: "standard", Lexicon: "CSW24", RatingKey: pool,
			Variant: "classic", TimeControl: "regular", ChallengeRule: "void", Rated: true, GameMode: "realtime",
			Round: -1, GameEvents: 24, Turns: 12, Plays: 12, Bingos: 2, TilesPlayed: 50, HighTurn: 80,
			HighTurnWord: "RETAINS", TimeUsedMs: 120000, ClockLeftMs: 60000, StatsVersion: gamestats.Version}
	}
	rows := []gamestats.PlayerGame{mk(a, b, score, opp, true), mk(b, a, opp, score, false)}
	if change != nil {
		change(&rows[0], &rows[1])
	}
	insert(e, "player_games", rows)
	return id
}

func insert[T any](e *env, table string, rows []T) {
	e.t.Helper()
	if err := e.ch.Insert(context.Background(), `INSERT INTO `+table, len(rows), func(b driver.Batch) error {
		for i := range rows {
			if err := b.AppendStruct(&rows[i]); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) play(who, game string, ended time.Time, idx uint16, word string, score int16, change func(*gamestats.Turn)) {
	e.t.Helper()
	valid := false
	t := gamestats.Turn{UserID: e.ids[who], EndedAt: ended, GameUUID: game, TurnIdx: idx, Lexicon: "CSW24", Kind: "play",
		Score: score, Word: word, WordsFormed: []string{word}, PhonyWords: []string{}, Phony: &valid,
		WordLen: uint8(len(word)), MsUsed: 10000, StatsVersion: gamestats.Version}
	if change != nil {
		change(&t)
	}
	insert(e, "turns", []gamestats.Turn{t})
}

func code(err error) connect.Code {
	if err == nil {
		return 0
	}
	return connect.CodeOf(err)
}

func TestSummaryIsLast100PerPool(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	start := now.AddDate(0, -3, 0)
	for i := range 105 { // the first five are losses
		score := int16(400)
		if i < 5 {
			score = 200
		}
		e.game("alice", "bob", score, 300, start.Add(time.Duration(i)*time.Hour), nil)
	}
	for i := range 3 {
		e.game("alice", "HastyBot", 350, 420, start.Add(time.Duration(i)*time.Minute),
			func(a, b *gamestats.PlayerGame) { a.RatingKey, b.RatingKey = blitz, blitz })
	}
	e.game("alice", "bob", 1000, 0, start, func(a, b *gamestats.PlayerGame) { a.ChallengeRule = "triple" })

	resp, err := e.s.GetPlayerSummary(e.anon, connect.NewRequest(&pb.PlayerSummaryRequest{Username: "alice"}))
	is.NoErr(err)
	is.Equal(len(resp.Msg.Pools), 2)
	p := resp.Msg.Pools[0]
	is.Equal(p.Pool, pool)
	is.True(proto.Equal(p.Record, &pb.Record{Games: 100, Wins: 100}))
	is.Equal(p.AverageScore, 400.0)
	is.Equal(p.BingosPerGame, 2.0)
	is.Equal(p.HighTurn, int32(80))
	is.True(proto.Equal(resp.Msg.Pools[1].Record, &pb.Record{Games: 3, Losses: 3}))
	// The totals are of all time in every window, and need no login.
	totals := &pb.Totals{Games: 108, Wins: 100, Points: 5*200 + 100*400 + 3*350, Bingos: 216}
	is.True(proto.Equal(resp.Msg.Totals, totals))

	resp, err = e.s.GetPlayerSummary(e.anon, connect.NewRequest(&pb.PlayerSummaryRequest{Username: "alice", Window: pb.Window_LAST_500}))
	is.NoErr(err)
	is.True(proto.Equal(resp.Msg.Pools[0].Record, &pb.Record{Games: 105, Wins: 100, Losses: 5}))
	is.True(proto.Equal(resp.Msg.Totals, totals))
	stats, err := e.s.GetPlayerStats(e.anon, connect.NewRequest(&pb.PlayerStatsRequest{Username: "alice", Pool: pool, Window: pb.Window_LAST_500}))
	is.NoErr(err)
	is.Equal(stats.Msg.Summary.Record.Games, int32(105))

	all := connect.NewRequest(&pb.PlayerSummaryRequest{Username: "alice", Window: pb.Window_ALL_TIME})
	_, err = e.s.GetPlayerSummary(e.anon, all)
	is.Equal(code(err), connect.CodeUnauthenticated)
	resp, err = e.s.GetPlayerSummary(e.ctx, all)
	is.NoErr(err)
	is.True(proto.Equal(resp.Msg.Pools[0].Record, &pb.Record{Games: 105, Wins: 100, Losses: 5}))

	// The default: all time, the last 500 without a login, a bot's last 100.
	for _, c := range []struct {
		ctx  context.Context
		user string
		want pb.Window
	}{
		{e.ctx, "alice", pb.Window_ALL_TIME},
		{e.anon, "alice", pb.Window_LAST_500},
		{e.ctx, "HastyBot", pb.Window_LAST_100},
		{e.anon, "HastyBot", pb.Window_LAST_100},
	} {
		def, err := e.s.GetPlayerSummary(c.ctx, connect.NewRequest(&pb.PlayerSummaryRequest{Username: c.user, Window: pb.Window_DEFAULT}))
		is.NoErr(err)
		is.Equal(def.Msg.Window, c.want)
		same, err := e.s.GetPlayerSummary(c.ctx, connect.NewRequest(&pb.PlayerSummaryRequest{Username: c.user, Window: c.want}))
		is.NoErr(err)
		is.True(proto.Equal(def.Msg, same.Msg))
	}

	// A reset hides what came before it, kept answers included.
	e.exec(`INSERT INTO user_actions (user_id, action_type, start_time, email_type) VALUES ($1, 6, $2, 0)`,
		e.ids["alice"], start.Add(102*time.Hour+time.Minute))
	resp, err = e.s.GetPlayerSummary(e.ctx, all)
	is.NoErr(err)
	is.Equal(len(resp.Msg.Pools), 1)
	is.Equal(resp.Msg.Pools[0].Record.Games, int32(2))
	is.Equal(resp.Msg.Totals.Games, int32(2))
}

// The window's games are the same ones that sorting all of them would give:
// with pools of every size and age, and games that ended at the same second
// on the window's edge.
func TestSummaryWindowsAgainstSortingEverything(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	rng := rand.New(rand.NewPCG(1, 2))
	var rows []gamestats.PlayerGame
	for p, n := range []int{1, 99, 100, 101, 130, 260, 501} {
		for i := range n {
			// Four games a second, so that ties cross the window's edge.
			ended := now.AddDate(-p, 0, 0).Add(time.Duration(i/4) * time.Second)
			rows = append(rows, gamestats.PlayerGame{UserID: e.ids["alice"], EndedAt: ended, GameUUID: fmt.Sprintf("p%d-%03d", p, rng.IntN(1000)*1000+i),
				StartedAt: ended, OpponentID: e.ids["bob"], Score: int16(rng.IntN(500)), OppScore: int16(rng.IntN(500)),
				Result: []string{"win", "loss", "draw"}[rng.IntN(3)], RatingKey: fmt.Sprintf("CSW19.classic.p%d", p), Rated: true,
				ChallengeRule: "void", Turns: 12, Bingos: uint16(rng.IntN(5)), HighTurn: int16(rng.IntN(150)), StatsVersion: gamestats.Version})
		}
	}
	insert(e, "player_games", rows)
	for w, last := range map[pb.Window]int{pb.Window_LAST_100: 100, pb.Window_LAST_500: 500} {
		var want []summaryRow
		is.NoErr(e.ch.Select(context.Background(), &want, `SELECT toString(rating_key) AS rating_key, `+summaryColumns+`
			FROM (SELECT * FROM `+countedGames+` ORDER BY ended_at DESC, game_uuid DESC LIMIT ? BY rating_key)
			GROUP BY rating_key ORDER BY games DESC, last_played DESC`, e.ids["alice"], time.Unix(0, 0), last))
		resp, err := e.s.GetPlayerSummary(e.anon, connect.NewRequest(&pb.PlayerSummaryRequest{Username: "alice", Window: w}))
		is.NoErr(err)
		is.Equal(len(want), 7)
		is.Equal(len(resp.Msg.Pools), len(want))
		for i := range want {
			if !proto.Equal(resp.Msg.Pools[i], want[i].proto()) {
				t.Errorf("last %d: got %v, want %v", last, resp.Msg.Pools[i], want[i].proto())
			}
		}
		is.Equal(resp.Msg.Totals.Games, int32(len(rows)))
	}
}

func TestSuspendedPlayersAreHidden(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	e.game("carol", "bob", 700, 300, now.AddDate(0, 0, -1), nil)
	e.game("bob", "carol", 600, 300, now.AddDate(0, 0, -1), nil)
	e.exec(`INSERT INTO user_actions (user_id, action_type, start_time, email_type) VALUES ($1, 1, NOW(), 0)`, e.ids["carol"])
	_, err := e.s.GetPlayerSummary(e.anon, connect.NewRequest(&pb.PlayerSummaryRequest{Username: "carol"}))
	is.Equal(code(err), connect.CodeNotFound)
	b, err := e.s.GetLeaderboard(e.anon, connect.NewRequest(&pb.LeaderboardRequest{Kind: pb.LeaderboardKind_HIGH_GAME}))
	is.NoErr(err)
	is.Equal(len(b.Msg.Entries), 1)
	is.Equal(b.Msg.Entries[0].Player.Username, "bob")
}

func TestBingoStreakEnds(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	ended := now.AddDate(0, 0, -1)
	g := e.game("alice", "bob", 500, 300, ended, nil)
	bingo := func(t *gamestats.Turn) { t.IsBingo = true }
	yes := true
	e.play("alice", g, ended, 0, "AAAAAAA", 70, bingo)
	e.play("alice", g, ended, 2, "", 0, func(t *gamestats.Turn) { t.Kind = "exchange" })
	e.play("alice", g, ended, 4, "BBBBBBB", 70, bingo)
	e.play("alice", g, ended, 6, "CCCCCCC", 71, bingo)
	e.play("alice", g, ended, 8, "DDDDDDD", 72, func(t *gamestats.Turn) { t.IsBingo = true; t.Phony = &yes })
	e.play("alice", g, ended, 10, "EEEEEEE", 73, bingo)
	resp, err := e.s.GetPlayerStats(e.anon, connect.NewRequest(&pb.PlayerStatsRequest{Username: "alice", Pool: pool}))
	is.NoErr(err)
	is.Equal(resp.Msg.Plays.BingoStreak, []string{"BBBBBBB", "CCCCCCC"})
	is.Equal(resp.Msg.Plays.BingoStreakStart.TurnNumber, int32(5))
	is.Equal(resp.Msg.Plays.BingoStreakStart.Score, int32(70))
}

func TestLatestLongBingos(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	old, ended := now.AddDate(0, 0, -2), now.AddDate(0, 0, -1)
	g0 := e.game("alice", "bob", 500, 300, old, nil)
	g1 := e.game("alice", "bob", 500, 300, ended, nil)
	bingo := func(t *gamestats.Turn) { t.IsBingo = true }
	yes := true
	e.play("alice", g0, old, 0, "AAAAAAAAA", 90, bingo)
	e.play("alice", g1, ended, 0, "BBBBBBBB", 80, bingo) // too short
	e.play("alice", g1, ended, 2, "CCCCCCCCCC", 60, bingo)
	e.play("alice", g1, ended, 4, "CCCCCCCCCCED", 20, nil) // an extension
	e.play("alice", g1, ended, 6, "DDDDDDDDD", 70, func(t *gamestats.Turn) { t.IsBingo = true; t.Phony = &yes })
	e.play("alice", g1, ended, 8, "EEEEEEEEE", 65, bingo)
	resp, err := e.s.GetPlayerStats(e.anon, connect.NewRequest(&pb.PlayerStatsRequest{Username: "alice", Pool: pool}))
	is.NoErr(err)
	var words []string
	for _, p := range resp.Msg.Plays.LatestLongBingos {
		words = append(words, p.Word)
	}
	is.Equal(words, []string{"EEEEEEEEE", "CCCCCCCCCC", "AAAAAAAAA"})
	is.Equal(resp.Msg.Plays.LatestLongBingos[1].TurnNumber, int32(3))
}

func TestPlayerStatsList(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	// Many ties, so the order depends on more than the score.
	for i := range 60 {
		at := now.Add(-time.Duration(i+1) * time.Hour)
		g := e.game("alice", "bob", int16(300+i%7), 200, at, nil)
		e.play("alice", g, at, 0, "AAAAAAAAA", int16(60+i%3), func(t *gamestats.Turn) { t.IsBingo = i%2 == 0 })
	}
	first, err := e.s.GetPlayerStats(e.anon, connect.NewRequest(&pb.PlayerStatsRequest{Username: "alice", Pool: pool}))
	is.NoErr(err)
	type entry struct {
		game  string
		score int32
		at    time.Time
	}
	games := func(gs []*pb.GameRef) (out []entry) {
		for _, g := range gs {
			is.Equal(g.Opponent.Username, "bob")
			out = append(out, entry{g.GameId, g.Score, g.EndedAt.AsTime()})
		}
		return
	}
	plays := func(ps []*pb.PlayRef) (out []entry) {
		for _, p := range ps {
			out = append(out, entry{p.GameId, p.Score, p.EndedAt.AsTime()})
		}
		return
	}
	byScore := func(a, b entry) int { return cmp.Or(cmp.Compare(b.score, a.score), a.at.Compare(b.at)) }
	latest := func(a, b entry) int { return b.at.Compare(a.at) }
	for _, c := range []struct {
		list  pb.StatsList
		got   []entry
		order func(a, b entry) int
		total int
		pages int
	}{
		{pb.StatsList_TOP_GAMES, games(first.Msg.TopGames), byScore, 60, 3},
		{pb.StatsList_TOP_PLAYS, plays(first.Msg.Plays.TopPlays), byScore, 60, 3},
		// 5 and 25 is all of them: there is no empty page after.
		{pb.StatsList_LATEST_LONG_BINGOS, plays(first.Msg.Plays.LatestLongBingos), latest, 30, 1},
	} {
		is.Equal(len(c.got), 5)
		pages := 0
		for offset := int32(5); offset > 0; pages++ {
			resp, err := e.s.GetPlayerStatsList(e.anon, connect.NewRequest(&pb.PlayerStatsListRequest{
				Username: "alice", Pool: pool, List: c.list, Offset: offset}))
			is.NoErr(err)
			c.got = append(append(c.got, games(resp.Msg.Games)...), plays(resp.Msg.Plays)...)
			offset = resp.Msg.NextOffset
		}
		is.Equal(pages, c.pages)
		is.Equal(len(c.got), c.total)
		is.True(slices.IsSortedFunc(c.got, c.order))
		seen := map[string]bool{}
		for _, g := range c.got {
			is.True(!seen[g.game])
			seen[g.game] = true
		}
	}

	ask := func(ctx context.Context, r *pb.PlayerStatsListRequest) connect.Code {
		r.Username, r.Pool = cmp.Or(r.Username, "alice"), pool
		_, err := e.s.GetPlayerStatsList(ctx, connect.NewRequest(r))
		if err == nil {
			return 0
		}
		return connect.CodeOf(err)
	}
	is.Equal(ask(e.anon, &pb.PlayerStatsListRequest{Window: pb.Window_ALL_TIME}), connect.CodeUnauthenticated)
	is.Equal(ask(e.ctx, &pb.PlayerStatsListRequest{Window: pb.Window_ALL_TIME, Offset: 5}), connect.Code(0))
	is.Equal(ask(e.anon, &pb.PlayerStatsListRequest{Offset: -1}), connect.CodeInvalidArgument)
	is.Equal(ask(e.anon, &pb.PlayerStatsListRequest{Offset: 500}), connect.CodeInvalidArgument)
	is.Equal(ask(e.anon, &pb.PlayerStatsListRequest{List: 9}), connect.CodeInvalidArgument)
}

func TestPlayerStats(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	t0 := now.AddDate(0, 0, -2)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	g1 := e.game("alice", "bob", 405, 400, at(0), func(a, _ *gamestats.PlayerGame) { a.MaxDeficit = 120 })
	// Starts right after g1 ended.
	e.game("alice", "HastyBot", 500, 300, at(30), nil)
	// Goofing off: a high score, mostly phonies. Lost, after a big lead.
	e.game("alice", "bob", 900, 950, at(200), func(a, _ *gamestats.PlayerGame) { a.PhonyPoints = 700; a.MaxLead = 150 })
	// Starts right after that loss. Overtime.
	e.game("bob", "alice", 350, 380, at(230), func(_, a *gamestats.PlayerGame) { a.ClockLeftMs = -1000 })
	e.play("alice", g1, at(0), 0, "RETAINS", 80, func(t *gamestats.Turn) { t.IsBingo = true; t.Combinations = 500 })
	e.play("alice", g1, at(0), 2, "RETAINS", 70, func(t *gamestats.Turn) { t.IsBingo = true; t.Combinations = 500; t.MsUsed = 2000 })
	e.play("alice", g1, at(0), 4, "ZYGOSIS", 90, func(t *gamestats.Turn) { t.IsBingo = true; t.Combinations = 5 })
	e.play("alice", g1, at(0), 6, "QI", 60, nil)
	e.play("alice", g1, at(0), 8, "ZZZ", 200, func(t *gamestats.Turn) { yes := true; t.Phony = &yes })
	rd := float32(100)
	insert(e, "rating_history", []finishedgames.RatingRow{{UserID: e.ids["bob"], SystemVersion: 2, RatingKey: pool,
		GameUUID: g1, TS: at(0), RatingBefore: 1812, RatingAfter: 1800, RDAfter: &rd, VolatilityAfter: &rd}})

	resp, err := e.s.GetPlayerStats(e.anon, connect.NewRequest(&pb.PlayerStatsRequest{Username: "alice", Pool: pool}))
	is.NoErr(err)
	m := resp.Msg
	is.True(proto.Equal(m.Summary.Record, &pb.Record{Games: 4, Wins: 3, Losses: 1}))
	is.Equal(m.Summary.HighGame, int32(500)) // not the 900
	is.True(proto.Equal(m.GoingFirst, &pb.Record{Games: 3, Wins: 2, Losses: 1}))
	is.True(proto.Equal(m.GoingSecond, &pb.Record{Games: 1, Wins: 1}))
	is.True(proto.Equal(m.AgainstBots, &pb.Record{Games: 1, Wins: 1}))
	is.True(proto.Equal(m.CloseGames, &pb.Record{Games: 1, Wins: 1}))
	is.Equal(m.LongestWinStreak, int32(2))
	is.Equal(m.CurrentWinStreak, int32(1))
	is.True(proto.Equal(m.AfterWin, &pb.Record{Games: 1, Wins: 1}))
	is.True(proto.Equal(m.AfterLoss, &pb.Record{Games: 1, Wins: 1}))
	is.Equal(m.Comebacks, int32(1))
	is.Equal(m.BlownLeads, int32(1))
	is.Equal(m.BiggestComeback.GameId, g1)
	is.Equal(m.BiggestComebackDeficit, int32(120))
	is.Equal(len(m.TopGames), 3)
	is.Equal(m.TopGames[0].Opponent.Username, "HastyBot")
	is.Equal(m.Time.Overtime, int32(1))
	is.Equal(m.Time.SecondsPerTurn, 10.0)
	is.Equal(m.BestWin.GameId, g1)
	is.Equal(m.BestWinOpponentRating, 1812.0)
	is.Equal(m.BiggestWin.Opponent.Username, "HastyBot")
	is.Equal(m.MostBingos.Score, int32(500)) // the higher score, of games with as many
	is.Equal(m.MostBingosCount, int32(2))
	p := m.Plays
	is.Equal(p.Plays, int32(4)) // not the phony
	is.Equal(p.BingoStreak, []string{"RETAINS", "RETAINS", "ZYGOSIS"})
	is.Equal(p.BingoStreakStart.TurnNumber, int32(1))
	is.Equal(p.AveragePlay, 75.0)
	is.Equal(p.BingosOf_7, int32(3))
	is.Equal(p.DistinctWords, int32(3))
	is.Equal(p.AverageOpening, 80.0)
	is.Equal(p.OpeningBingoRate, 1.0)
	is.Equal(p.FastPlayShare, 0.25)
	is.Equal(p.TopPlays[0].Word, "ZYGOSIS")
	is.Equal(p.TopPlays[0].TurnNumber, int32(5))
	is.Equal(p.BestNonBingo.Word, "QI")
	is.Equal(p.Rarest_7.Word, "ZYGOSIS")
	is.True(p.Rarest_8 == nil)
	is.Equal(len(p.FavoriteBingos), 1)
	is.Equal(p.FavoriteBingos[0].Count, int32(2))

	resp, err = e.s.GetPlayerStats(e.ctx, connect.NewRequest(&pb.PlayerStatsRequest{Username: "alice", Pool: pool,
		HumansOnly: true, Window: pb.Window_ALL_TIME}))
	is.NoErr(err)
	is.Equal(resp.Msg.Summary.Record.Games, int32(3))
	is.Equal(resp.Msg.Plays.Plays, int32(4))

	// A pool never played, and a bot's all-time stats.
	resp, err = e.s.GetPlayerStats(e.anon, connect.NewRequest(&pb.PlayerStatsRequest{Username: "alice", Pool: "NWL18.classic.blitz"}))
	is.NoErr(err)
	is.Equal(resp.Msg.Summary.Record.Games, int32(0))
	resp, err = e.s.GetPlayerStats(e.ctx, connect.NewRequest(&pb.PlayerStatsRequest{Username: "HastyBot", Pool: pool, Window: pb.Window_ALL_TIME}))
	is.NoErr(err)
	is.Equal(resp.Msg.Summary.Record.Losses, int32(1))
	is.True(resp.Msg.Plays == nil)

	tr, err := e.s.GetPlayerTrends(e.ctx, connect.NewRequest(&pb.PlayerTrendsRequest{Username: "alice", Pool: pool}))
	is.NoErr(err)
	is.Equal(len(tr.Msg.Points), 1)
	is.Equal(tr.Msg.Points[0].Month, "2026-12")
	is.Equal(tr.Msg.Points[0].BingosPerGame, 2.0)
}

func TestHeadToHeadAndOpponents(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	for i := range 12 {
		e.game("alice", "bob", 400, 350, now.Add(-time.Duration(i+1)*time.Hour), nil)
		e.game("alice", "carol", 300, 350, now.Add(-time.Duration(i+1)*time.Hour), nil)
	}
	e.game("alice", "HastyBot", 300, 350, now.Add(-time.Hour), nil)

	h2h := func(a, b string) *pb.HeadToHeadResponse {
		t.Helper()
		r, err := e.s.GetHeadToHead(e.ctx, connect.NewRequest(&pb.HeadToHeadRequest{Username: a, OpponentUsername: b}))
		is.NoErr(err)
		return r.Msg
	}
	r := h2h("alice", "bob")
	is.True(proto.Equal(r.Record, &pb.Record{Games: 12, Wins: 12}))
	is.Equal(r.AverageOpponentScore, 350.0)
	is.Equal(len(r.RecentGames), 10)
	// A bot's side is read from the human's.
	r = h2h("HastyBot", "alice")
	is.Equal(r.Player.Username, "HastyBot")
	is.True(proto.Equal(r.Record, &pb.Record{Games: 1, Wins: 1}))
	is.Equal(r.AverageScore, 350.0)
	is.Equal(r.RecentGames[0].Result, "win")
	is.Equal(r.RecentGames[0].Opponent.Username, "alice")

	_, err := e.s.GetHeadToHead(e.anon, connect.NewRequest(&pb.HeadToHeadRequest{Username: "alice", OpponentUsername: "bob"}))
	is.Equal(code(err), connect.CodeUnauthenticated)
	_, err = e.s.GetHeadToHead(e.ctx, connect.NewRequest(&pb.HeadToHeadRequest{Username: "alice", OpponentUsername: "ALICE"}))
	is.Equal(code(err), connect.CodeInvalidArgument)

	o, err := e.s.GetOpponents(e.ctx, connect.NewRequest(&pb.OpponentsRequest{Username: "alice", Pool: pool}))
	is.NoErr(err)
	is.Equal(len(o.Msg.MostPlayed), 2) // no bots
	is.Equal(len(o.Msg.Favorites), 1)
	is.Equal(o.Msg.Favorites[0].Opponent.Username, "bob")
	is.Equal(len(o.Msg.Nemeses), 1)
	is.Equal(o.Msg.Nemeses[0].Opponent.Username, "carol")
}

func TestRatings(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	row := func(who string, version uint16, game string, ts time.Time, before, after, rd float32) finishedgames.RatingRow {
		r := finishedgames.RatingRow{UserID: e.ids[who], SystemVersion: version, RatingKey: pool, GameUUID: game, TS: ts,
			RatingBefore: before, RatingAfter: after}
		if version > 1 {
			r.RDAfter, r.VolatilityAfter = &rd, &rd
		}
		return r
	}
	old := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC) // under version 1
	recent := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	insert(e, "rating_history", []finishedgames.RatingRow{
		row("alice", 1, "old", old, 1900, 2000, 0), row("HastyBot", 1, "old", old, 2050, 2025, 0),
		row("alice", 2, "old", old, 1600, 1700, 300), // the replay
		row("alice", 2, "new", recent, 1500, 1510, 80),
		row("alice", 2, "new2", recent.Add(time.Hour), 1510, 1505, 80),
	})
	h, err := e.s.GetRatingHistory(e.anon, connect.NewRequest(&pb.RatingHistoryRequest{Username: "alice", Pool: pool}))
	is.NoErr(err)
	is.Equal(len(h.Msg.Lines), 2)
	is.Equal(h.Msg.Lines[0].SystemVersion, int32(2))
	is.Equal(len(h.Msg.Lines[0].Points), 2)
	is.Equal(h.Msg.Lines[0].Points[1].Rating, float32(1505))
	is.Equal(h.Msg.Lines[0].Peak, float32(1510)) // not the 1700, before it was established
	is.True(h.Msg.Lines[0].Points[0].Provisional)
	is.True(!h.Msg.Lines[0].Points[1].Provisional)
	is.Equal(h.Msg.Lines[1].Points[0].Date, "2026-11-01")
	is.True(!h.Msg.Lines[1].Points[0].Provisional) // not known

	addGame := func(id string, ended time.Time, mode string, reason int) {
		e.exec(`INSERT INTO games (created_at, updated_at, uuid, type, player0_id, player1_id, game_end_reason, game_request)
			VALUES ($1, $1, $2, 0, $3, $4, $5, $6)`, ended, id, e.ids["alice"], e.ids["HastyBot"], reason,
			`{"lexicon":"CSW24","rules":{"variantName":"classic","boardLayoutName":"CrosswordGame","letterDistributionName":"english"},"initialTimeSeconds":1200,"ratingMode":"`+mode+`"}`)
	}
	addGame("old", old, "RATED", 1)
	addGame("new", recent, "RATED", 1)
	addGame("casual", recent, "CASUAL", 1)
	addGame("live", recent, "RATED", 0)
	addGame("justnow", recent, "RATED", 1)
	e.exec(`INSERT INTO rating_outbox (game_uuid, user_id, system_version, rating_key, lexicon, variant, time_control,
		rating_before, rating_after, rd_after, volatility_after, ended_at)
		VALUES ('justnow', $1, 2, $2, 'CSW24', 'classic', 'regular', 1505, 1520, 80, 0.06, NOW())`, e.ids["alice"], pool)
	change := func(id string) []*pb.RatingChange {
		t.Helper()
		r, err := e.s.GetGameRatingChange(e.ctx, connect.NewRequest(&pb.GameRatingChangeRequest{GameId: id}))
		is.NoErr(err)
		return r.Msg.Changes
	}
	// What the players saw then, not the replay; the bot's rating moved.
	c := change("old")
	is.Equal(len(c), 2)
	is.Equal(c[0].Before, 1900.0)
	is.Equal(c[1].Player.Username, "HastyBot")
	is.Equal(c[1].After, 2025.0)
	is.True(!c[1].Fixed)
	c = change("new")
	is.Equal(len(c), 2)
	is.Equal(c[0].After, 1510.0)
	is.True(c[1].Fixed)
	is.Equal(c[1].Before, 2050.0)
	is.Equal(change("justnow")[0].After, 1520.0)
	is.Equal(len(change("casual")), 0)
	_, err = e.s.GetGameRatingChange(e.ctx, connect.NewRequest(&pb.GameRatingChangeRequest{GameId: "live"}))
	is.Equal(code(err), connect.CodeInvalidArgument)
	_, err = e.s.GetGameRatingChange(e.ctx, connect.NewRequest(&pb.GameRatingChangeRequest{GameId: "nope"}))
	is.Equal(code(err), connect.CodeNotFound)
}

func TestSearchWord(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	for i := range 7 { // over three years
		e.play("bob", fmt.Sprintf("w%d", i), now.AddDate(0, -6*i, -1), 3, "MUZJIKS", 100+int16(i), nil)
	}
	e.play("HastyBot", "w0", now.AddDate(0, 0, -1), 4, "MUZJIKS", 120, nil)
	e.play("carol", "hook", now.AddDate(0, 0, -1), 5, "AT", 20, func(t *gamestats.Turn) { t.WordsFormed = []string{"AT", "MUZJIKS"} })
	e.play("bob", "es", now.AddDate(0, 0, -1), 1, "[CH]I[RR]O", 20, nil)
	e.play("bob", "ca", now.AddDate(0, 0, -1), 1, "NUL·LA", 20, nil)
	// The same play written twice, not merged yet.
	e.play("bob", "w0", now.AddDate(0, 0, -1), 3, "MUZJIKS", 100, nil)

	var got []string
	req := &pb.SearchWordRequest{Word: " muzjiks", PageSize: 3}
	pages := 0
	for {
		r, err := e.s.SearchWord(e.ctx, connect.NewRequest(req))
		is.NoErr(err)
		pages++
		for _, p := range r.Msg.Plays {
			is.Equal(p.Player.Username, "bob")
			got = append(got, p.Play.GameId)
		}
		if r.Msg.NextCursor == "" {
			break
		}
		req.Cursor = r.Msg.NextCursor
		is.True(pages < 10)
	}
	is.Equal(got, []string{"w0", "w1", "w2", "w3", "w4", "w5", "w6"})

	one := func(req *pb.SearchWordRequest) []*pb.WordPlay {
		t.Helper()
		r, err := e.s.SearchWord(e.ctx, connect.NewRequest(req))
		is.NoErr(err)
		return r.Msg.Plays
	}
	// One player's plays are searched all at once.
	all, err := e.s.SearchWord(e.ctx, connect.NewRequest(&pb.SearchWordRequest{Word: "MUZJIKS", Username: "bob"}))
	is.NoErr(err)
	is.Equal(len(all.Msg.Plays), 7)
	is.Equal(all.Msg.NextCursor, "")
	is.Equal(len(one(&pb.SearchWordRequest{Word: "MUZJIKS", IncludeBots: true})), 8)
	is.Equal(len(one(&pb.SearchWordRequest{Word: "MUZJIKS", Username: "carol"})), 1) // as a hook
	is.Equal(len(one(&pb.SearchWordRequest{Word: "MUZJIKS", Lexicon: "NWL23"})), 0)
	is.Equal(len(one(&pb.SearchWordRequest{Word: "chirro"})), 1)
	is.Equal(len(one(&pb.SearchWordRequest{Word: "nul·la"})), 1)

	for _, bad := range []*pb.SearchWordRequest{{Word: "A"}, {Word: "A%B"}, {Word: "CAT", Cursor: "x"}} {
		_, err := e.s.SearchWord(e.ctx, connect.NewRequest(bad))
		is.Equal(code(err), connect.CodeInvalidArgument)
	}
	_, err = e.s.SearchWord(e.anon, connect.NewRequest(&pb.SearchWordRequest{Word: "CAT"}))
	is.Equal(code(err), connect.CodeUnauthenticated)
}

func TestLeaderboards(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	last := now.AddDate(0, 0, -1)
	e.game("alice", "bob", 700, 210, last, nil)
	e.game("alice", "bob", 690, 300, last, nil)                                                                    // not alice's best
	e.game("bob", "carol", 1043, 0, last, nil)                                                                     // staged
	e.game("bob", "carol", 650, 260, now.AddDate(-1, 0, 0), func(b, _ *gamestats.PlayerGame) { b.HighTurn = 203 }) // last year
	e.game("carol", "HastyBot", 800, 300, last, nil)
	e.game("carol", "bob", 900, 400, last, func(c, _ *gamestats.PlayerGame) { c.PhonyPoints = 50 })
	board := func(r *pb.LeaderboardRequest) []string {
		t.Helper()
		resp, err := e.s.GetLeaderboard(e.anon, connect.NewRequest(r))
		is.NoErr(err)
		var out []string
		for _, x := range resp.Msg.Entries {
			out = append(out, fmt.Sprintf("%s %d", x.Player.Username, x.Value))
		}
		return out
	}
	game := pb.LeaderboardKind_HIGH_GAME
	is.Equal(board(&pb.LeaderboardRequest{Kind: game}), []string{"alice 700", "bob 650", "carol 260"})
	is.Equal(board(&pb.LeaderboardRequest{Kind: game, MinOpponentScore: proto.Int32(290)})[0], "alice 690") // 250: the 700 lost to 210
	is.Equal(board(&pb.LeaderboardRequest{Kind: game, MinOpponentScore: proto.Int32(0)})[0], "bob 1043")
	is.Equal(board(&pb.LeaderboardRequest{Kind: game, IncludeBotGames: true})[0], "carol 800")
	is.Equal(board(&pb.LeaderboardRequest{Kind: game, Period: pb.LeaderboardPeriod_THIS_YEAR})[0], "alice 700")
	is.Equal(board(&pb.LeaderboardRequest{Kind: pb.LeaderboardKind_HIGH_PLAY})[0], "bob 203")
	is.Equal(len(board(&pb.LeaderboardRequest{Kind: game, Pool: blitz})), 0)

	// Ratings: bob plays enough, carol isn't established, alice barely plays.
	for i := range 20 {
		e.game("bob", "carol", 400, 300, last.Add(-time.Duration(i)*time.Hour), nil)
	}
	rating := func(who string, r, rd float64) {
		e.exec(`UPDATE profiles SET ratings = $1 WHERE user_id = $2`, fmt.Sprintf(
			`{"Data":{%q:{"r":%f,"rd":%f,"v":0.06,"ts":%d}}}`, pool, r, rd, last.Unix()), e.ids[who])
	}
	rating("alice", 2000, 70)
	rating("bob", 1700.4, 70)
	rating("carol", 1900, 300)
	is.Equal(board(&pb.LeaderboardRequest{Kind: pb.LeaderboardKind_RATING, Pool: pool}), []string{"bob 1700"})
	_, err := e.s.GetLeaderboard(e.anon, connect.NewRequest(&pb.LeaderboardRequest{}))
	is.Equal(code(err), connect.CodeInvalidArgument)
}

func TestUnavailableWithoutClickHouse(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	e.s.ch = nil
	_, err := e.s.GetPlayerSummary(e.anon, connect.NewRequest(&pb.PlayerSummaryRequest{Username: "alice"}))
	is.Equal(code(err), connect.CodeUnavailable)
}

func TestCheckPool(t *testing.T) {
	is := is.New(t)
	for _, ok := range []string{"", "CSW19.classic.regular", "NWL18.classic_super.ultrablitz", "OMGNums.omgnums.corres"} {
		is.NoErr(checkPool(ok))
	}
	for _, bad := range []string{"CSW19", "CSW19.classic", "CSW19.classic.regular.x", "x' OR 1=1 -- ", "CSW19.classic.regular\n",
		strings.Repeat("A", 21) + ".classic.regular"} {
		is.Equal(code(checkPool(bad)), connect.CodeInvalidArgument)
	}
}
