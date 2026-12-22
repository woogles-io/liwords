package entity

import (
	"fmt"

	"github.com/domino14/word-golib/tilemapping"

	"github.com/woogles-io/liwords/pkg/xwordgame/omgnums"
)

var AllowedNewGameLexica []string

func init() {
	AllowedNewGameLexica = append(AllowedNewGameLexica,
		"CSW24X",
		"CSW24",
		"ECWL",
		"FILE2017",
		"FRA24",
		"NSF26",
		"NSWL23",
		"NWL23",
		"RD29",
		"DISC2",
		"OSPS52",
		"SLV26",
		omgnums.LexiconName, // for the omgnums variant only; see ValidateGameRequest
	)
}

// LetterDistributionForLexicon returns the letter distribution that must be
// used with the given lexicon. A lexicon's word graph and its letter
// distribution have to agree on the alphabet: if they don't, consumers walk
// the word graph and index into the (shorter) tile mapping with machine
// letters that don't exist in it. Macondo's move generator does exactly that,
// so a mismatch takes the bot down with an out-of-range panic rather than
// returning an error.
//
// Because the distribution is fully determined by the lexicon, it should be
// derived here rather than taken from a client.
func LetterDistributionForLexicon(lexicon string) (string, error) {
	if lexicon == omgnums.LexiconName {
		return omgnums.Distribution, nil
	}
	ld, err := tilemapping.ProbableLetterDistributionName(lexicon)
	if err != nil {
		return "", fmt.Errorf("no letter distribution is known for lexicon %s", lexicon)
	}
	return ld, nil
}

// ValidateLetterDistribution returns an error if the given letter distribution
// cannot be used with the given lexicon. An empty distribution is allowed;
// callers are expected to fill it in with LetterDistributionForLexicon.
func ValidateLetterDistribution(lexicon, letterDistribution string) error {
	if letterDistribution == "" {
		return nil
	}
	expected, err := LetterDistributionForLexicon(lexicon)
	if err != nil {
		return err
	}
	if letterDistribution == expected {
		return nil
	}
	// The super variant uses a bigger bag, but the same alphabet.
	if super, ok := SuperLetterDistribution(expected); ok && letterDistribution == super {
		return nil
	}
	return fmt.Errorf("letter distribution %s cannot be used with lexicon %s; expected %s",
		letterDistribution, lexicon, expected)
}

// superLetterDistributions are the 200-tile sets the super variants play on
// the 21x21 board, keyed by the set a lexicon plays otherwise.
var superLetterDistributions = map[string]string{
	"english": "english_super",
	"catalan": "catalan_super",
	"german":  "german_super",
}

// SuperLetterDistribution returns the set the super variants play with in
// place of letterDistribution, and false if there is none.
func SuperLetterDistribution(letterDistribution string) (string, bool) {
	super, ok := superLetterDistributions[letterDistribution]
	return super, ok
}
