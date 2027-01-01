package xwordbridge

import (
	"fmt"
	"slices"

	"github.com/woogles-io/liwords/pkg/xwordgame"
)

// stateDiff is one field on which two positions disagree.
type stateDiff struct {
	Field     string
	Got, Want string
}

func (d stateDiff) String() string {
	return fmt.Sprintf("%s: got %s, want %s", d.Field, d.Got, d.Want)
}

// diffStates lists every field on which got and want disagree, in a fixed
// order, rather than stopping at the first: one cause usually shows in several
// fields, and which ones is the diagnosis.
//
// TurnNum is not compared: a position rebuilt from turn rows and one replayed
// from the whole history count plies the same way, but the field is
// bookkeeping, and PlayerTurns already catches a drift in move counting.
func diffStates(got, want *xwordgame.State) []stateDiff {
	var out []stateDiff
	add := func(field string, a, b any) {
		out = append(out, stateDiff{Field: field, Got: fmt.Sprint(a), Want: fmt.Sprint(b)})
	}
	if got.Dim() != want.Dim() {
		add("dim", got.Dim(), want.Dim())
		return out
	}
	for row := range got.Dim() {
		for col := range got.Dim() {
			if a, b := got.TileAt(row, col), want.TileAt(row, col); a != b {
				add(fmt.Sprintf("board[%d,%d]", row, col), a, b)
			}
		}
	}
	for p := range xwordgame.MaxPlayers {
		if a, b := got.Rack(p), want.Rack(p); !slices.Equal(a, b) {
			add(fmt.Sprintf("rack[%d]", p), a, b)
		}
		if a, b := got.Scores[p], want.Scores[p]; a != b {
			add(fmt.Sprintf("score[%d]", p), a, b)
		}
		if a, b := got.Bingos[p], want.Bingos[p]; a != b {
			add(fmt.Sprintf("bingos[%d]", p), a, b)
		}
		if a, b := got.PlayerTurns[p], want.PlayerTurns[p]; a != b {
			add(fmt.Sprintf("turns[%d]", p), a, b)
		}
	}
	if a, b := got.BagCounts(), want.BagCounts(); !slices.Equal(a, b) {
		add("bag", a, b)
	}
	if a, b := got.ScorelessTurns, want.ScorelessTurns; a != b {
		add("scorelessTurns", a, b)
	}
	if a, b := got.OnTurn, want.OnTurn; a != b {
		add("onTurn", a, b)
	}
	if a, b := got.PlayState, want.PlayState; a != b {
		add("playState", a, b)
	}
	if a, b := got.LastWordsFormed, want.LastWordsFormed; !slices.EqualFunc(a, b, slices.Equal) {
		add("lastWordsFormed", a, b)
	}
	return out
}
