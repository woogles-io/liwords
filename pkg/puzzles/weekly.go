package puzzles

import (
	"context"
	"errors"
	"fmt"
	"time"

	macondo "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/rs/zerolog/log"
	"google.golang.org/protobuf/encoding/protojson"

	pb "github.com/woogles-io/liwords/rpc/api/proto/puzzle_service"
)

type weeklyPuzzles struct {
	letterDistribution     string
	avoidBotGames          bool
	equityLossTotalLimit   uint32
	gameConsiderationLimit int32
	buckets                []*macondo.PuzzleBucket
}

var weeklyPuzzleConfigs = map[string]weeklyPuzzles{
	// English: avoid bots, strict equity filter, CEL_ONLY buckets, high game volume.
	"CSW24": {
		letterDistribution:     "english",
		avoidBotGames:          true,
		equityLossTotalLimit:   150,
		gameConsiderationLimit: 10000,
		buckets:                englishBuckets(),
	},
	"NWL23": {
		letterDistribution:     "english",
		avoidBotGames:          true,
		equityLossTotalLimit:   150,
		gameConsiderationLimit: 10000,
		buckets:                englishBuckets(),
	},
	// French: include bot games (low PvP volume), very lenient equity filter, no CEL_ONLY.
	"FRA24": {
		letterDistribution:     "french",
		avoidBotGames:          false,
		equityLossTotalLimit:   300,
		gameConsiderationLimit: 20000,
		buckets:                frenchBuckets(),
	},
	// German: now avoid bots (enough PvP games), medium equity filter, no CEL_ONLY.
	// Third bucket uses excludes=[NON_BINGO] to capture power-tile / high-scoring plays.
	"RD29": {
		letterDistribution:     "german",
		avoidBotGames:          true,
		equityLossTotalLimit:   160,
		gameConsiderationLimit: 25000,
		buckets:                germanBuckets(),
	},
}

func englishBuckets() []*macondo.PuzzleBucket {
	// Proportions mirror historical runs (1000:1000:500:1000:500 = 2:2:1:2:1), scaled to 60/week.
	return []*macondo.PuzzleBucket{
		{
			Includes: []macondo.PuzzleTag{macondo.PuzzleTag_EQUITY, macondo.PuzzleTag_NON_BINGO, macondo.PuzzleTag_CEL_ONLY},
			Excludes: []macondo.PuzzleTag{macondo.PuzzleTag_POWER_TILE},
			Size:     15,
		},
		{
			Includes: []macondo.PuzzleTag{macondo.PuzzleTag_EQUITY, macondo.PuzzleTag_BINGO},
			Size:     15,
		},
		{
			Includes: []macondo.PuzzleTag{macondo.PuzzleTag_EQUITY, macondo.PuzzleTag_NON_BINGO},
			Size:     8,
		},
		{
			Includes: []macondo.PuzzleTag{macondo.PuzzleTag_EQUITY, macondo.PuzzleTag_BINGO, macondo.PuzzleTag_CEL_ONLY},
			Size:     15,
		},
		{
			Includes: []macondo.PuzzleTag{macondo.PuzzleTag_EQUITY, macondo.PuzzleTag_CEL_ONLY, macondo.PuzzleTag_NON_BINGO},
			Size:     7,
		},
	}
}

func frenchBuckets() []*macondo.PuzzleBucket {
	// Proportions mirror historical runs (750:1000:250 = 3:4:1), scaled to 60/week.
	return []*macondo.PuzzleBucket{
		{
			Includes: []macondo.PuzzleTag{macondo.PuzzleTag_EQUITY, macondo.PuzzleTag_NON_BINGO},
			Excludes: []macondo.PuzzleTag{macondo.PuzzleTag_POWER_TILE},
			Size:     22,
		},
		{
			Includes: []macondo.PuzzleTag{macondo.PuzzleTag_EQUITY, macondo.PuzzleTag_BINGO},
			Size:     30,
		},
		{
			Includes: []macondo.PuzzleTag{macondo.PuzzleTag_EQUITY, macondo.PuzzleTag_NON_BINGO},
			Size:     8,
		},
	}
}

func germanBuckets() []*macondo.PuzzleBucket {
	// Proportions mirror historical runs (750:1000:250 = 3:4:1), scaled to 60/week.
	// Third bucket excludes NON_BINGO (not the same as BINGO — also captures power-tile plays).
	return []*macondo.PuzzleBucket{
		{
			Includes: []macondo.PuzzleTag{macondo.PuzzleTag_EQUITY, macondo.PuzzleTag_NON_BINGO},
			Excludes: []macondo.PuzzleTag{macondo.PuzzleTag_POWER_TILE},
			Size:     22,
		},
		{
			Includes: []macondo.PuzzleTag{macondo.PuzzleTag_EQUITY, macondo.PuzzleTag_BINGO},
			Size:     30,
		},
		{
			Includes: []macondo.PuzzleTag{macondo.PuzzleTag_EQUITY},
			Excludes: []macondo.PuzzleTag{macondo.PuzzleTag_NON_BINGO},
			Size:     8,
		},
	}
}

// weeklyDays is how many days of games, by when they were created, a weekly run
// takes puzzles from. It is more than a week because a league season's games are
// all created on its first day and have two weeks to be finished: with 7 days,
// one not done by the first Monday would never be looked at. A game that
// has a puzzle isn't used again.
const weeklyDays = 28

// weeklyRequest asks for lexicon's puzzles from the weeklyDays days of games
// before the UTC day now is in.
func weeklyRequest(lexicon string, now time.Time) (*pb.PuzzleGenerationJobRequest, error) {
	cfg, ok := weeklyPuzzleConfigs[lexicon]
	if !ok {
		return nil, fmt.Errorf("no weekly puzzle settings for lexicon %q", lexicon)
	}
	now = now.UTC()
	return &pb.PuzzleGenerationJobRequest{
		Lexicon:                lexicon,
		LetterDistribution:     cfg.letterDistribution,
		AvoidBotGames:          cfg.avoidBotGames,
		StartDate:              now.Format(time.DateOnly),
		DaysPerChunk:           weeklyDays,
		EarliestStartDate:      now.AddDate(0, 0, -weeklyDays).Format(time.DateOnly),
		GameConsiderationLimit: cfg.gameConsiderationLimit,
		EquityLossTotalLimit:   cfg.equityLossTotalLimit,
		Request:                &macondo.PuzzleGenerationRequest{Buckets: cfg.buckets},
	}, nil
}

// WeeklyJob starts one puzzle generation task for each of lexica, on the
// last weeks' games. One lexicon failing to start doesn't stop the others.
func WeeklyJob(lexica []string, task ECSTask) func(context.Context) error {
	return weeklyJob(lexica, time.Now, func(ctx context.Context, arg, token string) error {
		return invokeECSPuzzleGen(ctx, arg, token, task)
	})
}

func weeklyJob(lexica []string, now func() time.Time, start func(ctx context.Context, arg, token string) error) func(context.Context) error {
	return func(ctx context.Context) error {
		var errs []error
		for _, lexicon := range lexica {
			req, err := weeklyRequest(lexicon, now())
			if err != nil {
				errs = append(errs, err)
				continue
			}
			arg, err := protojson.Marshal(req)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", lexicon, err))
				continue
			}
			// A run cut off by a deploy is run again from the start; with
			// the same token, ECS doesn't start the same task twice.
			if err := start(ctx, string(arg), "weekly-"+lexicon+"-"+req.StartDate); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", lexicon, err))
				continue
			}
			log.Info().Str("lexicon", lexicon).Str("from", req.EarliestStartDate).Str("to", req.StartDate).
				Msg("weekly-puzzles-started")
		}
		return errors.Join(errs...)
	}
}
