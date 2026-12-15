package puzzles

import (
	"sync"

	"github.com/domino14/macondo/game"
	"github.com/domino14/macondo/move"
	macondopuzzles "github.com/domino14/macondo/puzzles"
	"github.com/domino14/macondo/siuengine"
)

// fixtureLister lists moves for the fixture games RecreateDB grades. Every test
// rebuilds the same fixture, so each position is asked of the engine once and
// its answer replayed after. Turning the engine's answer back into macondo
// moves is most of the cost of making a puzzle, and the tests would otherwise
// pay it once per test for the same positions.
var fixtureLister = sync.OnceValue(func() macondopuzzles.MoveLister {
	return memoLister(testEngine().ListMoves)
})

type listing struct {
	moves      []*move.Move
	madeEquity float64
}

// memoLister remembers list's answer for each position and move made there.
// It hands out copies: the puzzle code keeps the moves it is given. Like
// ListMoves, it sets the made move's equity.
func memoLister(list macondopuzzles.MoveLister) macondopuzzles.MoveLister {
	var mu sync.Mutex
	seen := map[string]listing{}
	return func(g *game.Game, made *move.Move) ([]*move.Move, error) {
		// The position as the engine is asked it: ListMoves blanks the
		// opponent's rack, which a replay draws at random each time.
		cgp, err := siuengine.SetRackField(g.ToCGP(false), "")
		if err != nil {
			return nil, err
		}
		key := cgp + "|" + made.ShortDescription()
		mu.Lock()
		l, ok := seen[key]
		mu.Unlock()
		if !ok {
			moves, err := list(g, made)
			if err != nil {
				return nil, err
			}
			l = listing{moves: copyMoves(moves), madeEquity: made.Equity()}
			mu.Lock()
			seen[key] = l
			mu.Unlock()
		}
		made.SetEquity(l.madeEquity)
		return copyMoves(l.moves), nil
	}
}

func copyMoves(moves []*move.Move) []*move.Move {
	out := make([]*move.Move, len(moves))
	for i, m := range moves {
		out[i] = &move.Move{}
		out[i].CopyFrom(m)
	}
	return out
}
