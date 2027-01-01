package kad

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/domino14/word-golib/config"
	"github.com/domino14/word-golib/kwg"
	"github.com/domino14/word-golib/tilemapping"
	"github.com/rs/zerolog"
)

func TestMain(m *testing.M) {
	zerolog.SetGlobalLevel(zerolog.WarnLevel)
	os.Exit(m.Run())
}

func testConfig() *config.Config {
	p := os.Getenv("MACONDO_DATA_PATH")
	if p == "" {
		p = filepath.Join("..", "..", "..", "data")
	}
	return &config.Config{DataPath: p}
}

// representative is one lexicon per language but Polish (whose 2.9 million
// words would dominate the run), checked on every run. Checking
// all of them takes minutes under the race detector, which CI uses, and the
// files only change when a lexicon is added: set KAD_ALL_LEXICONS=1 then to
// check every lexicon on disk.
var representative = map[string]bool{
	"CSW24": true, "NWL23": true, "FRA24": true, "RD29": true, "DISC2": true,
	"FILE2017": true, "NSF26": true, "SLV26": true,
}

// lexiconsWithBoth lists the lexicons to check that have both a .kwg and a
// .kad on disk. The word graphs are not in git; CI restores them, and without
// them these tests skip.
func lexiconsWithBoth(t *testing.T, cfg *config.Config) []string {
	t.Helper()
	kads, _ := filepath.Glob(filepath.Join(cfg.DataPath, "lexica", "gaddag", "*"+Extension))
	var names []string
	for _, p := range kads {
		name := strings.TrimSuffix(filepath.Base(p), Extension)
		if !representative[name] && os.Getenv("KAD_ALL_LEXICONS") == "" {
			continue
		}
		if _, err := os.Stat(strings.TrimSuffix(p, Extension) + ".kwg"); err == nil {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		t.Skip("no lexicon has both a .kwg and a .kad under", cfg.DataPath)
	}
	return names
}

// entries lists every entry of a DAWG whose root is node 0's arc -- a .kad's
// root, and the DAWG half of a .kwg.
func entries(k *kwg.KWG) []tilemapping.MachineWord {
	var out []tilemapping.MachineWord
	var walk func(arc uint32, prefix tilemapping.MachineWord)
	walk = func(arc uint32, prefix tilemapping.MachineWord) {
		if arc == 0 {
			return
		}
		for i := arc; ; i++ {
			w := append(slices.Clone(prefix), tilemapping.MachineLetter(k.Tile(i)))
			if k.Accepts(i) {
				out = append(out, w)
			}
			walk(k.ArcIndex(i), w)
			if k.IsEnd(i) {
				return
			}
		}
	}
	walk(k.ArcIndex(0), nil)
	return out
}

func sorted(w tilemapping.MachineWord) string {
	b := []byte(string(w))
	slices.Sort(b)
	return string(b)
}

// The .kad must hold exactly the alphagrams of the .kwg's words: every word's
// sorted letters, and nothing else. This is the whole question of whether the
// two files agree, answered without the slow anagram search.
func TestKADMatchesKWG(t *testing.T) {
	cfg := testConfig()
	for _, name := range lexiconsWithBoth(t, cfg) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			words, err := kwg.GetKWG(cfg, name)
			if err != nil {
				t.Fatal(err)
			}
			lex, err := Get(cfg, name, "")
			if err != nil {
				t.Fatal(err)
			}

			wordList := entries(words)
			want := map[string]bool{}
			for _, w := range wordList {
				if len(w) >= 2 {
					want[sorted(w)] = true
				}
			}
			got := map[string]bool{}
			for _, e := range entries(lex.k) {
				if len(e) >= 2 {
					got[string(e)] = true
				}
			}
			alph := words.GetAlphabet()
			show := func(s string) string { return tilemapping.MachineWord(s).UserVisible(alph) }
			var missing, extra []string
			for a := range want {
				if !got[a] {
					missing = append(missing, show(a))
				}
			}
			for a := range got {
				if !want[a] {
					extra = append(extra, show(a))
				}
			}
			if len(missing)+len(extra) > 0 {
				slices.Sort(missing)
				slices.Sort(extra)
				t.Errorf("%d alphagrams of words missing from the .kad (first %v), %d .kad entries that are no word's (first %v)",
					len(missing), missing[:min(len(missing), 10)], len(extra), extra[:min(len(extra), 10)])
			}
			t.Logf("%d words, %d alphagrams, %d kad entries", len(wordList), len(want), len(got))
			if len(want) == 0 {
				t.Fatal("no words read from the .kwg")
			}
		})
	}
}

// HasWord against word-golib's anagram search over the .kwg, on real words in
// shuffled order (all true) and on words with one letter changed (mostly
// false). This checks the walk, where TestKADMatchesKWG checks the file.
func TestHasWordAgreesWithKWGAnagrammer(t *testing.T) {
	cfg := testConfig()
	const perLexicon = 3000
	for _, name := range lexiconsWithBoth(t, cfg) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			k, err := kwg.GetKWG(cfg, name)
			if err != nil {
				t.Fatal(err)
			}
			oracle := kwg.Lexicon{KWG: *k}
			lex, err := Get(cfg, name, "")
			if err != nil {
				t.Fatal(err)
			}
			numLetters := int(k.GetAlphabet().NumLetters())
			rng := rand.New(rand.NewPCG(1, uint64(len(name))))

			words := entries(k)
			trues, falses := 0, 0
			for range perLexicon {
				w := slices.Clone(words[rng.IntN(len(words))])
				rng.Shuffle(len(w), func(i, j int) { w[i], w[j] = w[j], w[i] })
				if len(w) >= 2 && !lex.HasWord(w) {
					t.Errorf("%s: a shuffled word is not valid", w.UserVisible(k.GetAlphabet()))
				}
				w[rng.IntN(len(w))] = tilemapping.MachineLetter(1 + rng.IntN(numLetters-1))
				want := len(w) >= 2 && oracle.HasAnagram(w)
				if got := lex.HasWord(w); got != want {
					t.Errorf("%s: kad says %v, the kwg anagrammer %v", w.UserVisible(k.GetAlphabet()), got, want)
				}
				if want {
					trues++
				} else {
					falses++
				}
			}
			if falses == 0 {
				t.Error("no mutated word was invalid; the test checks nothing")
			}
		})
	}
}

func TestHasWordEdges(t *testing.T) {
	cfg := testConfig()
	lex, err := Get(cfg, "NWL23", "english")
	if err != nil {
		t.Skip("NWL23.kad not on disk:", err)
	}
	alph := lex.k.GetAlphabet()
	mw := func(s string) tilemapping.MachineWord {
		w, err := tilemapping.ToMachineWord(s, alph)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	for _, c := range []struct {
		word tilemapping.MachineWord
		want bool
	}{
		{mw("CARE"), true},
		{mw("ECAR"), true}, // an anagram of a word
		{mw("RACEE"), false},
		{mw("A"), false}, // one letter is never a word
		{mw("Qi"), true}, // a designated blank counts as its letter
		{tilemapping.MachineWord{0, mw("A")[0]}, false},  // an undesignated blank
		{tilemapping.MachineWord{60, mw("A")[0]}, false}, // outside the alphabet
	} {
		if got := lex.HasWord(c.word); got != c.want {
			t.Errorf("%v: got %v, want %v", c.word, got, c.want)
		}
		if lex.HasAnagram(c.word) != lex.HasWord(c.word) {
			t.Errorf("%v: HasAnagram and HasWord differ", c.word)
		}
	}
}
