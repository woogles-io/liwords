package puzzles

import (
	macondoconfig "github.com/domino14/macondo/config"
	macondogame "github.com/domino14/macondo/game"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"google.golang.org/protobuf/proto"

	"github.com/woogles-io/liwords/pkg/cwgame/board"
	"github.com/woogles-io/liwords/pkg/entity"
)

// macondoGame rebuilds g as a macondo game, which puzzle generation analyzes.
// Games themselves no longer hold one: xwordgame plays them. It replays a copy
// of the history, so g's is left as it is.
func macondoGame(mcfg *macondoconfig.Config, g *entity.Game) (*macondogame.Game, error) {
	hist := proto.Clone(g.History()).(*macondopb.GameHistory)
	lexicon := hist.Lexicon
	if lexicon == "" {
		// Some early games' histories have no lexicon.
		lexicon = g.GameReq.Lexicon
	}
	boardLayoutName, letterDistributionName, variantName := board.CrosswordGameLayout, "english", "classic"
	if r := g.GameReq.Rules; r != nil {
		boardLayoutName, letterDistributionName, variantName = r.BoardLayoutName, r.LetterDistributionName, r.VariantName
	}
	rules, err := macondogame.NewBasicGameRules(mcfg, lexicon, boardLayoutName,
		letterDistributionName, macondogame.CrossScoreOnly, macondogame.Variant(variantName))
	if err != nil {
		return nil, err
	}
	playState, challengeRule := hist.GetPlayState(), hist.GetChallengeRule()
	// A void game's words were valid under the lexicon of its day, which may
	// have changed since (RD28 did); replaying under a challenge rule keeps a
	// word that is no longer in the lexicon from refusing the replay.
	if challengeRule == macondopb.ChallengeRule_VOID {
		hist.ChallengeRule = macondopb.ChallengeRule_SINGLE
	}
	mcg, err := macondogame.NewFromHistory(hist, rules, len(hist.Events))
	if err != nil {
		return nil, err
	}
	mcg.SetBackupMode(macondogame.InteractiveGameplayMode)
	mcg.SetPlaying(playState)
	mcg.History().ChallengeRule = challengeRule
	mcg.History().PlayState = playState
	return mcg, nil
}
