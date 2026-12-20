// Command backfill-stats writes the stats database's rows (ClickHouse) for
// games that finished before the finished_games job (pkg/finishedgames)
// began: player_games and turns for every rated game, and the rating
// history's first rating system (v1) from the ratings quickdata kept for
// games rated before the 2026-11-30 switch. Rows written again replace
// themselves, so a run can be stopped, resumed (-from-id) or repeated.
//
// It reads the history bytea, so it must run before that column is dropped.
// It is in the API image, and runs as a Fargate task with the API's settings
// (scripts/fargate/run-backfill-stats.sh): the database, ClickHouse
// (CLICKHOUSE_ADDR and the writer's password) and the word lists
// (MACONDO_DATA_PATH).
//
//	backfill-stats -every 100            # a 1% sample, to measure
//	backfill-stats                       # every game
//	backfill-stats -from-id 4100000      # carry on after a stop
//	backfill-stats -mode ratings-v1      # only the v1 ratings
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
	"github.com/woogles-io/liwords/pkg/finishedgames"
	"github.com/woogles-io/liwords/pkg/stores/clickhouse"
	"github.com/woogles-io/liwords/pkg/stores/models"
)

func main() {
	zerolog.SetGlobalLevel(zerolog.InfoLevel)
	fs := flag.NewFlagSet("backfill-stats", flag.ExitOnError)
	mode := fs.String("mode", "all", "what to write: stats, ratings-v1, or all")
	from := fs.Int("from-id", 0, "start after this games.id: where a stopped run got to")
	to := fs.Int("to-id", 0, "stop at this games.id (0: the newest game when it starts)")
	batch := fs.Int("batch", 1000, "games per batch")
	workers := fs.Int("workers", 4, "batches at once")
	every := fs.Int("every", 1, "only games whose id is a multiple of this: 100 for a 1% sample")
	dryRun := fs.Bool("dry-run", false, "compute everything, write nothing")
	fs.Parse(os.Args[1:])
	if err := run(*mode, int32(*from), int32(*to), *batch, *workers, int32(*every), *dryRun); err != nil {
		log.Fatal().Err(err).Msg("backfill-stats")
	}
}

func run(mode string, from, to int32, batch, workers int, every int32, dryRun bool) error {
	b := finishedgames.Backfill{Batch: batch, Workers: workers, Every: every, DryRun: dryRun}
	switch mode {
	case "stats":
		b.Stats = true
	case "ratings-v1":
		b.RatingsV1 = true
	case "all":
		b.Stats, b.RatingsV1 = true, true
	default:
		return fmt.Errorf("-mode %q: stats, ratings-v1 or all", mode)
	}

	// Settings from the environment, as the API's.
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
		User: cfg.ClickHouseWriterUser, Password: cfg.ClickHouseWriterPassword})
	if err != nil {
		return err
	}
	defer ch.Close()
	if _, err := clickhouse.Migrate(ctx, ch); err != nil {
		return err
	}
	if to == 0 {
		if err := pool.QueryRow(ctx, `SELECT coalesce(max(id), 0) FROM games`).Scan(&to); err != nil {
			return err
		}
	}
	b.Q, b.CH, b.WGL = models.New(pool), ch, cfg.WGLConfig()

	start := time.Now()
	log.Info().Str("mode", mode).Int32("fromID", from).Int32("toID", to).Int32("every", every).
		Int("workers", workers).Bool("dryRun", dryRun).Msg("backfill-starting")
	last := time.Time{}
	p, err := b.Run(ctx, from, to, func(p finishedgames.BackfillProgress) {
		if time.Since(last) < 30*time.Second {
			return
		}
		last = time.Now()
		logProgress(p, from, to, start, "backfill-progress")
	})
	logProgress(p, from, to, start, "backfill-finished")
	if err != nil {
		return fmt.Errorf("%w (resume with -from-id %d)", err, p.Through)
	}
	return nil
}

func logProgress(p finishedgames.BackfillProgress, from, to int32, start time.Time, msg string) {
	elapsed := time.Since(start)
	done := float64(p.Through-from) / float64(max(to-from, 1))
	var eta time.Duration
	if done > 0 {
		eta = time.Duration(float64(elapsed) * (1 - done) / done)
	}
	log.Info().Int32("through", p.Through).Float64("done", done).Int("games", p.Games).
		Int("playerGames", p.PlayerGames).Int("turns", p.Turns).Int("ratings", p.Ratings).
		Str("skipped", strings.Join(finishedgames.SortedSkips(p.Skipped), " ")).
		Dur("elapsed", elapsed.Round(time.Second)).Dur("eta", eta.Round(time.Second)).Msg(msg)
}
