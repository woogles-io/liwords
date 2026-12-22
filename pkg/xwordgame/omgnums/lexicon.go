package omgnums

import (
	"github.com/domino14/word-golib/config"
	"github.com/domino14/word-golib/tilemapping"
)

const (
	// LexiconName stands where a game names its word list. There is no such
	// list; macondo knows OMGNums' equations by the same name.
	LexiconName = "OMGNums"
	// Distribution names the letter distribution OMGNums is played with.
	Distribution = "omgnums"
)

// Lexicon accepts the lines that are equations, in place of a word list.
type Lexicon struct {
	Alph *tilemapping.TileMapping
}

// Load returns the Lexicon for the distribution OMGNums is played with.
func Load(cfg *config.Config) (*Lexicon, error) {
	ld, err := tilemapping.GetDistribution(cfg, Distribution)
	if err != nil {
		return nil, err
	}
	return &Lexicon{Alph: ld.TileMapping()}, nil
}

// Valid reports whether a line as an event's WordsFormed writes it ("1⊕2=3")
// is a valid equation. One that can't be read isn't.
func (l *Lexicon) Valid(line string) bool {
	mw, err := tilemapping.ToMachineWord(line, l.Alph)
	return err == nil && l.HasWord(mw)
}

// HasWord reports whether the tiles of a line, as played (a designated
// blank as what it was played as), make a valid equation.
func (l *Lexicon) HasWord(word tilemapping.MachineWord) bool {
	return l.Verdict(word) == Valid
}

// HasAnagram is HasWord: OMGNums has no anagram variant.
func (l *Lexicon) HasAnagram(word tilemapping.MachineWord) bool {
	return l.HasWord(word)
}

// Verdict says whether a line is an equation, and if not, why.
func (l *Lexicon) Verdict(word tilemapping.MachineWord) Verdict {
	faces := make([]Face, len(word))
	for i, ml := range word {
		f, ok := FaceOf(l.Alph.Letter(ml.Unblank()))
		if !ok {
			return Syntax
		}
		faces[i] = f
	}
	return Check(faces)
}
