package puzzles

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/common"
	"github.com/woogles-io/liwords/pkg/entity"
	gamestore "github.com/woogles-io/liwords/pkg/stores/game"
	"github.com/woogles-io/liwords/pkg/stores/models"
	pb "github.com/woogles-io/liwords/rpc/api/proto/puzzle_service"
)

// A whole job on players' games, as the weekly one runs: the games come from
// S3, and only those in the job's dates and lexicon are used.
func TestGenerateFromRealGames(t *testing.T) {
	is := is.New(t)
	dbc, _, _ := RecreateDB()
	defer dbc.cleanup()
	ctx := ctxForTests()
	dbc.gs.(*gamestore.DBStore).SetHistoryFetcher(dbc.archive)

	// The fixture's games without their puzzles, the last few too old.
	_, err := dbc.pool.Exec(ctx, `TRUNCATE puzzles CASCADE`)
	is.NoErr(err)
	_, err = dbc.pool.Exec(ctx, `UPDATE games SET created_at = NOW() - INTERVAL '3 days',
		player0_id = (SELECT min(id) FROM users), player1_id = (SELECT max(id) FROM users)`)
	is.NoErr(err)
	_, err = dbc.pool.Exec(ctx, `UPDATE games SET created_at = NOW() - INTERVAL '20 days'
		WHERE id IN (SELECT id FROM games WHERE game_request->>'lexicon' = $1 ORDER BY id DESC LIMIT 3)`, common.DefaultLexicon)
	is.NoErr(err)

	now := time.Now().UTC()
	request := func(size int32) *pb.PuzzleGenerationJobRequest {
		return &pb.PuzzleGenerationJobRequest{
			Lexicon: common.DefaultLexicon, LetterDistribution: "english", AvoidBotGames: true,
			StartDate: now.Format(time.DateOnly), EarliestStartDate: now.AddDate(0, 0, -7).Format(time.DateOnly),
			DaysPerChunk: 7, GameConsiderationLimit: 1000, EquityLossTotalLimit: 1000,
			Request: &macondopb.PuzzleGenerationRequest{Buckets: []*macondopb.PuzzleBucket{
				{Size: size, Includes: []macondopb.PuzzleTag{macondopb.PuzzleTag_EQUITY}}}},
		}
	}

	genID, err := Generate(ctx, DefaultConfig, dbc.gs, dbc.ps, request(2))
	is.NoErr(err)
	_, _, _, fulfilled, status, total, _, _, err := GetJobInfo(ctx, dbc.ps, genID)
	is.NoErr(err)
	is.True(status == nil)
	is.True(*fulfilled)
	is.Equal(total, 2)

	// More than the week has: it stops at the week's start.
	genID, err = Generate(ctx, DefaultConfig, dbc.gs, dbc.ps, request(10000))
	is.NoErr(err)
	_, _, _, fulfilled, status, total, _, _, err = GetJobInfo(ctx, dbc.ps, genID)
	is.NoErr(err)
	is.True(!*fulfilled)
	is.Equal(*status, "ran out of games")
	is.True(total > 0)
	var wrong int
	is.NoErr(dbc.pool.QueryRow(ctx, `SELECT count(*) FROM puzzles p JOIN games g ON g.id = p.game_id
		WHERE g.created_at < NOW() - INTERVAL '10 days' OR g.game_request->>'lexicon' <> $1`, common.DefaultLexicon).Scan(&wrong))
	is.Equal(wrong, 0)
}

// Pages follow on from each other: every game once, whatever the page size.
func TestPotentialPuzzleGamesPages(t *testing.T) {
	is := is.New(t)
	dbc, _, _ := RecreateDB()
	defer dbc.cleanup()
	ctx := ctxForTests()
	_, err := dbc.pool.Exec(ctx, `TRUNCATE puzzles CASCADE`)
	is.NoErr(err)
	_, err = dbc.pool.Exec(ctx, `UPDATE games SET created_at = NOW()`)
	is.NoErr(err)
	from, to := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	sorted := func(ids []pgtype.Text) []string {
		var out []string
		for _, id := range ids {
			out = append(out, id.String)
		}
		slices.Sort(out)
		return out
	}
	for _, avoidBots := range []bool{false, true} {
		all, err := dbc.ps.GetPotentialPuzzleGames(ctx, from, to, "1", "", 1000, common.DefaultLexicon, avoidBots)
		is.NoErr(err)
		is.True(len(all) > 3)
		// Another job has the same games in another order.
		reordered := false
		for seed := 2; seed < 10; seed++ {
			other, err := dbc.ps.GetPotentialPuzzleGames(ctx, from, to, strconv.Itoa(seed), "", 1000, common.DefaultLexicon, avoidBots)
			is.NoErr(err)
			is.Equal(sorted(other), sorted(all))
			reordered = reordered || !slices.Equal(other, all)
		}
		is.True(reordered)
		var paged []pgtype.Text
		after := ""
		for {
			page, err := dbc.ps.GetPotentialPuzzleGames(ctx, from, to, "1", after, 2, common.DefaultLexicon, avoidBots)
			is.NoErr(err)
			paged = append(paged, page...)
			if len(page) < 2 {
				break
			}
			after = page[1].String
		}
		is.Equal(paged, all)
	}
}

// What a puzzle's tags and answer give away is sent only once the player has
// finished it, and the answer then only when asked for.
func TestPuzzleSpoilers(t *testing.T) {
	is := is.New(t)
	dbc, _, _ := RecreateDB()
	defer dbc.cleanup()
	ctx := apiserver.PlaceInContext(ctxForTests(), &entity.Session{Username: "Puzzler", UserUUID: PuzzlerUUID})
	svc := NewPuzzleService(dbc.ps, dbc.us, "", ECSTask{}, models.New(dbc.pool))

	id, _, err := GetNextPuzzleId(ctx, dbc.ps, PuzzlerUUID, common.DefaultLexicon)
	is.NoErr(err)
	get := func(include bool) *pb.PuzzleResponse {
		t.Helper()
		resp, err := svc.GetPuzzle(ctx, connect.NewRequest(&pb.PuzzleRequest{PuzzleId: id, IncludeSolution: include}))
		is.NoErr(err)
		return resp.Msg
	}
	for _, include := range []bool{false, true} {
		p := get(include)
		is.Equal(p.CategoryTags, []string{"EQUITY"})
		is.Equal(len(p.DescriptiveTags), 0)
		is.True(p.Answer.CorrectAnswer == nil)
		is.Equal(p.Answer.GameId, "")
	}

	sub, err := svc.SubmitAnswer(ctx, connect.NewRequest(&pb.SubmissionRequest{PuzzleId: id, ShowSolution: true}))
	is.NoErr(err)
	is.True(len(sub.Msg.DescriptiveTags) > 0)
	is.True(!strings.Contains(strings.Join(sub.Msg.DescriptiveTags, ","), "EQUITY"))

	p := get(false)
	is.Equal(p.Answer.Status, pb.PuzzleStatus_INCORRECT)
	is.Equal(p.DescriptiveTags, sub.Msg.DescriptiveTags)
	is.True(p.Answer.CorrectAnswer == nil)
	is.Equal(p.Answer.GameId, "")
	p = get(true)
	is.True(p.Answer.CorrectAnswer != nil)
	is.True(p.Answer.GameId != "")
}
