// Command backfill-stats writes the stats database's rows (ClickHouse) for
// games that finished before the finished_games job (pkg/finishedgames)
// began: player_games and turns for every rated game. Rows written again
// replace themselves (the higher stats_version wins), so a run can be
// stopped, resumed (-from-id) or repeated, and running it again after
// gamestats.Version is raised recomputes every game.
//
// It wrote the v1 rating history once, on 2026-12-20; that history was then
// repaired in ClickHouse and must never be written from quickdata again, so
// stats is the only mode left.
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

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	gamestore "github.com/woogles-io/liwords/pkg/stores/game"
	"github.com/woogles-io/liwords/pkg/utilities"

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
	mode := fs.String("mode", "stats", "what to write: stats (the only mode left; see run)")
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
	// The v1 rating history was written once, then repaired in ClickHouse
	// (docs/clickhouse_runbook.md, "Data repairs"): quickdata's v1 ratings
	// are reversed in about one game in eight, so writing them again would
	// undo the repair. Only the stats can be written again.
	if mode != "stats" {
		return fmt.Errorf("-mode %q: only stats; v1 ratings are final in ClickHouse and must not be rewritten from quickdata", mode)
	}
	b.Stats = true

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
	// An archived game, whose turn rows are gone, is read from its S3 copy.
	bucket := os.Getenv("GAMEHISTORY_UPLOAD_BUCKET")
	if bucket == "" {
		return fmt.Errorf("GAMEHISTORY_UPLOAD_BUCKET is not set: archived games are read from S3")
	}
	awscfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}
	b.Histories = gamestore.NewHistoryArchiver(bucket, s3.NewFromConfig(awscfg, utilities.CustomClientOptions), nil)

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
