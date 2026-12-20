package rerate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog/log"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/gameplay"
	"github.com/woogles-io/liwords/pkg/stores/config"
	"github.com/woogles-io/liwords/pkg/stores/user"
)

// SwitchOptions shape a switch to rating system 2.
type SwitchOptions struct {
	// DryRun reads and replays everything and reports what the switch would
	// write, without pausing ratings or writing anything but a temporary
	// table.
	DryRun bool
	// Settle is how long to wait after pausing and after switching, for
	// games already being rated to finish. Defaults to 10 seconds.
	Settle time.Duration
	// BatchUsers is how many user ids each profile update covers.
	BatchUsers int64
	Extract    ExtractOptions

	// afterSwitch runs right after the setting becomes 2, for tests.
	afterSwitch func()
}

// SwitchResult says what a switch did, or (DryRun) would do.
type SwitchResult struct {
	Data   *Data
	Replay *Result
	// Written profiles get their v2 game ratings (a fixed-rating bot, its
	// fixed rating in each pool it played); Cleared ones had game ratings
	// but get none under v2 (players whose only games aren't rated). Both keep their puzzle ratings. NoProfile players have
	// v2 ratings but no profile to write them to.
	Written, Cleared, NoProfile int64
	// GapRated games ended while ratings were paused, after the last read,
	// and were rated after the switch.
	GapRated   int
	SwitchedAt time.Time
}

// The SQL pieces for a profile's ratings JSON, {"Data": {key: rating}}.
// Puzzle ratings (keys like CSW21.puzzle.corres) are their own system and
// are kept as they are.
const (
	profileData   = `CASE WHEN jsonb_typeof(p.ratings->'Data') = 'object' THEN p.ratings->'Data' ELSE '{}'::jsonb END`
	puzzleRatings = `coalesce((SELECT jsonb_object_agg(k, v) FROM jsonb_each(` + profileData + `) e(k, v)
		WHERE split_part(k, '.', 2) = 'puzzle'), '{}'::jsonb)`
	hasGameRating = `EXISTS (SELECT 1 FROM jsonb_object_keys(` + profileData + `) k WHERE split_part(k, '.', 2) <> 'puzzle')`
	hasV2         = `EXISTS (SELECT 1 FROM rerate_v2 n WHERE n.user_id = p.user_id)`
)

// Switch moves the site to rating system 2, with everyone's ratings as if it
// had always been used (docs/ratings_plan.md, step 5):
//
//  1. Catch up prev (a recent extract) while ratings run normally.
//  2. Pause ratings and wait for games being rated to finish.
//  3. Catch up again (seconds), replay every game under v2, and write each
//     player's v2 game ratings into their profile in batches, keeping puzzle
//     ratings. Games that end meanwhile aren't rated: ratings are paused.
//  4. Set the rating system to 2. Games that end from now on are rated
//     under v2 as they end.
//  5. Rate, as game end would, the games that ended while paused after the
//     last read.
//
// If it fails before writing any profile, ratings go back to system 1. If
// it fails while writing, ratings stay paused, and running it again
// finishes the job.
func Switch(ctx context.Context, pool *pgxpool.Pool, prev *Data, opts SwitchOptions) (*SwitchResult, error) {
	if opts.Settle == 0 {
		opts.Settle = 10 * time.Second
	}
	if opts.BatchUsers <= 0 {
		opts.BatchUsers = 20000
	}
	settings := config.NewDBStore(pool)
	cur, err := settings.RatingSystemSetting(ctx)
	if err != nil {
		return nil, err
	}
	if cur != "1" && cur != "paused" {
		return nil, fmt.Errorf("the rating system setting is %q; a switch starts from 1 (or paused, to finish one)", cur)
	}

	quick := opts.Extract
	quick.KeepCurrent = true
	d, err := Extract(ctx, pool, prev, quick)
	if err != nil {
		return nil, fmt.Errorf("catching up: %w", err)
	}
	log.Info().Int("games", len(d.Games)).Msg("caught-up")

	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	res := &SwitchResult{}

	if opts.DryRun {
		res.Data = d
		res.Replay = Replay(gameplay.RatingSystemV2, d, ReplayOptions{})
		if err := loadV2(ctx, conn.Conn(), profileRatings(gameplay.RatingSystemV2, d, res.Replay)); err != nil {
			return nil, err
		}
		err := conn.QueryRow(ctx, `
			SELECT count(*) FILTER (WHERE `+hasV2+`),
			       count(*) FILTER (WHERE NOT `+hasV2+` AND `+hasGameRating+`)
			FROM profiles p`).Scan(&res.Written, &res.Cleared)
		if err != nil {
			return nil, err
		}
		err = conn.QueryRow(ctx, `SELECT count(*) FROM rerate_v2 n
			WHERE NOT EXISTS (SELECT 1 FROM profiles p WHERE p.user_id = n.user_id)`).Scan(&res.NoProfile)
		return res, err
	}

	if err := settings.SetRatingSystemSetting(ctx, "paused"); err != nil {
		return nil, err
	}
	pausedAt := time.Now()
	log.Info().Msg("ratings-paused")
	written := false
	fail := func(err error) (*SwitchResult, error) {
		if written {
			log.Error().Err(err).Msg("switch-failed-ratings-stay-paused-run-again")
			return nil, err
		}
		if rerr := settings.SetRatingSystemSetting(context.Background(), "1"); rerr != nil {
			return nil, errors.Join(err, fmt.Errorf("putting ratings back on system 1: %w", rerr))
		}
		log.Error().Err(err).Msg("switch-failed-back-on-system-1")
		return nil, err
	}
	if err := sleep(ctx, opts.Settle); err != nil {
		return fail(err)
	}

	quick.KeepPenalties = true
	if d, err = Extract(ctx, pool, d, quick); err != nil {
		return fail(fmt.Errorf("catching up while paused: %w", err))
	}
	res.Data = d
	res.Replay = Replay(gameplay.RatingSystemV2, d, ReplayOptions{})
	log.Info().Int("rated", res.Replay.Rated).Interface("skipped", res.Replay.Skipped).
		Int64("last-game", res.Replay.LastID).Msg("replayed")

	if err := loadV2(ctx, conn.Conn(), profileRatings(gameplay.RatingSystemV2, d, res.Replay)); err != nil {
		return fail(err)
	}
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM rerate_v2 n
		WHERE NOT EXISTS (SELECT 1 FROM profiles p WHERE p.user_id = n.user_id)`).Scan(&res.NoProfile); err != nil {
		return fail(err)
	}
	var maxUser int64
	if err := conn.QueryRow(ctx, `SELECT coalesce(max(user_id), 0) FROM profiles`).Scan(&maxUser); err != nil {
		return fail(err)
	}
	// Each batch commits by itself: while ratings are paused nothing else
	// writes them, and short batches don't hold up other profile updates.
	for lo := int64(0); lo <= maxUser; lo += opts.BatchUsers {
		hi := lo + opts.BatchUsers - 1
		var w, c int64
		err := conn.QueryRow(ctx, `
			WITH u AS (
				UPDATE profiles p
				SET ratings = jsonb_build_object('Data', `+puzzleRatings+` ||
					coalesce((SELECT n.data FROM rerate_v2 n WHERE n.user_id = p.user_id), '{}'::jsonb))
				WHERE p.user_id BETWEEN $1 AND $2 AND (`+hasV2+` OR `+hasGameRating+`)
				RETURNING `+hasV2+` AS v2)
			SELECT count(*) FILTER (WHERE v2), count(*) FILTER (WHERE NOT v2) FROM u`, lo, hi).Scan(&w, &c)
		if err != nil {
			return fail(fmt.Errorf("writing profiles %d-%d: %w", lo, hi, err))
		}
		written = true
		res.Written += w
		res.Cleared += c
	}
	log.Info().Int64("written", res.Written).Int64("cleared", res.Cleared).Int64("no-profile", res.NoProfile).
		Dur("paused-for", time.Since(pausedAt)).Msg("profiles-written")

	if err := settings.SetRatingSystemSetting(ctx, "2"); err != nil {
		return fail(err)
	}
	res.SwitchedAt = time.Now()
	log.Info().Time("at", res.SwitchedAt).Msg("switched-to-rating-system-2")
	if opts.afterSwitch != nil {
		opts.afterSwitch()
	}

	// Games that ended after the last read and before the switch weren't
	// rated (ratings were paused). Games that end after the switch are rated
	// as they end and record their ratings in quickdata, so they're left out.
	if err := sleep(ctx, opts.Settle); err != nil {
		return res, err
	}
	n, err := rateGap(ctx, pool, d, quick)
	res.GapRated = n
	if err != nil {
		return res, fmt.Errorf("switched, but rating the games that ended while paused: %w", err)
	}
	return res, nil
}

// profileRatings are the game ratings to save in each profile: the replay's,
// plus each fixed-rating bot's fixed rating (RD 0) in every pool it has
// played in. Rating never reads a bot's saved rating, but the profile page
// shows what's saved.
func profileRatings(sys gameplay.RatingSystem, d *Data, res *Result) map[int64]map[entity.VariantKey]entity.SingleRating {
	out := make(map[int64]map[entity.VariantKey]entity.SingleRating, len(res.Ratings))
	for id, rs := range res.Ratings {
		out[id] = rs
	}
	for i := range d.Games {
		g := &d.Games[i]
		for _, id := range g.Players {
			u := d.Users[id]
			r, ok := sys.FixedBotRatings[u.Username]
			if !ok || !u.Bot {
				continue
			}
			if out[id] == nil {
				out[id] = map[entity.VariantKey]entity.SingleRating{}
			}
			key := d.Keys[g.Key]
			end, _, _ := d.Result(g)
			if cur, ok := out[id][key]; ok && cur.LastGameTimestamp >= end {
				continue
			}
			out[id][key] = entity.SingleRating{Rating: r, RatingDeviation: 0,
				Volatility: sys.Glicko.InitialVolatility, LastGameTimestamp: end}
		}
	}
	return out
}

// loadV2 puts the ratings to save into a temporary table, rerate_v2, on conn.
func loadV2(ctx context.Context, conn *pgx.Conn, ratings map[int64]map[entity.VariantKey]entity.SingleRating) error {
	if _, err := conn.Exec(ctx, `CREATE TEMP TABLE IF NOT EXISTS rerate_v2 (user_id int PRIMARY KEY, data jsonb NOT NULL);
		TRUNCATE rerate_v2`); err != nil {
		return err
	}
	ids := make([]int64, 0, len(ratings))
	for id := range ratings {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	rows := make([][]any, 0, len(ids))
	for _, id := range ids {
		data, err := json.Marshal(ratings[id])
		if err != nil {
			return err
		}
		rows = append(rows, []any{id, string(data)})
	}
	_, err := conn.CopyFrom(ctx, pgx.Identifier{"rerate_v2"}, []string{"user_id", "data"}, pgx.CopyFromRows(rows))
	return err
}

// rateGap rates the games that ended since d was read and weren't rated
// when they ended, in end order, the way game end does.
func rateGap(ctx context.Context, pool *pgxpool.Pool, d *Data, opts ExtractOptions) (int, error) {
	d2, err := Extract(ctx, pool, d, opts)
	if err != nil {
		return 0, err
	}
	gap := d2.Games[len(d.Games):]
	if len(gap) == 0 {
		return 0, nil
	}
	ids := make([]int64, len(gap))
	for i := range gap {
		ids[i] = gap[i].ID
	}
	rows, err := pool.Query(ctx, `SELECT id FROM games WHERE id = ANY($1)
		AND jsonb_typeof(quickdata->'NewRatings') = 'array'`, ids)
	if err != nil {
		return 0, err
	}
	ratedAtEnd, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return 0, err
	}
	skip := map[int64]bool{}
	for _, id := range ratedAtEnd {
		skip[id] = true
	}
	type gapGame struct {
		g      *Game
		end    int64
		spread int
	}
	var todo []gapGame
	for i := range gap {
		g := &gap[i]
		if skip[g.ID] {
			continue
		}
		end, scores, winner := d2.Result(g)
		spread, err := gameplay.RatingSpread(g.Reason, int(winner), scores[0], scores[1])
		if err != nil {
			continue
		}
		todo = append(todo, gapGame{g, end, spread})
	}
	sort.Slice(todo, func(i, j int) bool { return todo[i].end < todo[j].end })

	users, err := user.NewDBStore(pool)
	if err != nil {
		return 0, err
	}
	sys := gameplay.RatingSystemV2
	n := 0
	for _, t := range todo {
		var us [2]*entity.User
		for i, id := range t.g.Players {
			u, err := users.GetByUUID(ctx, d2.Users[id].UUID)
			if err != nil {
				return n, err
			}
			us[i] = u
		}
		key := d2.Keys[t.g.Key]
		// No outbox record: the rating history of a system's switch comes
		// from its replay, which covers these games too.
		err := users.UpdateRatings(ctx, us[0].UUID, us[1].UUID, key, nil,
			func(r0, r1 *entity.SingleRating) (entity.RatedGame, error) {
				before, after, err := sys.RateGame([2]*entity.SingleRating{r0, r1}, us[:], key, t.spread, t.end)
				return entity.RatedGame{Before: before, After: after}, err
			})
		if errors.Is(err, gameplay.ErrBotsNotRated) || errors.Is(err, gameplay.ErrNoFixedRating) {
			continue
		}
		if err != nil {
			return n, fmt.Errorf("game %d: %w", t.g.ID, err)
		}
		log.Info().Int64("game", t.g.ID).Msg("rated-game-that-ended-while-paused")
		n++
	}
	return n, nil
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
