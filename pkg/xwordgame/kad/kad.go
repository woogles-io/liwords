// Package kad is the WordSmog lexicon: a word list in which a word is valid
// when some anagram of it is.
//
// A .kad file ("Kurnia Alpha Dawg", from wolges) is a word graph of a
// lexicon's alphagrams -- each word's letters sorted -- rather than of its
// words: CARE, RACE and ACRE are all the one entry ACER. Asking whether some
// anagram of a word is valid is then a single walk: count the letters, and
// follow them through the graph in ascending order. word-golib's
// kwg.Lexicon answers the same question from a .kwg by searching for an
// arrangement of the letters that is a word, which is correct but slower, and
// the two files are built separately.
//
// The file is byte-for-byte a DAWG-only KWG, one little-endian uint32 per
// node, so word-golib loads it. The one structural difference is the root: a
// .kwg keeps a GADDAG root at node 1, while a .kad's DAWG root is node 0's
// arc, so kwg.KWG.GetRootNodeIndex must not be used on one.
//
// This depends only on word-golib, like xwordgame itself, so it outlives
// macondo. The walk follows wolges' and magpie's (src/ent/kwg_alpha.h).
package kad

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/domino14/word-golib/cache"
	wglconfig "github.com/domino14/word-golib/config"
	"github.com/domino14/word-golib/kwg"
	"github.com/domino14/word-golib/tilemapping"
)

// Extension is a .kad file's extension.
const Extension = ".kad"

// cacheKeyPrefix keeps alpha DAWGs apart from the .kwg of the same lexicon in
// word-golib's global object cache. macondo uses the same prefix and key for
// the same file, so a process running both keeps one copy.
const cacheKeyPrefix = "kad:"

// Lexicon answers xwordgame's word checks from a .kad. HasWord and HasAnagram
// are the same question, because the graph holds no spellings.
type Lexicon struct {
	k          *kwg.KWG
	numLetters int
}

// New wraps an alpha DAWG already loaded.
func New(k *kwg.KWG) *Lexicon {
	return &Lexicon{k: k, numLetters: int(k.GetAlphabet().NumLetters())}
}

// Path is where the .kad for lexicon lives under cfg's data path, beside the
// lexicon's .kwg.
func Path(cfg *wglconfig.Config, lexicon string) string {
	return filepath.Join(cfg.DataPath, "lexica", "gaddag", cfg.KWGPathPrefix, lexicon+Extension)
}

// Get returns the .kad lexicon for the named lexicon, loading it on first use
// and sharing it afterwards; the graph is read-only, so it is safe across
// goroutines. dist names the letter distribution, as for kwg.GetKWG; empty
// guesses it from the lexicon's name.
//
// It only reads the data directory, never downloads.
func Get(cfg *wglconfig.Config, lexicon, dist string) (*Lexicon, error) {
	key := cacheKeyPrefix + lexicon
	if dist != "" {
		key += ":" + strings.ToLower(dist)
	}
	obj, err := cache.Load(cfg, key, func(cfg *wglconfig.Config, _ string) (any, error) {
		path := Path(cfg, lexicon)
		if _, err := os.Stat(path); err != nil {
			return nil, fmt.Errorf("kad: no WordSmog lexicon for %s: %w", lexicon, err)
		}
		var opts []kwg.LoadOption
		if dist != "" {
			opts = append(opts, kwg.WithDistribution(dist))
		}
		return kwg.LoadKWG(cfg, path, opts...)
	})
	if err != nil {
		return nil, err
	}
	k, ok := obj.(*kwg.KWG)
	if !ok {
		return nil, errors.New("kad: cached object is not a word graph")
	}
	return New(k), nil
}

// Name is the lexicon's name.
func (l *Lexicon) Name() string {
	return l.k.LexiconName()
}

// HasWord reports whether some anagram of word is in the lexicon. A word of
// fewer than two letters never is.
//
// The letters are expected to be designated: a blank counts as the letter it
// was played as. An undesignated blank, or a tile outside the alphabet, makes
// the word invalid.
func (l *Lexicon) HasWord(word tilemapping.MachineWord) bool {
	if len(word) < 2 {
		return false
	}
	var t tally
	for _, ml := range word {
		u := int(ml.Unblank())
		if u == 0 || u >= l.numLetters {
			return false
		}
		t[u]++
	}
	return l.accepts(&t)
}

// HasAnagram is HasWord: in an alpha DAWG they are the same question.
func (l *Lexicon) HasAnagram(word tilemapping.MachineWord) bool {
	return l.HasWord(word)
}

// tally counts tiles by letter. Index 0, the blank, is never used: HasWord
// refuses undesignated blanks.
type tally [tilemapping.MaxAlphabetSize + 1]uint8

// accepts walks the tallied letters through the graph in ascending order and
// reports whether they end on an accepting node. Entries are sorted and
// sibling lists are in ascending tile order, so there is exactly one path to
// try.
func (l *Lexicon) accepts(t *tally) bool {
	nodes := l.k.Nodes()
	// Node 0 is the root pointer; seek follows its arc to the root's children.
	var nodeIdx uint32
	for letter := 1; letter < l.numLetters; letter++ {
		for range t[letter] {
			nodeIdx = seek(nodes, nodeIdx, uint8(letter))
			if nodeIdx == 0 {
				return false
			}
		}
	}
	return nodeIdx != 0 && nodes[nodeIdx]&kwg.KWGNodeAcceptsBit != 0
}

// seek follows nodeIdx's arc to its children and returns the index of the
// child holding tile, or 0 when there is none.
func seek(nodes []uint32, nodeIdx uint32, tile uint8) uint32 {
	child := nodes[nodeIdx] & kwg.KWGNodeArcMask
	if child == 0 {
		return 0
	}
	for {
		node := nodes[child]
		if uint8(node>>kwg.KWGNodeTileShift) == tile {
			return child
		}
		if node&kwg.KWGNodeIsEndBit != 0 {
			return 0
		}
		child++
	}
}
