package gameplay_test

import (
	"testing"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/gameplay"
	"github.com/woogles-io/liwords/pkg/xwordbridge"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// A correspondence game of OMGNums, loaded from the database for every move:
// its 8-tile racks, choice tiles, blanks and two-digit tiles all come back,
// and it ends and is found again.
func TestOMGNumsCorrespondence(t *testing.T) {
	is := is.New(t)
	gs := setupNewGame(withCorrespondence, withChallengeRule(macondopb.ChallengeRule_VOID),
		func(gr *pb.GameRequest) {
			gr.Lexicon = "OMGNums"
			gr.Rules = &pb.GameRules{BoardLayoutName: "OMGNums",
				LetterDistributionName: "omgnums", VariantName: "omgnums"}
			gr.InitialTimeSeconds = 3 * 24 * 3600
			gr.IncrementSeconds = 3 * 24 * 3600
			gr.MaxOvertimeMinutes = 0
		})
	defer teardownGame(gs)
	ctx := ctxForTests()

	// The first turns of the game in xwordbridge's omgnums_test.go.
	turns := []struct {
		rack, coords, tiles string
		score               int32
	}{
		{"5578−×÷=", "8H", "5÷5=8−7", 19},
		{"399[10][12][13][14][16]", "", "399[10][12][13][14][16]", 0},
		{"1259[17]+−×", "8A", "9+[17]−25×.......", 96},
		{"458[12]÷=±±", "D4", "⊖[12]÷4.5=⊖8", 104},
		{"?12+÷==[×÷]", "D4", ".........÷1", 19},
		{"?27+×÷±[×÷]", "D1", "7×?0...........", 25},
		{"?23+==±[×÷]", "1A", "2=⊖.+?3⊗3", 81},
	}
	var want [2]int32
	for i, turn := range turns {
		g := gs.reload(t)
		p := g.PlayerOnTurn()
		is.Equal(p, i%2)
		racks := make([]string, 2)
		racks[p] = turn.rack
		if i+1 < len(turns) {
			racks[1-p] = turns[i+1].rack
		} else {
			racks[1-p] = turns[i-1].rack
		}
		setRacks(t, g, racks...)
		is.NoErr(gs.stores.GameStore.Set(ctx, g))

		evt := &pb.ClientGameplayEvent{Type: pb.ClientGameplayEvent_TILE_PLACEMENT,
			GameId: g.GameID(), PositionCoords: turn.coords, Tiles: turn.tiles}
		if turn.coords == "" {
			evt.Type = pb.ClientGameplayEvent_EXCHANGE
		}
		_, err := gameplay.HandleEvent(ctx, gs.stores, g.PlayerIDOnTurn(), evt)
		if err != nil {
			t.Fatalf("turn %d: %v", i+1, err)
		}
		want[p] += turn.score
		after := gs.reload(t)
		is.Equal(after.Referee.State.Scores, want)
		is.Equal(after.RackSizes(), [2]int32{8, 8})
	}

	g := gs.reload(t)
	is.True(g.IsCorrespondence())
	// It is its replay from the history, too.
	res, err := xwordbridge.ReplayHistory(g.History(), g.Referee.Rules, nil)
	is.NoErr(err)
	is.Equal(res.State.Scores, want)

	live, err := gs.stores.GameStore.ListActiveCorrespondenceForUser(ctx, g.PlayerIDOnTurn())
	is.NoErr(err)
	is.Equal(len(live.GameInfo), 1)

	_, err = gameplay.HandleEvent(ctx, gs.stores, g.PlayerIDOnTurn(),
		&pb.ClientGameplayEvent{Type: pb.ClientGameplayEvent_RESIGN, GameId: g.GameID()})
	is.NoErr(err)
	is.Equal(gs.reload(t).GameEndReason, pb.GameEndReason_RESIGNED)
}
