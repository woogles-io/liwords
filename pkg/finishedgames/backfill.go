package finishedgames

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	wglconfig "github.com/domino14/word-golib/config"
	"github.com/rs/zerolog/log"
	"golang.org/x/sync/errgroup"

	"github.com/woogles-io/liwords/pkg/gamestats"
	"github.com/woogles-io/liwords/pkg/stores/clickhouse"
	"github.com/woogles-io/liwords/pkg/stores/models"
)

// V2LiveFrom is when the second rating system went live (rerate switch,
// 2026-11-30). A game that ended before it was rated under v1; one that ended
// after it, under v2. The rating history of both is in ClickHouse, written
// once (docs/clickhouse_runbook.md); the backfill writes only stats.
var V2LiveFrom = time.Date(2026, 11, 30, 3, 27, 22, 0, time.UTC)

// BackfillQueries is what the backfill reads.
type BackfillQueries interface {
	FinishedGamesForBackfill(ctx context.Context, arg models.FinishedGamesForBackfillParams) ([]models.FinishedGamesForBackfillRow, error)
	GamesForStats(ctx context.Context, uuids []string) ([]models.GamesForStatsRow, error)
}

// Backfill writes the stats database's rows for games that finished before
// the finished_games job ran (cmd/backfill-stats): the same rows, from the
// same code, read from each game's history bytea where it has no turn rows.
// Rows written again replace themselves, so overlapping the job, or running
// again over games already written, is harmless.
type Backfill struct {
	Q   BackfillQueries
	CH  *clickhouse.DB
	WGL *wglconfig.Config

	Stats  bool // player_games and turns
	DryRun bool // compute everything, write nothing
	// Histories reads a game's S3 copy when it has neither turn rows nor a
	// history bytea (one saved with config:history-bytea off). Nil: such a
	// game has no stats to write.
	Histories HistoryFetcher

	Batch   int   // games per batch
	Workers int   // batches at once
	Every   int32 // 1: every game; 100: one in a hundred (a sample)
}

// BackfillProgress is how far a run has got.
type BackfillProgress struct {
	// Through is the id up to which every game is done: the -from-id to
	// resume from.
	Through     int32
	Games       int
	PlayerGames int
	Turns       int
	Ratings     int
	Skipped     map[string]int
}

func (p *BackfillProgress) add(o batchResult) {
	p.Games += o.games
	p.PlayerGames += o.playerGames
	p.Turns += o.turns
	p.Ratings += o.ratings
	for k, v := range o.skipped {
		p.Skipped[k] += v
	}
}

type batch struct {
	seq   int
	last  int32
	uuids []string
}

type batchResult struct {
	seq                                int
	last                               int32
	games, playerGames, turns, ratings int
	skipped                            map[string]int
}

// Run backfills the games with ids after fromID, up to toID, calling report
// after each batch completes. On error it returns how far it got.
func (b *Backfill) Run(ctx context.Context, fromID, toID int32, report func(BackfillProgress)) (BackfillProgress, error) {
	progress := BackfillProgress{Through: fromID, Skipped: map[string]int{}}
	if b.Batch <= 0 {
		b.Batch = 1000
	}
	if b.Workers <= 0 {
		b.Workers = 1
	}
	if b.Every <= 0 {
		b.Every = 1
	}
	g, ctx := errgroup.WithContext(ctx)
	batches := make(chan batch)
	results := make(chan batchResult)

	g.Go(func() error {
		defer close(batches)
		after, seq := fromID, 0
		for {
			rows, err := b.Q.FinishedGamesForBackfill(ctx, models.FinishedGamesForBackfillParams{
				AfterID: after, ToID: toID, Every: b.Every, MaxGames: int32(b.Batch)})
			if err != nil {
				return err
			}
			if len(rows) == 0 {
				return nil
			}
			bt := batch{seq: seq, last: rows[len(rows)-1].ID}
			for _, r := range rows {
				bt.uuids = append(bt.uuids, r.Uuid.String)
			}
			select {
			case batches <- bt:
			case <-ctx.Done():
				return ctx.Err()
			}
			after, seq = bt.last, seq+1
		}
	})
	var workers sync.WaitGroup
	for range b.Workers {
		workers.Add(1)
		g.Go(func() error {
			defer workers.Done()
			stats := NewStats(b.CH, b.WGL)
			for bt := range batches {
				res, err := b.runBatch(ctx, stats, bt)
				if err != nil {
					return fmt.Errorf("games after %d: %w", bt.last, err)
				}
				select {
				case results <- res:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		})
	}
	go func() {
		workers.Wait()
		close(results)
	}()

	// Batches finish out of order; Through only moves past a batch once
	// every one before it is done.
	pending := map[int]batchResult{}
	next := 0
	for res := range results {
		pending[res.seq] = res
		for {
			r, ok := pending[next]
			if !ok {
				break
			}
			delete(pending, next)
			progress.add(r)
			progress.Through = r.last
			next++
			if report != nil {
				report(progress)
			}
		}
	}
	return progress, g.Wait()
}

func (b *Backfill) runBatch(ctx context.Context, stats *Stats, bt batch) (batchResult, error) {
	res := batchResult{seq: bt.seq, last: bt.last, skipped: map[string]int{}}
	if b.Stats {
		rows, err := b.Q.GamesForStats(ctx, bt.uuids)
		if err != nil {
			return res, err
		}
		// A game whose player is gone isn't returned: count it, so no game
		// goes missing silently.
		res.skipped["no-players"] += len(bt.uuids) - len(rows)
		var pgs []gamestats.PlayerGame
		var turns []gamestats.Turn
		for _, r := range rows {
			p, t, why, err := stats.Rows(r)
			if err == nil && why == "no-history" && b.Histories != nil {
				if archived, ferr := fetchArchived(ctx, b.Histories, r); ferr != nil {
					err = ferr
				} else if archived != nil {
					p, t, why, err = stats.RowsFrom(r, archived)
				}
			}
			if err != nil {
				// One bad game mustn't stop a run over millions: it is logged,
				// to be fixed and backfilled again on its own.
				log.Warn().Err(err).Str("gameID", r.Uuid.String).Msg("backfill-game-failed")
				res.skipped["error"]++
				continue
			}
			if why != "" {
				res.skipped[why]++
				continue
			}
			pgs = append(pgs, p...)
			turns = append(turns, t...)
			res.games++
		}
		if !b.DryRun {
			if err := stats.Insert(ctx, pgs, turns); err != nil {
				return res, err
			}
		}
		res.playerGames, res.turns = len(pgs), len(turns)
	}
	return res, nil
}

// SortedSkips is skipped's reasons, most first, for logs.
func SortedSkips(skipped map[string]int) []string {
	var out []string
	for k, v := range skipped {
		out = append(out, fmt.Sprintf("%s=%d", k, v))
	}
	sort.Strings(out)
	return out
}
