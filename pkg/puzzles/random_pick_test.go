package puzzles

import (
	"testing"

	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/common"
)

// A logged-out visitor's puzzle is as likely to be any one of the lexicon's
// valid puzzles as any other, however far apart their ids are.
func TestRandomPuzzleIsEven(t *testing.T) {
	is := is.New(t)
	dbc, _, _ := RecreateDB()
	defer dbc.cleanup()
	ctx := ctxForTests()
	lexicon := common.DefaultGameReq.Lexicon

	// Leave the first two and the last, with a gap of ids in between.
	_, err := dbc.pool.Exec(ctx, `
		UPDATE puzzles SET valid = false WHERE lexicon = $1 AND id NOT IN (
			(SELECT id FROM puzzles WHERE lexicon = $1 ORDER BY id LIMIT 2)
			UNION ALL
			(SELECT id FROM puzzles WHERE lexicon = $1 ORDER BY id DESC LIMIT 1))`, lexicon)
	is.NoErr(err)

	const picks = 600
	counts := map[string]int{}
	for range picks {
		id, _, err := GetStartPuzzleId(ctx, dbc.ps, "", lexicon)
		is.NoErr(err)
		counts[id]++
	}
	t.Log(counts)
	is.Equal(len(counts), 3)
	for _, n := range counts {
		// 200 expected; 130 is six standard deviations below.
		is.True(n > 130)
	}

	// With none left there is an error, not a puzzle that isn't valid.
	_, err = dbc.pool.Exec(ctx, `UPDATE puzzles SET valid = false WHERE lexicon = $1`, lexicon)
	is.NoErr(err)
	_, _, err = GetStartPuzzleId(ctx, dbc.ps, "", lexicon)
	is.True(err != nil)
	_, _, err = GetNextClosestRatingPuzzleId(ctx, dbc.ps, PuzzlerUUID, lexicon)
	is.True(err != nil)
}
