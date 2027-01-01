package gameplay

import (
	"context"
	"strconv"
	"time"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/rs/zerolog/log"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores"
	"github.com/woogles-io/liwords/pkg/stores/models"
)

// A bot move request is published once and forgotten. If it is lost (NATS
// restarting, a bot task dying mid-move) or the bot's answer is, nothing asks
// again and the game sits with the bot on turn until an admin runs
// UnfreezeBot. ResendStaleBotRequests, a scheduled job, asks again.
//
// Asking again means a bot may answer the same position twice, or answer
// after the game has moved on. Each request therefore carries an ID, the
// number of events in the game when it was sent, which the bot echoes in its
// response; a response whose ID no longer matches the game is dropped
// (StaleBotResponse).

const (
	// BotTurnStaleAfter is how long a bot may be on turn, with nothing saved,
	// before its request is sent again. Bots other than BestBot answer in
	// seconds; a request resent early only costs a duplicate move that is
	// then dropped.
	BotTurnStaleAfter = 2 * time.Minute
	// BestBotTurnStaleAfter is BotTurnStaleAfter for BestBot, whose moves
	// are simmed and take longer. Resending early would start another sim.
	BestBotTurnStaleAfter = 5 * time.Minute
)

// BotRequestID identifies the position a bot is asked to move in.
func BotRequestID(g *entity.Game) string {
	return strconv.Itoa(len(g.History().Events))
}

func setBotRequestID(req *macondopb.BotRequest, id string) {
	req.RequestId = id
}

// BotResponseRequestID is the request ID the bot echoed, or "" for a bot
// that doesn't echo one.
func BotResponseRequestID(resp *macondopb.BotResponse) string {
	return resp.GetRequestId()
}

// StaleBotResponse says why a bot's move shouldn't be applied to g, or ""
// if it should. botOnTurn is whether the player on turn in g is a bot.
func StaleBotResponse(resp *macondopb.BotResponse, g *entity.Game, botOnTurn bool) string {
	if !botOnTurn {
		return "bot-not-on-turn"
	}
	if id := BotResponseRequestID(resp); id != "" && id != BotRequestID(g) {
		return "position-changed"
	}
	return ""
}

// ResendStaleBotRequests resends the move request of every game whose bot
// has been on turn for longer than staleAfter (bestBotStaleAfter for
// BestBot), and returns the IDs of those games. Each game is claimed in the
// database as it is found, so it isn't resent again until its threshold has
// passed again, however often this runs.
func ResendStaleBotRequests(ctx context.Context, s *stores.Stores, staleAfter, bestBotStaleAfter time.Duration) ([]string, error) {
	gameIDs, err := s.Queries.ClaimStaleBotTurns(ctx, models.ClaimStaleBotTurnsParams{
		StaleSeconds:        staleAfter.Seconds(),
		BestbotStaleSeconds: bestBotStaleAfter.Seconds(),
	})
	if err != nil {
		return nil, err
	}
	for _, gid := range gameIDs {
		// One game failing shouldn't keep the rest stuck. Its claim stands,
		// so it is tried again after its threshold.
		if err := resendBotRequest(ctx, s, gid); err != nil {
			log.Err(err).Str("gid", gid).Msg("bot-watchdog-resend")
		}
	}
	return gameIDs, nil
}

func resendBotRequest(ctx context.Context, s *stores.Stores, gid string) error {
	// Under the lock, so the request is for the position the game is in and
	// not one a bot move is about to replace.
	lock, err := s.GameStore.LockGame(ctx, gid)
	if err != nil {
		return err
	}
	defer lock.Unlock(ctx)
	g, err := s.GameStore.Get(ctx, gid)
	if err != nil {
		return err
	}
	log.Warn().Str("gid", gid).Str("request-id", BotRequestID(g)).Msg("bot-watchdog-resending-move-request")
	return PotentiallySendBotMoveRequest(ctx, s.UserStore, g)
}
