package league

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/woogles-io/liwords/pkg/gameplay"
	"github.com/woogles-io/liwords/pkg/stores"
)

// ForceFinishManager handles force-finishing and repair operations for league games
type ForceFinishManager struct {
	stores *stores.Stores
}

// NewForceFinishManager creates a new force-finish manager
func NewForceFinishManager(allStores *stores.Stores) *ForceFinishManager {
	return &ForceFinishManager{
		stores: allStores,
	}
}

// ForceFinishResult tracks the outcome of force-finishing games
type ForceFinishResult struct {
	TotalGames        int
	ForceForfeitGames int
	Errors            []string
}

// ForceFinishUnfinishedGames finds all unfinished games for a season and adjudicates them.
// This is called when the ongoing season is closed.
func (ffm *ForceFinishManager) ForceFinishUnfinishedGames(
	ctx context.Context,
	seasonID uuid.UUID,
) (*ForceFinishResult, error) {
	result := &ForceFinishResult{
		Errors: []string{},
	}

	// Get all unfinished games for this season
	unfinishedGames, err := ffm.stores.LeagueStore.GetUnfinishedLeagueGames(ctx, seasonID)
	if err != nil {
		return nil, fmt.Errorf("failed to get unfinished games: %w", err)
	}

	result.TotalGames = len(unfinishedGames)

	// Adjudicate each game using the gameplay package
	for _, gameRow := range unfinishedGames {
		// Adjudicate the game - gameplay.AdjudicateGame handles most of the work:
		// - Locks and loads the game, and skips it if it has already ended
		// - Sets game end reason to ADJUDICATED
		// - Determines winner/loser based on current score
		// - Adds final scores to history
		// - Sets PlayState to GAME_OVER (stops timer)
		// - Computes and updates ratings/stats
		// - Saves game to DB
		// - Inserts game_players rows
		// - Updates league standings (via injected LeagueStandingsUpdater)
		// - Sends events to clients
		// - Archives game history to S3 (synchronously via performEndgameDuties)
		err := gameplay.AdjudicateGame(ctx, gameRow.GameID, ffm.stores)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("failed to adjudicate game %s: %v", gameRow.GameID, err))
			continue
		}

		result.ForceForfeitGames++
	}

	return result, nil
}
