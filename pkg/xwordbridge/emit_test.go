package xwordbridge

import (
	"slices"
	"testing"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"google.golang.org/protobuf/proto"

	"github.com/woogles-io/liwords/pkg/xwordgame"
)

// The time penalty event is liwords' own (gameplay's end of game), so this
// pins it to the fields liwords writes there.
func TestTimePenaltyEvent(t *testing.T) {
	r := testRules(t, classicEnglish)
	s := dealtState(t, r, 1)
	alph := r.LetterDistribution.TileMapping()
	s.Scores = [xwordgame.MaxPlayers]int32{300, 250}
	if _, err := s.ApplyTimePenalty(r, 1, 30); err != nil {
		t.Fatal(err)
	}
	got := TimePenaltyEvent(s, 1, 30, -150000, alph)
	want := &macondopb.GameEvent{
		Type: macondopb.GameEvent_TIME_PENALTY, PlayerIndex: 1, Rack: rackString(s, 1, alph),
		LostScore: 30, Cumulative: 220, MillisRemaining: -150000,
	}
	if !proto.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestFinalResult(t *testing.T) {
	s := dealtState(t, testRules(t, classicEnglish), 1)
	for _, c := range []struct {
		scores  [xwordgame.MaxPlayers]int32
		decided int8
		winner  int32
	}{
		{[xwordgame.MaxPlayers]int32{400, 300}, -1, 0},
		{[xwordgame.MaxPlayers]int32{300, 400}, -1, 1},
		{[xwordgame.MaxPlayers]int32{350, 350}, -1, -1},
		// A timeout decides it whatever the score.
		{[xwordgame.MaxPlayers]int32{400, 300}, 1, 1},
	} {
		s.Scores = c.scores
		scores, winner := FinalResult(s, c.decided)
		if !slices.Equal(scores, c.scores[:]) || winner != c.winner {
			t.Errorf("%v decided %d: got %v winner %d, want winner %d", c.scores, c.decided, scores, winner, c.winner)
		}
	}
}
