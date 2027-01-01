package analysis

import (
	"testing"

	macondo "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/matryer/is"
	"google.golang.org/protobuf/proto"

	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// fingerprintDoc is a short annotated game: two plays, the second
// challenged, then a third play.
func fingerprintDoc() *ipc.GameDocument {
	return &ipc.GameDocument{
		Players: []*ipc.GameDocument_MinimalPlayerInfo{
			{Nickname: "alice", RealName: "Alice"}, {Nickname: "bob", RealName: "Bob"},
		},
		Lexicon:            "NWL23",
		Variant:            "classic",
		BoardLayout:        "CrosswordGame",
		LetterDistribution: "english",
		Description:        "round 3",
		Events: []*ipc.GameEvent{
			{Type: ipc.GameEvent_TILE_PLACEMENT_MOVE, PlayerIndex: 0, Rack: []byte{5, 7, 22}, Row: 7, Column: 6,
				Position: "8G", PlayedTiles: []byte{22, 5, 7}, Score: 14, Cumulative: 14},
			{Type: ipc.GameEvent_TILE_PLACEMENT_MOVE, PlayerIndex: 1, Rack: []byte{1, 12, 14, 18, 19, 20, 20},
				Row: 5, Column: 7, Direction: ipc.GameEvent_VERTICAL, Position: "H6",
				PlayedTiles: []byte{20, 18, 0, 14, 20, 1, 12, 19}, Score: 59, Cumulative: 59},
			{Type: ipc.GameEvent_TILE_PLACEMENT_MOVE, PlayerIndex: 0, Rack: []byte{9, 16, 18, 20, 26},
				Row: 12, Column: 7, Position: "13H", PlayedTiles: []byte{0, 16, 18, 9, 20, 26}, Score: 40, Cumulative: 54},
		},
	}
}

func TestGameFingerprint(t *testing.T) {
	base := GameFingerprint(fingerprintDoc())

	unchanged := map[string]func(d *ipc.GameDocument){
		"note":        func(d *ipc.GameDocument) { d.Events[1].Note = "nice bingo" },
		"names":       func(d *ipc.GameDocument) { d.Players[0].Nickname, d.Players[1].Nickname = "bob", "alice" },
		"real name":   func(d *ipc.GameDocument) { d.Players[1].RealName = "Robert" },
		"description": func(d *ipc.GameDocument) { d.Description = "round 4" },
		"clock":       func(d *ipc.GameDocument) { d.Events[0].MillisRemaining = 1234 },
		"derived":     func(d *ipc.GameDocument) { d.Events[1].IsBingo = true; d.Events[1].Cumulative = 60 },
	}
	changed := map[string]func(d *ipc.GameDocument){
		"challenge bonus inserted": func(d *ipc.GameDocument) {
			d.Events = append(d.Events[:2], append([]*ipc.GameEvent{
				{Type: ipc.GameEvent_CHALLENGE_BONUS, PlayerIndex: 1, Bonus: 5, Cumulative: 64},
			}, d.Events[2:]...)...)
		},
		"event removed":  func(d *ipc.GameDocument) { d.Events = d.Events[:2] },
		"rack":           func(d *ipc.GameDocument) { d.Events[2].Rack = []byte{9, 16, 18, 20, 26, 5} },
		"score":          func(d *ipc.GameDocument) { d.Events[1].Score = 60 },
		"tiles":          func(d *ipc.GameDocument) { d.Events[0].PlayedTiles = []byte{22, 5, 5} },
		"position":       func(d *ipc.GameDocument) { d.Events[0].Column = 7 },
		"direction":      func(d *ipc.GameDocument) { d.Events[0].Direction = ipc.GameEvent_VERTICAL },
		"player swapped": func(d *ipc.GameDocument) { d.Events[0].PlayerIndex, d.Events[1].PlayerIndex = 1, 0 },
		"exchange": func(d *ipc.GameDocument) {
			d.Events[2].Type = ipc.GameEvent_EXCHANGE
			d.Events[2].Exchanged = []byte{26}
		},
		"lexicon":         func(d *ipc.GameDocument) { d.Lexicon = "CSW24" },
		"board":           func(d *ipc.GameDocument) { d.BoardLayout = "SuperCrosswordGame" },
		"distribution":    func(d *ipc.GameDocument) { d.LetterDistribution = "english_super" },
		"end rack points": func(d *ipc.GameDocument) { d.Events[2].EndRackPoints = 4 },
	}

	for name, edit := range unchanged {
		t.Run("same/"+name, func(t *testing.T) {
			d := fingerprintDoc()
			edit(d)
			is.New(t).Equal(GameFingerprint(d), base)
		})
	}
	for name, edit := range changed {
		t.Run("differs/"+name, func(t *testing.T) {
			d := fingerprintDoc()
			edit(d)
			is.New(t).True(GameFingerprint(d) != base)
		})
	}
}

// analysisOf is what the analysis of fingerprintDoc looks like: one turn per
// move, numbered by event.
func analysisOf() *macondo.GameAnalysisResult {
	return &macondo.GameAnalysisResult{Turns: []*macondo.TurnAnalysis{
		{TurnNumber: 1, PlayerIndex: 0, PlayedMove: "8G VEG"},
		{TurnNumber: 2, PlayerIndex: 1, PlayedMove: "H6 TR.NTALS"},
		{TurnNumber: 3, PlayerIndex: 0, PlayedMove: "13H .PRITZ"},
	}}
}

func TestGameChanged(t *testing.T) {
	is := is.New(t)
	doc := fingerprintDoc()
	fp := GameFingerprint(doc)

	is.True(!gameChanged(fp, doc, nil))
	edited := proto.Clone(doc).(*ipc.GameDocument)
	edited.Events[2].Rack = []byte{9, 16, 18, 20, 26, 5}
	is.True(gameChanged(fp, edited, nil))

	// A fingerprint from another scheme says nothing either way.
	is.True(!gameChanged("v0:abc", edited, analysisOf()))
}

// TestGameChangedWithoutFingerprint covers jobs analyzed before fingerprints:
// their turns are lined up with the game's events instead.
func TestGameChangedWithoutFingerprint(t *testing.T) {
	is := is.New(t)

	is.True(!gameChanged("", fingerprintDoc(), analysisOf()))

	// A challenge bonus added after the analysis shifts every later turn.
	inserted := fingerprintDoc()
	inserted.Events = append(inserted.Events[:2], append([]*ipc.GameEvent{
		{Type: ipc.GameEvent_CHALLENGE_BONUS, PlayerIndex: 1, Bonus: 5},
	}, inserted.Events[2:]...)...)
	is.True(gameChanged("", inserted, analysisOf()))

	// An event removed leaves a turn past the end of the game.
	is.True(gameChanged("", &ipc.GameDocument{Events: fingerprintDoc().Events[:2]}, analysisOf()))

	// A move moved elsewhere on the board.
	moved := fingerprintDoc()
	moved.Events[2].Position = "13G"
	is.True(gameChanged("", moved, analysisOf()))

	// A play challenged off is analyzed as a pass, at the play's own index;
	// that is not a change.
	phony := analysisOf()
	phony.Turns[1].PlayedMove = "(Pass)"
	is.True(!gameChanged("", fingerprintDoc(), phony))

	// Exchanges carry no coordinates to compare.
	exch := fingerprintDoc()
	exch.Events[2].Type = ipc.GameEvent_EXCHANGE
	exchAnalysis := analysisOf()
	exchAnalysis.Turns[2].PlayedMove = "(exch Z)"
	is.True(!gameChanged("", exch, exchAnalysis))
}

// TestRelabelPlayers: an analysis is shown under the game's current names,
// matched by seat, so renaming or swapping names needs no reanalysis.
func TestRelabelPlayers(t *testing.T) {
	is := is.New(t)
	doc := fingerprintDoc()
	result := analysisOf()
	for _, tr := range result.Turns {
		tr.PlayerName = []string{"alice", "bob"}[tr.PlayerIndex]
	}
	result.PlayerSummaries = []*macondo.PlayerSummary{{PlayerName: "alice"}, {PlayerName: "bob"}}

	// The annotator typed the names in the wrong order, and swaps them.
	doc.Players[0].Nickname, doc.Players[1].Nickname = "bob", "alice"
	is.True(!gameChanged(GameFingerprint(fingerprintDoc()), doc, nil))
	relabelPlayers(result, doc)
	is.Equal(result.PlayerSummaries[0].PlayerName, "bob")
	is.Equal(result.PlayerSummaries[1].PlayerName, "alice")
	is.Equal(result.Turns[0].PlayerName, "bob")   // seat 0's move
	is.Equal(result.Turns[1].PlayerName, "alice") // seat 1's move

	// A blank name keeps the stored one.
	doc.Players[1].Nickname = ""
	relabelPlayers(result, doc)
	is.Equal(result.PlayerSummaries[1].PlayerName, "alice")
}
