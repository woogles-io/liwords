package cwgame

import (
	"bytes"
	"fmt"

	wglconfig "github.com/domino14/word-golib/config"
	"github.com/domino14/word-golib/tilemapping"

	"github.com/woogles-io/liwords/pkg/cwgame/tiles"
	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// In an annotated game a rack holds only the tiles known to be on it; the
// unknown ones stay in the bag, which is therefore the unseen pool. A move is
// played on racks topped up from the unseen pool, and the top-up goes back
// after.
func withFilledRacks(cfg *wglconfig.Config, gdoc *ipc.GameDocument, fn func() error) error {
	if gdoc.Type != ipc.GameType_ANNOTATED {
		return fn()
	}
	known := make([]tilemapping.MachineWord, len(gdoc.Racks))
	for i, r := range gdoc.Racks {
		known[i] = tilemapping.FromByteArr(r)
	}
	firstEvt := len(gdoc.Events)
	inv := NewTileInventory(gdoc, cfg)
	for i, size := range rackSizes(gdoc) {
		if _, err := inv.drawTilesFromBagToRack(i, size-len(gdoc.Racks[i])); err != nil {
			return err
		}
	}
	if err := fn(); err != nil {
		// A caller may keep the document after a failed move (an amendment
		// truncates there), so the top-up must still go back.
		if perr := returnFill(gdoc, known); perr != nil {
			return perr
		}
		return err
	}

	var err error
	for _, evt := range gdoc.Events[firstEvt:] {
		p := evt.PlayerIndex
		switch evt.Type {
		case ipc.GameEvent_PASS, ipc.GameEvent_UNSUCCESSFUL_CHALLENGE_TURN_LOSS, ipc.GameEvent_CHALLENGE_BONUS:
			evt.Rack = known[p].ToByteArr() // playMove recorded the filled rack
		case ipc.GameEvent_TILE_PLACEMENT_MOVE:
			known[p], err = tilemapping.Leave(known[p], tilemapping.FromByteArr(evt.PlayedTiles), true)
		case ipc.GameEvent_EXCHANGE:
			known[p], err = tilemapping.Leave(known[p], tilemapping.FromByteArr(evt.Exchanged), false)
		case ipc.GameEvent_PHONY_TILES_RETURNED:
			known[p] = tilemapping.FromByteArr(evt.Rack)
		}
		if err != nil {
			return err
		}
	}
	if err := returnFill(gdoc, known); err != nil {
		return err
	}
	return resolveKnownRacks(cfg, gdoc)
}

// returnFill puts every tile of each rack that isn't known back in the unseen
// pool.
func returnFill(gdoc *ipc.GameDocument, known []tilemapping.MachineWord) error {
	for i, rack := range gdoc.Racks {
		unknown, err := tilemapping.Leave(tilemapping.FromByteArr(rack), known[i], false)
		if err != nil {
			return err
		}
		tiles.PutBack(gdoc.Bag, unknown)
		gdoc.Racks[i] = known[i].ToByteArr()
	}
	return nil
}

// resolveKnownRacks completes the only rack with unknown tiles once the bag is
// empty, since those tiles must be all that is left.
func resolveKnownRacks(cfg *wglconfig.Config, gdoc *ipc.GameDocument) error {
	sizes := rackSizes(gdoc)
	unknown := []int{}
	for i, size := range sizes {
		if size > len(gdoc.Racks[i]) {
			unknown = append(unknown, i)
		}
	}
	if len(unknown) != 1 || len(gdoc.Bag.Tiles) > sizes[unknown[0]]-len(gdoc.Racks[unknown[0]]) {
		return nil
	}
	_, err := NewTileInventory(gdoc, cfg).drawTilesFromBagToRack(unknown[0], len(gdoc.Bag.Tiles))
	return err
}

// CheckTypedRacks refuses, in an annotated game, a rack that holds more
// tiles than its player has at this point. The moves settle that count: each
// player holds 7 while the bag has tiles, and once it is empty, what is left
// of 7 after their plays. A shorter rack is fine (the rest are unknown); a
// longer one could only be filled with the other player's tiles.
func CheckTypedRacks(gdoc *ipc.GameDocument, racks [][]byte) error {
	if gdoc.Type != ipc.GameType_ANNOTATED {
		return nil
	}
	sizes := rackSizes(gdoc)
	for i, r := range racks {
		if i >= len(sizes) || len(r) <= sizes[i] {
			continue
		}
		name := fmt.Sprintf("player %d", i+1)
		if i < len(gdoc.Players) && gdoc.Players[i].Nickname != "" {
			name = gdoc.Players[i].Nickname
		}
		return fmt.Errorf("%s holds %s at this point in the game, so the rack can't have %d",
			name, tileCount(sizes[i]), len(r))
	}
	return nil
}

func tileCount(n int) string {
	if n == 1 {
		return "1 tile"
	}
	return fmt.Sprintf("%d tiles", n)
}

// rackSizes returns how many tiles each player really holds.
func rackSizes(gdoc *ipc.GameDocument) []int {
	offBoard := len(gdoc.Bag.Tiles) + len(gdoc.Racks[0]) + len(gdoc.Racks[1])
	sizes := []int{RackTileLimit, RackTileLimit}
	if offBoard >= 2*RackTileLimit {
		return sizes
	}
	// The bag is empty. Walk back to the play that emptied it; the other
	// player held a full rack then.
	placed := []int{0, 0}
	for i := len(gdoc.Events) - 1; i >= 0; i-- {
		evt := gdoc.Events[i]
		if evt.Type != ipc.GameEvent_TILE_PLACEMENT_MOVE ||
			(i+1 < len(gdoc.Events) && gdoc.Events[i+1].Type == ipc.GameEvent_PHONY_TILES_RETURNED) {
			continue
		}
		n := len(evt.PlayedTiles) - bytes.Count(evt.PlayedTiles, []byte{0})
		if offBoard+placed[0]+placed[1]+n > 2*RackTileLimit {
			sizes[evt.PlayerIndex] = offBoard + placed[0] + placed[1] - RackTileLimit
			break
		}
		placed[evt.PlayerIndex] += n
	}
	return []int{max(sizes[0]-placed[0], 0), max(sizes[1]-placed[1], 0)}
}

// revealTiles adds the tiles a move uses to player p's known rack, or makes
// them the whole known rack if that would hold more tiles than p really has.
func revealTiles(cfg *wglconfig.Config, gdoc *ipc.GameDocument, p int, used []tilemapping.MachineLetter) ([]byte, error) {
	counts := map[tilemapping.MachineLetter]int{}
	for _, t := range gdoc.Racks[p] {
		counts[tilemapping.MachineLetter(t)]++
	}
	rack := tilemapping.FromByteArr(gdoc.Racks[p])
	for _, t := range used {
		if counts[t] > 0 {
			counts[t]--
		} else {
			rack = append(rack, t)
		}
	}
	if len(rack) == len(gdoc.Racks[p]) {
		return gdoc.Racks[p], nil
	}
	if len(rack) > rackSizes(gdoc)[p] {
		rack = used
	}
	err := NewTileInventory(gdoc, cfg).SetRack(p, rack.ToByteArr())
	return gdoc.Racks[p], err
}

// RestoreRackForAmendment sets up the rack for re-playing an amended event:
// the rack known before the old move showed its tiles. That keeps the tiles
// the annotator typed and forgets the ones only the old move showed. If the
// amended move then would not fit, the known rack was wrong, and the tiles
// it shares with the old move go: they were typed with that move in mind.
func RestoreRackForAmendment(cfg *wglconfig.Config, gdoc *ipc.GameDocument, old *ipc.GameEvent,
	amended *ipc.ClientGameplayEvent) error {

	p := int(old.PlayerIndex)
	size := rackSizes(gdoc)[p]
	before := tilemapping.FromByteArr(gdoc.Racks[p]) // known from earlier turns
	oldMove := oldMoveRackTiles(old)
	used, err := clientEventRackTiles(cfg, gdoc, amended)
	if err != nil {
		return err
	}

	var rack tilemapping.MachineWord
	if len(old.RackKnownBeforeMove) > 0 {
		// A typed rack replaced the leave, so the leave has no say here.
		rack = tilemapping.FromByteArr(old.RackKnownBeforeMove)
		if len(union(rack, used)) > size {
			rack = subtract(rack, oldMove)
		}
	} else {
		// Recorded before rack_known_before_move existed. The best guess is
		// the old rack less the old move's tiles earlier turns don't explain.
		rack = union(before, subtract(tilemapping.FromByteArr(old.Rack), subtract(oldMove, before)))
		if len(rack) > size {
			return nil // keep the known rack from before the event
		}
		if len(union(rack, used)) > size {
			rack = before
		}
	}
	if err := NewTileInventory(gdoc, cfg).SetRack(p, rack.ToByteArr()); err != nil {
		return err
	}
	return resolveKnownRacks(cfg, gdoc)
}

// NoteWrittenRack records the rack a file such as a GCG gives for a move as
// known before it, as if typed, unless it holds only the move's own tiles:
// then the move may be all that showed them, as for an opponent's rack.
func NoteWrittenRack(evt *ipc.GameEvent) {
	switch evt.Type {
	case ipc.GameEvent_TILE_PLACEMENT_MOVE, ipc.GameEvent_EXCHANGE, ipc.GameEvent_PASS:
	default:
		return
	}
	if len(subtract(tilemapping.FromByteArr(evt.Rack), oldMoveRackTiles(evt))) > 0 {
		evt.RackKnownBeforeMove = bytes.Clone(evt.Rack)
	}
}

// oldMoveRackTiles returns the rack tiles a recorded move used.
func oldMoveRackTiles(evt *ipc.GameEvent) tilemapping.MachineWord {
	switch evt.Type {
	case ipc.GameEvent_TILE_PLACEMENT_MOVE:
		return placedRackTiles(tilemapping.FromByteArr(evt.PlayedTiles))
	case ipc.GameEvent_EXCHANGE:
		return tilemapping.FromByteArr(evt.Exchanged)
	}
	return nil
}

// placedRackTiles turns a placement's tiles into the rack tiles it used:
// play-through markers drop out and designated blanks become blanks.
func placedRackTiles(played tilemapping.MachineWord) tilemapping.MachineWord {
	var out tilemapping.MachineWord
	for _, t := range played {
		switch {
		case t == 0:
		case t.IsBlanked():
			out = append(out, 0)
		default:
			out = append(out, t)
		}
	}
	return out
}

// subtract removes one copy of each of b's tiles from a, where a has it.
func subtract(a, b tilemapping.MachineWord) tilemapping.MachineWord {
	counts := map[tilemapping.MachineLetter]int{}
	for _, t := range b {
		counts[t]++
	}
	var out tilemapping.MachineWord
	for _, t := range a {
		if counts[t] > 0 {
			counts[t]--
		} else {
			out = append(out, t)
		}
	}
	return out
}

// union returns a plus the tiles of b that a lacks, so each letter appears
// as many times as in whichever holds more of it.
func union(a, b tilemapping.MachineWord) tilemapping.MachineWord {
	return append(append(tilemapping.MachineWord{}, a...), subtract(b, a)...)
}
