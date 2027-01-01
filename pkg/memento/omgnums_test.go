package memento

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/gif"
	"os"
	"testing"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/domino14/word-golib/tilemapping"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/xwordgame"
)

// The board drawn is the one played on, but for the star on its center.
func TestOMGNumsBoard(t *testing.T) {
	is := is.New(t)
	layout, err := xwordgame.NamedLayout(xwordgame.OMGNumsLayout)
	is.NoErr(err)
	bd := BoardDrawers["omgnums"]
	is.Equal(len(bd.BoardConfig), layout.Dim())
	for r, row := range bd.BoardConfig {
		is.Equal(len(row), layout.Dim())
		for c, square := range row {
			if r == 7 && c == 7 {
				is.Equal(square, '*')
				square = '"' // the star is on a triple-letter
			}
			is.Equal(square, rune(layout.Bonus(r, c)))
		}
	}
}

// Every tile of a rack and of the board has its own sprite.
func TestOMGNumsSprites(t *testing.T) {
	is := is.New(t)
	bd := BoardDrawers["omgnums"]
	tm := bd.LetterDistribution.TileMapping()
	tiles := []tilemapping.MachineLetter{0}
	for ml := tilemapping.MachineLetter(1); ml < tilemapping.MachineLetter(tm.NumLetters()); ml++ {
		tiles = append(tiles, ml)
	}
	// a blank is any number, operator or =
	for ml := tilemapping.MachineLetter(1); ml <= 26; ml++ {
		tiles = append(tiles, ml|0x80)
	}
	is.Equal(len(tiles), 33+26)
	for _, sprites := range []map[byte]*image.Paletted{bd.Tile0Sprite, bd.Tile1Sprite} {
		is.Equal(len(sprites), len(tiles))
		seen := map[image.Rectangle]bool{}
		for _, ml := range tiles {
			sprite, ok := sprites[byte(ml)]
			is.True(ok)
			seen[sprite.Bounds()] = true
		}
		is.Equal(len(seen), len(tiles))
	}
}

// A whole game, with choice tiles, blanks and exchanges, in every kind of
// image.
func TestOMGNumsRender(t *testing.T) {
	is := is.New(t)
	bts, err := os.ReadFile("testdata/omgnums.json")
	is.NoErr(err)
	hist := &macondopb.GameHistory{}
	is.NoErr(json.Unmarshal(bts, hist))
	for _, wf := range []WhichFile{
		{FileType: "png"}, {FileType: "png", Version: 2}, {FileType: "gif"},
		{FileType: "animated-gif"}, {FileType: "animated-gif-b", Version: 2},
	} {
		wf.WhichColor = -1
		img, err := RenderImage(context.Background(), hist, wf)
		is.NoErr(err)
		is.True(len(img) > 0)
	}
}

// A ± played as + and a blank leave the rack for the board: once all its
// tiles have, the rack is empty.
func TestOMGNumsChoiceTileLeavesRack(t *testing.T) {
	is := is.New(t)
	hist := &macondopb.GameHistory{
		Lexicon: "OMGNums", Variant: "omgnums",
		BoardLayout: "OMGNums", LetterDistribution: "omgnums",
		Players:        []*macondopb.PlayerInfo{{Nickname: "a"}, {Nickname: "b"}},
		LastKnownRacks: []string{"5", "7"},
		PlayState:      macondopb.PlayState_GAME_OVER,
		Events: []*macondopb.GameEvent{{
			Type: macondopb.GameEvent_TILE_PLACEMENT_MOVE, Rack: "?12±=",
			Position: "8F", Row: 7, Column: 5, PlayedTiles: "1⊕2=?3", Score: 10, Cumulative: 10,
		}},
	}
	img, err := RenderImage(context.Background(), hist, WhichFile{FileType: "animated-gif", Version: 2, WhichColor: -1})
	is.NoErr(err)
	anim, err := gif.DecodeAll(bytes.NewReader(img))
	is.NoErr(err)

	// each frame draws over the last
	screen := image.NewPaletted(anim.Image[0].Bounds(), anim.Image[0].Palette)
	bd := BoardDrawers["omgnums"]
	rackMiddle := screen.Bounds().Dy() - (squareDim/2 + bd.PadSpread + bd.SpreadHeight + bd.PadBottom)
	emptied := false
	for _, frame := range anim.Image {
		fastDrawOver(screen, frame.Bounds(), frame, frame.Bounds().Min)
		row := screen.SubImage(image.Rect(0, rackMiddle, screen.Bounds().Dx(), rackMiddle+1)).(*image.Paletted)
		emptied = emptied || isImageOneColor(row)
	}
	is.True(emptied)
}
