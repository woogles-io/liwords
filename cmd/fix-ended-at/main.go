// Command fix-ended-at repairs games.updated_at (and game_players.updated_at)
// for the two runs of games whose updated_at isn't when they ended, from the
// times ClickHouse was repaired with (pkg/endedat has the details). It only
// reports unless -apply is given.
//
// It is in the API image and runs as a Fargate task with the API's settings:
//
//	BINARY=fix-ended-at scripts/fargate/run-backfill-stats.sh           # dry run
//	BINARY=fix-ended-at scripts/fargate/run-backfill-stats.sh -apply    # write
//
// Run it outside the database backup's window (18:00-22:00 UTC).
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/endedat"
	"github.com/woogles-io/liwords/pkg/stores/clickhouse"
)

func main() {
	zerolog.SetGlobalLevel(zerolog.InfoLevel)
	fs := flag.NewFlagSet("fix-ended-at", flag.ExitOnError)
	apply := fs.Bool("apply", false, "write the changes (without it, only report)")
	batch := fs.Int64("batch", 2000, "games ids per batch")
	fs.Parse(os.Args[1:])
	if err := run(*apply, *batch); err != nil {
		log.Fatal().Err(err).Msg("fix-ended-at")
	}
}

func run(apply bool, batch int64) error {
	cfg := &config.Config{}
	if err := cfg.Load(nil); err != nil {
		return err
	}
	if cfg.ClickHouseAddr == "" {
		return fmt.Errorf("CLICKHOUSE_ADDR is not set")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := pgxpool.New(ctx, cfg.DBConnDSN)
	if err != nil {
		return err
	}
	defer pool.Close()
	ch, err := clickhouse.Open(ctx, clickhouse.Config{Addr: cfg.ClickHouseAddr, Database: cfg.ClickHouseDatabase,
		User: cfg.ClickHouseReaderUser, Password: cfg.ClickHouseReaderPassword})
	if err != nil {
		return err
	}
	defer ch.Close()

	log.Info().Bool("apply", apply).Interface("ranges", endedat.Ranges).Msg("fix-ended-at-starting")
	last := time.Now()
	rep, err := endedat.Fix(ctx, pool, ch, endedat.Ranges, batch, apply, func(r endedat.Report, through int64) {
		if time.Since(last) > 30*time.Second {
			last = time.Now()
			log.Info().Int64("through", through).Int("examined", r.Examined).Int("changed", r.Changed).Msg("fix-ended-at-progress")
		}
	})
	log.Info().Bool("apply", apply).Int("examined", rep.Examined).Int("fromStats", rep.FromStats).
		Int("fromLastMove", rep.FromLastMove).Int("ratedNotInClickHouse", rep.RatedNotInCH).Int("noTime", rep.NoTime).
		Int("unchanged", rep.Unchanged).Int("changed", rep.Changed).Int("gamePlayersRows", rep.GamePlayers).
		Str("shifts", strings.Join(rep.Buckets(), ", ")).Strs("examples", rep.Examples).Msg("fix-ended-at-finished")
	return err
}
