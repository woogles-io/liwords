package clickhouse

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

// Migrations are migrations/NNNN_name.sql, applied in order by Migrate when
// the API starts.
//
// ClickHouse has no transactions, so a migration that fails partway is run
// again from its first statement next time. Every statement must therefore be
// safe to run twice: CREATE TABLE IF NOT EXISTS, ALTER TABLE … ADD COLUMN IF
// NOT EXISTS, an INSERT into a ReplacingMergeTree. TestMigrationsCanRunTwice
// enforces this. Changes must also be additive: while a deploy rolls, the
// old API still reads and writes the tables.
//
// End each statement with a semicolon at the end of a line.
//
//go:embed migrations/*.sql
var migrations embed.FS

type migration struct {
	version int
	name    string
	stmts   []string
}

var fileName = regexp.MustCompile(`^(\d{4})_([a-z0-9_]+)\.sql$`)

func loadMigrations(fsys fs.FS) ([]migration, error) {
	paths, err := fs.Glob(fsys, "migrations/*.sql")
	if err != nil {
		return nil, err
	}
	var ms []migration
	seen := map[int]string{}
	for _, p := range paths {
		base := p[strings.LastIndex(p, "/")+1:]
		m := fileName.FindStringSubmatch(base)
		if m == nil {
			return nil, fmt.Errorf("clickhouse migration %s: name it NNNN_name.sql", base)
		}
		v, _ := strconv.Atoi(m[1])
		if other, ok := seen[v]; ok {
			return nil, fmt.Errorf("clickhouse migrations %s and %s have the same version", other, base)
		}
		seen[v] = base
		body, err := fs.ReadFile(fsys, p)
		if err != nil {
			return nil, err
		}
		ms = append(ms, migration{version: v, name: m[2], stmts: statements(string(body))})
	}
	sort.Slice(ms, func(i, j int) bool { return ms[i].version < ms[j].version })
	return ms, nil
}

var stmtEnd = regexp.MustCompile(`;[ \t]*(\n|$)`)

// statements splits a file at semicolons that end a line, dropping comment
// lines.
func statements(body string) []string {
	var kept []string
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue
		}
		kept = append(kept, line)
	}
	var out []string
	for _, s := range stmtEnd.Split(strings.Join(kept, "\n"), -1) {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// Migrate applies the migrations not yet applied to db's database, and
// returns how many it applied.
func Migrate(ctx context.Context, db *DB) (int, error) {
	ms, err := loadMigrations(migrations)
	if err != nil {
		return 0, err
	}
	n, err := migrate(ctx, db, ms)
	if err == nil {
		db.migrated.Store(true)
	}
	return n, err
}

// MigrateInBackground runs Migrate until it succeeds, every retry interval,
// logging each failure. The API starts without waiting for it: nothing a
// player does needs ClickHouse.
func MigrateInBackground(ctx context.Context, db *DB, retry time.Duration) {
	go func() {
		for {
			n, err := Migrate(ctx, db)
			if err == nil {
				log.Info().Int("applied", n).Msg("clickhouse-migrated")
				return
			}
			log.Err(err).Msg("clickhouse-migrate-failed")
			select {
			case <-ctx.Done():
				return
			case <-time.After(retry):
			}
		}
	}()
}

func migrate(ctx context.Context, db *DB, ms []migration) (int, error) {
	if err := db.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    UInt32,
		name       String,
		applied_at DateTime DEFAULT now()
	) ENGINE = ReplacingMergeTree ORDER BY version`); err != nil {
		return 0, fmt.Errorf("clickhouse schema_migrations: %w", err)
	}
	var rows []struct {
		Version uint32 `ch:"version"`
	}
	if err := db.Select(ctx, &rows, `SELECT version FROM schema_migrations FINAL`); err != nil {
		return 0, fmt.Errorf("clickhouse schema_migrations: %w", err)
	}
	applied := map[int]bool{}
	for _, r := range rows {
		applied[int(r.Version)] = true
	}
	n := 0
	for _, m := range ms {
		if applied[m.version] {
			continue
		}
		for i, s := range m.stmts {
			if err := db.Exec(ctx, s); err != nil {
				return n, fmt.Errorf("clickhouse migration %04d_%s, statement %d: %w", m.version, m.name, i+1, err)
			}
		}
		if err := db.Exec(ctx, `INSERT INTO schema_migrations (version, name) VALUES (?, ?)`,
			uint32(m.version), m.name); err != nil {
			return n, fmt.Errorf("clickhouse migration %04d_%s: recording it: %w", m.version, m.name, err)
		}
		n++
	}
	return n, nil
}
