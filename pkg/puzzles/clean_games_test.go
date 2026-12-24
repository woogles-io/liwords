package puzzles

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/domino14/macondo/gcgio"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/gameplay"
	"github.com/woogles-io/liwords/pkg/gamestats"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
	pb "github.com/woogles-io/liwords/rpc/api/proto/puzzle_service"
)

// Games by ID, newest (highest) first: c is clean, p has a phony left on the
// board, x one challenged off.
type cleanGames struct {
	gameplay.GameStore
	PuzzleStore
	t       *testing.T
	kinds   string // of games len(kinds), len(kinds)-1, ... 1
	queries int
}

func (c *cleanGames) GetPotentialPuzzleGames(_ context.Context, _, _ time.Time, beforeID int32, limit int,
	_ string, _ bool) ([]models.GetPotentialPuzzleGamesRow, error) {
	c.queries++
	var out []models.GetPotentialPuzzleGamesRow
	for i := range c.kinds {
		if id := int32(len(c.kinds) - i); id < beforeID && len(out) < limit {
			out = append(out, models.GetPotentialPuzzleGamesRow{ID: id, Uuid: pgtype.Text{String: string(c.kinds[i]), Valid: true}})
		}
	}
	return out, nil
}

func (c *cleanGames) Get(_ context.Context, kind string) (*entity.Game, error) {
	file := map[string]string{"c": "all_triple_letters_covered", "p": cleanFixtures.phony, "x": cleanFixtures.challenged}[kind]
	h, err := gcgio.ParseGCG(DefaultConfig.MacondoConfig(), "../gamestats/testdata/"+file+".gcg")
	if err != nil {
		c.t.Fatal(err)
	}
	g := &entity.Game{GameReq: &entity.GameRequest{GameRequest: &ipc.GameRequest{Lexicon: "CSW19",
		Rules: &ipc.GameRules{BoardLayoutName: entity.CrosswordGame, LetterDistributionName: "english", VariantName: "classic"}}}}
	g.SetHistory(h)
	return g, nil
}

func (c *cleanGames) Unload(context.Context, string) {}

// Fixtures whose only phonies stayed on, and whose only ones came off
// (pkg/gamestats/testdata/old_stats.json).
var cleanFixtures = struct{ phony, challenged string }{"josh_nationals_round_1", "all_triple_words_covered"}

func TestEachCleanGame(t *testing.T) {
	defer func(n int) { maxPuzzleGamePage = n }(maxPuzzleGamePage)
	maxPuzzleGamePage = 3
	lex := gamestats.LoadLexicon(DefaultConfig.WGLConfig(), "CSW19", "classic")
	for _, tc := range []struct {
		name          string
		kinds         string
		limit         int32
		stopAt        int // use returns true at this one
		used, queries int
		fulfilled     bool
	}{
		{"phonies are passed over and don't count", "pcxcpccx", 3, 0, 3, 2, false},
		{"a limit under a page", "ppcc", 1, 0, 1, 3, false},
		{"runs out", "cpxc", math.MaxInt32, 0, 2, 2, false},
		{"stops when fulfilled", "ccccc", 100, 2, 2, 1, true},
		{"none", "", 100, 0, 0, 1, false},
		{"no limit given", "ccc", 0, 0, 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			is := is.New(t)
			c := &cleanGames{t: t, kinds: tc.kinds}
			used := 0
			done, err := eachCleanGame(context.Background(), DefaultConfig.WGLConfig(), c, c,
				&pb.PuzzleGenerationJobRequest{GameConsiderationLimit: tc.limit, Lexicon: "CSW19"},
				time.Time{}, time.Time{}, lex, func(g *entity.Game) (bool, error) {
					used++
					return used == tc.stopAt, nil
				})
			is.NoErr(err)
			is.Equal(done, tc.fulfilled)
			is.Equal(used, tc.used)
			is.Equal(c.queries, tc.queries)
			is.True(used <= strings.Count(tc.kinds, "c"))
		})
	}
}
