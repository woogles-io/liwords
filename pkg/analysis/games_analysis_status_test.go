package analysis_test

import (
	"context"
	"sort"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/matryer/is"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/woogles-io/liwords/pkg/analysis"
	pb "github.com/woogles-io/liwords/rpc/api/proto/analysis_service"
)

// TestGamesAnalysisStatusMistakeIndexes covers the mistake indexes that
// GetGamesAnalysisStatus returns alongside the analyzed game ids.
func TestGamesAnalysisStatusMistakeIndexes(t *testing.T) {
	is := is.New(t)
	ctx := context.Background()

	pool, queries := setupTestDB(t)
	defer pool.Close()
	createTestUsers(t, pool)

	reanalyzed := uuid.New().String()
	oneSided := uuid.New().String()
	pending := uuid.New().String()
	unknown := uuid.New().String()

	// A reanalysis adds a job; the latest completed one counts. A perfect
	// game's 0 is reported, not dropped.
	completeAnalysis(t, ctx, queries, reanalyzed, analysisResult(3, 4))
	completeAnalysis(t, ctx, queries, reanalyzed, analysisResult(1.5, 0))
	// A result with one player's summary leaves the other's index absent.
	completeAnalysis(t, ctx, queries, oneSided, &macondopb.GameAnalysisResult{
		AnalysisVersion: 2,
		PlayerSummaries: []*macondopb.PlayerSummary{{PlayerName: "testuser1", MistakeIndex: 2.2}},
	})
	// Enqueued last, so claimAndComplete above never picks it up.
	is.NoErr(analysis.EnqueueGameForAnalysis(ctx, queries, pending, 0))

	s := analysis.NewAnalysisService(nil, nil, queries, pool)
	resp, err := s.GetGamesAnalysisStatus(ctx, connect.NewRequest(&pb.GetGamesAnalysisStatusRequest{
		GameIds: []string{reanalyzed, oneSided, pending, unknown},
	}))
	is.NoErr(err)

	ids := append([]string(nil), resp.Msg.AnalyzedGameIds...)
	sort.Strings(ids)
	want := []string{reanalyzed, oneSided}
	sort.Strings(want)
	is.Equal(ids, want) // each analyzed game once; pending and unknown left out

	games := map[string]*pb.GameMistakeIndexes{}
	for _, g := range resp.Msg.Games {
		games[g.GameId] = g
	}
	is.Equal(len(games), 2)

	r := games[reanalyzed]
	is.True(r.Player0MistakeIndex != nil && r.Player1MistakeIndex != nil)
	is.Equal(r.GetPlayer0MistakeIndex(), 1.5)
	is.Equal(r.GetPlayer1MistakeIndex(), float64(0))

	o := games[oneSided]
	is.True(o.Player0MistakeIndex != nil)
	is.Equal(o.GetPlayer0MistakeIndex(), 2.2)
	is.True(o.Player1MistakeIndex == nil)
}
