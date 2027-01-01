package entity

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestRatingPool(t *testing.T) {
	for lex, want := range map[string]string{
		"NWL23":    "NWL18",
		"NWL18":    "NWL18",
		"CSW24":    "CSW19",
		"CSW24X":   "CSW19",
		"NSWL20":   "NSWL20",
		"NSWL23":   "NSWL20",
		"ECWL":     "ECWL",
		"NSF26":    "NSF21",
		"RD29":     "RD28",
		"FRA24":    "FRA20",
		"DISC2":    "DISC",
		"OSPS52":   "OSPS",
		"FILE2017": "FILE",
		"SLV26":    "SLV",
		"OSPD6":    "OSPD6", // an old lexicon of its own
	} {
		if got := RatingPool(lex); got != want {
			t.Errorf("RatingPool(%s) = %s, want %s", lex, got, want)
		}
	}
	if got := ToVariantKey("NSWL23", "classic", TCRegular); got != "NSWL20.classic.regular" {
		t.Errorf("ToVariantKey = %s", got)
	}
}

// A lexicon that matched no family would start a pool of its own with every
// new edition, splitting the family's players.
func TestRatingPoolsCoverNewGameLexica(t *testing.T) {
	for _, lex := range AllowedNewGameLexica {
		found := false
		for _, f := range RatingPools {
			found = found || strings.HasPrefix(lex, f.Prefix)
		}
		if !found {
			t.Errorf("%s matches no family in RatingPools", lex)
		}
	}
}

// RatingPool takes the first prefix that matches, so no prefix may start
// another one.
func TestRatingPoolsDontOverlap(t *testing.T) {
	for i, a := range RatingPools {
		for j, b := range RatingPools {
			if i != j && strings.HasPrefix(b.Prefix, a.Prefix) {
				t.Errorf("prefix %s also matches %s", a.Prefix, b.Prefix)
			}
		}
	}
}

// The frontend looks up a player's rating by pool name, so its copy of the
// table must match.
func TestRatingPoolsMatchFrontend(t *testing.T) {
	src, err := os.ReadFile("../../liwords-ui/src/shared/lexica.ts")
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile(`(?s)const ratingPools[^=]*= \[(.*?)\n\];`).FindSubmatch(src)
	if block == nil {
		t.Fatal("ratingPools not found in lexica.ts")
	}
	var got []string
	for _, m := range regexp.MustCompile(`\["(\w+)", "(\w+)"\]`).FindAllSubmatch(block[1], -1) {
		got = append(got, string(m[1])+"="+string(m[2]))
	}
	var want []string
	for _, f := range RatingPools {
		want = append(want, f.Prefix+"="+f.Pool)
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("lexica.ts ratingPools:\n  %s\nwant (pkg/entity/ratings.go):\n  %s", strings.Join(got, " "), strings.Join(want, " "))
	}
}
