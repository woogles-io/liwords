package xwordbridge

import (
	"testing"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"

	"github.com/woogles-io/liwords/pkg/xwordgame"
	"github.com/woogles-io/liwords/pkg/xwordgame/kad"
)

func TestRulesForLiveNeedsALexicon(t *testing.T) {
	cfg := testConfig(t)
	spec := RulesSpec{ChallengeRule: macondopb.ChallengeRule_VOID}

	// Replay degrades: no lexicon, no error.
	r, err := RulesFor(cfg, spec)
	if err != nil || r.Lexicon != nil {
		t.Fatalf("RulesFor without a lexicon: %v, %v", r, err)
	}

	if _, err := RulesForLive(cfg, spec); err == nil {
		t.Error("RulesForLive accepted a game with no lexicon")
	}
	spec.Lexicon = "NOSUCHLEX"
	if r, err := RulesFor(cfg, spec); err != nil || r.Lexicon != nil {
		t.Errorf("RulesFor with a missing lexicon: %v, %v", r, err)
	}
	if _, err := RulesForLive(cfg, spec); err == nil {
		t.Error("RulesForLive accepted a lexicon that does not load")
	}
}

func TestRulesForLiveLoadsTheVariantsLexicon(t *testing.T) {
	cfg := testConfig(t)
	r, err := RulesForLive(cfg, RulesSpec{Lexicon: "CSW21", ChallengeRule: macondopb.ChallengeRule_VOID})
	if err != nil {
		t.Fatal(err)
	}
	if _, isKAD := r.Lexicon.(*kad.Lexicon); isKAD {
		t.Error("classic got the .kad")
	}
	r, err = RulesForLive(cfg, RulesSpec{Lexicon: "CSW21", Variant: string(xwordgame.VarWordSmog),
		ChallengeRule: macondopb.ChallengeRule_VOID})
	if err != nil {
		t.Fatal(err)
	}
	if _, isKAD := r.Lexicon.(*kad.Lexicon); !isKAD {
		t.Errorf("wordsmog got %T, want the .kad", r.Lexicon)
	}
}

func TestChallengeRuleFromMacondo(t *testing.T) {
	for _, c := range []struct {
		in   macondopb.ChallengeRule
		want xwordgame.ChallengeRule
	}{
		{macondopb.ChallengeRule_VOID, xwordgame.ChallengeRuleVoid},
		{macondopb.ChallengeRule_SINGLE, xwordgame.ChallengeRuleSingle},
		{macondopb.ChallengeRule_DOUBLE, xwordgame.ChallengeRuleDouble},
		{macondopb.ChallengeRule_FIVE_POINT, xwordgame.ChallengeRuleFivePoint},
		{macondopb.ChallengeRule_TEN_POINT, xwordgame.ChallengeRuleTenPoint},
		{macondopb.ChallengeRule_TRIPLE, xwordgame.ChallengeRuleTriple},
	} {
		got, err := ChallengeRuleFromMacondo(c.in)
		if err != nil || got != c.want {
			t.Errorf("%v: got %v, %v", c.in, got, err)
		}
		// The names line up too, or a log line would mislead.
		if got.String() != c.in.String() {
			t.Errorf("%v is named %q here", c.in, got.String())
		}
	}
	if _, err := ChallengeRuleFromMacondo(macondopb.ChallengeRule(99)); err == nil {
		t.Error("an unknown rule converted")
	}
}
