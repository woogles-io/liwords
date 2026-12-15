package xwordbridge

import (
	"slices"
	"strings"
	"testing"

	"github.com/domino14/word-golib/tilemapping"

	"github.com/woogles-io/liwords/pkg/xwordgame"
	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// Every form a client can send a play in -- played-through squares as dots
// or spelled out, as letters or machine letters, coordinates in either case --
// parses to the same move.
func TestMoveFromClientForms(t *testing.T) {
	r := testRules(t, classicEnglish)
	alph := r.LetterDistribution.TileMapping()
	s := dealtState(t, r, 1)
	if err := s.AssignRack(0, mustWord(t, alph, "CAT")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyMove(r, nil, xwordgame.NewPlacementMove(7, 7, false, mustWord(t, alph, "CAT"))); err != nil {
		t.Fatal(err)
	}
	ml := func(word string) []byte {
		w := mustWord(t, alph, word)
		b := make([]byte, len(w))
		for i, l := range w {
			b[i] = byte(l)
		}
		return b
	}
	for _, c := range []struct {
		name     string
		coords   string
		dotted   string
		spelled  string
		row, col int
		vertical bool
		tiles    tilemapping.MachineWord
	}{
		{"across, through the whole word", "8H", "...S", "CATS", 7, 7, false,
			append(tilemapping.MachineWord{0, 0, 0}, mustWord(t, alph, "S")...)},
		{"down, through one letter", "I7", "B.D", "BAD", 6, 8, true,
			tilemapping.MachineWord{mustWord(t, alph, "B")[0], 0, mustWord(t, alph, "D")[0]}},
	} {
		for _, cge := range []*ipc.ClientGameplayEvent{
			{PositionCoords: c.coords, Tiles: c.dotted},
			{PositionCoords: c.coords, Tiles: c.spelled},
			{PositionCoords: c.coords, MachineLetters: bytesWithThroughs(c.tiles)},
			{PositionCoords: strings.ToLower(c.coords), MachineLetters: ml(c.spelled)},
		} {
			m, err := MoveFromClient(s, cge, alph)
			if err != nil {
				t.Fatalf("%s: %+v: %v", c.name, cge, err)
			}
			if m.Row != c.row || m.Col != c.col || m.Vertical != c.vertical || !slices.Equal(m.Tiles, c.tiles) {
				t.Errorf("%s: %+v: got %d,%d,%v %v; want %d,%d,%v %v", c.name, cge,
					m.Row, m.Col, m.Vertical, m.Tiles, c.row, c.col, c.vertical, c.tiles)
			}
		}
	}
}

func bytesWithThroughs(mw tilemapping.MachineWord) []byte {
	b := make([]byte, len(mw))
	for i, l := range mw {
		b[i] = byte(l)
	}
	return b
}

func TestMoveFromClientRefuses(t *testing.T) {
	r := testRules(t, classicEnglish)
	alph := r.LetterDistribution.TileMapping()
	s := dealtState(t, r, 1)
	// Put a word on the board to play through.
	is := func(cond bool, msg string) {
		t.Helper()
		if !cond {
			t.Error(msg)
		}
	}
	if err := s.AssignRack(0, mustWord(t, alph, "CATSXYZ")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ApplyMove(r, nil, xwordgame.NewPlacementMove(7, 7, false, mustWord(t, alph, "CAT"))); err != nil {
		t.Fatal(err)
	}

	parse := func(coords, tiles string) error {
		_, err := MoveFromClient(s, &ipc.ClientGameplayEvent{PositionCoords: coords, Tiles: tiles}, alph)
		return err
	}
	is(parse("8H", "CATS") == nil, "spelling out the board's letters")
	is(parse("8H", "...S") == nil, "played-through markers")
	is(parse("8H", "COTS") != nil, "a spelled-out letter that is not the one on the board")
	is(parse("8O", "SS") != nil, "a play running off the board")
	for _, coords := range []string{"", "8", "H", "88", "HH", "0H", "H0", "8H8", "-1H", "8 H"} {
		is(parse(coords, "AB") != nil, "coordinates "+coords)
	}
	both := &ipc.ClientGameplayEvent{PositionCoords: "8H", Tiles: "...S", MachineLetters: []byte{0, 0, 0, 19}}
	_, err := MoveFromClient(s, both, alph)
	is(err == errBothTileForms, "letters and machine letters together")
	_, err = MoveFromClient(s, &ipc.ClientGameplayEvent{Type: ipc.ClientGameplayEvent_EXCHANGE}, alph)
	is(err == errEmptyExchange, "an exchange of nothing")
	_, err = MoveFromClient(s, &ipc.ClientGameplayEvent{Type: ipc.ClientGameplayEvent_RESIGN}, alph)
	is(err != nil, "a resignation is not a move")
}

func TestParseCoords(t *testing.T) {
	for _, c := range []struct {
		in       string
		row, col int
		vertical bool
	}{
		{"8H", 7, 7, false}, {"H8", 7, 7, true}, {"1A", 0, 0, false}, {"a1", 0, 0, true},
		{"15O", 14, 14, false}, {"U21", 20, 20, true}, {"08h", 7, 7, false},
	} {
		row, col, vertical, err := ParseCoords(c.in)
		if err != nil || row != c.row || col != c.col || vertical != c.vertical {
			t.Errorf("%q: got %d,%d,%v,%v", c.in, row, col, vertical, err)
		}
	}
}
