package statsexport

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	macondoconfig "github.com/domino14/macondo/config"
	"github.com/domino14/macondo/gcgio"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lithammer/shortuuid/v4"
	"github.com/matryer/is"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores/clickhouse"
	commondb "github.com/woogles-io/liwords/pkg/stores/common"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/pkg/stores/user"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

const pkg = "statsexport"

var cfg = config.DefaultConfig()

func TestMain(m *testing.M) {
	cfg.MacondoConfig().Set(macondoconfig.ConfigDefaultLexicon, "CSW19")
	os.Exit(m.Run())
}

// env is a Postgres test database with two players, and a ClickHouse
// database of its own with the stats tables.
type env struct {
	pool  *pgxpool.Pool
	q     *models.Queries
	ch    *clickhouse.DB
	ids   map[string]int32 // users.id by uuid
	ctx   context.Context
	clock time.Time
}

func setup(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	if err := commondb.RecreateTestDB(pkg); err != nil {
		t.Fatal(err)
	}
	pool, err := commondb.OpenTestingDB(pkg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	us, err := user.NewDBStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{pool: pool, q: models.New(pool), ids: map[string]int32{}, ctx: ctx,
		clock: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
	for _, u := range []string{"alice", "bob"} {
		if err := us.New(ctx, &entity.User{Username: u, Email: u + "@woogles.io", UUID: u + "-uuid"}); err != nil {
			t.Fatal(err)
		}
		var id int32
		if err := pool.QueryRow(ctx, `SELECT id FROM users WHERE uuid = $1`, u+"-uuid").Scan(&id); err != nil {
			t.Fatal(err)
		}
		e.ids[u+"-uuid"] = id
	}
	e.ch = clickhouseDB(t)
	if _, err := clickhouse.Migrate(ctx, e.ch); err != nil {
		t.Fatal(err)
	}
	return e
}

// clickhouseDB is a database of its own on the test server
// (TEST_CLICKHOUSE_ADDR), dropped when the test ends.
func clickhouseDB(t *testing.T) *clickhouse.DB {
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
	name := "statsexport_test_" + shortuuid.New()[:10]
	if err := admin.Exec(ctx, fmt.Sprintf("CREATE DATABASE `%s`", name)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Exec(context.Background(), fmt.Sprintf("DROP DATABASE `%s` SYNC", name)) })
	db, err := clickhouse.Open(ctx, clickhouse.Config{Addr: addr, Database: name, User: "default"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func (e *env) exporter() *Exporter {
	x := New(e.q, e.ch, cfg.WGLConfig())
	x.now = func() time.Time { return e.clock }
	return x
}

// game is a finished game to insert: a fixture's history, its players
// alice (who moved first) and bob.
type game struct {
	id        string
	reason    pb.GameEndReason
	gameType  pb.GameType
	winner    int
	swapped   bool // games.player0_id is the history's second player, as in some old games
	changedAt time.Time
	casual    bool
	// turnRows: the game has its turn rows (and no history bytea), as games
	// finishing once the export runs do. Otherwise only the bytea, as games
	// archived before it.
	turnRows bool
	archived bool
}

func (e *env) insert(t *testing.T, g game) *macondopb.GameHistory {
	t.Helper()
	h, err := gcgio.ParseGCG(cfg.MacondoConfig(), "../stats/testdata/josh_nationals_round_18.gcg")
	if err != nil {
		t.Fatal(err)
	}
	h.Players[0].UserId, h.Players[1].UserId = "alice-uuid", "bob-uuid"
	h.Winner = int32(g.winner)
	hist, err := proto.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	mode := pb.RatingMode_RATED
	if g.casual {
		mode = pb.RatingMode_CASUAL
	}
	req, err := protojson.Marshal(&pb.GameRequest{Lexicon: "CSW19",
		ChallengeRule: macondopb.ChallengeRule_FIVE_POINT, RatingMode: mode,
		InitialTimeSeconds: 1500, Rules: &pb.GameRules{BoardLayoutName: entity.CrosswordGame,
			LetterDistributionName: "english", VariantName: "classic"}})
	if err != nil {
		t.Fatal(err)
	}
	p0, p1 := e.ids["alice-uuid"], e.ids["bob-uuid"]
	if g.swapped {
		p0, p1 = p1, p0
	}
	ended := g.changedAt.Add(-time.Second)
	var key *string
	if g.archived {
		k := "archive/" + g.id
		key = &k
	}
	if g.turnRows {
		hist = nil // only the rows: the export must not need the bytea
	}
	_, err = e.pool.Exec(e.ctx, `INSERT INTO games (uuid, player0_id, player1_id, timers, started,
		game_end_reason, winner_idx, loser_idx, type, game_request, history, created_at, updated_at,
		history_s3_key)
		VALUES ($1, $2, $3, $4, true, $5, $6, $7, $8, $9, $10, $11, $11, $12)`,
		g.id, p0, p1, fmt.Sprintf(`{"lu": %d, "ts": %d}`, ended.UnixMilli(), ended.Add(-time.Hour).UnixMilli()),
		int(g.reason), g.winner, 1-g.winner, int(g.gameType), string(req), hist, ended.Add(-time.Hour), key)
	if err != nil {
		t.Fatal(err)
	}
	if g.turnRows {
		for i, ev := range h.Events {
			js, err := protojson.Marshal(ev)
			if err != nil {
				t.Fatal(err)
			}
			bin, err := proto.Marshal(ev)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.pool.Exec(e.ctx, `INSERT INTO game_turns (game_uuid, turn_idx, event, event_bin)
				VALUES ($1, $2, $3, $4)`, g.id, i, string(js), bin); err != nil {
				t.Fatal(err)
			}
		}
	}
	// The official scores, the board's unless a penalty changes them. In
	// the games row's player order.
	official := [2]int32{h.FinalScores[0], h.FinalScores[1]}
	if g.swapped {
		official[0], official[1] = official[1], official[0]
	}
	for i, p := range []int32{p0, p1} {
		if g.reason == pb.GameEndReason_NONE {
			break // a live game has none yet
		}
		_, err = e.pool.Exec(e.ctx, `INSERT INTO game_players (game_uuid, player_id, player_index, score,
			won, game_end_reason, created_at, game_type, opponent_id, opponent_score, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
			g.id, p, i, official[i], i == g.winner, int(g.reason), ended.Add(-time.Hour), int(g.gameType),
			[]int32{p1, p0}[i], official[1-i], g.changedAt)
		if err != nil {
			t.Fatal(err)
		}
	}
	return h
}

type pgRow struct {
	UserID         uint32 `ch:"user_id"`
	Result         string `ch:"result"`
	ResultAdjusted bool   `ch:"result_adjusted"`
	Score          int16  `ch:"score"`
	WentFirst      bool   `ch:"went_first"`
	Bingos         uint16 `ch:"bingos"`
}

func (e *env) playerGames(t *testing.T, id string) []pgRow {
	t.Helper()
	var rows []pgRow
	if err := e.ch.Select(e.ctx, &rows, `SELECT user_id, result, result_adjusted, score, went_first, bingos
		FROM player_games FINAL WHERE game_uuid = ? ORDER BY went_first DESC`, id); err != nil {
		t.Fatal(err)
	}
	return rows
}

func (e *env) count(t *testing.T, query string, args ...any) uint64 {
	t.Helper()
	var n uint64
	if err := e.ch.QueryRow(e.ctx, query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A run exports the games that finished since the watermark, skips the ones
// with no stats, and moves the watermark; running again changes nothing.
func TestExportStats(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	at := e.clock.Add(-30 * time.Second)
	h := e.insert(t, game{id: "done", reason: pb.GameEndReason_STANDARD, winner: 1, changedAt: at, turnRows: true})
	e.insert(t, game{id: "aborted", reason: pb.GameEndReason_ABORTED, winner: 0, changedAt: at})
	e.insert(t, game{id: "annotated", reason: pb.GameEndReason_STANDARD, gameType: pb.GameType_ANNOTATED,
		winner: 0, changedAt: at})
	e.insert(t, game{id: "old", reason: pb.GameEndReason_STANDARD, winner: 0,
		changedAt: e.clock.Add(-time.Hour)}) // before the export began: the backfill's

	x := e.exporter()
	is.NoErr(x.ExportStats(e.ctx))
	rows := e.playerGames(t, "done")
	is.Equal(len(rows), 2)
	is.Equal(rows[0].UserID, uint32(e.ids["alice-uuid"])) // she moved first
	is.Equal(rows[0].Result, "loss")
	is.Equal(rows[1].Result, "win")
	is.Equal(int32(rows[0].Score), h.FinalScores[0])
	is.True(!rows[0].ResultAdjusted)
	is.Equal(e.count(t, `SELECT count() FROM turns FINAL WHERE game_uuid = 'done'`), uint64(len(h.Events)))
	is.Equal(e.count(t, `SELECT count() FROM player_games FINAL WHERE game_uuid IN ('aborted', 'annotated', 'old')`), uint64(0))
	mark, err := x.watermark(e.ctx, statsWatermark)
	is.NoErr(err)
	is.True(mark.Equal(at))

	// Again: the same rows, not twice as many.
	is.NoErr(x.ExportStats(e.ctx))
	is.Equal(e.count(t, `SELECT count() FROM player_games FINAL`), uint64(2))
	is.Equal(e.count(t, `SELECT count() FROM turns FINAL`), uint64(len(h.Events)))
}

// A league penalty rewrites a finished game's winner and its game_players
// rows; the next run exports the game again, with the official result and
// the board's scores.
func TestExportStatsAfterALeaguePenalty(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	h := e.insert(t, game{id: "league", reason: pb.GameEndReason_STANDARD, winner: 1,
		changedAt: e.clock.Add(-30 * time.Second), turnRows: true})
	_, err := e.pool.Exec(e.ctx, `UPDATE games SET season_id = $1 WHERE uuid = 'league'`, uuid.New())
	is.NoErr(err)
	x := e.exporter()
	is.NoErr(x.ExportStats(e.ctx))
	is.Equal(e.playerGames(t, "league")[1].Result, "win")

	// The penalty, as leagues.sql applies it to the cheater (bob, the board's
	// winner): his score 100 under his opponent's, the result flipped.
	e.clock = e.clock.Add(10 * time.Minute)
	_, err = e.pool.Exec(e.ctx, `UPDATE games SET winner_idx = 0, loser_idx = 1 WHERE uuid = 'league'`)
	is.NoErr(err)
	_, err = e.pool.Exec(e.ctx, `UPDATE game_players SET
		score = CASE WHEN player_index = 1 THEN opponent_score - 100 ELSE score END,
		opponent_score = CASE WHEN player_index = 0 THEN score - 100 ELSE opponent_score END,
		won = (player_index = 0), updated_at = $1 WHERE game_uuid = 'league'`, e.clock.Add(-time.Second))
	is.NoErr(err)
	is.NoErr(x.ExportStats(e.ctx))
	rows := e.playerGames(t, "league")
	is.Equal(rows[0].Result, "win")
	is.Equal(rows[1].Result, "loss")
	is.True(rows[0].ResultAdjusted)
	is.Equal(int32(rows[1].Score), h.FinalScores[1]) // the board's
}

// A game read from the history bytea (one archived before the export ran):
// in some old games games.player0_id is the history's second player, so
// players are matched by UUID.
func TestExportStatsMatchesPlayersByUUID(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	e.insert(t, game{id: "swapped", reason: pb.GameEndReason_STANDARD, winner: 1, swapped: true,
		changedAt: e.clock.Add(-30 * time.Second)})
	is.NoErr(e.exporter().ExportStats(e.ctx))
	rows := e.playerGames(t, "swapped")
	is.Equal(len(rows), 2)
	is.Equal(rows[0].UserID, uint32(e.ids["alice-uuid"]))
	is.True(rows[0].WentFirst)
}

func (e *env) outbox(t *testing.T) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM rating_outbox`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Ratings move from the outbox to rating_history and leave the outbox; if
// ClickHouse refuses them, they stay for the next run.
func TestExportRatings(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	ended := e.clock.Add(-time.Minute)
	for i, u := range []string{"alice-uuid", "bob-uuid"} {
		_, err := e.pool.Exec(e.ctx, `INSERT INTO rating_outbox (game_uuid, user_id, system_version,
			rating_key, lexicon, variant, time_control, rating_before, rating_after, rd_after,
			volatility_after, ended_at) VALUES ('g1', $1, 2, 'CSW24.classic.blitz', 'CSW24', 'classic',
			'blitz', $2, $3, 80, 0.06, $4)`, e.ids[u], 1500+100*i, 1510+100*i, ended)
		is.NoErr(err)
	}
	x := e.exporter()

	// ClickHouse refusing them: they stay.
	is.NoErr(e.ch.Exec(e.ctx, `RENAME TABLE rating_history TO rating_history_away`))
	is.True(x.ExportRatings(e.ctx) != nil)
	is.Equal(e.outbox(t), 2)
	is.NoErr(e.ch.Exec(e.ctx, `RENAME TABLE rating_history_away TO rating_history`))

	is.NoErr(x.ExportRatings(e.ctx))
	is.Equal(e.outbox(t), 0)
	var got []struct {
		UserID uint32    `ch:"user_id"`
		Before float32   `ch:"rating_before"`
		After  float32   `ch:"rating_after"`
		TS     time.Time `ch:"ts"`
		RD     *float32  `ch:"rd_after"`
	}
	is.NoErr(e.ch.Select(e.ctx, &got, `SELECT user_id, rating_before, rating_after, ts, rd_after
		FROM rating_history FINAL WHERE system_version = 2 ORDER BY rating_before`))
	is.Equal(len(got), 2)
	is.Equal(got[0].UserID, uint32(e.ids["alice-uuid"]))
	is.Equal([2]float32{got[0].Before, got[0].After}, [2]float32{1500, 1510})
	is.True(got[0].TS.Equal(ended))
	is.Equal(*got[0].RD, float32(80))

	is.NoErr(x.ExportRatings(e.ctx)) // nothing left
	is.Equal(e.count(t, `SELECT count() FROM rating_history`), uint64(2))
}

// Without a stats database, or before its tables exist, the exports do
// nothing at all.
func TestNotReadyDoesNothing(t *testing.T) {
	is := is.New(t)
	q := &panicQueries{}
	is.NoErr(New(q, nil, cfg.WGLConfig()).ExportStats(context.Background()))
	is.NoErr(New(q, nil, cfg.WGLConfig()).ExportRatings(context.Background()))
	unmigrated, err := clickhouse.Open(context.Background(), clickhouse.Config{
		Addr: "127.0.0.1:1", Database: "x", User: "default"})
	is.NoErr(err)
	is.NoErr(New(q, unmigrated, cfg.WGLConfig()).ExportStats(context.Background()))
	is.NoErr(New(q, unmigrated, cfg.WGLConfig()).ExportRatings(context.Background()))
}

type panicQueries struct{ Queries }

func (e *env) turnRows(t *testing.T, id string) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(e.ctx, `SELECT count(*) FROM game_turns WHERE game_uuid = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Only rated games are exported. A finished game's turn rows, which the
// export reads, stay until the game is both archived and read; then the
// export deletes them, casual games' too. A live game's are never touched.
func TestExportStatsKeepsTurnRowsUntilReadAndArchived(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	at := e.clock.Add(-30 * time.Second)
	h := e.insert(t, game{id: "rated", reason: pb.GameEndReason_STANDARD, winner: 1, changedAt: at, turnRows: true})
	e.insert(t, game{id: "casual", reason: pb.GameEndReason_STANDARD, winner: 1, changedAt: at, turnRows: true, casual: true})
	e.insert(t, game{id: "live", reason: pb.GameEndReason_NONE, changedAt: at, turnRows: true, archived: true})
	n := len(h.Events)

	x := e.exporter()
	is.NoErr(x.ExportStats(e.ctx))
	is.Equal(len(e.playerGames(t, "rated")), 2)
	is.Equal(len(e.playerGames(t, "casual")), 0) // rated games only
	// Read, but not archived yet: kept.
	is.Equal([3]int{e.turnRows(t, "rated"), e.turnRows(t, "casual"), e.turnRows(t, "live")}, [3]int{n, n, n})

	// Archived since (as archival does with the export on: the rows stay).
	_, err := e.pool.Exec(e.ctx, `UPDATE games SET history_s3_key = 'archive/' || uuid WHERE uuid IN ('rated', 'casual')`)
	is.NoErr(err)
	is.NoErr(x.ExportStats(e.ctx)) // nothing new to export; it still frees rows
	is.Equal([3]int{e.turnRows(t, "rated"), e.turnRows(t, "casual"), e.turnRows(t, "live")}, [3]int{0, 0, n})
	is.Equal(len(e.playerGames(t, "rated")), 2) // the stats stay

	// A game archived that the export hasn't read: its game_players rows are
	// after the watermark (it finished between a run's read and its
	// clean-up). Its rows stay until a run reads it.
	e.insert(t, game{id: "later", reason: pb.GameEndReason_STANDARD, winner: 0,
		changedAt: e.clock.Add(time.Hour), turnRows: true, archived: true})
	mark, err := x.watermark(e.ctx, statsWatermark)
	is.NoErr(err)
	is.NoErr(x.freeTurns(e.ctx, mark))
	is.Equal(e.turnRows(t, "later"), n)
	is.NoErr(x.ExportStats(e.ctx)) // reads it, then frees it
	is.Equal(len(e.playerGames(t, "later")), 2)
	is.Equal(e.turnRows(t, "later"), 0)
}

// Each run frees the turn rows of the games read in the hour before the
// watermark; once an hour it frees every read, archived game's, which
// catches one archived later than that.
func TestExportStatsFreesLateArchivedGamesHourly(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	x := e.exporter()
	is.NoErr(x.ExportStats(e.ctx)) // the first run's full pass, over nothing

	// Read long before the watermark (here, before the export began), and
	// only now archived, as after an archival that failed for hours.
	e.insert(t, game{id: "late", reason: pb.GameEndReason_STANDARD, winner: 0,
		changedAt: e.clock.Add(-3 * time.Hour), turnRows: true, archived: true})
	e.insert(t, game{id: "recent", reason: pb.GameEndReason_STANDARD, winner: 0,
		changedAt: e.clock.Add(-10 * time.Second), turnRows: true, archived: true})
	n := e.turnRows(t, "late")

	e.clock = e.clock.Add(time.Minute)
	is.NoErr(x.ExportStats(e.ctx))
	is.Equal(e.turnRows(t, "recent"), 0) // in the hour: freed
	is.Equal(e.turnRows(t, "late"), n)   // outside it: waits for the hourly pass

	e.clock = e.clock.Add(time.Hour)
	is.NoErr(x.ExportStats(e.ctx))
	is.Equal(e.turnRows(t, "late"), 0)
}
