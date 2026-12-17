package gameplay_test

import (
	"testing"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/xwordbridge"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// setRacks gives the players these racks (see xwordbridge.SetRacks).
func setRacks(t testing.TB, g *entity.Game, racks ...string) {
	t.Helper()
	if err := xwordbridge.SetRacks(g, racks...); err != nil {
		t.Fatal(err)
	}
}

// withChallengeRule creates the game under rule. It goes in the request, as a
// real game's does: liwords reads it from there, xwordgame from the history.
func withChallengeRule(rule macondopb.ChallengeRule) TestGameOption {
	return func(gr *pb.GameRequest) { gr.ChallengeRule = rule }
}
