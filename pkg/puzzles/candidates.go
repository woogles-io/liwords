package puzzles

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/woogles-io/liwords/pkg/stores/clickhouse"
)

// CandidateQuery asks for games puzzles may be made from.
type CandidateQuery struct {
	Lexicon string
	// When the games ended: From is included, To isn't.
	From, To  time.Time
	AvoidBots bool
	// Seed gives the order, which is random; each seed has its own.
	Seed string
	// After is the last game of the page before, or empty.
	After string
	Limit int
}

// Candidates finds games puzzles may be made from.
type Candidates interface {
	PuzzleCandidates(ctx context.Context, q CandidateQuery) ([]string, error)
}

// StatsCandidates finds them in the stats database, which has every finished
// rated game, and no casual ones.
type StatsCandidates struct {
	DB *clickhouse.DB // the read-only user's
}

// PuzzleCandidates is the UUIDs of up to q.Limit classic games in which nobody
// played a phony, in the random order q.Seed gives.
//
// It reads every player's games in the date range, where the API's queries
// stick to one player's; but only a few columns of them, grouped by game. A
// year of CSW24 games between people takes 0.4 s and 50 MB, of the 2 s and
// 300 MB that the read-only user may use.
func (c StatsCandidates) PuzzleCandidates(ctx context.Context, q CandidateQuery) ([]string, error) {
	if c.DB == nil {
		return nil, errors.New("no stats database to find games in: set CLICKHOUSE_ADDR")
	}
	people := ""
	if q.AvoidBots {
		people = "AND NOT is_bot AND NOT opponent_is_bot"
	}
	var rows []struct {
		GameUUID string `ch:"game_uuid"`
	}
	// A game has a row for each player, with that player's phonies.
	err := c.DB.Select(ctx, &rows, `
		SELECT game_uuid FROM player_games
		WHERE ended_at >= ? AND ended_at < ? AND lexicon = ? AND variant = 'classic' `+people+`
			AND (? = '' OR (cityHash64(?, game_uuid), game_uuid) > (cityHash64(?, ?), ?))
		GROUP BY game_uuid
		HAVING sum(phonies_played) = 0
		ORDER BY cityHash64(?, game_uuid), game_uuid
		LIMIT ?`,
		q.From, q.To, q.Lexicon, q.After, q.Seed, q.Seed, q.After, q.After, q.Seed, q.Limit)
	if err != nil {
		return nil, fmt.Errorf("finding games in the stats database: %w", err)
	}
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.GameUUID
	}
	return out, nil
}
