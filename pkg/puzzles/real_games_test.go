package puzzles

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/jackc/pgx/v5"
	"github.com/lithammer/shortuuid/v4"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/common"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores/clickhouse"
	gamestore "github.com/woogles-io/liwords/pkg/stores/game"
	"github.com/woogles-io/liwords/pkg/stores/models"
	pb "github.com/woogles-io/liwords/rpc/api/proto/puzzle_service"
)

// testStats is an empty stats database.
func testStats(t *testing.T) *clickhouse.DB {
	t.Helper()
	addr := os.Getenv("TEST_CLICKHOUSE_ADDR")
	if addr == "" {
		t.Fatal("TEST_CLICKHOUSE_ADDR is not set (docker compose up -d clickhouse; localhost:19000)")
	}
	ctx := context.Background()
	open := func(name string) *clickhouse.DB {
		db, err := clickhouse.Open(ctx, clickhouse.Config{Addr: addr, Database: name, User: "default"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return db
	}
	admin := open("default")
	name := "puzzles_test_" + shortuuid.New()[:10]
	if err := admin.Exec(ctx, fmt.Sprintf("CREATE DATABASE `%s`", name)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Exec(context.Background(), fmt.Sprintf("DROP DATABASE `%s` SYNC", name)) })
	db := open(name)
	if _, err := clickhouse.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	return db
}

type statsGame struct {
	uuid, lexicon, variant string
	ended                  time.Time
	bot                    bool   // the second player
	phonies                [2]int // each player's
}

func addStats(t *testing.T, db *clickhouse.DB, games ...statsGame) {
	t.Helper()
	for _, g := range games {
		for p := range 2 {
			if err := db.Exec(context.Background(), `INSERT INTO player_games
				(user_id, opponent_id, ended_at, game_uuid, lexicon, variant, is_bot, opponent_is_bot, phonies_played)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				p+1, 2-p, g.ended, g.uuid, g.lexicon, g.variant, g.bot && p == 1, g.bot && p == 0, g.phonies[p]); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// A whole job on players' games, as the weekly one runs: the stats database
// says which, and they come from S3.
func TestGenerateFromRealGames(t *testing.T) {
	is := is.New(t)
	dbc, _, _ := RecreateDB()
	defer dbc.cleanup()
	ctx := ctxForTests()
	dbc.gs.(*gamestore.DBStore).SetHistoryFetcher(dbc.archive)

	// The fixture's games without their puzzles, the last few too old.
	_, err := dbc.pool.Exec(ctx, `TRUNCATE puzzles CASCADE`)
	is.NoErr(err)
	_, err = dbc.pool.Exec(ctx, `UPDATE games SET
		player0_id = (SELECT min(id) FROM users), player1_id = (SELECT max(id) FROM users)`)
	is.NoErr(err)
	rows, err := dbc.pool.Query(ctx, `SELECT uuid FROM games WHERE game_request->>'lexicon' = $1 ORDER BY id`, common.DefaultLexicon)
	is.NoErr(err)
	uuids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	is.NoErr(err)
	is.True(len(uuids) > 5)
	now := time.Now().UTC()
	old := uuids[len(uuids)-3:]
	stats := testStats(t)
	for _, id := range uuids {
		ended := now.AddDate(0, 0, -3)
		if slices.Contains(old, id) {
			ended = now.AddDate(0, 0, -20)
		}
		addStats(t, stats, statsGame{uuid: id, lexicon: common.DefaultLexicon, variant: "classic", ended: ended})
	}

	request := func(size int32) *pb.PuzzleGenerationJobRequest {
		return &pb.PuzzleGenerationJobRequest{
			Lexicon: common.DefaultLexicon, LetterDistribution: "english", AvoidBotGames: true,
			StartDate: now.Format(time.DateOnly), EarliestStartDate: now.AddDate(0, 0, -7).Format(time.DateOnly),
			GameConsiderationLimit: 1000, EquityLossTotalLimit: 1000,
			Request: &macondopb.PuzzleGenerationRequest{Buckets: []*macondopb.PuzzleBucket{
				{Size: size, Includes: []macondopb.PuzzleTag{macondopb.PuzzleTag_EQUITY}}}},
		}
	}

	genID, err := Generate(ctx, DefaultConfig, dbc.gs, dbc.ps, StatsCandidates{stats}, request(2))
	is.NoErr(err)
	_, _, _, fulfilled, status, total, _, _, err := GetJobInfo(ctx, dbc.ps, genID)
	is.NoErr(err)
	is.True(status == nil)
	is.True(*fulfilled)
	is.Equal(total, 2)

	// More than the week has: it uses the rest of the week's games and stops.
	genID, err = Generate(ctx, DefaultConfig, dbc.gs, dbc.ps, StatsCandidates{stats}, request(10000))
	is.NoErr(err)
	_, _, _, fulfilled, status, total, _, _, err = GetJobInfo(ctx, dbc.ps, genID)
	is.NoErr(err)
	is.True(!*fulfilled)
	is.Equal(*status, "ran out of games")
	is.True(total > 0)
	var tooOld, twice int
	is.NoErr(dbc.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE g.uuid = ANY($1)) FROM puzzles p
		JOIN games g ON g.id = p.game_id`, old).Scan(&tooOld))
	is.Equal(tooOld, 0)
	// No game was used by both jobs.
	is.NoErr(dbc.pool.QueryRow(ctx, `SELECT count(*) FROM (SELECT game_id FROM puzzles GROUP BY game_id
		HAVING count(DISTINCT generation_id) > 1) x`).Scan(&twice))
	is.Equal(twice, 0)

	// With no stats database, the job's log says so.
	genID, err = Generate(ctx, DefaultConfig, dbc.gs, dbc.ps, StatsCandidates{}, request(2))
	is.NoErr(err)
	_, _, _, fulfilled, status, _, _, _, err = GetJobInfo(ctx, dbc.ps, genID)
	is.NoErr(err)
	is.True(!*fulfilled)
	is.True(strings.Contains(*status, "CLICKHOUSE_ADDR"))
}

func TestStatsCandidates(t *testing.T) {
	is := is.New(t)
	ctx := context.Background()
	stats := testStats(t)
	from, to := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)
	in := from.Add(time.Hour)
	var people []string
	for i := range 20 {
		id := fmt.Sprintf("good%02d", i)
		people = append(people, id)
		addStats(t, stats, statsGame{uuid: id, lexicon: "CSW24", variant: "classic", ended: in})
	}
	people = append(people, "atstart")
	addStats(t, stats,
		statsGame{uuid: "atstart", lexicon: "CSW24", variant: "classic", ended: from},
		statsGame{uuid: "atend", lexicon: "CSW24", variant: "classic", ended: to},
		statsGame{uuid: "before", lexicon: "CSW24", variant: "classic", ended: from.Add(-time.Second)},
		statsGame{uuid: "nwl", lexicon: "NWL23", variant: "classic", ended: in},
		statsGame{uuid: "smog", lexicon: "CSW24", variant: "wordsmog", ended: in},
		statsGame{uuid: "phony1", lexicon: "CSW24", variant: "classic", ended: in, phonies: [2]int{1, 0}},
		statsGame{uuid: "phony2", lexicon: "CSW24", variant: "classic", ended: in, phonies: [2]int{0, 1}},
		statsGame{uuid: "bot", lexicon: "CSW24", variant: "classic", ended: in, bot: true})
	slices.Sort(people)

	find := func(q CandidateQuery) []string {
		t.Helper()
		q.Lexicon, q.From, q.To = "CSW24", from, to
		ids, err := StatsCandidates{stats}.PuzzleCandidates(ctx, q)
		is.NoErr(err)
		return ids
	}
	all := find(CandidateQuery{AvoidBots: true, Seed: "1", Limit: 100})
	is.Equal(slices.Sorted(slices.Values(all)), people)
	is.Equal(slices.Sorted(slices.Values(find(CandidateQuery{Seed: "1", Limit: 100}))),
		slices.Sorted(slices.Values(append([]string{"bot"}, people...))))

	// Random, but the same for the same seed.
	is.True(!slices.Equal(all, people))
	is.Equal(find(CandidateQuery{AvoidBots: true, Seed: "1", Limit: 100}), all)
	is.True(!slices.Equal(find(CandidateQuery{AvoidBots: true, Seed: "2", Limit: 100}), all))

	// Pages follow on from each other.
	var paged []string
	for after := ""; ; after = paged[len(paged)-1] {
		page := find(CandidateQuery{AvoidBots: true, Seed: "1", After: after, Limit: 4})
		paged = append(paged, page...)
		if len(page) < 4 {
			break
		}
	}
	is.Equal(paged, all)
}

func TestJobDates(t *testing.T) {
	for _, tc := range []struct{ earliest, start, from, to, err string }{
		{"2026-12-28", "2027-01-04", "2026-12-28", "2027-01-04", ""},
		{"", "2027-01-04", "2026-01-04", "2027-01-04", ""},
		{"", "", "", "", "start_date"},
		{"Monday", "2027-01-04", "", "", "earliest_start_date"},
		{"2027-01-04", "2027-01-04", "", "", "not before"},
	} {
		t.Run(tc.earliest+" "+tc.start, func(t *testing.T) {
			is := is.New(t)
			from, to, err := jobDates(&pb.PuzzleGenerationJobRequest{StartDate: tc.start, EarliestStartDate: tc.earliest})
			if tc.err != "" {
				is.True(err != nil && strings.Contains(err.Error(), tc.err))
				return
			}
			is.NoErr(err)
			is.Equal(from.Format(time.DateOnly), tc.from)
			is.Equal(to.Format(time.DateOnly), tc.to)
		})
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
