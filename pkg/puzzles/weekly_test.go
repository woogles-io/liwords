package puzzles

import (
	"context"
	"errors"
	"testing"
	"time"

	macondopuzzles "github.com/domino14/macondo/puzzles"
	"github.com/matryer/is"
	"google.golang.org/protobuf/encoding/protojson"

	pb "github.com/woogles-io/liwords/rpc/api/proto/puzzle_service"
)

// Macondo accepts every lexicon's buckets, and they ask for 60 puzzles.
func TestWeeklyPuzzleConfigs(t *testing.T) {
	for lexicon := range weeklyPuzzleConfigs {
		t.Run(lexicon, func(t *testing.T) {
			is := is.New(t)
			req, err := weeklyRequest(lexicon, time.Now())
			is.NoErr(err)
			is.NoErr(macondopuzzles.InitializePuzzleGenerationRequest(req.Request))
			total := 0
			for _, b := range req.Request.Buckets {
				total += int(b.Size)
			}
			is.Equal(total, 60)
			is.True(req.GameConsiderationLimit > 0)
			is.True(req.EquityLossTotalLimit > 0)
		})
	}
}

// Each lexicon gets a task for the week before, whatever happens to the
// others, and a second run of the same day's job asks with the same token.
func TestWeeklyJob(t *testing.T) {
	is := is.New(t)
	type started struct{ arg, token string }
	var got []started
	down := errors.New("no capacity")
	now := time.Date(2027, 1, 4, 9, 0, 3, 0, time.UTC)
	job := weeklyJob([]string{"CSW24", "KLINGON", "NWL23", "FRA24"}, func() time.Time { return now },
		func(_ context.Context, arg, token string) error {
			if token == "weekly-NWL23-2027-01-04" {
				return down
			}
			got = append(got, started{arg, token})
			return nil
		})
	err := job(context.Background())
	is.True(errors.Is(err, down))
	is.Equal(len(got), 2)
	is.Equal(got[0].token, "weekly-CSW24-2027-01-04")
	is.Equal(got[1].token, "weekly-FRA24-2027-01-04")

	req := &pb.PuzzleGenerationJobRequest{}
	is.NoErr(protojson.Unmarshal([]byte(got[0].arg), req))
	is.Equal(req.Lexicon, "CSW24")
	is.Equal(req.StartDate, "2027-01-04")
	is.Equal(req.EarliestStartDate, "2026-12-07")
	is.Equal(req.DaysPerChunk, uint32(28))
	is.True(!req.BotVsBot)

	first := got[0]
	now = now.Add(time.Minute)
	got = nil
	is.True(job(context.Background()) != nil)
	is.Equal(got[0], first)
}
