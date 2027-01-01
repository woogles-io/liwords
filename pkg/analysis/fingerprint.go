package analysis

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"strings"

	macondo "github.com/domino14/macondo/gen/api/proto/macondo"

	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// fingerprintScheme prefixes every fingerprint. Change it whenever the fields
// hashed below change: a stored fingerprint from another scheme says nothing
// about whether the game changed, so it is treated like a missing one rather
// than flagging every annotated analysis at once.
const fingerprintScheme = "v1:"

// GameFingerprint hashes everything in an annotated game that its analysis
// depends on: what the worker reads from the game's GCG. That is the rules
// (lexicon, variant, board, tile distribution) and, for every event, who made
// it, the rack, the play or exchange, and the points. Edits to any of these
// change the fingerprint; notes, player names, timers and descriptions don't,
// as they don't change the analysis. Swapping which player made each move does
// change it, as the per-player summaries would then belong to the wrong player.
//
// Values derived from the hashed ones (cumulative scores, words formed, bingo
// flags) are left out.
func GameFingerprint(doc *ipc.GameDocument) string {
	h := sha256.New()
	writeField(h, "lexicon", doc.Lexicon)
	writeField(h, "variant", doc.Variant)
	writeField(h, "board", doc.BoardLayout)
	writeField(h, "dist", doc.LetterDistribution)
	writeField(h, "players", fmt.Sprint(len(doc.Players)))
	writeField(h, "events", fmt.Sprint(len(doc.Events)))
	for _, e := range doc.Events {
		writeField(h, "type", fmt.Sprint(int32(e.Type)))
		writeField(h, "player", fmt.Sprint(e.PlayerIndex))
		writeField(h, "rack", hex.EncodeToString(e.Rack))
		writeField(h, "at", fmt.Sprintf("%d,%d,%d", e.Row, e.Column, int32(e.Direction)))
		writeField(h, "tiles", hex.EncodeToString(e.PlayedTiles))
		writeField(h, "exch", hex.EncodeToString(e.Exchanged))
		writeField(h, "pts", fmt.Sprintf("%d,%d,%d,%d", e.Score, e.Bonus, e.EndRackPoints, e.LostScore))
	}
	return fingerprintScheme + hex.EncodeToString(h.Sum(nil))
}

// writeField writes a length-prefixed field, so that no two different games
// can serialize to the same bytes.
func writeField(h hash.Hash, name, value string) {
	fmt.Fprintf(h, "%s:%d:%s;", name, len(value), value)
}

// gameChanged reports whether an annotated game no longer matches the analysis
// of it. A job with a fingerprint from this scheme is compared exactly. A job
// claimed before fingerprints existed is checked by lining its turns up with
// the game's events instead, which catches inserted or removed events (the
// edits that scramble the analysis view) but not changed racks.
func gameChanged(storedFingerprint string, doc *ipc.GameDocument, result *macondo.GameAnalysisResult) bool {
	if strings.HasPrefix(storedFingerprint, fingerprintScheme) {
		return storedFingerprint != GameFingerprint(doc)
	}
	if storedFingerprint != "" {
		// Another scheme's fingerprint: we can't tell.
		return false
	}
	return result != nil && !turnsLineUp(result, doc)
}

// turnsLineUp reports whether each analyzed turn still sits on a move by the
// same player at the event index the analysis view shows it at
// (turn_number - 1), with the same coordinates for a placed play. A play that
// was challenged off is analyzed as a pass, so a pass is accepted on any move.
func turnsLineUp(result *macondo.GameAnalysisResult, doc *ipc.GameDocument) bool {
	for _, t := range result.Turns {
		idx := int(t.TurnNumber) - 1
		if idx < 0 || idx >= len(doc.Events) {
			return false
		}
		e := doc.Events[idx]
		if e.PlayerIndex != uint32(t.PlayerIndex) {
			return false
		}
		switch e.Type {
		case ipc.GameEvent_TILE_PLACEMENT_MOVE, ipc.GameEvent_PASS,
			ipc.GameEvent_EXCHANGE, ipc.GameEvent_UNSUCCESSFUL_CHALLENGE_TURN_LOSS:
		default:
			return false
		}
		coord, _, _ := strings.Cut(t.PlayedMove, " ")
		if coord != "" && !strings.HasPrefix(coord, "(") &&
			e.Type == ipc.GameEvent_TILE_PLACEMENT_MOVE && coord != e.Position {
			return false
		}
	}
	return true
}

// relabelPlayers puts an annotated game's current player names on its
// analysis. The names a result carries are the ones the game had when it was
// analyzed, but the analysis itself belongs to the seats (player index), not
// the names: an annotator who renames the players, or swaps two names typed in
// the wrong order, changes nothing the analysis says, only whom it should be
// shown under. Summaries are in player-index order.
func relabelPlayers(result *macondo.GameAnalysisResult, doc *ipc.GameDocument) {
	name := func(idx int) (string, bool) {
		if idx < 0 || idx >= len(doc.Players) || doc.Players[idx].Nickname == "" {
			return "", false
		}
		return doc.Players[idx].Nickname, true
	}
	for i, ps := range result.GetPlayerSummaries() {
		if n, ok := name(i); ok {
			ps.PlayerName = n
		}
	}
	for _, t := range result.GetTurns() {
		if n, ok := name(int(t.PlayerIndex)); ok {
			t.PlayerName = n
		}
	}
}
