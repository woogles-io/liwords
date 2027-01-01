package main

import (
	"context"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/finishedgames"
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

// finishedGames is the finished_games and rating_export jobs, with S3 and
// the stats database where they are configured.
func finishedGames(s *stores.Stores, cfg *config.Config) *finishedgames.Job {
	var archiver finishedgames.Archiver
	if s.GameHistoryArchiver != nil {
		archiver = s.GameHistoryArchiver
	}
	return finishedgames.New(s.Queries, s.GameStore, archiver, s.ClickHouse, cfg.WGLConfig())
}
