// Package endedat repairs games.updated_at where it isn't when the game
// ended, for games the stats database has already dated correctly
// (cmd/fix-ended-at).
//
// A finished native game's updated_at is when it ended: the stats database
// keys each game by it, and a game exported again must get the same value
// (finishedgames.endedAt). Two runs of games have the wrong one:
//
//   - ids 1-4344: a migration on 2020-10-07 rewrote every game's updated_at
//     to 05:28 that morning;
//   - ids 9,451,874-9,736,636 (2025-09-12 to 2025-10-16): the game store
//     saved the creation time instead (97b1cf5e3, fixed by 2e40c415c).
//
// ClickHouse's player_games was repaired on 2026-12-21 with each game's last
// move, or for a realtime game lost on time the moment the loser's clock ran
// out. A rated game gets that value here, to the second, so a re-export
// matches what is stored; a casual game, which ClickHouse doesn't have, gets
// its last move. game_players.updated_at, which game lists sort by, gets the
// same value.
package endedat

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/woogles-io/liwords/pkg/stores/clickhouse"
)

// wrong is the SQL for a games row whose updated_at is one of the two wrong
// values: the 2020-10-07 migration's minute (for a game made before it), or
// the game's creation time. A game already fixed matches neither, so a run
// can be repeated.
const wrong = `(updated_at >= '2020-10-07 05:28:00+00' AND updated_at < '2020-10-07 05:29:00+00'
		AND created_at < '2020-10-07 05:00:00+00') OR updated_at = created_at`

// Range is a span of games.id, inclusive.
type Range struct{ From, To int64 }

// Ranges are the games with the wrong updated_at (see the package doc).
var Ranges = []Range{{1, 4344}, {9451874, 9736636}}

// Report is what a run found and did.
type Report struct {
	Examined      int            // finished native games in the ranges
	FromStats     int            // rated: ClickHouse's ended_at
	FromLastMove  int            // casual, or rated but missing from ClickHouse: the last move
	RatedNotInCH  int            // rated games ClickHouse doesn't have (among FromLastMove)
	NoTime        int            // no ClickHouse row and no last move: left alone
	Unchanged     int            // already right
	Changed       int            // would change (a dry run) or did
	GamePlayers   int            // game_players rows updated
	ShiftsSeconds map[string]int // how far updated_at moves, bucketed
	Examples      []string
}

// Fix repairs the games in ranges, batch ids at a time. Without apply it
// only reports.
func Fix(ctx context.Context, pool *pgxpool.Pool, ch *clickhouse.DB, ranges []Range, batch int64, apply bool,
	progress func(Report, int64)) (Report, error) {
	rep := Report{ShiftsSeconds: map[string]int{}}
	for _, r := range ranges {
		for lo := r.From; lo <= r.To; lo += batch {
			hi := min(lo+batch-1, r.To)
			if err := fixBatch(ctx, pool, ch, lo, hi, apply, &rep); err != nil {
				return rep, fmt.Errorf("games %d-%d: %w", lo, hi, err)
			}
			if progress != nil {
				progress(rep, hi)
			}
		}
	}
	return rep, nil
}

type game struct {
	id      int64
	uuid    string
	updated time.Time
	lu      int64
	rated   bool
}

func fixBatch(ctx context.Context, pool *pgxpool.Pool, ch *clickhouse.DB, lo, hi int64, apply bool, rep *Report) error {
	rows, err := pool.Query(ctx, `
		SELECT id, uuid, updated_at, coalesce((timers->>'lu')::bigint, 0),
		       coalesce(game_request->>'rating_mode', game_request->>'ratingMode', '') NOT IN ('1', 'CASUAL')
		  FROM games
		 WHERE id BETWEEN $1 AND $2 AND type = 0 AND game_end_reason NOT IN (0, 5, 7)
		   AND (`+wrong+`)`, lo, hi)
	if err != nil {
		return err
	}
	games, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (game, error) {
		var g game
		err := row.Scan(&g.id, &g.uuid, &g.updated, &g.lu, &g.rated)
		return g, err
	})
	if err != nil {
		return err
	}
	if len(games) == 0 {
		return nil
	}
	var rated []string
	for _, g := range games {
		if g.rated {
			rated = append(rated, g.uuid)
		}
	}
	stats := map[string]time.Time{}
	if len(rated) > 0 {
		var ended []struct {
			GameUUID string    `ch:"game_uuid"`
			EndedAt  time.Time `ch:"ended_at"`
		}
		if err := ch.Select(ctx, &ended, `SELECT game_uuid, any(ended_at) AS ended_at
			FROM player_games FINAL WHERE game_uuid IN ? GROUP BY game_uuid`, rated); err != nil {
			return fmt.Errorf("clickhouse: %w", err)
		}
		for _, e := range ended {
			stats[e.GameUUID] = e.EndedAt.UTC()
		}
	}

	var ids []int64
	var uuids []string
	var olds, news []time.Time
	for _, g := range games {
		rep.Examined++
		t, ok := stats[g.uuid]
		switch {
		case ok:
			rep.FromStats++
		case g.lu > 0:
			t = time.UnixMilli(g.lu).UTC().Truncate(time.Second)
			rep.FromLastMove++
			if g.rated {
				rep.RatedNotInCH++
			}
		default:
			rep.NoTime++
			continue
		}
		if g.updated.Truncate(time.Second).Equal(t) {
			rep.Unchanged++
			continue
		}
		rep.Changed++
		shift := t.Sub(g.updated)
		rep.ShiftsSeconds[bucket(shift)]++
		if len(rep.Examples) < 8 {
			rep.Examples = append(rep.Examples, fmt.Sprintf("game %d %s: %s -> %s (%s)",
				g.id, g.uuid, g.updated.UTC().Format(time.DateTime), t.Format(time.DateTime), shift.Round(time.Second)))
		}
		ids, uuids, olds, news = append(ids, g.id), append(uuids, g.uuid), append(olds, g.updated), append(news, t)
	}
	if !apply || len(ids) == 0 {
		return nil
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Only a row still as read: nothing writes a finished game, but a row
	// that changed meanwhile is left for the next run to look at again.
	tag, err := tx.Exec(ctx, `
		UPDATE games g SET updated_at = v.t
		  FROM unnest($1::bigint[], $2::timestamptz[], $3::timestamptz[]) AS v(id, t, old)
		 WHERE g.id = v.id AND g.updated_at = v.old`, ids, news, olds)
	if err != nil {
		return err
	}
	if int(tag.RowsAffected()) != len(ids) {
		return fmt.Errorf("%d of %d games changed while being fixed; nothing written for this batch",
			len(ids)-int(tag.RowsAffected()), len(ids))
	}
	tag, err = tx.Exec(ctx, `
		UPDATE game_players gp SET updated_at = v.t
		  FROM unnest($1::text[], $2::timestamptz[]) AS v(uuid, t)
		 WHERE gp.game_uuid = v.uuid`, uuids, news)
	if err != nil {
		return err
	}
	rep.GamePlayers += int(tag.RowsAffected())
	return tx.Commit(ctx)
}

func bucket(d time.Duration) string {
	switch {
	case d < 0:
		return "earlier"
	case d <= time.Minute:
		return "up to 1 min later"
	case d <= 10*time.Minute:
		return "1-10 min later"
	case d <= time.Hour:
		return "10-60 min later"
	case d <= 24*time.Hour:
		return "1-24 h later"
	}
	return "over a day later"
}

// Buckets is the report's shift buckets in order, for printing.
func (r Report) Buckets() []string {
	keys := make([]string, 0, len(r.ShiftsSeconds))
	for k, n := range r.ShiftsSeconds {
		keys = append(keys, fmt.Sprintf("%s: %d", k, n))
	}
	sort.Strings(keys)
	return keys
}
