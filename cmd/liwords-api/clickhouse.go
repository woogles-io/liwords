package main

import (
	"context"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/statsexport"
	"github.com/woogles-io/liwords/pkg/stores"
	"github.com/woogles-io/liwords/pkg/stores/clickhouse"
)

// openClickHouse makes the stats database's two pools and applies its
// migrations in the background. A bad setting is logged and leaves both nil;
// a server that is down is retried.
func openClickHouse(ctx context.Context, cfg *config.Config) (writer, reader *clickhouse.DB) {
	writer, err := clickhouse.Open(ctx, clickhouse.Config{Addr: cfg.ClickHouseAddr,
		Database: cfg.ClickHouseDatabase, User: cfg.ClickHouseWriterUser, Password: cfg.ClickHouseWriterPassword})
	if err != nil {
		log.Err(err).Msg("clickhouse-writer-config")
		return nil, nil
	}
	reader, err = clickhouse.Open(ctx, clickhouse.Config{Addr: cfg.ClickHouseAddr,
		Database: cfg.ClickHouseDatabase, User: cfg.ClickHouseReaderUser, Password: cfg.ClickHouseReaderPassword})
	if err != nil {
		log.Err(err).Msg("clickhouse-reader-config")
		writer.Close()
		return nil, nil
	}
	for _, db := range []struct {
		name string
		db   *clickhouse.DB
	}{{"writer", writer}, {"reader", reader}} {
		if err := db.db.Ping(ctx); err != nil {
			log.Err(err).Str("user", db.name).Msg("clickhouse-unreachable")
		}
	}
	clickhouse.MigrateInBackground(ctx, writer, time.Minute)
	return writer, reader
}

// statsExporter keeps the stats database up to date, or is nil without one.
func statsExporter(s *stores.Stores, cfg *config.Config) *statsexport.Exporter {
	if s.ClickHouse == nil {
		return nil
	}
	return statsexport.New(s.Queries, s.ClickHouse, cfg.WGLConfig())
}
