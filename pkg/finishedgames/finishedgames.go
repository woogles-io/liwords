// Package finishedgames does what follows a game's end, from an outbox:
// finished_games, a row per finished game written in the transaction that
// ends it (GameStore.Set). The finished_games job, every minute, takes each
// row through the steps its game needs:
//
//  1. Archive: its history, built from its turn rows and checked, to S3
//     (HistoryArchiver.ArchiveAndCleanup, which records the key). Not for a
//     cancelled game, which has nothing to archive.
//  2. Export: its stats (pkg/gamestats) to ClickHouse, if it is a rated game
//     and ClickHouse is configured; otherwise there is nothing to export.
//  3. Done: its row is deleted, and its turn rows with it -- which the first
//     two steps read, so they stay until both are done.
//
// A step that fails leaves the row for a later run, with the error and a
// growing wait. Every step is safe to repeat: an archived game isn't
// archived again, and stats rows written again replace themselves. A league
// penalty queues a game again, to re-export it with its new result.
//
// The rating_export job moves the ratings outbox (rating_outbox, written by
// UserStore.UpdateRatings with each new rating) to ClickHouse's
// rating_history.
package finishedgames

import (
	"context"
	"fmt"
	"math"
	"time"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	wglconfig "github.com/domino14/word-golib/config"
	"github.com/rs/zerolog/log"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/gamestats"
	"github.com/woogles-io/liwords/pkg/stores/clickhouse"
	"github.com/woogles-io/liwords/pkg/stores/models"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

const (
	// maxGames and maxRatings bound one run; the next run takes the rest.
	maxGames   = 500
	maxRatings = 5000
	// A failed step is tried again after a minute, doubling up to six hours.
	firstRetry = time.Minute
	maxRetry   = 6 * time.Hour
)

// Queries is what the jobs read and write in Postgres.
type Queries interface {
	DueFinishedGames(ctx context.Context, maxGames int32) ([]models.DueFinishedGamesRow, error)
	GamesForStats(ctx context.Context, uuids []string) ([]models.GamesForStatsRow, error)
	MarkFinishedGamesExported(ctx context.Context, uuids []string) error
	FinishedGameFailed(ctx context.Context, arg models.FinishedGameFailedParams) error
	CompleteFinishedGame(ctx context.Context, arg models.CompleteFinishedGameParams) (int64, error)
	RatingOutboxBatch(ctx context.Context, maxRows int32) ([]models.RatingOutboxBatchRow, error)
	DeleteRatingOutbox(ctx context.Context, ids []int64) (int64, error)
}

// Archiver uploads a finished game's history to S3 and records its key.
type Archiver interface {
	ArchiveAndCleanup(ctx context.Context, g *entity.Game) error
}

// HistoryFetcher reads an archived game's history from S3. The archiver is
// one (*game.HistoryArchiver).
type HistoryFetcher interface {
	Fetch(ctx context.Context, s3Key string) (*macondopb.GameHistory, error)
}

// Games loads a game, as the archiver needs it.
type Games interface {
	Get(ctx context.Context, id string) (*entity.Game, error)
}

// Job runs the finished_games and rating_export jobs.
type Job struct {
	q        Queries
	games    Games
	archiver Archiver // nil: no S3 (local development); turn rows are kept
	// histories reads archived games for a re-export (a league penalty) of
	// a game with no turn rows left; the archiver, when it can.
	histories HistoryFetcher
	ch        *clickhouse.DB // nil: no stats database; nothing is exported
	stats     *Stats
	now       func() time.Time
}

// New makes the jobs. archiver and ch may be nil.
func New(q Queries, games Games, archiver Archiver, ch *clickhouse.DB, wgl *wglconfig.Config) *Job {
	j := &Job{q: q, games: games, archiver: archiver, ch: ch, stats: NewStats(ch, wgl), now: time.Now}
	if f, ok := archiver.(HistoryFetcher); ok {
		j.histories = f
	}
	return j
}

// HasStatsDatabase says whether the jobs export to a stats database.
func (j *Job) HasStatsDatabase() bool {
	return j != nil && j.ch != nil
}

// exportReady says whether stats can be exported now: there is a stats
// database, and its tables exist.
func (j *Job) exportReady() bool {
	return j.ch != nil && j.ch.Migrated()
}

// game is one outbox row as a run takes it through its steps.
type game struct {
	due      models.DueFinishedGamesRow
	row      models.GamesForStatsRow
	gone     bool // its games row is deleted (a cancelled game, after two days)
	archived bool // or nothing to archive
	exported bool // or nothing to export
	failed   bool
}

// Run is the finished_games job.
func (j *Job) Run(ctx context.Context) error {
	due, err := j.q.DueFinishedGames(ctx, maxGames)
	if err != nil || len(due) == 0 {
		return err
	}
	ids := make([]string, len(due))
	for i, d := range due {
		ids[i] = d.GameUuid
	}
	rows, err := j.q.GamesForStats(ctx, ids)
	if err != nil {
		return err
	}
	byID := make(map[string]models.GamesForStatsRow, len(rows))
	for _, r := range rows {
		byID[r.Uuid.String] = r
	}
	games := make([]*game, 0, len(due))
	for _, d := range due {
		r, ok := byID[d.GameUuid]
		games = append(games, &game{due: d, row: r, gone: !ok, exported: d.ExportedAt.Valid})
	}

	counts := map[string]int{}
	for _, g := range games {
		j.archive(ctx, g, counts)
	}
	if err := j.export(ctx, games, counts); err != nil {
		return err
	}
	for _, g := range games {
		if g.failed || !g.archived || !g.exported {
			continue
		}
		n, err := j.q.CompleteFinishedGame(ctx, models.CompleteFinishedGameParams{
			GameUuid: g.due.GameUuid, QueuedAt: g.due.QueuedAt,
			// Without S3 nothing else holds the history, so the turn rows
			// stay (local development).
			DeleteTurns: j.archiver != nil,
		})
		if err != nil {
			return err
		}
		counts["done"]++
		counts["turnRowsFreed"] += int(n)
	}
	log.Info().Int("games", len(games)).Interface("counts", counts).Msg("finished-games-run")
	return nil
}

// archive does step 1 for g, if it needs it.
func (j *Job) archive(ctx context.Context, g *game, counts map[string]int) {
	key := g.row.HistoryS3Key.String
	reason := pb.GameEndReason(g.row.GameEndReason.Int32)
	switch {
	case g.gone:
		g.archived = true // nothing to archive; its turn rows can go
		return
	case g.row.HistoryS3Key.Valid && key != "" && key != "0":
		g.archived = true
		return
	case reason == pb.GameEndReason_CANCELLED:
		g.archived = true // never started: nothing to archive
		return
	case j.archiver == nil:
		g.archived = true // no S3: the turn rows are kept instead
		return
	}
	loaded, err := j.games.Get(ctx, g.due.GameUuid)
	if err == nil {
		err = j.archiver.ArchiveAndCleanup(ctx, loaded)
	}
	if err != nil {
		j.fail(ctx, g, "archive", err)
		counts["archiveFailed"]++
		return
	}
	g.archived = true
	counts["archived"]++
}

// export does step 2 for the games that need it, in one insert.
func (j *Job) export(ctx context.Context, games []*game, counts map[string]int) error {
	var (
		none    []string // nothing to export
		pending []*game  // exported once the insert succeeds
		pgs     []gamestats.PlayerGame
		turns   []gamestats.Turn
	)
	for _, g := range games {
		if g.exported || g.failed {
			continue
		}
		if j.ch == nil || g.gone {
			none = append(none, g.due.GameUuid)
			continue
		}
		if !j.exportReady() {
			continue // its tables are being made; the next run exports
		}
		p, t, why, err := j.stats.Rows(g.row)
		if err == nil && why == "no-history" {
			// Neither turn rows nor a bytea: its S3 copy, read only for a
			// game that would have stats (not one skipped as casual or
			// aborted).
			archived, ferr := j.archived(ctx, g.row)
			if ferr != nil {
				j.fail(ctx, g, "fetch", ferr)
				counts["fetchFailed"]++
				continue
			}
			if archived != nil {
				p, t, why, err = j.stats.RowsFrom(g.row, archived)
			}
		}
		if err != nil {
			j.fail(ctx, g, "stats", err)
			counts["statsFailed"]++
			continue
		}
		if why != "" {
			counts["skipped:"+why]++
			none = append(none, g.due.GameUuid)
			continue
		}
		pgs = append(pgs, p...)
		turns = append(turns, t...)
		pending = append(pending, g)
	}
	if len(pending) > 0 {
		if err := j.stats.Insert(ctx, pgs, turns); err != nil {
			// ClickHouse refused the batch: every game in it waits.
			for _, g := range pending {
				j.fail(ctx, g, "export", err)
			}
			counts["exportFailed"] += len(pending)
			pending = nil
		}
	}
	ids := none
	for _, g := range pending {
		ids = append(ids, g.due.GameUuid)
	}
	if len(ids) == 0 {
		return nil
	}
	if err := j.q.MarkFinishedGamesExported(ctx, ids); err != nil {
		return err
	}
	exported := map[string]bool{}
	for _, id := range ids {
		exported[id] = true
	}
	for _, g := range games {
		if exported[g.due.GameUuid] {
			g.exported = true
		}
	}
	counts["exported"] += len(pending)
	return nil
}

// fail records a failed step: the game is tried again later, after a wait
// that doubles with each attempt.
func (j *Job) fail(ctx context.Context, g *game, step string, err error) {
	g.failed = true
	wait := float64(firstRetry) * math.Pow(2, float64(g.due.Attempts))
	wait = math.Min(wait, float64(maxRetry))
	log.Warn().Err(err).Str("gameID", g.due.GameUuid).Str("step", step).
		Int32("attempts", g.due.Attempts+1).Msg("finished-game-step-failed")
	if ferr := j.q.FinishedGameFailed(ctx, models.FinishedGameFailedParams{
		GameUuid:          g.due.GameUuid,
		LastError:         fmt.Sprintf("%s: %v", step, err),
		RetryAfterSeconds: time.Duration(wait).Seconds(),
	}); ferr != nil {
		log.Err(ferr).Str("gameID", g.due.GameUuid).Msg("finished-game-record-failure")
	}
}

// archived is the S3 history of a game with neither turn rows nor a history
// bytea to compute its stats from, or nil for any other game.
func (j *Job) archived(ctx context.Context, r models.GamesForStatsRow) (*macondopb.GameHistory, error) {
	if j.histories == nil {
		return nil, nil
	}
	return fetchArchived(ctx, j.histories, r)
}

// fetchArchived is r's S3 copy when it has neither turn rows nor a bytea,
// else nil.
func fetchArchived(ctx context.Context, f HistoryFetcher, r models.GamesForStatsRow) (*macondopb.GameHistory, error) {
	key := r.HistoryS3Key.String
	if len(r.TurnEvents) > 0 || len(r.History) > 0 || !r.HistoryS3Key.Valid || key == "" || key == "0" {
		return nil, nil
	}
	return f.Fetch(ctx, key)
}
