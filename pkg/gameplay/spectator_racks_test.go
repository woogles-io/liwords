package gameplay_test

import (
	"strings"
	"testing"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/gameplay"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// correspondence makes the game a correspondence one, a day a move.
func correspondence() TestGameOption {
	return func(gr *pb.GameRequest) {
		gr.GameMode = pb.GameMode_CORRESPONDENCE
		gr.IncrementSeconds = 86400
	}
}

// toSpectators is whether an event goes to a game's spectators.
func toSpectators(e *entity.EventWrapper) bool {
	for _, a := range e.Audience() {
		if strings.HasPrefix(a, entity.AudGameTV+".") {
			return true
		}
	}
	return false
}

// The spectators of a correspondence game never see a rack: not in a move,
// not in a challenge's events (the tiles returned to the rack), and not in
// the history they are sent after each, which says instead how many tiles
// each player holds. The players get their moves with the racks.
func TestSpectatorsSeeOnlyRackCounts(t *testing.T) {
	is := is.New(t)
	gs := setupNewGame(withChallengeRule(macondopb.ChallengeRule_DOUBLE), correspondence())
	defer teardownGame(gs)
	ctx := ctxForTests()
	jesse, cesar := "3xpEkpRAy3AizbVmDg3kdi", "xjCWug7EZtDxDHX5fRZTLo"

	setRacks(t, gs.g, "ABEJNOR", "AGLSYYZ")
	is.NoErr(gs.stores.GameStore.Set(ctx, gs.g))
	gs.nower.Sleep(3750)
	_, err := gameplay.HandleEvent(ctx, gs.stores, jesse, &pb.ClientGameplayEvent{
		Type: pb.ClientGameplayEvent_TILE_PLACEMENT, GameId: gs.g.GameID(),
		PositionCoords: "8D", MachineLetters: []byte{2, 1, 14, 10, 15, 5, 18}, // BANJOER, a phony
	})
	is.NoErr(err)
	gs.nower.Sleep(7620)
	_, err = gameplay.HandleEvent(ctx, gs.stores, cesar, &pb.ClientGameplayEvent{
		Type: pb.ClientGameplayEvent_CHALLENGE_PLAY, GameId: gs.g.GameID(),
	})
	is.NoErr(err)
	gs.cancel()
	<-gs.donechan

	var spectatorMoves, spectatorHistories, playerMoves int
	var phonyReturned bool
	for _, e := range gs.consumer.evts {
		switch ev := e.Event.(type) {
		case *pb.ServerGameplayEvent:
			if toSpectators(e) {
				spectatorMoves++
				is.Equal(ev.NewRack, "")
				is.Equal(ev.Event.Rack, "")
				phonyReturned = phonyReturned || ev.Event.Type == macondopb.GameEvent_PHONY_TILES_RETURNED
			} else {
				playerMoves++
				is.True(ev.Event.Rack != "") // the players see their own
			}
		case *pb.GameHistoryRefresher:
			if !toSpectators(e) {
				continue
			}
			spectatorHistories++
			is.Equal(ev.History.LastKnownRacks, []string{"", ""})
			for _, he := range ev.History.Events {
				is.Equal(he.Rack, "")
			}
			is.Equal(ev.HiddenRackSizes, []int32{7, 7})
		}
	}
	is.Equal(spectatorMoves, 2) // the play, and its tiles coming back
	is.True(phonyReturned)
	is.Equal(playerMoves, 2)
	is.Equal(spectatorHistories, 3) // the game's start, after the play, after the challenge
}

// A real-time game shows its spectators the racks.
func TestSpectatorsOfARealTimeGameSeeRacks(t *testing.T) {
	is := is.New(t)
	gs := setupNewGame()
	defer teardownGame(gs)
	ctx := ctxForTests()

	setRacks(t, gs.g, "ABEJNOR", "AGLSYYZ")
	is.NoErr(gs.stores.GameStore.Set(ctx, gs.g))
	_, err := gameplay.HandleEvent(ctx, gs.stores, "3xpEkpRAy3AizbVmDg3kdi", &pb.ClientGameplayEvent{
		Type: pb.ClientGameplayEvent_TILE_PLACEMENT, GameId: gs.g.GameID(),
		PositionCoords: "8D", MachineLetters: []byte{2, 1, 14, 10, 15, 5, 18},
	})
	is.NoErr(err)
	gs.cancel()
	<-gs.donechan
	for _, e := range gs.consumer.evts {
		if ev, ok := e.Event.(*pb.ServerGameplayEvent); ok && toSpectators(e) {
			is.Equal(ev.Event.Rack, "ABEJNOR")
		}
		if ev, ok := e.Event.(*pb.GameHistoryRefresher); ok && toSpectators(e) {
			is.Equal(len(ev.HiddenRackSizes), 0)
		}
	}
}
