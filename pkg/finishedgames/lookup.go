package finishedgames

import (
	"context"
	"fmt"
	"time"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	wglconfig "github.com/domino14/word-golib/config"
	"github.com/google/uuid"
	"github.com/rs/zerolog/log"

	"github.com/woogles-io/liwords/pkg/gamestats"
	"github.com/woogles-io/liwords/pkg/stores/clickhouse"
	"github.com/woogles-io/liwords/pkg/stores/models"
)

// lookupBatch bounds how many games' turn rows are read at once.
const lookupBatch = 100

// GameLookup is the one query of Queries that Lookup makes.
type GameLookup interface {
	GamesForStats(ctx context.Context, uuids []string) ([]models.GamesForStatsRow, error)
}

// Lookup reads finished games' stats for the league standings.
type Lookup struct {
	q         GameLookup
	ch        *clickhouse.DB // nil: no stats database; every game is computed
	histories HistoryFetcher // nil: no S3
	wgl       *wglconfig.Config
}

// NewLookup makes a Lookup. ch, a reader, and histories may be nil.
func NewLookup(q GameLookup, ch *clickhouse.DB, histories HistoryFetcher, wgl *wglconfig.Config) *Lookup {
	return &Lookup{q: q, ch: ch, histories: histories, wgl: wgl}
}

// DivisionGames is both players' stats of a league division's games, by game
// and user ID. games are those wanted, all between the given players and
// finished after since. One small query gets them from the stats database;
// any it doesn't have, such as one finished in the last minute, are computed
// from the game itself. It is an error for a game's stats to be found
// nowhere.
func (l *Lookup) DivisionGames(ctx context.Context, divisionID uuid.UUID, players []int32, since time.Time,
	games []string) (map[string]map[int32]gamestats.PlayerGame, error) {
	out := make(map[string]map[int32]gamestats.PlayerGame, len(games))
	if len(games) == 0 {
		return out, nil
	}
	add := func(pg gamestats.PlayerGame) {
		if out[pg.GameUUID] == nil {
			out[pg.GameUUID] = map[int32]gamestats.PlayerGame{}
		}
		out[pg.GameUUID][int32(pg.UserID)] = pg
	}
	if l.ch != nil {
		ids := make([]uint32, len(players))
		for i, p := range players {
			ids[i] = uint32(p)
		}
		var rows []gamestats.PlayerGame
		// By player and time, the table's sorting key; FINAL as for any
		// query of a few players.
		if err := l.ch.Select(ctx, &rows, `SELECT user_id, game_uuid, turns, bingos, tiles_played, blanks_played, high_turn
			FROM player_games FINAL
			WHERE user_id IN ? AND ended_at >= ? AND league_division_id = ?`,
			ids, since.UTC(), divisionID); err != nil {
			return nil, fmt.Errorf("stats database: %w", err)
		}
		for _, r := range rows {
			add(r)
		}
	}
	var missing []string
	for _, g := range games {
		if len(out[g]) != 2 {
			missing = append(missing, g)
		}
	}
	if len(missing) > 0 {
		log.Info().Stringer("divisionID", divisionID).Int("games", len(missing)).Msg("division-games-computed")
	}
	stats := NewStats(nil, l.wgl)
	for len(missing) > 0 {
		n := min(len(missing), lookupBatch)
		rows, err := l.q.GamesForStats(ctx, missing[:n])
		if err != nil {
			return nil, err
		}
		if len(rows) != n {
			return nil, fmt.Errorf("found %d of %d games", len(rows), n)
		}
		for _, r := range rows {
			var archived *macondopb.GameHistory
			if l.histories != nil {
				if archived, err = fetchArchived(ctx, l.histories, r); err != nil {
					return nil, fmt.Errorf("game %s: %w", r.Uuid.String, err)
				}
			}
			pgs, _, why, err := stats.RowsFrom(r, archived)
			if err != nil {
				return nil, fmt.Errorf("game %s: %w", r.Uuid.String, err)
			}
			if why != "" {
				return nil, fmt.Errorf("game %s has no stats: %s", r.Uuid.String, why)
			}
			for _, pg := range pgs {
				add(pg)
			}
		}
		missing = missing[n:]
	}
	return out, nil
}
