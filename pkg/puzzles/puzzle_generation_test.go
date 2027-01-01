package puzzles

import (
	"context"
	"testing"

	macondoconfig "github.com/domino14/macondo/config"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"google.golang.org/protobuf/proto"

	"github.com/matryer/is"
	pb "github.com/woogles-io/liwords/rpc/api/proto/puzzle_service"
)

var DefaultPuzzleGenerationJobRequest = &pb.PuzzleGenerationJobRequest{
	BotVsBot:               true,
	Lexicon:                "CSW21",
	LetterDistribution:     "english",
	SqlOffset:              0,
	GameConsiderationLimit: 1000000,
	GameCreationLimit:      100,
	Request: &macondopb.PuzzleGenerationRequest{
		Buckets: []*macondopb.PuzzleBucket{
			{
				Size:     50,
				Includes: []macondopb.PuzzleTag{macondopb.PuzzleTag_EQUITY},
				Excludes: []macondopb.PuzzleTag{},
			},
		},
	},
}

// What this checks is liwords' side of a generation job, not which turns make
// puzzles (macondo tests that): a job stops once every bucket is full, stops
// unfulfilled at its game limit, records an error, and reports what each bucket
// got. Puzzles come from bot-vs-bot games played on the engine, and every
// puzzle asked for costs games, so the buckets are small.
func TestPuzzleGeneration(t *testing.T) {
	// Bot-vs-bot generation is off (processJob): its games were stored only as
	// the history bytea, which is no longer written.
	t.Skip("bot-vs-bot puzzle generation is off")
	is := is.New(t)
	dbc, _, _ := RecreateDB()
	defer func() {
		dbc.cleanup()
	}()
	gs, ps := dbc.gs, dbc.ps
	cfg := DefaultConfig
	cfg.MacondoConfig().Set(macondoconfig.ConfigDefaultLexicon, DefaultPuzzleGenerationJobRequest.Lexicon)
	cfg.MacondoConfig().Set(macondoconfig.ConfigDefaultLetterDistribution, DefaultPuzzleGenerationJobRequest.LetterDistribution)
	ctx := context.Background()

	bucket := func(size int32, tags ...macondopb.PuzzleTag) *macondopb.PuzzleBucket {
		return &macondopb.PuzzleBucket{Size: size, Includes: tags, Excludes: []macondopb.PuzzleTag{}}
	}

	// Fulfilled: several buckets, which fill at different times, so a full
	// one has to stop taking puzzles while the others go on.
	pgrjReq := proto.Clone(DefaultPuzzleGenerationJobRequest).(*pb.PuzzleGenerationJobRequest)
	pgrjReq.GameCreationLimit = 1000
	pgrjReq.Request.Buckets = []*macondopb.PuzzleBucket{
		bucket(3, macondopb.PuzzleTag_EQUITY),
		bucket(2, macondopb.PuzzleTag_BINGO),
		bucket(1, macondopb.PuzzleTag_CEL_ONLY),
		bucket(1, macondopb.PuzzleTag_POWER_TILE),
	}
	genId, err := Generate(ctx, cfg, gs, ps, nil, pgrjReq)
	is.NoErr(err)
	_, _, _, fulfilledOption, errorStatusOption, totalPuzzles, _, breakdowns, err := GetJobInfo(ctx, ps, genId)
	is.NoErr(err)
	is.True(*fulfilledOption)
	is.Equal(errorStatusOption, nil)
	is.Equal(totalPuzzles, 7)
	got := map[int]int{}
	for _, bd := range breakdowns {
		got[bd[0]] = bd[1]
	}
	is.Equal(got, map[int]int{0: 3, 1: 2, 2: 1, 3: 1})

	// Unfulfilled: the game limit comes first.
	pgrjReq = proto.Clone(DefaultPuzzleGenerationJobRequest).(*pb.PuzzleGenerationJobRequest)
	pgrjReq.GameCreationLimit = 2
	pgrjReq.Request.Buckets = []*macondopb.PuzzleBucket{
		bucket(1000, macondopb.PuzzleTag_EQUITY),
		bucket(1000, macondopb.PuzzleTag_BINGO),
	}
	genId, err = Generate(ctx, cfg, gs, ps, nil, pgrjReq)
	is.NoErr(err)
	_, _, _, fulfilledOption, errorStatusOption, _, totalGames, _, err := GetJobInfo(ctx, ps, genId)
	is.NoErr(err)
	is.True(!*fulfilledOption)
	is.Equal(errorStatusOption, nil)
	is.Equal(totalGames, 2)

	// An error is recorded on the job.
	pgrjReq = proto.Clone(DefaultPuzzleGenerationJobRequest).(*pb.PuzzleGenerationJobRequest)
	pgrjReq.Request = nil
	genId, err = Generate(ctx, cfg, gs, ps, nil, pgrjReq)
	is.NoErr(err)
	_, _, _, fulfilledOption, errorStatusOption, totalPuzzles, totalGames, _, err = GetJobInfo(ctx, ps, genId)
	is.NoErr(err)
	is.Equal(*fulfilledOption, false)
	is.Equal(*errorStatusOption, "puzzle generation request is nil")
	is.Equal(totalGames, 0)
	is.Equal(totalPuzzles, 0)
}
