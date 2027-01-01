package gamestats

import (
	"errors"
	"strings"

	wglconfig "github.com/domino14/word-golib/config"
	"github.com/domino14/word-golib/tilemapping"

	"github.com/woogles-io/liwords/pkg/entity"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// OfGame is Rows for a finished game in memory, for code that needs its
// numbers now rather than from the stats database. The rows are not for
// writing there: they lack what the game itself doesn't say, such as when it
// ended and who is a bot. With a nil lex no play is a phony or not, which
// matters only to the phony columns.
func OfGame(g *entity.Game, wgl *wglconfig.Config, lex Lexicon) ([2]PlayerGame, []Turn, error) {
	if g.GameReq == nil || g.GameReq.GameRequest == nil {
		return [2]PlayerGame{}, nil, errors.New("gamestats: a game with no request")
	}
	req := g.GameReq.GameRequest
	dist, err := Distribution(wgl, req)
	if err != nil {
		return [2]PlayerGame{}, nil, err
	}
	return Rows(Game{
		UUID:      g.GameID(),
		History:   g.History(),
		Request:   req,
		Players:   [2]Player{{ID: uint32(g.PlayerDBIDs[0])}, {ID: uint32(g.PlayerDBIDs[1])}},
		EndReason: g.GameEndReason,
		Winner:    g.WinnerIdx,
		Round:     -1,
	}, dist, lex)
}

// Distribution is the letter distribution of a game's request.
func Distribution(wgl *wglconfig.Config, req *pb.GameRequest) (*tilemapping.LetterDistribution, error) {
	name := "english"
	if req.Rules != nil && req.Rules.LetterDistributionName != "" {
		name = strings.ToLower(req.Rules.LetterDistributionName)
	}
	return tilemapping.GetDistribution(wgl, name)
}
