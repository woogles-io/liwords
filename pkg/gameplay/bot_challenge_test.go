package gameplay_test

import (
	"testing"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/gameplay"
	"github.com/woogles-io/liwords/pkg/xwordgame"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// A bot's challenge reaches PlayMove as a move, the way the bus hands it any
// bot move. It is settled as a challenge: a phony comes off the board.
func TestBotChallengeTakesAPhonyOff(t *testing.T) {
	is := is.New(t)
	ctx := ctxForTests()
	gs := setupNewGame()
	defer func() {
		gs.cancel()
		<-gs.donechan
		teardownGame(gs)
	}()

	setChallengeRule(t, gs.g, macondopb.ChallengeRule_DOUBLE)
	setRacks(t, gs.g, "ABEJNOR", "AGLSYYZ")
	is.NoErr(gs.stores.GameStore.Set(ctx, gs.g))

	gs.nower.Sleep(1000)
	_, err := gameplay.HandleEvent(ctx, gs.stores, jesseID, &pb.ClientGameplayEvent{
		Type:           pb.ClientGameplayEvent_TILE_PLACEMENT,
		GameId:         gs.g.GameID(),
		PositionCoords: "8D",
		MachineLetters: []byte{2, 1, 14, 10, 15, 5, 18}, // BANJOER, a phony
	})
	is.NoErr(err)

	// As the bus does with a bot's move: under the lock, on the loaded game.
	gameLock, err := gs.stores.GameStore.LockGame(ctx, gs.g.GameID())
	is.NoErr(err)
	locked := true
	defer func() {
		if locked {
			gameLock.Unlock(ctx)
		}
	}()
	g := gs.reload(t)
	onTurn := g.PlayerOnTurn()
	is.Equal(g.PlayerIDOnTurn(), cesarID)
	gs.nower.Sleep(1000)
	is.NoErr(gameplay.PlayMove(ctx, g, gs.stores, cesarID, onTurn,
		g.TimeRemaining(onTurn), xwordgame.NewChallengeMove()))
	is.NoErr(gs.stores.GameStore.Set(ctx, g))
	gameLock.Unlock(ctx)
	locked = false

	after := gs.reload(t)
	evts := after.History().Events
	is.Equal(evts[len(evts)-1].Type, macondopb.GameEvent_PHONY_TILES_RETURNED)
	is.Equal(after.PointsFor(0), 0)
	is.Equal(after.PlayerIDOnTurn(), cesarID) // under double, the challenger moves next
}
