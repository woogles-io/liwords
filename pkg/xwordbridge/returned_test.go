package xwordbridge

import (
	"testing"

	"github.com/domino14/word-golib/tilemapping"

	"github.com/woogles-io/liwords/pkg/xwordgame"
)

// The tiles a phony's player drew after it are their rack now less what the
// play left them, in machine letter order. These are the cases the old
// calculateReturnedTiles was tested with.
func TestReturnedTiles(t *testing.T) {
	cfg := testConfig(t)
	testcases := []struct {
		dist       string
		rackNow    string // the challengee's rack after drawing
		rackBefore string // their rack before the phony
		played     string // the phony's tiles: '.' played through, lowercase a blank
		want       string
	}{
		{"english", "ABCCDEF", "CCDJMUY", "JUM.Y", "ABEF"},
		{"english", "ZY??YVA", "VYAYNKE", "KA.VYEN", "??AVYZ"},
		{"english", "BEFITAR", "DANGLES", "GEN..DL.A....S", "ABEFIRT"},
		// a blank played as a letter (the lowercase u) left the rack as a blank
		{"english", "UVABCDE", "?QRSTUV", "QuRST", "ABCDE"},
		// machine letter order puts the cedilla C right after the C, where
		// the order of the labels' bytes would put it after the Z
		{"catalan", "ÇAZ?C", "", "", "?ACÇZ"},
	}
	for _, tc := range testcases {
		ld, err := tilemapping.GetDistribution(cfg.WGLConfig(), tc.dist)
		if err != nil {
			t.Fatal(err)
		}
		tm := ld.TileMapping()
		mls := func(s string) []tilemapping.MachineLetter {
			t.Helper()
			ml, err := tilemapping.ToMachineLetters(s, tm)
			if err != nil {
				t.Fatalf("%q: %v", s, err)
			}
			return ml
		}
		prev, err := xwordgame.NewState(15)
		if err != nil {
			t.Fatal(err)
		}
		current := prev.Clone()
		if err := prev.SetRack(1, mls(tc.rackBefore)); err != nil {
			t.Fatal(err)
		}
		if err := current.SetRack(1, mls(tc.rackNow)); err != nil {
			t.Fatal(err)
		}
		m := &xwordgame.Move{Tiles: mls(tc.played)}
		if got := ReturnedTiles(prev, current, 1, m, tm); got != tc.want {
			t.Errorf("%s %s/%s/%s: got %q, want %q", tc.dist, tc.rackNow, tc.rackBefore, tc.played, got, tc.want)
		}
	}
}
