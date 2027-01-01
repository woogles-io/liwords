package xwordbridge

// Turning a player's move, as the client sends it, into an xwordgame.Move.
//
// It replaced macondo's CreateAndScorePlacementMove (by way of
// gameplay.clientEventToMove) when xwordgame took over live moves. It parses
// only. Whether the move is legal, and what it scores, is xwordgame's
// ValidateMove and ApplyMove.

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/domino14/word-golib/tilemapping"

	"github.com/woogles-io/liwords/pkg/xwordgame"
	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

var (
	errBothTileForms = errors.New("xwordbridge: a move names its tiles as letters or as machine letters, not both")
	errEmptyExchange = errors.New("xwordbridge: an exchange must name at least one tile")
)

// MoveFromClient parses a client's move against the position it is made in.
// The position decides one thing: letters the client spelled out on squares
// that are already occupied become played-through markers, and must match
// the letter there (a blank matches its letter either way).
//
// A challenge's word indices (per-word five-point scoring) are not part of a
// Move; the caller reads them off the event.
//
// Two differences from macondo's parsing, both for input no real client
// sends: coordinates that do not parse are an error, where macondo reads them
// as 1A across; and a play running off the board is an error here, before
// anything indexes the board.
func MoveFromClient(s *xwordgame.State, cge *ipc.ClientGameplayEvent,
	alph *tilemapping.TileMapping) (*xwordgame.Move, error) {

	if len(cge.Tiles) > 0 && len(cge.MachineLetters) > 0 {
		return nil, errBothTileForms
	}
	switch cge.Type {
	case ipc.ClientGameplayEvent_PASS:
		return xwordgame.NewPassMove(), nil

	case ipc.ClientGameplayEvent_CHALLENGE_PLAY:
		return xwordgame.NewChallengeMove(), nil

	case ipc.ClientGameplayEvent_EXCHANGE:
		tiles, err := clientTiles(cge, alph)
		if err != nil {
			return nil, err
		}
		if len(tiles) == 0 {
			return nil, errEmptyExchange
		}
		return xwordgame.NewExchangeMove(tiles), nil

	case ipc.ClientGameplayEvent_TILE_PLACEMENT:
		row, col, vertical, err := ParseCoords(cge.PositionCoords)
		if err != nil {
			return nil, err
		}
		tiles, err := clientTiles(cge, alph)
		if err != nil {
			return nil, err
		}
		if err := resolvePlaythrough(s, tiles, vertical, row, col); err != nil {
			return nil, err
		}
		return xwordgame.NewPlacementMove(row, col, vertical, tiles), nil
	}
	return nil, fmt.Errorf("xwordbridge: %s is not a move", cge.Type)
}

// clientTiles reads a move's tiles from whichever form the client used:
// machine letters, or letters with '.' for a played-through square and
// lowercase for a blank. It returns a fresh slice the caller may rewrite.
func clientTiles(cge *ipc.ClientGameplayEvent, alph *tilemapping.TileMapping) (tilemapping.MachineWord, error) {
	if len(cge.MachineLetters) > 0 {
		return append(tilemapping.MachineWord(nil), tilemapping.FromByteArr(cge.MachineLetters)...), nil
	}
	parse := tilemapping.ToMachineLetters
	if cge.Type == ipc.ClientGameplayEvent_EXCHANGE {
		parse = tilemapping.ToRackLetters
	}
	tiles, err := parse(cge.Tiles, alph)
	if err != nil {
		return nil, fmt.Errorf("xwordbridge: parsing tiles %q: %w", cge.Tiles, err)
	}
	return tiles, nil
}

// ParseCoords reads board coordinates as the client writes them: the row
// number before the column letter for a play across ("8H"), the column letter
// first for a play down ("H8"). Rows count from 1 and columns from A, either
// case; the returned row and column count from 0.
func ParseCoords(coords string) (row, col int, vertical bool, err error) {
	bad := fmt.Errorf("xwordbridge: unrecognized coordinates %q", coords)
	if len(coords) < 2 {
		return 0, 0, false, bad
	}
	letter, digits := coords[0], coords[1:]
	if isDigit(coords[0]) {
		letter, digits = coords[len(coords)-1], coords[:len(coords)-1]
	} else {
		vertical = true
	}
	switch {
	case 'A' <= letter && letter <= 'Z':
		col = int(letter - 'A')
	case 'a' <= letter && letter <= 'z':
		col = int(letter - 'a')
	default:
		return 0, 0, false, bad
	}
	for i := range len(digits) {
		if !isDigit(digits[i]) {
			return 0, 0, false, bad
		}
	}
	n, err := strconv.Atoi(digits)
	if err != nil || n < 1 {
		return 0, 0, false, bad
	}
	return n - 1, col, vertical, nil
}

func isDigit(b byte) bool { return '0' <= b && b <= '9' }
