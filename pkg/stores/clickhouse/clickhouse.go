// Package clickhouse connects to the stats database (docs/stats_redesign_plan.md,
// docs/clickhouse_runbook.md) and applies its migrations.
//
// Nothing a player waits for may depend on it: if ClickHouse is down, games
// still end, and stats are late, not lost.
package clickhouse

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Config is one user's connection.
type Config struct {
	Addr     string // host:port of the native protocol (9000)
	Database string
	User     string
	Password string
}

// DB is a connection pool. Every call gets a span.
type DB struct {
	conn     driver.Conn
	db       string
	migrated atomic.Bool
}

var tracer = otel.Tracer("clickhouse")

// Open makes a pool. It doesn't connect: the first call does, and a server
// that is down when the API starts is used once it's back.
func Open(ctx context.Context, cfg Config) (*DB, error) {
	if cfg.Addr == "" || cfg.Database == "" || cfg.User == "" {
		return nil, fmt.Errorf("clickhouse: an address, a database and a user are needed")
	}
	conn, err := clickhouse.Open(&clickhouse.Options{
		Addr: []string{cfg.Addr},
		Auth: clickhouse.Auth{
			Database: cfg.Database,
			Username: cfg.User,
			Password: cfg.Password,
		},
		DialTimeout:     5 * time.Second,
		ReadTimeout:     30 * time.Second,
		MaxOpenConns:    5,
		MaxIdleConns:    2,
		ConnMaxLifetime: time.Hour,
		Compression:     &clickhouse.Compression{Method: clickhouse.CompressionLZ4},
		ClientInfo: clickhouse.ClientInfo{Products: []struct{ Name, Version string }{
			{Name: "liwords"},
		}},
	})
	if err != nil {
		return nil, fmt.Errorf("clickhouse: %w", err)
	}
	return &DB{conn: conn, db: cfg.Database}, nil
}

// Ping checks the connection.
func (db *DB) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return db.conn.Ping(ctx)
}

// Migrated says whether this process has applied the migrations, so the
// tables it writes exist.
func (db *DB) Migrated() bool { return db.migrated.Load() }

// Close closes the pool.
func (db *DB) Close() error { return db.conn.Close() }

// Exec runs a statement that returns no rows.
func (db *DB) Exec(ctx context.Context, query string, args ...any) (err error) {
	ctx, span := db.start(ctx, query)
	defer func() { end(span, err) }()
	return db.conn.Exec(ctx, query, args...)
}

// Select runs a query and scans its rows into dest, a pointer to a slice of
// structs with `ch` tags.
func (db *DB) Select(ctx context.Context, dest any, query string, args ...any) (err error) {
	ctx, span := db.start(ctx, query)
	defer func() { end(span, err) }()
	return db.conn.Select(ctx, dest, query, args...)
}

// QueryRow runs a query that returns at most one row. The row has been read
// by the time it returns, so its span ends here.
func (db *DB) QueryRow(ctx context.Context, query string, args ...any) driver.Row {
	ctx, span := db.start(ctx, query)
	row := db.conn.QueryRow(ctx, query, args...)
	end(span, row.Err())
	return row
}

// Insert sends rows in one batch: append calls add for each row.
func (db *DB) Insert(ctx context.Context, query string, rows int, add func(b driver.Batch) error) (err error) {
	ctx, span := db.start(ctx, query)
	span.SetAttributes(attribute.Int("db.rows", rows))
	defer func() { end(span, err) }()
	b, err := db.conn.PrepareBatch(ctx, query)
	if err != nil {
		return err
	}
	if err := add(b); err != nil {
		b.Abort()
		return err
	}
	return b.Send()
}

// start opens a span named like the API's other un-generated queries: the
// statement's first 100 characters, whitespace collapsed. The trace goes to
// ClickHouse too, so system.query_log can be matched to it.
func (db *DB) start(ctx context.Context, query string) (context.Context, trace.Span) {
	text := strings.Join(strings.Fields(query), " ")
	name := text
	if len(name) > 100 {
		name = name[:100]
	}
	ctx, span := tracer.Start(ctx, name, trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			attribute.String("db.system", "clickhouse"),
			attribute.String("db.name", db.db),
			attribute.String("db.query.text", text),
		))
	return clickhouse.Context(ctx, clickhouse.WithSpan(span.SpanContext())), span
}

func end(span trace.Span, err error) {
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	span.End()
}
