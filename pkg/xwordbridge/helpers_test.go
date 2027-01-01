package xwordbridge

import (
	"math/rand/v2"
	"os"
	"testing"

	macondoconfig "github.com/domino14/macondo/config"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/domino14/word-golib/tilemapping"
	"github.com/rs/zerolog"

	"github.com/woogles-io/liwords/pkg/xwordgame"
)

func TestMain(m *testing.M) {
	// word-golib logs at debug on every lexicon and distribution load.
	zerolog.SetGlobalLevel(zerolog.WarnLevel)
	os.Exit(m.Run())
}

func testConfig(tb testing.TB) *macondoconfig.Config {
	tb.Helper()
	cfg := macondoconfig.DefaultConfig()
	if p := os.Getenv("MACONDO_DATA_PATH"); p != "" {
		cfg.Set(macondoconfig.ConfigDataPath, p)
	}
	return cfg
}

// classicEnglish is the configuration most tests use: CSW21 on the 15x15
// board, under DOUBLE, where words are only checked when challenged.
var classicEnglish = RulesSpec{
	Lexicon:       "CSW21",
	ChallengeRule: macondopb.ChallengeRule_DOUBLE,
}

// testRules resolves a configuration through the helper production uses.
func testRules(tb testing.TB, spec RulesSpec) *xwordgame.Rules {
	tb.Helper()
	r, err := RulesFor(testConfig(tb), spec)
	if err != nil {
		tb.Fatal(err)
	}
	return r
}

// dealtState is a game's opening position: a full bag, and both racks drawn
// from it with a seeded generator so a failure reproduces.
func dealtState(tb testing.TB, r *xwordgame.Rules, seed uint64) *xwordgame.State {
	tb.Helper()
	s, err := xwordgame.NewState(r.Layout.Dim())
	if err != nil {
		tb.Fatal(err)
	}
	if err := s.FillBag(r.LetterDistribution); err != nil {
		tb.Fatal(err)
	}
	rng := rand.New(rand.NewPCG(seed, 1))
	for p := range xwordgame.MaxPlayers {
		if _, err := s.DrawToFull(rng, p); err != nil {
			tb.Fatal(err)
		}
	}
	return s
}

func mustWord(tb testing.TB, alph *tilemapping.TileMapping, s string) tilemapping.MachineWord {
	tb.Helper()
	w, err := tilemapping.ToMachineWord(s, alph)
	if err != nil {
		tb.Fatal(err)
	}
	return w
}
