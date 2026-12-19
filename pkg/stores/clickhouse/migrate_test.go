package clickhouse

import (
	"context"
	"regexp"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/matryer/is"
)

func TestStatements(t *testing.T) {
	is := is.New(t)
	got := statements(`-- a comment; with a semicolon;
CREATE TABLE a (
    x UInt8 -- inline; fine
) ENGINE = Memory;

INSERT INTO a VALUES (1), (2);
-- trailing comment
SELECT 'no semicolon at the end'`)
	is.Equal(got, []string{
		"CREATE TABLE a (\n    x UInt8 -- inline; fine\n) ENGINE = Memory",
		"INSERT INTO a VALUES (1), (2)",
		"SELECT 'no semicolon at the end'",
	})
}

func TestMigrationFileNames(t *testing.T) {
	is := is.New(t)
	_, err := loadMigrations(fstest.MapFS{"migrations/1_x.sql": {Data: []byte("SELECT 1")}})
	is.True(err != nil)
	_, err = loadMigrations(fstest.MapFS{
		"migrations/0001_a.sql": {Data: []byte("SELECT 1")},
		"migrations/0001_b.sql": {Data: []byte("SELECT 1")},
	})
	is.True(err != nil)

	ms, err := loadMigrations(migrations)
	is.NoErr(err)
	is.True(len(ms) > 0)
	for i, m := range ms {
		is.Equal(m.version, i+1) // no gaps
	}
}

func TestMigrate(t *testing.T) {
	is := is.New(t)
	ctx := context.Background()
	db := testDB(t)

	ms, err := loadMigrations(migrations)
	is.NoErr(err)
	n, err := Migrate(ctx, db)
	is.NoErr(err)
	is.Equal(n, len(ms))

	var tables []struct {
		Name   string `ch:"name"`
		Engine string `ch:"engine"`
	}
	is.NoErr(db.Select(ctx, &tables, `SELECT name, engine FROM system.tables WHERE database = currentDatabase() ORDER BY name`))
	got := map[string]string{}
	for _, tb := range tables {
		got[tb.Name] = tb.Engine
	}
	for _, name := range []string{"player_games", "turns", "rating_history", "rating_systems", "game_analysis", "export_state", "schema_migrations"} {
		is.Equal(got[name], "ReplacingMergeTree")
	}

	var live []struct {
		Version  uint16     `ch:"system_version"`
		LiveFrom *time.Time `ch:"live_from"`
	}
	is.NoErr(db.Select(ctx, &live, `SELECT system_version, live_from FROM rating_systems FINAL ORDER BY system_version`))
	is.Equal(len(live), 2)
	is.Equal(live[1].LiveFrom.UTC(), time.Date(2026, 11, 30, 3, 27, 22, 0, time.UTC))

	// Nothing left to do.
	n, err = Migrate(ctx, db)
	is.NoErr(err)
	is.Equal(n, 0)
}

// A migration that fails partway is run again from the start, so every
// statement has to be safe to run twice. Each is of a form that is, and
// running each migration's statements twice changes nothing.
func TestMigrationsCanRunTwice(t *testing.T) {
	is := is.New(t)
	ctx := context.Background()
	db := testDB(t)
	ms, err := loadMigrations(migrations)
	is.NoErr(err)

	safe := regexp.MustCompile(`^(?s)(CREATE TABLE IF NOT EXISTS |` +
		`ALTER TABLE \w+ (ADD|DROP|MODIFY) (COLUMN|INDEX|PROJECTION) IF (NOT )?EXISTS |` +
		`INSERT INTO (\w+) )`)
	for _, m := range ms {
		for _, s := range m.stmts {
			match := safe.FindStringSubmatch(s)
			if match == nil {
				t.Fatalf("%04d_%s: not safe to run twice:\n%s", m.version, m.name, s)
			}
			if table := match[5]; table != "" {
				// An INSERT repeats harmlessly only into a table that keeps
				// one row per key.
				var engine string
				is.NoErr(db.QueryRow(ctx, `SELECT engine FROM system.tables WHERE database = currentDatabase() AND name = ?`, table).Scan(&engine))
				if engine != "ReplacingMergeTree" {
					t.Fatalf("%04d_%s: INSERT into %s (%s) isn't safe to run twice", m.version, m.name, table, engine)
				}
			}
			is.NoErr(db.Exec(ctx, s))
			is.NoErr(db.Exec(ctx, s))
		}
	}
	var n uint64
	is.NoErr(db.QueryRow(ctx, `SELECT count() FROM rating_systems FINAL`).Scan(&n))
	is.Equal(n, uint64(2))
}

func TestMigrateResumesAfterAFailure(t *testing.T) {
	is := is.New(t)
	ctx := context.Background()
	db := testDB(t)

	broken := []migration{
		{version: 1, name: "a", stmts: []string{`CREATE TABLE IF NOT EXISTS a (x UInt8) ENGINE = MergeTree ORDER BY x`}},
		{version: 2, name: "b", stmts: []string{
			`CREATE TABLE IF NOT EXISTS b (x UInt8) ENGINE = MergeTree ORDER BY x`,
			`ALTER TABLE b ADD COLUMN IF NOT EXISTS y NoSuchType`,
		}},
	}
	n, err := migrate(ctx, db, broken)
	is.True(err != nil)
	is.Equal(n, 1)

	fixed := []migration{broken[0], {version: 2, name: "b", stmts: []string{
		broken[1].stmts[0],
		`ALTER TABLE b ADD COLUMN IF NOT EXISTS y UInt8`,
	}}}
	n, err = migrate(ctx, db, fixed)
	is.NoErr(err)
	is.Equal(n, 1)

	var versions []struct {
		Version uint32 `ch:"version"`
	}
	is.NoErr(db.Select(ctx, &versions, `SELECT version FROM schema_migrations FINAL ORDER BY version`))
	is.Equal(len(versions), 2)
}

// Writing a game's rows again replaces them. For rating_history that holds
// even when the two copies disagree on the end time, since its rows can come
// from different sources.
func TestRowsAreReplacedNotDuplicated(t *testing.T) {
	is := is.New(t)
	ctx := context.Background()
	db := testDB(t)
	_, err := Migrate(ctx, db)
	is.NoErr(err)

	end := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for i, ts := range []time.Time{end, end.Add(time.Second)} {
		is.NoErr(db.Insert(ctx, `INSERT INTO rating_history (user_id, system_version, rating_key, game_uuid, ts, rating_before, rating_after)`, 1,
			func(b driver.Batch) error {
				return b.Append(uint32(7), uint16(2), "NWL23.classic.blitz", "g1", ts, float32(1500), float32(1510+i))
			}))
	}
	var n uint64
	var after float32
	is.NoErr(db.QueryRow(ctx, `SELECT count(), any(rating_after) FROM rating_history FINAL WHERE user_id = 7`).Scan(&n, &after))
	is.Equal(n, uint64(1))
	is.Equal(after, float32(1511)) // the last one written

	// A new stats_version replaces the old row, and an old one doesn't
	// replace a new one.
	for _, v := range []uint16{1, 3, 2} {
		is.NoErr(db.Insert(ctx, `INSERT INTO player_games (user_id, ended_at, game_uuid, score, stats_version)`, 1,
			func(b driver.Batch) error { return b.Append(uint32(7), end, "g1", int16(400+v), v) }))
	}
	var score int16
	is.NoErr(db.QueryRow(ctx, `SELECT count(), any(score) FROM player_games FINAL WHERE user_id = 7`).Scan(&n, &score))
	is.Equal(n, uint64(1))
	is.Equal(score, int16(403))
}

// The API applies migrations without waiting for them, and keeps trying while
// the server is unreachable.
func TestMigrateInBackground(t *testing.T) {
	is := is.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	down, err := Open(ctx, Config{Addr: "127.0.0.1:1", Database: "x", User: "default"})
	is.NoErr(err) // opening doesn't connect
	MigrateInBackground(ctx, down, 10*time.Millisecond)

	db := testDB(t)
	is.True(!db.Migrated())
	MigrateInBackground(ctx, db, time.Second)
	deadline := time.Now().Add(10 * time.Second)
	for !db.Migrated() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	is.True(db.Migrated())
	is.True(!down.Migrated())
}
