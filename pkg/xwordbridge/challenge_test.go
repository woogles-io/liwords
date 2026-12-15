package xwordbridge

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	macondogame "github.com/domino14/macondo/game"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/domino14/word-golib/tilemapping"
	"google.golang.org/protobuf/proto"

	"github.com/woogles-io/liwords/pkg/xwordgame"
)

// validPlay tries random placements from the rack until one forms only
// valid words, and returns it, or nil. Under the challenge rules nothing
// checks words at play time, so random plays are nearly all phonies; these
// are what let a challenge be wrong.
func validPlay(s *xwordgame.State, r *xwordgame.Rules, rng *rand.Rand, maxLtr tilemapping.MachineLetter) *xwordgame.Move {
	void := *r
	void.ChallengeRule = xwordgame.ChallengeRuleVoid
	for range 300 {
		m := randomPlacementFromRack(s, rng, maxLtr)
		if m == nil {
			return nil
		}
		if _, err := s.ValidateMove(&void, m); err == nil {
			return m
		}
	}
	return nil
}

// playBoth makes m in both engines and has ours adopt macondo's draws.
func playBoth(t *testing.T, where string, g *macondogame.Game, s *xwordgame.State, r *xwordgame.Rules,
	rng *rand.Rand, m *xwordgame.Move) {
	t.Helper()
	alph := r.LetterDistribution.TileMapping()
	mm, err := macondoMove(g, s, m, alph, r.LetterDistribution)
	if err != nil {
		t.Fatalf("%s: %v", where, err)
	}
	if _, err := s.ApplyMove(r, rng, m); err != nil {
		t.Fatalf("%s: ours: %v", where, err)
	}
	if err := g.PlayMove(mm, true, 0); err != nil {
		t.Fatalf("%s: macondo: %v", where, err)
	}
	theirs, err := StateFromGame(g)
	if err != nil {
		t.Fatal(err)
	}
	if err := AdoptDraw(s, [xwordgame.MaxPlayers][]tilemapping.MachineLetter{theirs.Rack(0), theirs.Rack(1)},
		nil, r.LetterDistribution); err != nil {
		t.Fatalf("%s: %v", where, err)
	}
}

type challengeCounts struct {
	challenges, phonies, bonuses, turnLosses, triples, afterGoingOut, endings, returned int
}

// Both engines decide every challenge, under every rule, and must agree on
// the verdict, the position it leaves, and every event and history field
// macondo writes for it. The position before the challenged play comes from
// PositionBeforeLastPlay, as it will live, and is checked against the one
// this test kept.
func TestChallengeParityAgainstMacondo(t *testing.T) {
	base := parityConfigs[0] // english, CSW21
	for _, rule := range []macondopb.ChallengeRule{
		macondopb.ChallengeRule_SINGLE, macondopb.ChallengeRule_DOUBLE, macondopb.ChallengeRule_TRIPLE,
		macondopb.ChallengeRule_FIVE_POINT, macondopb.ChallengeRule_TEN_POINT,
	} {
		t.Run(rule.String(), func(t *testing.T) {
			t.Parallel()
			pc := base
			pc.rule = rule
			var c challengeCounts
			seeds := 80
			if rule == macondopb.ChallengeRule_TRIPLE {
				seeds = 200 // every triple challenge ends its game
			}
			for seed := range seeds {
				challengeGame(t, pc, seed, &c)
			}
			t.Logf("%s: %d challenges: %d phonies off, %d bonuses, %d turns lost, %d triple endings, %d after going out, %d games ended by a challenge",
				rule, c.challenges, c.phonies, c.bonuses, c.turnLosses, c.triples, c.afterGoingOut, c.endings)
			if c.phonies < 20 || c.phonies == c.challenges {
				t.Errorf("challenges must both succeed and fail often enough to mean something: %+v", c)
			}
			if c.afterGoingOut == 0 {
				t.Errorf("no challenge of a play that went out: %+v", c)
			}
		})
	}
}

func challengeGame(t *testing.T, pc parityConfig, seed int, c *challengeCounts) {
	t.Helper()
	rng := rand.New(rand.NewPCG(uint64(seed), 99))
	g, s, r := newGamePair(t, pc, seed)
	// As liwords runs every game it loads: macondo takes a phony back by
	// restoring a backup.
	g.SetBackupMode(macondogame.InteractiveGameplayMode)
	maxLtr := maxTile(r.LetterDistribution)

	for turn := 0; turn < 200 && s.PlayState != xwordgame.GameOver; turn++ {
		where := fmt.Sprintf("%s seed %d turn %d", pc.rule, seed, turn)
		var m *xwordgame.Move
		if s.PlayState == xwordgame.Playing && rng.IntN(3) == 0 {
			m = validPlay(s, r, rng, maxLtr)
		}
		if m == nil {
			m = randomLegalMove(s, r, rng, maxLtr)
		}
		before := s.Clone()
		playBoth(t, where, g, s, r, rng, m)
		if m.Type != xwordgame.MoveTypePlay || s.PlayState == xwordgame.GameOver {
			continue
		}
		// Challenge most plays, and always one that went out. Under the
		// triple rule a challenge ends the game, so it is rare there, or no
		// game would reach its end.
		skip := rng.IntN(3) == 0
		if pc.rule == macondopb.ChallengeRule_TRIPLE {
			skip = rng.IntN(12) > 0
		}
		if s.PlayState != xwordgame.WaitingForFinalPass && skip {
			continue
		}
		challengeBoth(t, where, g, s, r, before, m, c)
	}
	if s.PlayState != xwordgame.GameOver {
		t.Fatalf("%s seed %d: game did not finish", pc.rule, seed)
	}
}

func challengeBoth(t *testing.T, where string, g *macondogame.Game, s *xwordgame.State, r *xwordgame.Rules,
	beforePlay *xwordgame.State, m *xwordgame.Move, c *challengeCounts) {
	t.Helper()
	alph := r.LetterDistribution.TileMapping()
	hist := g.History()
	play := hist.Events[len(hist.Events)-1]
	wentOut := s.PlayState == xwordgame.WaitingForFinalPass

	// Decide it from macondo's live position, as the shadow and phase 2 do,
	// not from ours: the two agree on everything compared, but macondo's
	// turn number counts the history's events, ours only moves.
	live, err := StateFromGame(g)
	if err != nil {
		t.Fatal(err)
	}
	if divs := CompareStates(live, s); len(divs) > 0 {
		t.Fatalf("%s: before the challenge: %s", where, joinDivs(divs))
	}
	*s = *live

	prev, err := PositionBeforeLastPlay(hist, r, s)
	if err != nil {
		t.Fatalf("%s: %v", where, err)
	}
	if divs := CompareStates(prev, beforePlay); len(divs) > 0 {
		t.Fatalf("%s: position before the play, from the history: %s", where, joinDivs(divs))
	}

	beforeChallenge := s.Clone()
	theirsBefore, err := StateFromGame(g)
	if err != nil {
		t.Fatal(err)
	}
	numEvents := len(hist.Events)
	out, ourErr := s.AdjudicateChallenge(xwordgame.ChallengeParams{Rules: r, Prev: prev})
	valid, theirErr := g.ChallengeEvent(0, 0)
	if (ourErr == nil) != (theirErr == nil) {
		t.Fatalf("%s: challenge ours=%v macondo=%v", where, ourErr, theirErr)
	}
	if ourErr != nil {
		return
	}
	c.challenges++
	if out.PlayLegal != valid {
		t.Fatalf("%s: ours says the play is legal=%v, macondo %v", where, out.PlayLegal, valid)
	}
	switch {
	case out.TripleChallenge:
		c.triples++
	case out.PhonyReturned:
		c.phonies++
	case out.TurnLoss:
		c.turnLosses++
	default:
		c.bonuses++
	}
	if out.PhonyReturned && out.TripleChallenge {
		c.phonies++
	}
	if wentOut {
		c.afterGoingOut++
	}
	if out.GameOver {
		c.endings++
	}

	theirs, err := StateFromGame(g)
	if err != nil {
		t.Fatal(err)
	}
	if divs := CompareStates(s, theirs); len(divs) > 0 {
		t.Fatalf("%s: after the challenge (legal=%v): %s", where, valid, joinDivs(divs))
	}

	// The tiles the client is told came back are the ones that went back
	// into macondo's bag.
	if out.PhonyReturned {
		var back tilemapping.MachineWord
		for ml, n := range theirs.BagCounts() {
			for range int(n) - int(theirsBefore.BagCounts()[ml]) {
				back = append(back, tilemapping.MachineLetter(ml))
			}
		}
		challengee := int(out.Challengee)
		if got := ReturnedTiles(prev, beforeChallenge, challengee, m, alph); got != back.UserVisible(alph) {
			t.Fatalf("%s: returned tiles %q, macondo's bag took back %q", where, got, back.UserVisible(alph))
		}
		c.returned++
	}

	em := ChallengeEvents(beforeChallenge, s, play, out, alph, 0)
	want := g.History().Events[numEvents:]
	if len(em.Events) != len(want) {
		t.Fatalf("%s: %d events, macondo wrote %d:\n ours   %v\n macondo %v", where, len(em.Events), len(want), em.Events, want)
	}
	for i := range want {
		if !proto.Equal(em.Events[i], want[i]) {
			t.Fatalf("%s: event %d:\n ours   %v\n macondo %v", where, i, em.Events[i], want[i])
		}
	}
	h := g.History()
	if em.PlayState != h.PlayState {
		t.Fatalf("%s: play state %v, macondo %v", where, em.PlayState, h.PlayState)
	}
	if p := em.LastKnownRackPlayer; p >= 0 && em.LastKnownRack != h.LastKnownRacks[p] {
		t.Fatalf("%s: last known rack %q, macondo %q", where, em.LastKnownRack, h.LastKnownRacks[p])
	}
	if out.GameOver && (!slices.Equal(em.FinalScores, h.FinalScores) || em.Winner != h.Winner) {
		t.Fatalf("%s: final scores %v winner %d, macondo %v winner %d",
			where, em.FinalScores, em.Winner, h.FinalScores, h.Winner)
	}
}

// Under void there is nothing to challenge, and both engines say so.
func TestChallengeRefusedUnderVoid(t *testing.T) {
	pc := parityConfigs[0]
	pc.rule = macondopb.ChallengeRule_VOID
	for seed := range 50 {
		g, s, r := newGamePair(t, pc, seed)
		rng := rand.New(rand.NewPCG(uint64(seed), 3))
		m := validPlay(s, r, rng, maxTile(r.LetterDistribution))
		if m == nil {
			continue // no word found in this opening rack; try another game
		}
		playBoth(t, "void", g, s, r, rng, m)
		_, ourErr := s.AdjudicateChallenge(xwordgame.ChallengeParams{Rules: r})
		_, theirErr := g.ChallengeEvent(0, 0)
		if ourErr == nil || theirErr == nil {
			t.Errorf("a challenge under void: ours %v, macondo %v", ourErr, theirErr)
		}
		return
	}
	t.Fatal("no opening word found in 50 games")
}
