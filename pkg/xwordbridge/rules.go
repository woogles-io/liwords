package xwordbridge

// Building xwordgame.Rules from the names liwords stores.
//
// A game's configuration reaches us as five strings and an enum -- whatever
// went into the GameRequest, or whatever a GameHistory recorded -- and turning
// those into a Rules value means resolving a board layout, a letter
// distribution and a lexicon, each from a different place. Doing that in one
// helper matters more than it looks: the corpus test and the production load
// path have to agree on every default, and a lexicon that resolves in the test
// but not in production would make the corpus evidence worthless.

import (
	"errors"
	"fmt"

	macondoboard "github.com/domino14/macondo/board"
	macondoconfig "github.com/domino14/macondo/config"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/domino14/word-golib/kwg"
	"github.com/domino14/word-golib/tilemapping"

	"github.com/woogles-io/liwords/pkg/xwordgame"
	"github.com/woogles-io/liwords/pkg/xwordgame/kad"
	"github.com/woogles-io/liwords/pkg/xwordgame/omgnums"
)

// ChallengeRuleFromMacondo converts the challenge rule a history or game
// request records.
func ChallengeRuleFromMacondo(cr macondopb.ChallengeRule) (xwordgame.ChallengeRule, error) {
	switch cr {
	case macondopb.ChallengeRule_VOID:
		return xwordgame.ChallengeRuleVoid, nil
	case macondopb.ChallengeRule_SINGLE:
		return xwordgame.ChallengeRuleSingle, nil
	case macondopb.ChallengeRule_DOUBLE:
		return xwordgame.ChallengeRuleDouble, nil
	case macondopb.ChallengeRule_FIVE_POINT:
		return xwordgame.ChallengeRuleFivePoint, nil
	case macondopb.ChallengeRule_TEN_POINT:
		return xwordgame.ChallengeRuleTenPoint, nil
	case macondopb.ChallengeRule_TRIPLE:
		return xwordgame.ChallengeRuleTriple, nil
	}
	return 0, fmt.Errorf("xwordbridge: unknown challenge rule %v", cr)
}

// RulesSpec is a game's configuration as liwords stores it: names, not objects.
//
// Every field may be empty; Defaults fills in what macondo would have used, so
// a history that predates a field still resolves.
type RulesSpec struct {
	Lexicon            string
	BoardLayout        string
	LetterDistribution string
	Variant            string
	ChallengeRule      macondopb.ChallengeRule
}

// Defaults returns the spec with empty names replaced by the ones macondo
// applies when a history leaves them unset.
//
// OMGNums always has its own board and tiles, whatever a record names or
// leaves out, as in macondo's HistoryToVariant.
func (s RulesSpec) Defaults() RulesSpec {
	if xwordgame.Variant(s.Variant) == xwordgame.VarOMGNums {
		s.BoardLayout = xwordgame.OMGNumsLayout
		s.LetterDistribution = omgnums.Distribution
		return s
	}
	if s.BoardLayout == "" {
		s.BoardLayout = macondoboard.CrosswordGameLayout
	}
	if s.LetterDistribution == "" {
		s.LetterDistribution = "english"
	}
	if s.Variant == "" {
		s.Variant = "classic"
	}
	return s
}

// SpecFromHistory reads a spec off a GameHistory.
func SpecFromHistory(hist *macondopb.GameHistory) RulesSpec {
	return RulesSpec{
		Lexicon:            hist.Lexicon,
		BoardLayout:        hist.BoardLayout,
		LetterDistribution: hist.LetterDistribution,
		Variant:            hist.Variant,
		ChallengeRule:      hist.ChallengeRule,
	}.Defaults()
}

// RulesFor resolves a spec into a Rules value.
//
// TrustRecordedPlays is deliberately not settable here. ReplayHistory turns it
// on for itself, because it is a property of replaying a log rather than of the
// game's configuration, and a second way to set it would eventually be set the
// wrong way for live play.
//
// A lexicon that fails to load is not an error. Most of what a replay does --
// placing tiles, scoring, tracking the bag -- needs no word list at all, and a
// game played under a lexicon this server no longer ships should still load.
// The rules that do need one degrade honestly: an adjudication without a
// lexicon reports that it could not decide, rather than guessing.
func RulesFor(cfg *macondoconfig.Config, spec RulesSpec) (*xwordgame.Rules, error) {
	spec = spec.Defaults()

	layout, err := xwordgame.NamedLayout(spec.BoardLayout)
	if err != nil {
		return nil, fmt.Errorf("xwordbridge: board layout %q: %w", spec.BoardLayout, err)
	}
	ld, err := tilemapping.GetDistribution(cfg.WGLConfig(), spec.LetterDistribution)
	if err != nil {
		return nil, fmt.Errorf("xwordbridge: letter distribution %q: %w", spec.LetterDistribution, err)
	}
	cr, err := ChallengeRuleFromMacondo(spec.ChallengeRule)
	if err != nil {
		return nil, err
	}

	r := &xwordgame.Rules{
		Layout:             layout,
		LetterDistribution: ld,
		Variant:            xwordgame.Variant(spec.Variant),
		ChallengeRule:      cr,
		ExchangeLimit:      xwordgame.ExchangeLimitForLexicon(spec.Lexicon),
	}
	if r.Variant == xwordgame.VarOMGNums {
		r.RackSize = xwordgame.OMGNumsRackSize
		r.BingoBonus = xwordgame.OMGNumsBingoBonus
		r.ExchangeLimit = xwordgame.OMGNumsExchangeLimit
		r.TransferEndRack = true
	}
	if spec.Lexicon != "" {
		if lex, err := lexiconFor(cfg, spec); err == nil {
			r.Lexicon = lex
		}
	}
	return r, nil
}

// RulesForLive is RulesFor for deciding moves as they are played, where a
// missing lexicon is an error rather than something to degrade around.
// Without one, xwordgame refuses every play under the void rule and cannot
// decide a challenge -- and the game's players would be told their words are
// wrong. (macondo, given no lexicon, accepts every word instead; neither is
// right for a live game.)
func RulesForLive(cfg *macondoconfig.Config, spec RulesSpec) (*xwordgame.Rules, error) {
	spec = spec.Defaults()
	if spec.Lexicon == "" {
		return nil, errors.New("xwordbridge: a live game needs a lexicon")
	}
	r, err := RulesFor(cfg, spec)
	if err != nil {
		return nil, err
	}
	lex, err := lexiconFor(cfg, spec)
	if err != nil {
		return nil, fmt.Errorf("xwordbridge: lexicon %q: %w", spec.Lexicon, err)
	}
	r.Lexicon = lex
	return r, nil
}

// lexiconFor loads the word list a game's variant checks against. WordSmog
// accepts any anagram of a word, which the .kad answers in one walk; OMGNums
// has equations to check and no word list; every other variant spells words
// out, from the .kwg.
func lexiconFor(cfg *macondoconfig.Config, spec RulesSpec) (xwordgame.Lexicon, error) {
	if xwordgame.Variant(spec.Variant) == xwordgame.VarOMGNums {
		return omgnums.Load(cfg.WGLConfig())
	}
	if xwordgame.Variant(spec.Variant).MatchesAnagrams() {
		return kad.Get(cfg.WGLConfig(), spec.Lexicon, spec.LetterDistribution)
	}
	k, err := kwg.GetKWG(cfg.WGLConfig(), spec.Lexicon,
		kwg.WithDistribution(spec.LetterDistribution))
	if err != nil {
		return nil, err
	}
	return kwg.Lexicon{KWG: *k}, nil
}
