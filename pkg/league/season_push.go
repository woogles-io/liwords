package league

import (
	"context"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	"go.opentelemetry.io/otel/attribute"

	"github.com/woogles-io/liwords/pkg/push"
	"github.com/woogles-io/liwords/pkg/stores/models"
)

// seasonGames is one player's games in a season that just started.
type seasonGames struct {
	games, yourMove int
	game            string // one waiting for their move, if any
}

// tallySeasonGames counts each registered player's games, and those whose
// first move is theirs (a new game's player0 moves first). Players are keyed
// by UUID; byID maps users.id to it. Each player's game is one waiting for
// their move if there is one, else their first.
func tallySeasonGames(byID map[int32]string, games []models.GetDivisionGamePlayersRow) map[string]*seasonGames {
	t := map[string]*seasonGames{}
	for _, g := range games {
		for i, id := range []int32{g.Player0ID.Int32, g.Player1ID.Int32} {
			u, ok := byID[id]
			if !ok {
				continue
			}
			sg := t[u]
			if sg == nil {
				sg = &seasonGames{game: g.Uuid.String}
				t[u] = sg
			}
			sg.games++
			if i == 0 {
				if sg.yourMove == 0 {
					sg.game = g.Uuid.String
				}
				sg.yourMove++
			}
		}
	}
	return t
}

// pushSeasonStarted sends each player of a season whose games were just
// created one web push for all of them. The games' own starts push nothing
// (gameplay.StartGameWithUsers): a player gets a dozen at once, and a push
// service throttles a burst to one device.
func (slm *SeasonLifecycleManager) pushSeasonStarted(ctx context.Context, seasonID uuid.UUID,
	leagueName, leagueSlug string, season int) {
	if slm.stores.PushSender == nil {
		return
	}
	regs, err := slm.stores.LeagueStore.GetSeasonRegistrations(ctx, seasonID)
	if err != nil {
		log.Err(err).Str("seasonID", seasonID.String()).Msg("season-start-push-registrations")
		return
	}
	byID := map[int32]string{}
	divisions := map[uuid.UUID]bool{}
	for _, r := range regs {
		if r.UserUuid == "" || !r.DivisionID.Valid {
			continue
		}
		byID[r.UserID] = r.UserUuid
		divisions[uuid.UUID(r.DivisionID.Bytes)] = true
	}
	var games []models.GetDivisionGamePlayersRow
	for d := range divisions {
		g, err := slm.stores.LeagueStore.GetDivisionGamePlayers(ctx, d)
		if err != nil {
			log.Err(err).Str("divisionID", d.String()).Msg("season-start-push-games")
			return
		}
		games = append(games, g...)
	}
	for u, sg := range tallySeasonGames(byID, games) {
		slm.stores.PushSender.Notify(ctx, u,
			push.SeasonStartedMessage(sg.game, leagueSlug, leagueName, season, sg.games, sg.yourMove),
			attribute.String("season.id", seasonID.String()))
	}
}
