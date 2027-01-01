package xwordbridge

// What it costs to load a game.
//
// These once compared replaying an event log against decoding a stored
// position, because the choice between them was open. It is not: the log
// reconstructs 113,009 of 113,010 production games exactly, so there is no
// stored position to decode and no benchmark for one. What is left measures the
// path that exists, on a realistic game rather than a chosen one.
//
//	go test ./pkg/xwordbridge/ -run XXX -bench BenchmarkLoad -benchmem

import (
	"testing"

	"github.com/domino14/macondo/gcgio"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/woogles-io/liwords/pkg/xwordgame"
)

// playedOutGame is a whole game played over the board, read from a GCG, so the
// event count is whatever a real game produces rather than a number chosen to
// flatter the replay.
func playedOutGame(tb testing.TB) (*macondopb.GameHistory, *xwordgame.Rules) {
	tb.Helper()
	cfg := testConfig(tb)
	hist, err := gcgio.ParseGCG(cfg, "testdata/r1_mike.gcg")
	if err != nil {
		tb.Fatal(err)
	}
	hist.ChallengeRule = macondopb.ChallengeRule_FIVE_POINT
	r, err := RulesFor(cfg, SpecFromHistory(hist))
	if err != nil {
		tb.Fatal(err)
	}
	return hist, r
}

// BenchmarkLoadByReplay is the cost of rebuilding a position from the event
// log: unmarshal the events, then drive the state machine through all of them.
func BenchmarkLoadByReplay(b *testing.B) {
	hist, r := playedOutGame(b)
	raw, err := proto.Marshal(hist)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportMetric(float64(len(hist.Events)), "events/game")
	b.ReportMetric(float64(len(raw)), "wire-bytes")

	b.ResetTimer()
	for range b.N {
		var h macondopb.GameHistory
		if err := proto.Unmarshal(raw, &h); err != nil {
			b.Fatal(err)
		}
		if _, err := ReplayHistory(&h, r, nil); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkLoadByReplayFromTurns is the cost of the shape actually proposed:
// rebuilding from game_turns, where each event is stored as protojson in a
// jsonb column rather than as binary proto. protojson is materially slower to
// parse, so measuring binary and calling it the cost of replaying the turns
// table would flatter the option.
func BenchmarkLoadByReplayFromTurns(b *testing.B) {
	hist, r := playedOutGame(b)

	// One protojson document per event, as game_turns holds them.
	rows := make([][]byte, len(hist.Events))
	total := 0
	for i, e := range hist.Events {
		raw, err := protojson.Marshal(e)
		if err != nil {
			b.Fatal(err)
		}
		rows[i] = raw
		total += len(raw)
	}
	b.ReportMetric(float64(len(rows)), "events/game")
	b.ReportMetric(float64(total), "jsonb-bytes")

	b.ResetTimer()
	for range b.N {
		h := &macondopb.GameHistory{
			Lexicon:            hist.Lexicon,
			LetterDistribution: hist.LetterDistribution,
			BoardLayout:        hist.BoardLayout,
			Variant:            hist.Variant,
			ChallengeRule:      hist.ChallengeRule,
			Players:            hist.Players,
			LastKnownRacks:     hist.LastKnownRacks,
			FinalScores:        hist.FinalScores,
			PlayState:          hist.PlayState,
			Events:             make([]*macondopb.GameEvent, 0, len(rows)),
		}
		for _, raw := range rows {
			e := &macondopb.GameEvent{}
			if err := protojson.Unmarshal(raw, e); err != nil {
				b.Fatal(err)
			}
			h.Events = append(h.Events, e)
		}
		if _, err := ReplayHistory(h, r, nil); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkUnmarshalHistoryOnly separates parsing the log from replaying it,
// because the two scale differently: parsing is proportional to the bytes and
// replaying to the rules work per event.
func BenchmarkUnmarshalHistoryOnly(b *testing.B) {
	hist, _ := playedOutGame(b)
	raw, err := proto.Marshal(hist)
	if err != nil {
		b.Fatal(err)
	}
	b.ResetTimer()
	for range b.N {
		var h macondopb.GameHistory
		if err := proto.Unmarshal(raw, &h); err != nil {
			b.Fatal(err)
		}
	}
}

// TestLoadCostShape reports the shape of the game the benchmarks measure, so
// the per-event cost can be read off rather than guessed.
func TestLoadCostShape(t *testing.T) {
	hist, _ := playedOutGame(t)
	t.Logf("events=%d", len(hist.Events))
}
