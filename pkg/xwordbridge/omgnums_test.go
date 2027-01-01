package xwordbridge

import (
	"strings"
	"testing"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/domino14/word-golib/tilemapping"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/xwordgame"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// omgnumsRecord is a game macondo's engine played against itself
// (omgnums/games/selfplay-2026.txt in macondo): each turn's rack, its play
// ("" a pass, "x" before an exchange's tiles) and score. In it ~+ is ± on a
// rack and ⊕ on the board, and so on.
//
// The record gives the first play 17: it was made when the centre square
// doubled its tile. It triples it now, which is worth 2 more.
var omgnumsRecord = []struct {
	rack, coords, play string
	score              int32
}{
	{"5578-*/=", "8H", "5/5=8-7", 19},
	{"399[10][12][13][14][16]", "", "x399[10][12][13][14][16]", 0},
	{"1259[17]+-*", "8A", "9+[17]-25*.......", 96},
	{"458[12]/=~+~+", "D4", "~-[12]/4.5=~-8", 104},
	{"?12+/==~*", "D4", "........./1", 19},
	{"?27+*/~+~*", "D1", "7*?0...........", 25},
	{"?23+==~+~*", "1A", "2=~-.+?3~*3", 81},
	{"2[13]++/=~+~*", "", "x[13]++/~+~*", 0},
	{"1449[11][14]*=", "14A", "14*.=[14]", 38},
	{"0123[16]=~*~*", "3B", "0=.~*123~*[16]", 66},
	{"12489[11][19]=", "M3", "29=48.[19]", 52},
	{"0129[10][12]==", "A12", "[10]=.0", 27},
	{"?01[11][20]+*=", "12D", ".*[11]+[20]=10?8", 86},
	{"012339[12]=", "H12", ".=20", 24},
	{"?66678+=", "14A", "......=.6+66?-78", 98},
	{"013399[12][18]", "10B", "39.39", 13},
	{"44[15]--=~+~+", "J2", "-.=-[15]~-.~+4", 35},
	{"01237[10][12][18]", "5H", "30.12.[18]", 13},
	{"146[13]/~*", "3B", "........./4.~*[13]", 23},
	{"7[10][12]", "", "", 0},
	{"16", "", "", 0},
	{"7[10][12]", "", "", 0},
	{"16", "", "", 0},
	{"7[10][12]", "", "", 0},
	{"16", "", "", 0},
}

var (
	omgnumsBoardText = strings.NewReplacer("~+", "⊕", "~-", "⊖", "~*", "⊗", "~/", "⊘", "*", "×", "/", "÷", "-", "−")
	omgnumsRackText  = strings.NewReplacer("~+", "±", "~*", "[×÷]", "*", "×", "/", "÷", "-", "−")
)

func newOMGNumsGame(t *testing.T, cr macondopb.ChallengeRule) *entity.Game {
	t.Helper()
	req := &pb.GameRequest{
		Lexicon:       "OMGNums",
		ChallengeRule: cr,
		Rules: &pb.GameRules{
			BoardLayoutName:        xwordgame.OMGNumsLayout,
			LetterDistributionName: "omgnums",
			VariantName:            string(xwordgame.VarOMGNums),
		},
	}
	hist, ref, err := DealGame(testConfig(t), req, []*macondopb.PlayerInfo{
		{Nickname: "p1", RealName: "p1", UserId: "u1"},
		{Nickname: "p2", RealName: "p2", UserId: "u2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	g := entity.NewGame(hist, ref, req)
	return g
}

// checkReplay rebuilds the game's position from its history, as loading a
// game does, and compares it with the one played.
func checkReplay(t *testing.T, g *entity.Game) {
	t.Helper()
	res, err := ReplayHistory(g.History(), g.Referee.Rules, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diffStates(res.State, g.Referee.State) {
		t.Errorf("replayed position differs: %s", d)
	}
}

func TestOMGNumsDeal(t *testing.T) {
	g := newOMGNumsGame(t, macondopb.ChallengeRule_VOID)
	for p := range xwordgame.MaxPlayers {
		if n := g.Referee.State.RackLen(p); n != 8 {
			t.Errorf("player %d was dealt %d tiles", p, n)
		}
		// The dealt rack reads back as the tiles dealt: a blank is written
		// first, before what would otherwise be read as its designation.
		tiles, err := tilemapping.ToRackLetters(g.History().LastKnownRacks[p],
			g.Referee.Rules.LetterDistribution.TileMapping())
		if err != nil || len(tiles) != 8 {
			t.Errorf("rack %q: %d tiles, %v", g.History().LastKnownRacks[p], len(tiles), err)
		}
	}
}

func TestOMGNumsPlaysMacondosGame(t *testing.T) {
	g := newOMGNumsGame(t, macondopb.ChallengeRule_VOID)
	alph := g.Referee.Rules.LetterDistribution.TileMapping()
	var want [xwordgame.MaxPlayers]int32
	for i, turn := range omgnumsRecord {
		p := i % 2
		racks := make([]string, 2)
		racks[p] = omgnumsRackText.Replace(turn.rack)
		if i+1 < len(omgnumsRecord) {
			racks[1-p] = omgnumsRackText.Replace(omgnumsRecord[i+1].rack)
		} else {
			racks[1-p] = omgnumsRackText.Replace(omgnumsRecord[i-1].rack)
		}
		if err := SetRacks(g, racks...); err != nil {
			t.Fatalf("turn %d: %v", i+1, err)
		}
		var err error
		switch {
		case turn.play == "":
			err = Play(g, xwordgame.NewPassMove(), 0)
		case turn.play[0] == 'x':
			var tiles tilemapping.MachineWord
			tiles, err = tilemapping.ToRackLetters(omgnumsRackText.Replace(turn.play[1:]), alph)
			if err == nil {
				err = Play(g, xwordgame.NewExchangeMove(tiles), 0)
			}
		default:
			err = PlayWord(g, turn.coords, omgnumsBoardText.Replace(turn.play))
		}
		if err != nil {
			t.Fatalf("turn %d: %v", i+1, err)
		}
		want[p] += turn.score
		if i < len(omgnumsRecord)-1 && g.Referee.State.Scores != want {
			t.Fatalf("turn %d: scores %v, want %v", i+1, g.Referee.State.Scores, want)
		}
	}
	// Six scoreless turns: each player loses their own rack.
	if got := g.Referee.State.Scores; got != [2]int32{544, 264} {
		t.Errorf("final scores %v", got)
	}
	checkReplay(t, g)
}

func TestOMGNumsGoingOutEvents(t *testing.T) {
	for _, cr := range []macondopb.ChallengeRule{macondopb.ChallengeRule_VOID, macondopb.ChallengeRule_DOUBLE} {
		g := newOMGNumsGame(t, cr)
		if err := SetRacks(g, "1+2=3", "[19]5"); err != nil {
			t.Fatal(err)
		}
		// Empty the bag. The tiles leave the game, so the history can't be
		// replayed here; it is what the events say that is checked.
		var buf [100]tilemapping.MachineLetter
		st := g.Referee.State
		st.DrawAtMost(xwordgame.DefaultRand, st.TilesRemaining(), buf[:0])
		if err := PlayWord(g, "8D", "1+2=3"); err != nil {
			t.Fatal(err)
		}
		if cr != macondopb.ChallengeRule_VOID {
			if err := Play(g, xwordgame.NewPassMove(), 0); err != nil {
				t.Fatal(err)
			}
		}
		score := g.History().Events[0].Score
		evts := g.History().Events
		pts, pen := evts[len(evts)-2], evts[len(evts)-1]
		if pts.Type != macondopb.GameEvent_END_RACK_PTS || pts.PlayerIndex != 0 ||
			pts.EndRackPoints != 9 || pts.Cumulative != score+9 {
			t.Errorf("%s: bonus event %v", cr, pts)
		}
		if pen.Type != macondopb.GameEvent_END_RACK_PENALTY || pen.PlayerIndex != 1 ||
			pen.LostScore != 9 || pen.Cumulative != -9 {
			t.Errorf("%s: penalty event %v", cr, pen)
		}
		if f := g.History().FinalScores; len(f) != 2 || f[0] != score+9 || f[1] != -9 {
			t.Errorf("%s: final scores %v", cr, f)
		}
	}
}

// A play challenged off gives back the ± and the blank it was played from.
func TestOMGNumsReturnedTilesReplay(t *testing.T) {
	g := newOMGNumsGame(t, macondopb.ChallengeRule_DOUBLE)
	if err := SetRacks(g, "?2±3=456", "?1234+=×"); err != nil {
		t.Fatal(err)
	}
	if err := PlayWord(g, "8E", "?9⊖2=3"); err != nil {
		t.Fatal(err)
	}
	checkReplay(t, g)

	ref := g.Referee
	hist := g.History()
	play := hist.Events[0]
	prev, err := PositionBeforeLastPlay(hist, ref.Rules, ref.State)
	if err != nil {
		t.Fatal(err)
	}
	s := ref.State.Clone()
	out, err := s.AdjudicateChallenge(xwordgame.ChallengeParams{Rules: ref.Rules, Prev: prev})
	if err != nil {
		t.Fatal(err)
	}
	if !out.PhonyReturned {
		t.Fatal("9−2=3 stood")
	}
	alph := ref.Rules.LetterDistribution.TileMapping()
	Commit(g, s, ChallengeEvents(ref.State, s, play, out, alph, 0))
	if got := tilemapping.MachineWord(s.Rack(0)).UserVisible(alph); got != "?23456=±" {
		t.Errorf("rack after the challenge: %s", got)
	}
	checkReplay(t, g)
}

func passTimes(t *testing.T, g *entity.Game, n int) {
	t.Helper()
	for range n {
		if err := Play(g, xwordgame.NewPassMove(), 0); err != nil {
			t.Fatal(err)
		}
	}
}

func wantPlayState(t *testing.T, g *entity.Game, want xwordgame.PlayState) {
	t.Helper()
	if got := g.Referee.State.PlayState; got != want {
		t.Fatalf("after %d events the game is %s, want %s", len(g.History().Events), got, want)
	}
}

// Six scoreless turns end the game only once a play is on the board.
func TestOMGNumsScorelessTurnsBeforeOpening(t *testing.T) {
	g := newOMGNumsGame(t, macondopb.ChallengeRule_VOID)
	// Past the point where the counter, a byte, wraps.
	passTimes(t, g, 264)
	wantPlayState(t, g, xwordgame.Playing)
	if got := g.Referee.State.Scores; got != [2]int32{} {
		t.Errorf("scores before the opening %v", got)
	}
	checkReplay(t, g)

	if err := SetRacks(g, "1+2=3456", "1234+=×−"); err != nil {
		t.Fatal(err)
	}
	if err := PlayWord(g, "8E", "1+2=3"); err != nil {
		t.Fatal(err)
	}
	// The turns before the opening play don't count.
	passTimes(t, g, 5)
	wantPlayState(t, g, xwordgame.Playing)
	passTimes(t, g, 1)
	wantPlayState(t, g, xwordgame.GameOver)
	checkReplay(t, g)
}

// An opening play challenged off leaves the game unopened.
func TestOMGNumsOpeningChallengedOff(t *testing.T) {
	g := newOMGNumsGame(t, macondopb.ChallengeRule_DOUBLE)
	passTimes(t, g, 5)
	if err := SetRacks(g, "1234+=×−", "1234+==×"); err != nil {
		t.Fatal(err)
	}
	if err := PlayWord(g, "8E", "1+2=4"); err != nil {
		t.Fatal(err)
	}
	ref, hist := g.Referee, g.History()
	play := hist.Events[len(hist.Events)-1]
	prev, err := PositionBeforeLastPlay(hist, ref.Rules, ref.State)
	if err != nil {
		t.Fatal(err)
	}
	s := ref.State.Clone()
	out, err := s.AdjudicateChallenge(xwordgame.ChallengeParams{Rules: ref.Rules, Prev: prev})
	if err != nil {
		t.Fatal(err)
	}
	if !out.PhonyReturned || out.GameOver || s.ScorelessTurns != 6 {
		t.Fatalf("returned %v, over %v, %d scoreless turns", out.PhonyReturned, out.GameOver, s.ScorelessTurns)
	}
	Commit(g, s, ChallengeEvents(ref.State, s, play, out, ref.Rules.LetterDistribution.TileMapping(), 0))
	passTimes(t, g, 3)
	wantPlayState(t, g, xwordgame.Playing)
	checkReplay(t, g)
}
