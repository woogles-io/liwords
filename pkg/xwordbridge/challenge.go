package xwordbridge

// What a live challenge needs that the game in memory doesn't hold.
//
// Permanent: phase 2 feeds the same function from StateFromTurns.

import (
	"errors"
	"fmt"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/domino14/word-golib/tilemapping"

	"github.com/woogles-io/liwords/pkg/xwordgame"
)

var errLastMoveNotAPlay = errors.New("xwordbridge: the last move is not a tile play, so there is nothing to challenge")

// PositionBeforeLastPlay is the position immediately before the game's last
// move, which must be a tile play: what xwordgame restores if a challenge
// takes that play off the board. current is the game as it stands now.
//
// The replay knows the board, scores and counters before the play exactly,
// but only the racks the log recorded, and the log names only the mover's
// rack before each move. So the racks are set from what is known:
//   - the challenger keeps the rack they hold now -- the play didn't touch it;
//   - the challengee gets back the rack recorded in the play's event;
//   - and the bag is what is left.
//
// The turn number is current's less one, whatever the replay counted. The two
// count differently -- macondo's live game counts every event in the
// history, challenge bonuses and returned phonies included, the replay only
// moves -- and AdjudicateChallenge checks that exactly one turn separates the
// positions it is given, so the one before must count the way current does.
func PositionBeforeLastPlay(hist *macondopb.GameHistory, r *xwordgame.Rules,
	current *xwordgame.State) (*xwordgame.State, error) {

	if n := len(hist.Events); n == 0 || hist.Events[n-1].Type != macondopb.GameEvent_TILE_PLACEMENT_MOVE {
		return nil, errLastMoveNotAPlay
	}
	play := hist.Events[len(hist.Events)-1]
	res, err := ReplayHistory(hist, r, nil)
	if err != nil {
		return nil, err
	}
	if res.Prev == nil {
		return nil, errLastMoveNotAPlay
	}
	prev := res.Prev.Clone()
	challengee := int(play.PlayerIndex)
	if challengee >= xwordgame.MaxPlayers {
		return nil, fmt.Errorf("xwordbridge: play by player %d", challengee)
	}
	rack, err := tilemapping.ToMachineWord(play.Rack, r.LetterDistribution.TileMapping())
	if err != nil {
		return nil, fmt.Errorf("xwordbridge: the play's rack %q: %w", play.Rack, err)
	}
	// Empty the guessed rack first, so the challengee's real tiles are free
	// in the bag whichever rack the guess put them on.
	challenger := 1 - challengee
	if err := prev.AssignRack(challenger, nil); err != nil {
		return nil, err
	}
	if err := prev.AssignRack(challengee, rack); err != nil {
		return nil, fmt.Errorf("xwordbridge: restoring the challengee's rack: %w", err)
	}
	if err := prev.AssignRack(challenger, current.Rack(challenger)); err != nil {
		return nil, fmt.Errorf("xwordbridge: restoring the challenger's rack: %w", err)
	}
	if current.TurnNum == 0 {
		return nil, errLastMoveNotAPlay
	}
	prev.TurnNum = current.TurnNum - 1
	return prev, nil
}

// ReturnedTiles is what ServerChallengeResultEvent.ReturnedTiles shows when a
// play is challenged off the board: the tiles the challengee drew after the
// phony, which go back to the bag. That is their rack now less what the play
// left them -- their rack before it (in prev) without the tiles it placed. In
// machine letter order, so a blank comes first.
func ReturnedTiles(prev, current *xwordgame.State, challengee int, m *xwordgame.Move,
	alph *tilemapping.TileMapping) string {
	var counts [xwordgame.AlphabetSize]int
	for _, ml := range current.Rack(challengee) {
		counts[ml]++
	}
	for _, ml := range prev.Rack(challengee) {
		counts[ml]--
	}
	for _, ml := range m.Tiles {
		switch {
		case ml == 0:
		case ml.IsBlanked():
			counts[0]++
		default:
			counts[ml]++
		}
	}
	var mw tilemapping.MachineWord
	for ml, n := range counts {
		for range max(n, 0) {
			mw = append(mw, tilemapping.MachineLetter(ml))
		}
	}
	return mw.UserVisible(alph)
}
