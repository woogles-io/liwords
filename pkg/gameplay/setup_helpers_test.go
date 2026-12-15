package gameplay_test

import (
	"testing"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/xwordbridge"
)

// setRacks gives the players these racks (see xwordbridge.SetRacks).
func setRacks(t testing.TB, g *entity.Game, racks ...string) {
	t.Helper()
	if err := xwordbridge.SetRacks(g, racks...); err != nil {
		t.Fatal(err)
	}
}

// setChallengeRule changes the game's challenge rule (see
// xwordbridge.SetChallengeRule).
func setChallengeRule(t testing.TB, g *entity.Game, rule macondopb.ChallengeRule) {
	t.Helper()
	if err := xwordbridge.SetChallengeRule(g, rule); err != nil {
		t.Fatal(err)
	}
}
