package gamestats

import (
	"github.com/domino14/macondo/game"
	wglconfig "github.com/domino14/word-golib/config"
	"github.com/domino14/word-golib/kwg"
	"github.com/domino14/word-golib/tilemapping"
)

// kwgLexicon checks words against a lexicon's word graph.
type kwgLexicon struct {
	lex      kwg.Lexicon
	wordSmog bool // any anagram of a word counts
}

// LoadLexicon is the lexicon a game was played in, for its variant (in
// WordSmog any anagram of a word is valid), or nil if its word graph can't be
// loaded: an old lexicon whose file is gone. Rows then leaves phoniness
// unknown rather than guess.
func LoadLexicon(cfg *wglconfig.Config, lexicon, variant string) Lexicon {
	g, err := kwg.GetKWG(cfg, lexicon)
	if err != nil {
		return nil
	}
	return &kwgLexicon{lex: kwg.Lexicon{KWG: *g}, wordSmog: variant == string(game.VarWordSmog)}
}

func (k *kwgLexicon) Valid(word string) bool {
	mw, err := tilemapping.ToMachineWord(word, k.lex.GetAlphabet())
	if err != nil {
		return false
	}
	if k.wordSmog {
		return k.lex.HasAnagram(mw)
	}
	return k.lex.HasWord(mw)
}
