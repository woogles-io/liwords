package utilities

import (
	"fmt"
	"strings"
	"testing"

	"github.com/domino14/macondo/gcgio"
	"github.com/domino14/word-golib/tilemapping"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// The racks entered for the turn being annotated are in the game's GCG, once
// each, where the GCG reader finds them: the live analysis for OBS
// (/analysis-board/obs.html) gets them there. A finished game's has none, and
// only a finished game has final scores.
func TestToGameHistoryUnfinished(t *testing.T) {
	is := is.New(t)
	cfg := config.DefaultConfig()
	dist, err := tilemapping.GetDistribution(cfg.WGLConfig(), "english")
	is.NoErr(err)
	tiles := func(s string) []byte {
		mw, err := tilemapping.ToMachineLetters(s, dist.TileMapping())
		is.NoErr(err)
		return tilemapping.MachineWord(mw).ToByteArr()
	}
	doc := &ipc.GameDocument{
		Players: []*ipc.GameDocument_MinimalPlayerInfo{
			{Nickname: "a", RealName: "a"}, {Nickname: "b", RealName: "b"}},
		Events: []*ipc.GameEvent{{
			Type: ipc.GameEvent_TILE_PLACEMENT_MOVE, Rack: tiles("DOGAEIU"), PlayedTiles: tiles("DOG"),
			WordsFormed: [][]byte{tiles("DOG")}, Position: "8G", Row: 7, Column: 6, Score: 10, Cumulative: 10,
		}},
		Lexicon:            "NWL23",
		LetterDistribution: "english",
		BoardLayout:        "CrosswordGame",
		Variant:            "classic",
		PlayState:          ipc.PlayState_PLAYING,
	}
	for _, racks := range [][]string{{"", "?AEINRT"}, {"AEIU", ""}, {"AEIU", "?AEINRT"}} {
		doc.Racks = [][]byte{tiles(racks[0]), tiles(racks[1])}
		hist, err := ToGameHistory(doc, cfg)
		is.NoErr(err)
		is.Equal(len(hist.FinalScores), 0)
		gcg, err := gcgio.GameHistoryToGCG(hist, true)
		is.NoErr(err)
		for i, rack := range racks {
			want := 1
			if rack == "" {
				want = 0
			}
			is.Equal(strings.Count(gcg, fmt.Sprintf("#rack%d", i+1)), want)
		}
		read, err := gcgio.ParseGCGFromReader(cfg.MacondoConfig(), strings.NewReader(gcg))
		is.NoErr(err)
		is.Equal(read.LastKnownRacks, racks)
	}

	doc.PlayState = ipc.PlayState_GAME_OVER
	hist, err := ToGameHistory(doc, cfg)
	is.NoErr(err)
	is.Equal(hist.FinalScores, []int32{10, 0})
	gcg, err := gcgio.GameHistoryToGCG(hist, true)
	is.NoErr(err)
	is.True(!strings.Contains(gcg, "#rack"))
}
