package xwordbridge

// Comparing around the draw.
//
// xwordgame and macondo draw replacement tiles from different random
// sources, so after any move that draws, their racks differ even when both
// are right. The comparison checks what the draw must get right -- how many
// tiles came out of the bag -- and then has xwordgame adopt the tiles macondo
// drew, so everything after can be compared exactly. Scaffolding: it goes
// when macondo does.

import (
	"fmt"

	"github.com/domino14/word-golib/tilemapping"

	"github.com/woogles-io/liwords/pkg/xwordgame"
)

// AdoptDraw makes s hold racks -- the racks macondo continued with -- in
// place of the tiles xwordgame drew, returning the tiles to and taking them
// from the bag so every tile stays accounted for.
//
// A move that drew can also end the game: an exchange that makes the sixth
// scoreless turn. The rack penalties it applied were worked out from
// xwordgame's racks, so they are worked out again from the adopted ones, in
// both the scores and res, as is the out bonus, which reads the opponent's
// rack.
func AdoptDraw(s *xwordgame.State, racks [xwordgame.MaxPlayers][]tilemapping.MachineLetter,
	res *xwordgame.ApplyResult, ld *tilemapping.LetterDistribution) error {

	for p := range xwordgame.MaxPlayers {
		if len(racks[p]) != s.RackLen(p) {
			return fmt.Errorf("xwordbridge: player %d holds %d tiles, macondo's rack has %d",
				p, s.RackLen(p), len(racks[p]))
		}
		if err := s.AssignRack(p, racks[p]); err != nil {
			return fmt.Errorf("xwordbridge: adopting player %d's rack: %w", p, err)
		}
	}
	if res == nil {
		return nil
	}
	if res.ScorelessPenalties != nil {
		var pens [xwordgame.MaxPlayers]int32
		for p := range pens {
			pens[p] = s.RackScoreFor(ld, p)
			s.Scores[p] += res.ScorelessPenalties[p] - pens[p]
		}
		res.ScorelessPenalties = &pens
	}
	if b := int(res.EndRackBonusPlayer); b >= 0 {
		bonus := 2 * s.RackScoreFor(ld, 1-b)
		s.Scores[b] += bonus - res.EndRackBonus
		res.EndRackBonus = bonus
	}
	return nil
}
