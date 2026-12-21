package endedat

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lithammer/shortuuid/v4"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores/clickhouse"
	commondb "github.com/woogles-io/liwords/pkg/stores/common"
	"github.com/woogles-io/liwords/pkg/stores/user"
)

const pkg = "endedat"

type env struct {
	ctx  context.Context
	pool *pgxpool.Pool
	ch   *clickhouse.DB
	ids  [2]int32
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
	e := &env{ctx: ctx, pool: pool}
	for i, u := range []string{"alice", "bob"} {
		if err := us.New(ctx, &entity.User{Username: u, Email: u + "@woogles.io", UUID: u + "-uuid"}); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `SELECT id FROM users WHERE uuid = $1`, u+"-uuid").Scan(&e.ids[i]); err != nil {
			t.Fatal(err)
		}
	}
	addr := os.Getenv("TEST_CLICKHOUSE_ADDR")
	if addr == "" {
		t.Fatal("TEST_CLICKHOUSE_ADDR is not set")
	}
	admin, err := clickhouse.Open(ctx, clickhouse.Config{Addr: addr, Database: "default", User: "default"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	name := "endedat_test_" + shortuuid.New()[:10]
	if err := admin.Exec(ctx, fmt.Sprintf("CREATE DATABASE `%s`", name)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Exec(context.Background(), fmt.Sprintf("DROP DATABASE `%s` SYNC", name)) })
	e.ch, err = clickhouse.Open(ctx, clickhouse.Config{Addr: addr, Database: name, User: "default"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.ch.Close() })
	if _, err := clickhouse.Migrate(ctx, e.ch); err != nil {
		t.Fatal(err)
	}
	return e
}

type testGame struct {
	id       int64
	uuid     string
	rated    bool
	created  time.Time
	updated  time.Time
	lastMove time.Time // zero: none
	stats    time.Time // ClickHouse's ended_at; zero: not in ClickHouse
}

func (e *env) insert(t *testing.T, g testGame) {
	t.Helper()
	mode := ""
	if !g.rated {
		mode = `, "rating_mode": "CASUAL"`
	}
	var lu int64
	if !g.lastMove.IsZero() {
		lu = g.lastMove.UnixMilli()
	}
	if _, err := e.pool.Exec(e.ctx, `INSERT INTO games (id, uuid, player0_id, player1_id, timers, started,
		game_end_reason, winner_idx, loser_idx, type, game_request, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, true, 2, 0, 1, 0, $6, $7, $8)`,
		g.id, g.uuid, e.ids[0], e.ids[1], fmt.Sprintf(`{"lu": %d}`, lu),
		`{"lexicon": "CSW21"`+mode+`}`, g.created, g.updated); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if _, err := e.pool.Exec(e.ctx, `INSERT INTO game_players (game_uuid, player_id, player_index, score,
			won, game_end_reason, created_at, game_type, opponent_id, opponent_score, updated_at)
			VALUES ($1, $2, $3, 400, $4, 2, $5, 0, $6, 300, $7)`,
			g.uuid, e.ids[i], i, i == 0, g.created, e.ids[1-i], g.updated); err != nil {
			t.Fatal(err)
		}
	}
	if !g.stats.IsZero() {
		if err := e.ch.Insert(e.ctx, `INSERT INTO player_games (user_id, ended_at, game_uuid, started_at)`, 2,
			func(b driver.Batch) error {
				for i := range 2 {
					if err := b.Append(uint32(e.ids[i]), g.stats, g.uuid, g.created); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
			t.Fatal(err)
		}
	}
}

func (e *env) updated(t *testing.T, uuid string) (time.Time, [2]time.Time) {
	t.Helper()
	var g time.Time
	if err := e.pool.QueryRow(e.ctx, `SELECT updated_at FROM games WHERE uuid = $1`, uuid).Scan(&g); err != nil {
		t.Fatal(err)
	}
	var gp [2]time.Time
	rows, err := e.pool.Query(e.ctx, `SELECT updated_at FROM game_players WHERE game_uuid = $1 ORDER BY player_index`, uuid)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; rows.Next(); i++ {
		if err := rows.Scan(&gp[i]); err != nil {
			t.Fatal(err)
		}
	}
	return g.UTC(), [2]time.Time{gp[0].UTC(), gp[1].UTC()}
}

func at(s string) time.Time {
	t, err := time.Parse(time.DateTime, s)
	if err != nil {
		panic(err)
	}
	return t.UTC()
}

// The games are numbered as in production's two ranges; Ranges is used as
// is.
func TestFix(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	created := at("2025-09-20 10:00:00")
	games := []testGame{
		// A rated game lost on time: ClickHouse has its deadline, later than
		// its last move.
		{id: 9500000, uuid: "ratedTO", rated: true, created: created, updated: created,
			lastMove: at("2025-09-20 10:20:00"), stats: at("2025-09-20 10:31:00")},
		// Casual: the last move.
		{id: 9500001, uuid: "casual", created: created, updated: created, lastMove: at("2025-09-20 10:25:30")},
		// Rated, but ClickHouse lacks it: the last move, counted.
		{id: 9500002, uuid: "ratedNoCH", rated: true, created: created, updated: created, lastMove: at("2025-09-20 10:26:00")},
		// Casual with no last move: left alone.
		{id: 9500003, uuid: "noTime", created: created, updated: created},
		// Already right (updated_at isn't the creation time): not touched,
		// even though its last move differs.
		{id: 9500004, uuid: "fine", created: created, updated: at("2025-09-20 10:40:00"),
			lastMove: at("2025-09-20 10:39:00")},
		// Outside the ranges: not touched.
		{id: 9800000, uuid: "outside", created: created, updated: created, lastMove: at("2025-09-20 10:27:00")},
		// The 2020 migration's minute: fixed from ClickHouse.
		{id: 100, uuid: "old2020", rated: true, created: at("2020-09-01 12:00:00"),
			updated: at("2020-10-07 05:28:04"), lastMove: at("2020-09-01 12:30:00"), stats: at("2020-09-01 12:30:00")},
	}
	for _, g := range games {
		e.insert(t, g)
	}

	// A dry run reports and writes nothing.
	rep, err := Fix(e.ctx, e.pool, e.ch, Ranges, 1000, false, nil)
	is.NoErr(err)
	is.Equal(rep.Examined, 5) // not "fine" (right already) nor "outside"
	is.Equal(rep.FromStats, 2)
	is.Equal(rep.FromLastMove, 2)
	is.Equal(rep.RatedNotInCH, 1)
	is.Equal(rep.NoTime, 1)
	is.Equal(rep.Changed, 4)
	got, _ := e.updated(t, "ratedTO")
	is.True(got.Equal(created))

	rep, err = Fix(e.ctx, e.pool, e.ch, Ranges, 1000, true, nil)
	is.NoErr(err)
	is.Equal(rep.Changed, 4)
	is.Equal(rep.GamePlayers, 8)
	want := map[string]time.Time{
		"ratedTO":   at("2025-09-20 10:31:00"), // ClickHouse's, not the last move
		"casual":    at("2025-09-20 10:25:30"),
		"ratedNoCH": at("2025-09-20 10:26:00"),
		"noTime":    created,
		"fine":      at("2025-09-20 10:40:00"),
		"outside":   created,
		"old2020":   at("2020-09-01 12:30:00"),
	}
	for uuid, w := range want {
		g, gp := e.updated(t, uuid)
		is.True(g.Equal(w))     // games
		is.True(gp[0].Equal(w)) // and game_players follow
		is.True(gp[1].Equal(w))
	}

	// Again: nothing left to do.
	rep, err = Fix(e.ctx, e.pool, e.ch, Ranges, 1000, true, nil)
	is.NoErr(err)
	is.Equal(rep.Changed, 0)
	is.Equal(rep.Examined, 1) // only "noTime" still has its creation time
}
