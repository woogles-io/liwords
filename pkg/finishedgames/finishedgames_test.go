package finishedgames

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	macondoconfig "github.com/domino14/macondo/config"
	"github.com/domino14/macondo/gcgio"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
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

const pkg = "finishedgames"

var cfg = config.DefaultConfig()

func TestMain(m *testing.M) {
	cfg.MacondoConfig().Set(macondoconfig.ConfigDefaultLexicon, "CSW19")
	os.Exit(m.Run())
}

// env is a Postgres test database with two players, and a ClickHouse
// database of its own with the stats tables.
type env struct {
	pool *pgxpool.Pool
	q    *models.Queries
	ch   *clickhouse.DB
	ids  map[string]int32 // users.id by uuid
	ctx  context.Context
	s3   *fakeArchiver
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
	e := &env{pool: pool, q: models.New(pool), ids: map[string]int32{}, ctx: ctx}
	e.s3 = &fakeArchiver{pool: pool, stored: map[string]*macondopb.GameHistory{}}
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
	name := "finishedgames_test_" + shortuuid.New()[:10]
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

// fakeArchiver stands in for S3: the upload records the key, as
// CommitArchival does, or fails; Fetch reads what the test archived.
type fakeArchiver struct {
	pool   *pgxpool.Pool
	mu     sync.Mutex
	calls  []string
	err    error
	stored map[string]*macondopb.GameHistory
}

func (f *fakeArchiver) Fetch(_ context.Context, key string) (*macondopb.GameHistory, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	h, ok := f.stored[key]
	if !ok {
		return nil, fmt.Errorf("no such key %s", key)
	}
	return proto.Clone(h).(*macondopb.GameHistory), nil
}

func (f *fakeArchiver) ArchiveAndCleanup(ctx context.Context, g *entity.Game) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, g.GameID())
	if f.err != nil {
		return f.err
	}
	_, err := f.pool.Exec(ctx, `UPDATE games SET history_s3_key = 'archive/' || uuid WHERE uuid = $1`, g.GameID())
	return err
}

// games stands in for the game store: the archiver only needs the ID.
type games struct{}

func (games) Get(_ context.Context, id string) (*entity.Game, error) {
	g := &entity.Game{}
	g.SetHistory(&macondopb.GameHistory{Uid: id})
	return g, nil
}

func (e *env) job(ch *clickhouse.DB, archiver Archiver) *Job {
	return New(e.q, games{}, archiver, ch, cfg.WGLConfig())
}

// testGame is a finished game to insert, with its turn rows and its history
// bytea, queued as ending it does: a fixture's history, its players alice
// (who moved first) and bob.
type testGame struct {
	id       string
	reason   pb.GameEndReason
	gameType pb.GameType
	winner   int
	swapped  bool // games.player0_id is the history's second player, as in some old games
	casual   bool
	noTurns  bool // no turn rows, as a game archived (archived) or with no moves
	archived bool
	season   *uuid.UUID
	ended    time.Time // default 2026-12-19 11:59
	unqueued bool      // finished before the outbox: not queued
}

func (e *env) insert(t *testing.T, g testGame) *macondopb.GameHistory {
	t.Helper()
	h, err := gcgio.ParseGCG(cfg.MacondoConfig(), "../gamestats/testdata/josh_nationals_round_18.gcg")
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
	ended := g.ended
	if ended.IsZero() {
		ended = time.Date(2026, 12, 19, 11, 59, 0, 0, time.UTC)
	}
	// The last move, then the server ending the game two minutes later, as
	// for a game lost on time: games are dated by the end.
	lastMove := ended.Add(-2 * time.Minute)
	var key *string
	if g.archived {
		k := "archive/" + g.id
		key = &k
		e.s3.mu.Lock()
		e.s3.stored[k] = proto.Clone(h).(*macondopb.GameHistory)
		e.s3.mu.Unlock()
	}
	var season any
	if g.season != nil {
		season = *g.season
	}
	_, err = e.pool.Exec(e.ctx, `INSERT INTO games (uuid, player0_id, player1_id, timers, started,
		game_end_reason, winner_idx, loser_idx, type, game_request, history, created_at, updated_at,
		history_s3_key, season_id)
		VALUES ($1, $2, $3, $4, true, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
		g.id, p0, p1, fmt.Sprintf(`{"lu": %d, "ts": %d}`, lastMove.UnixMilli(), ended.Add(-time.Hour).UnixMilli()),
		int(g.reason), g.winner, 1-g.winner, int(g.gameType), string(req), hist, ended.Add(-time.Hour), ended,
		key, season)
	if err != nil {
		t.Fatal(err)
	}
	if !g.noTurns {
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
	// The official scores, the board's unless a penalty changes them, in
	// the games row's player order.
	official := [2]int32{h.FinalScores[0], h.FinalScores[1]}
	if g.swapped {
		official[0], official[1] = official[1], official[0]
	}
	for i, p := range []int32{p0, p1} {
		_, err = e.pool.Exec(e.ctx, `INSERT INTO game_players (game_uuid, player_id, player_index, score,
			won, game_end_reason, created_at, game_type, opponent_id, opponent_score, updated_at,
			league_season_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
			g.id, p, i, official[i], i == g.winner, int(g.reason), ended.Add(-time.Hour), int(g.gameType),
			[]int32{p1, p0}[i], official[1-i], ended, season)
		if err != nil {
			t.Fatal(err)
		}
	}
	if !g.unqueued {
		if err := e.q.QueueFinishedGame(e.ctx, g.id); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

type pgRow struct {
	UserID         uint32    `ch:"user_id"`
	Result         string    `ch:"result"`
	ResultAdjusted bool      `ch:"result_adjusted"`
	Score          int16     `ch:"score"`
	WentFirst      bool      `ch:"went_first"`
	EndedAt        time.Time `ch:"ended_at"`
}

func (e *env) playerGames(t *testing.T, id string) []pgRow {
	t.Helper()
	var rows []pgRow
	if err := e.ch.Select(e.ctx, &rows, `SELECT user_id, result, result_adjusted, score, went_first, ended_at
		FROM player_games FINAL WHERE game_uuid = ? ORDER BY went_first DESC`, id); err != nil {
		t.Fatal(err)
	}
	return rows
}

func (e *env) chCount(t *testing.T, query string, args ...any) uint64 {
	t.Helper()
	var n uint64
	if err := e.ch.QueryRow(e.ctx, query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *env) pgCount(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(e.ctx, query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *env) turnRows(t *testing.T, id string) int {
	return e.pgCount(t, `SELECT count(*) FROM game_turns WHERE game_uuid = $1`, id)
}

func (e *env) queued(t *testing.T, id string) int {
	return e.pgCount(t, `SELECT count(*) FROM finished_games WHERE game_uuid = $1`, id)
}

// makeDue makes a game whose last attempt failed due again.
func (e *env) makeDue(t *testing.T, id string) {
	t.Helper()
	if _, err := e.pool.Exec(e.ctx, `UPDATE finished_games SET next_attempt_at = now() WHERE game_uuid = $1`, id); err != nil {
		t.Fatal(err)
	}
}

// A rated game is archived, its stats exported from its turn rows, and then
// its turn rows and its outbox row go; there is nothing left to do after.
func TestRatedGame(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	h := e.insert(t, testGame{id: "rated", reason: pb.GameEndReason_STANDARD, winner: 1})
	_, err := e.pool.Exec(e.ctx, `UPDATE games SET history = NULL WHERE uuid = 'rated'`)
	is.NoErr(err) // read from its turn rows, not the bytea
	j := e.job(e.ch, e.s3)

	is.NoErr(j.Run(e.ctx))
	is.Equal(e.s3.calls, []string{"rated"})
	rows := e.playerGames(t, "rated")
	is.Equal(len(rows), 2)
	// When the server ended it, not the last move.
	is.True(rows[0].EndedAt.Equal(time.Date(2026, 12, 19, 11, 59, 0, 0, time.UTC)))
	is.Equal(rows[0].UserID, uint32(e.ids["alice-uuid"])) // she moved first
	is.Equal(rows[0].Result, "loss")
	is.Equal(rows[1].Result, "win")
	is.Equal(int32(rows[0].Score), h.FinalScores[0])
	is.True(!rows[0].ResultAdjusted)
	is.Equal(e.chCount(t, `SELECT count() FROM turns FINAL WHERE game_uuid = 'rated'`), uint64(len(h.Events)))
	is.Equal(e.turnRows(t, "rated"), 0)
	is.Equal(e.queued(t, "rated"), 0)

	is.NoErr(j.Run(e.ctx)) // nothing waiting
	is.Equal(len(e.s3.calls), 1)
}

// Casual and aborted games are archived but not exported; a cancelled one is
// neither. All of them are done after one run, their turn rows gone.
func TestGamesWithNoStats(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	e.insert(t, testGame{id: "casual", reason: pb.GameEndReason_STANDARD, winner: 1, casual: true})
	e.insert(t, testGame{id: "aborted", reason: pb.GameEndReason_ABORTED, winner: 0})
	e.insert(t, testGame{id: "cancelled", reason: pb.GameEndReason_CANCELLED, winner: 0, noTurns: true})

	is.NoErr(e.job(e.ch, e.s3).Run(e.ctx))
	is.Equal(len(e.s3.calls), 2) // not the cancelled one
	is.Equal(e.chCount(t, `SELECT count() FROM player_games`), uint64(0))
	for _, id := range []string{"casual", "aborted", "cancelled"} {
		is.Equal(e.turnRows(t, id), 0)
		is.Equal(e.queued(t, id), 0)
	}
}

// A game whose upload fails keeps its turn rows and its outbox row, which
// records the error and waits; once due again, it is done. Its stats are
// exported meanwhile, and not twice.
func TestArchiveFailure(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	h := e.insert(t, testGame{id: "g", reason: pb.GameEndReason_STANDARD, winner: 1})
	e.s3.err = errors.New("s3 is down")
	j := e.job(e.ch, e.s3)

	is.NoErr(j.Run(e.ctx))
	is.Equal(e.turnRows(t, "g"), len(h.Events))
	var attempts int
	var lastErr string
	var wait time.Duration
	is.NoErr(e.pool.QueryRow(e.ctx, `SELECT attempts, last_error,
		EXTRACT(EPOCH FROM next_attempt_at - now())::int * interval '1 second'
		FROM finished_games WHERE game_uuid = 'g'`).Scan(&attempts, &lastErr, &wait))
	is.Equal(attempts, 1)
	is.Equal(lastErr, "archive: s3 is down")
	is.True(wait > 50*time.Second && wait <= time.Minute)

	is.NoErr(j.Run(e.ctx)) // not due yet
	is.Equal(len(e.s3.calls), 1)

	e.s3.err = nil
	e.makeDue(t, "g")
	is.NoErr(j.Run(e.ctx))
	is.Equal(e.turnRows(t, "g"), 0)
	is.Equal(e.queued(t, "g"), 0)
	is.Equal(len(e.playerGames(t, "g")), 2)
}

// If ClickHouse refuses the stats, the game keeps its turn rows and waits;
// once it accepts them, it is done.
func TestExportFailure(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	h := e.insert(t, testGame{id: "g", reason: pb.GameEndReason_STANDARD, winner: 1})
	j := e.job(e.ch, e.s3)
	is.NoErr(e.ch.Exec(e.ctx, `RENAME TABLE player_games TO player_games_away`))

	is.NoErr(j.Run(e.ctx))
	is.Equal(e.turnRows(t, "g"), len(h.Events))
	is.Equal(e.queued(t, "g"), 1)
	is.Equal(len(e.s3.calls), 1) // archived regardless

	is.NoErr(e.ch.Exec(e.ctx, `RENAME TABLE player_games_away TO player_games`))
	e.makeDue(t, "g")
	is.NoErr(j.Run(e.ctx))
	is.Equal(len(e.playerGames(t, "g")), 2)
	is.Equal(e.turnRows(t, "g"), 0)
	is.Equal(len(e.s3.calls), 1) // not archived twice
}

// Without a stats database games are archived and done; without S3 their
// stats are exported and their turn rows kept, since nothing else holds
// their history.
func TestWithoutClickHouseOrS3(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	e.insert(t, testGame{id: "noch", reason: pb.GameEndReason_STANDARD, winner: 1})
	is.NoErr(e.job(nil, e.s3).Run(e.ctx))
	is.Equal(e.turnRows(t, "noch"), 0)
	is.Equal(e.queued(t, "noch"), 0)
	is.Equal(e.chCount(t, `SELECT count() FROM player_games`), uint64(0))

	h := e.insert(t, testGame{id: "nos3", reason: pb.GameEndReason_STANDARD, winner: 1})
	is.NoErr(e.job(e.ch, nil).Run(e.ctx))
	is.Equal(len(e.playerGames(t, "nos3")), 2)
	is.Equal(e.turnRows(t, "nos3"), len(h.Events))
	is.Equal(e.queued(t, "nos3"), 0)
}

// A league penalty queues the game again; it is exported again with the
// official result -- from its S3 copy, its turn rows being gone -- and the
// board's scores.
func TestLeaguePenaltyRequeues(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	season := e.season(t)
	h := e.insert(t, testGame{id: "league", reason: pb.GameEndReason_STANDARD, winner: 1, season: &season})
	j := e.job(e.ch, e.s3)
	is.NoErr(j.Run(e.ctx))
	is.Equal(e.playerGames(t, "league")[1].Result, "win")
	is.Equal(e.queued(t, "league"), 0)
	e.s3.stored["archive/league"] = h // what the archive uploaded

	// bob, the board's winner, cheated.
	_, err := e.q.PenalizePlayerSeasonGames(e.ctx, models.PenalizePlayerSeasonGamesParams{
		CheaterID: pgtype.Int4{Int32: e.ids["bob-uuid"], Valid: true},
		SeasonID:  pgtype.UUID{Bytes: season, Valid: true},
	})
	is.NoErr(err)
	is.Equal(e.queued(t, "league"), 1)

	is.NoErr(j.Run(e.ctx))
	rows := e.playerGames(t, "league")
	// Replaced, not added beside: the penalty left the game's end alone.
	is.Equal(len(rows), 2)
	is.True(rows[0].EndedAt.Equal(time.Date(2026, 12, 19, 11, 59, 0, 0, time.UTC)))
	is.Equal(rows[0].Result, "win")
	is.Equal(rows[1].Result, "loss")
	is.True(rows[0].ResultAdjusted)
	is.Equal(int32(rows[1].Score), h.FinalScores[1]) // the board's
	is.Equal(e.queued(t, "league"), 0)
	is.Equal(len(e.s3.calls), 1)
}

// A run that read a game before a penalty queued it again leaves the new
// row for the next run.
func TestCompleteKeepsARequeuedGame(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	e.insert(t, testGame{id: "g", reason: pb.GameEndReason_STANDARD, winner: 1})
	due, err := e.q.DueFinishedGames(e.ctx, 10)
	is.NoErr(err)
	is.NoErr(e.q.MarkFinishedGamesExported(e.ctx, []string{"g"}))
	_, err = e.pool.Exec(e.ctx, `UPDATE finished_games SET queued_at = now() + interval '1 second',
		exported_at = NULL WHERE game_uuid = 'g'`) // as the penalty does
	is.NoErr(err)
	n, err := e.q.CompleteFinishedGame(e.ctx, models.CompleteFinishedGameParams{
		GameUuid: "g", QueuedAt: due[0].QueuedAt, DeleteTurns: true})
	is.NoErr(err)
	is.Equal(n, int64(0))
	is.Equal(e.queued(t, "g"), 1)
	is.True(e.turnRows(t, "g") > 0)
}

// A game read from the history bytea (one whose turn rows are gone): in some
// old games games.player0_id is the history's second player, so players are
// matched by UUID.
func TestBytea(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	e.insert(t, testGame{id: "old", reason: pb.GameEndReason_STANDARD, winner: 1, swapped: true,
		noTurns: true, archived: true})
	is.Equal(e.queued(t, "old"), 0) // an archived game isn't queued by saving it
	_, err := e.pool.Exec(e.ctx, `INSERT INTO finished_games (game_uuid) VALUES ('old')`)
	is.NoErr(err) // as a penalty queues it
	is.NoErr(e.job(e.ch, e.s3).Run(e.ctx))
	rows := e.playerGames(t, "old")
	is.Equal(len(rows), 2)
	is.Equal(rows[0].UserID, uint32(e.ids["alice-uuid"]))
	is.True(rows[0].WentFirst)
}

// season makes a league season for league games.
func (e *env) season(t *testing.T) uuid.UUID {
	t.Helper()
	league, season := uuid.New(), uuid.New()
	if _, err := e.q.CreateLeague(e.ctx, models.CreateLeagueParams{
		Uuid: league, Name: "League", Slug: uuid.NewString(), Settings: []byte(`{}`),
		IsActive:  pgtype.Bool{Bool: true, Valid: true},
		CreatedBy: pgtype.Int8{Int64: int64(e.ids["alice-uuid"]), Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.q.CreateSeason(e.ctx, models.CreateSeasonParams{
		Uuid: season, LeagueID: league, SeasonNumber: 1,
		StartDate: pgtype.Timestamptz{Time: time.Now().Add(-time.Hour), Valid: true},
		EndDate:   pgtype.Timestamptz{Time: time.Now().AddDate(0, 1, 0), Valid: true},
		Status:    int32(pb.SeasonStatus_SEASON_ACTIVE),
	}); err != nil {
		t.Fatal(err)
	}
	return season
}

func (e *env) outbox(t *testing.T) int {
	return e.pgCount(t, `SELECT count(*) FROM rating_outbox`)
}

// Ratings move from the outbox to rating_history and leave the outbox; if
// ClickHouse refuses them, they stay for the next run.
func TestExportRatings(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	ended := time.Date(2026, 12, 19, 11, 59, 0, 0, time.UTC)
	for i, u := range []string{"alice-uuid", "bob-uuid"} {
		_, err := e.pool.Exec(e.ctx, `INSERT INTO rating_outbox (game_uuid, user_id, system_version,
			rating_key, lexicon, variant, time_control, rating_before, rating_after, rd_after,
			volatility_after, ended_at) VALUES ('g1', $1, 2, 'CSW24.classic.blitz', 'CSW24', 'classic',
			'blitz', $2, $3, 80, 0.06, $4)`, e.ids[u], 1500+100*i, 1510+100*i, ended)
		is.NoErr(err)
	}
	j := e.job(e.ch, e.s3)

	is.NoErr(e.ch.Exec(e.ctx, `RENAME TABLE rating_history TO rating_history_away`))
	is.True(j.ExportRatings(e.ctx) != nil)
	is.Equal(e.outbox(t), 2)
	is.NoErr(e.ch.Exec(e.ctx, `RENAME TABLE rating_history_away TO rating_history`))

	is.NoErr(j.ExportRatings(e.ctx))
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

	is.NoErr(j.ExportRatings(e.ctx)) // nothing left
	is.Equal(e.chCount(t, `SELECT count() FROM rating_history`), uint64(2))
}

// Without a stats database, or before its tables exist, ratings stay in the
// outbox and nothing is read.
func TestRatingsWaitForClickHouse(t *testing.T) {
	is := is.New(t)
	q := &panicQueries{}
	is.NoErr(New(q, games{}, nil, nil, cfg.WGLConfig()).ExportRatings(context.Background()))
	unmigrated, err := clickhouse.Open(context.Background(), clickhouse.Config{
		Addr: "127.0.0.1:1", Database: "x", User: "default"})
	is.NoErr(err)
	is.NoErr(New(q, games{}, nil, unmigrated, cfg.WGLConfig()).ExportRatings(context.Background()))
}

type panicQueries struct{ Queries }

func (e *env) backfill() *Backfill {
	return &Backfill{Q: e.q, CH: e.ch, WGL: cfg.WGLConfig(), Stats: true,
		Batch: 2, Workers: 2, Every: 1, Histories: e.s3}
}

func (e *env) gameID(t *testing.T, uuid string) int32 {
	return int32(e.pgCount(t, `SELECT id FROM games WHERE uuid = $1`, uuid))
}

// The backfill writes every older rated game's stats from its history
// bytea, in batches finishing out of order; running again changes nothing.
// It writes no ratings.
func TestBackfill(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	before := V2LiveFrom.Add(-24 * time.Hour)
	ids := []string{"b1", "b2", "b3", "b4", "b5"}
	for _, id := range ids {
		e.insert(t, testGame{id: id, reason: pb.GameEndReason_STANDARD, winner: 1, noTurns: true,
			archived: true, unqueued: true, ended: before, swapped: id == "b2"})
	}
	e.insert(t, testGame{id: "casual", reason: pb.GameEndReason_STANDARD, winner: 1, noTurns: true,
		archived: true, unqueued: true, casual: true, ended: before})
	e.insert(t, testGame{id: "v2", reason: pb.GameEndReason_STANDARD, winner: 1, noTurns: true,
		archived: true, unqueued: true, ended: V2LiveFrom.Add(time.Hour)})
	// Lost on time: its last move before the switch, ended (and rated) after.
	e.insert(t, testGame{id: "v2time", reason: pb.GameEndReason_TIME, winner: 1, noTurns: true,
		archived: true, unqueued: true, ended: V2LiveFrom.Add(time.Minute)})
	// Rated, with no quickdata: stats, no ratings.
	e.insert(t, testGame{id: "noquick", reason: pb.GameEndReason_STANDARD, winner: 1, noTurns: true,
		archived: true, unqueued: true, ended: before})
	e.insert(t, testGame{id: "aborted", reason: pb.GameEndReason_ABORTED, winner: 0, noTurns: true,
		archived: true, unqueued: true, ended: before})
	// A game whose players are gone: counted, not written.
	e.insert(t, testGame{id: "noplayers", reason: pb.GameEndReason_STANDARD, winner: 1, noTurns: true,
		archived: true, unqueued: true, ended: before})
	_, err := e.pool.Exec(e.ctx, `UPDATE games SET player0_id = NULL, player1_id = NULL WHERE uuid = 'noplayers'`)
	is.NoErr(err)
	last := e.gameID(t, "noplayers")

	var reports []BackfillProgress
	p, err := e.backfill().Run(e.ctx, 0, last, func(p BackfillProgress) { reports = append(reports, p) })
	is.NoErr(err)
	is.Equal(p.Through, last) // the aborted game isn't listed
	is.Equal(p.Skipped["no-players"], 1)
	is.Equal(p.Games, 8) // b1-b5, v2, v2time and noquick; not the casual one
	is.Equal(p.Skipped["casual"], 1)
	is.Equal(p.Ratings, 0)
	for i := 1; i < len(reports); i++ {
		is.True(reports[i].Through > reports[i-1].Through) // in order
	}
	is.Equal(e.chCount(t, `SELECT count() FROM player_games FINAL`), uint64(16))

	rows := e.playerGames(t, "b2")
	is.Equal(rows[0].UserID, uint32(e.ids["alice-uuid"]))

	_, err = e.backfill().Run(e.ctx, 0, last, nil)
	is.NoErr(err)
	is.Equal(e.chCount(t, `SELECT count() FROM player_games FINAL`), uint64(16))
	is.Equal(e.chCount(t, `SELECT count() FROM rating_history FINAL`), uint64(0))
}

// A run resumes after an id; a sample takes one game in Every; a dry run
// writes nothing.
func TestBackfillResumeSampleAndDryRun(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	before := V2LiveFrom.Add(-time.Hour)
	for i := range 6 {
		e.insert(t, testGame{id: fmt.Sprintf("g%d", i), reason: pb.GameEndReason_STANDARD, winner: 1,
			noTurns: true, archived: true, unqueued: true, ended: before})
	}
	first, last := e.gameID(t, "g0"), e.gameID(t, "g5")

	b := e.backfill()
	b.DryRun = true
	p, err := b.Run(e.ctx, 0, last, nil)
	is.NoErr(err)
	is.Equal(p.Games, 6)
	is.Equal(e.chCount(t, `SELECT count() FROM player_games`), uint64(0))
	is.Equal(e.chCount(t, `SELECT count() FROM rating_history`), uint64(0))

	p, err = e.backfill().Run(e.ctx, first+2, last, nil) // after g2
	is.NoErr(err)
	is.Equal(p.Games, 3)
	is.Equal(e.chCount(t, `SELECT count(DISTINCT game_uuid) FROM player_games`), uint64(3))

	b = e.backfill()
	b.Every = 2
	p, err = b.Run(e.ctx, 0, last, nil)
	is.NoErr(err)
	is.Equal(p.Games, 3) // the even ids
}

// fetchingArchiver is fakeArchiver with the S3 bucket's copy of one history.
type fetchingArchiver struct {
	fakeArchiver
	hist    *macondopb.GameHistory
	fetched []string
}

func (f *fetchingArchiver) Fetch(_ context.Context, key string) (*macondopb.GameHistory, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fetched = append(f.fetched, key)
	return proto.Clone(f.hist).(*macondopb.GameHistory), nil
}

// A requeued game with neither turn rows nor a history bytea (the bytea not
// written, the rows deleted when it was first done) is exported from its S3
// copy, its players matched by UUID as for the bytea.
func TestReexportFromS3(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	h := e.insert(t, testGame{id: "s3only", reason: pb.GameEndReason_STANDARD, winner: 1, swapped: true,
		noTurns: true, archived: true})
	var key string
	is.NoErr(e.pool.QueryRow(e.ctx, `SELECT history_s3_key FROM games WHERE uuid = 's3only'`).Scan(&key))
	_, err := e.pool.Exec(e.ctx, `UPDATE games SET history = NULL WHERE uuid = 's3only'`)
	is.NoErr(err)
	requeue := func() {
		_, err := e.pool.Exec(e.ctx, `INSERT INTO finished_games (game_uuid) VALUES ('s3only')`)
		is.NoErr(err)
	}

	// Without S3 to read, it has nothing to export from.
	requeue()
	is.NoErr(e.job(e.ch, struct{ Archiver }{e.s3}).Run(e.ctx)) // uploads, can't read
	is.Equal(len(e.playerGames(t, "s3only")), 0)

	requeue()
	a := &fetchingArchiver{fakeArchiver: fakeArchiver{pool: e.pool}, hist: h}
	is.NoErr(e.job(e.ch, a).Run(e.ctx))
	is.Equal(a.fetched, []string{key})
	rows := e.playerGames(t, "s3only")
	is.Equal(len(rows), 2)
	is.Equal(rows[0].UserID, uint32(e.ids["alice-uuid"]))
	is.True(rows[0].WentFirst)
	is.Equal(rows[1].Result, "win")
	is.Equal(e.queued(t, "s3only"), 0)
}

// The backfill computes a game with neither turn rows nor a history bytea
// (saved with config:history-bytea off) from its S3 copy, given one to read;
// without, it has no history to compute from.
func TestBackfillFromS3(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	before := V2LiveFrom.Add(-time.Hour)
	h := e.insert(t, testGame{id: "nobytea", reason: pb.GameEndReason_STANDARD, winner: 1, swapped: true,
		noTurns: true, archived: true, unqueued: true, ended: before})
	_, err := e.pool.Exec(e.ctx, `UPDATE games SET history = NULL WHERE uuid = 'nobytea'`)
	is.NoErr(err)
	last := e.gameID(t, "nobytea")

	nos3 := e.backfill()
	nos3.Histories = nil
	p, err := nos3.Run(e.ctx, 0, last, nil)
	is.NoErr(err)
	is.Equal(p.Skipped["no-history"], 1)
	is.Equal(len(e.playerGames(t, "nobytea")), 0)

	b := e.backfill()
	a := &fetchingArchiver{hist: h}
	b.Histories = a
	p, err = b.Run(e.ctx, 0, last, nil)
	is.NoErr(err)
	is.Equal(p.Games, 1)
	is.Equal(len(a.fetched), 1)
	rows := e.playerGames(t, "nobytea")
	is.Equal(len(rows), 2)
	is.Equal(rows[0].UserID, uint32(e.ids["alice-uuid"])) // matched by UUID, though the games row has them swapped
}

// A rated game that ended before anyone moved, saved with
// config:history-bytea off, has no turn rows, no bytea and, when the job
// reads it, no archive yet: its stats come from its games row, with no turns.
func TestZeroMoveGameWithoutBytea(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	e.insert(t, testGame{id: "zeromove", reason: pb.GameEndReason_RESIGNED, winner: 1})
	_, err := e.pool.Exec(e.ctx, `UPDATE games SET history = NULL WHERE uuid = 'zeromove'`)
	is.NoErr(err)
	_, err = e.pool.Exec(e.ctx, `DELETE FROM game_turns WHERE game_uuid = 'zeromove'`)
	is.NoErr(err)

	is.NoErr(e.job(e.ch, e.s3).Run(e.ctx))
	is.Equal(e.s3.calls, []string{"zeromove"})
	rows := e.playerGames(t, "zeromove")
	is.Equal(len(rows), 2)
	is.Equal(rows[0].UserID, uint32(e.ids["alice-uuid"]))
	is.Equal(rows[0].Result, "loss")
	is.Equal(rows[1].Result, "win")
	is.Equal(e.chCount(t, `SELECT count() FROM turns FINAL WHERE game_uuid = 'zeromove'`), uint64(0))
	is.Equal(e.queued(t, "zeromove"), 0)
}
