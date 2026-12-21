// Command fill-ongoing-progress gives the live games whose ongoing_games row
// has no progress yet (scores and tiles; migration 202612210001) the progress
// their turn rows say. Games saved since the migration already have it. Run
// once after the deploy, as a Fargate task:
//
//	BINARY=fill-ongoing-progress scripts/fargate/run-backfill-stats.sh
//
// Running it again is harmless: it only fills rows still without progress.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/woogles-io/liwords/pkg/config"
	gamestore "github.com/woogles-io/liwords/pkg/stores/game"
	"github.com/woogles-io/liwords/pkg/stores/models"
)

func main() {
	zerolog.SetGlobalLevel(zerolog.InfoLevel)
	cfg := &config.Config{}
	if err := cfg.Load(nil); err != nil {
		log.Fatal().Err(err).Msg("config")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := pgxpool.New(ctx, cfg.DBConnDSN)
	if err != nil {
		log.Fatal().Err(err).Msg("db")
	}
	defer pool.Close()
	rep, err := gamestore.FillOngoingProgress(ctx, models.New(pool), cfg.WGLConfig(), 500)
	log.Info().Int("read", rep.Read).Int("filled", rep.Filled).Int("skipped", rep.Skipped).Msg("fill-ongoing-progress-finished")
	if err != nil {
		log.Fatal().Err(err).Msg("fill-ongoing-progress")
	}
}
