package analysis_test

import (
	"context"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/matryer/is"
	"google.golang.org/protobuf/proto"

	"github.com/woogles-io/liwords/pkg/analysis"
	"github.com/woogles-io/liwords/pkg/entity"
	owstores "github.com/woogles-io/liwords/pkg/omgwords/stores"
	"github.com/woogles-io/liwords/pkg/stores/user"
	pb "github.com/woogles-io/liwords/rpc/api/proto/analysis_service"
	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// fakeDocs holds annotated games in memory; a game without a document is a
// native game.
type fakeDocs struct {
	mu   sync.Mutex
	docs map[string]*ipc.GameDocument
}

func (f *fakeDocs) GetDocument(_ context.Context, id string) (*ipc.GameDocument, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.docs[id]
	if !ok {
		return nil, owstores.ErrDoesNotExist
	}
	return proto.Clone(d).(*ipc.GameDocument), nil
}

func (f *fakeDocs) edit(id string, fn func(d *ipc.GameDocument)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f.docs[id])
}

// endedGames reports every game as a finished classic game, which is all
// RequestAnalysis asks of the game store.
type endedGames struct{}

func (endedGames) Get(context.Context, string) (*entity.Game, error) { return nil, nil }
func (endedGames) GetMetadata(context.Context, string) (*ipc.GameInfoResponse, error) {
	return &ipc.GameInfoResponse{GameEndReason: ipc.GameEndReason_STANDARD}, nil
}

// tenMoveGame matches fullResult: two players, ten moves alternating between
// them.
func tenMoveGame() *ipc.GameDocument {
	d := &ipc.GameDocument{
		Players: []*ipc.GameDocument_MinimalPlayerInfo{{Nickname: "Ronan"}, {Nickname: "Josh"}},
		Lexicon: "NWL23", Variant: "classic",
	}
	for i := range 10 {
		d.Events = append(d.Events, &ipc.GameEvent{
			Type: ipc.GameEvent_TILE_PLACEMENT_MOVE, PlayerIndex: uint32(i % 2),
			Position: "8D", Rack: []byte{1, 2, 3}, Score: 365,
		})
	}
	return d
}

// rebuildService swaps the fixture's service for one whose game store can
// answer RequestAnalysis.
func rebuildService(t *testing.T, f *s3Fixture) *analysis.AnalysisService {
	ustore, err := user.NewDBStore(f.pool)
	is.New(t).NoErr(err)
	svc := analysis.NewAnalysisService(ustore, endedGames{}, f.queries, f.pool)
	svc.SetResultStore(f.store)
	return svc
}

func newChangedGameFixture(t *testing.T) (*s3Fixture, *fakeDocs) {
	f := newS3Fixture(t)
	docs := &fakeDocs{docs: map[string]*ipc.GameDocument{f.gameID: tenMoveGame()}}
	f.svc = rebuildService(t, f)
	f.svc.SetGameDocumentStore(docs)
	return f, docs
}

func (f *s3Fixture) requestForce(t *testing.T) *pb.RequestAnalysisResponse {
	t.Helper()
	resp, err := f.svc.RequestAnalysis(f.worker2, connect.NewRequest(&pb.RequestAnalysisRequest{
		GameId: f.gameID, Force: true,
	}))
	is.New(t).NoErr(err)
	return resp.Msg
}

// TestEditedGameIsReportedChanged: an annotated game edited after its
// analysis is reported changed, and can then be reanalyzed by request.
func TestEditedGameIsReportedChanged(t *testing.T) {
	is := is.New(t)
	f, docs := newChangedGameFixture(t)

	claim := f.claimJob(t, f.worker1)
	is.True(!claim.NoJobs)
	jobID := uuid.MustParse(claim.JobId)
	is.True(f.job(t).GameFingerprint.Valid)
	is.True(f.submit(t, f.worker1, jobID, fullResult(3.0, 4.0)).Accepted)

	// Unchanged, and edits that don't affect the analysis.
	is.True(!f.served(t).GameChanged)
	docs.edit(f.gameID, func(d *ipc.GameDocument) { d.Events[3].Note = "hmm" })
	is.True(!f.served(t).GameChanged)
	is.Equal(f.requestForce(t).Status, pb.RequestAnalysisResponse_ALREADY_REQUESTED)

	// Renamed players: not a change, but the analysis is shown under the
	// new names, by seat.
	docs.edit(f.gameID, func(d *ipc.GameDocument) {
		d.Players = []*ipc.GameDocument_MinimalPlayerInfo{{Nickname: "Josh"}, {Nickname: "Ronan"}}
	})
	served := f.served(t)
	is.True(!served.GameChanged)
	is.Equal(served.Result.PlayerSummaries[0].PlayerName, "Josh")
	is.Equal(served.Result.PlayerSummaries[1].PlayerName, "Ronan")
	is.Equal(served.Result.Turns[1].PlayerName, "Ronan") // seat 1 moved second

	// A rack corrected after the analysis.
	docs.edit(f.gameID, func(d *ipc.GameDocument) { d.Events[3].Rack = []byte{1, 2, 4} })
	served = f.served(t)
	is.True(served.Found)
	is.True(served.GameChanged)

	// Reanalysis is queued for the requester, at user priority.
	is.Equal(f.requestForce(t).Status, pb.RequestAnalysisResponse_SUCCESS)
	job := f.job(t)
	is.Equal(job.ID, jobID)
	is.Equal(job.Status, "pending")
	var requester string
	var priority int32
	is.NoErr(f.pool.QueryRow(context.Background(),
		`SELECT requested_by_user_uuid, priority FROM analysis_jobs WHERE id = $1`, jobID).Scan(&requester, &priority))
	is.Equal(requester, "test-uuid-4")
	is.Equal(priority, int32(5))

	// The next claim fingerprints the edited game, so the new result is current.
	is.Equal(f.claimJob(t, f.worker1).JobId, jobID.String())
	is.True(f.submit(t, f.worker1, jobID, fullResult(1.0, 2.0)).Accepted)
	is.True(!f.served(t).GameChanged)
}

// TestUnfingerprintedJobLinesUpTurns: a job claimed before fingerprints is
// judged by whether its turns still line up with the game's events.
func TestUnfingerprintedJobLinesUpTurns(t *testing.T) {
	is := is.New(t)
	f, docs := newChangedGameFixture(t)

	jobID := f.claim(t, "test-uuid-3") // straight from the queue: no fingerprint
	is.True(f.submit(t, f.worker1, jobID, fullResult(3.0, 4.0)).Accepted)
	is.True(!f.job(t).GameFingerprint.Valid)
	is.True(!f.served(t).GameChanged)

	// A challenge bonus inserted after the first move shifts the rest.
	docs.edit(f.gameID, func(d *ipc.GameDocument) {
		d.Events = append(d.Events[:1], append([]*ipc.GameEvent{
			{Type: ipc.GameEvent_CHALLENGE_BONUS, PlayerIndex: 0, Bonus: 5},
		}, d.Events[1:]...)...)
	})
	is.True(f.served(t).GameChanged)
	is.Equal(f.requestForce(t).Status, pb.RequestAnalysisResponse_SUCCESS)
}

// TestNativeGameNeverChanged: games with no document can't be edited.
func TestNativeGameNeverChanged(t *testing.T) {
	is := is.New(t)
	f, docs := newChangedGameFixture(t)
	docs.docs = map[string]*ipc.GameDocument{}

	claim := f.claimJob(t, f.worker1)
	jobID := uuid.MustParse(claim.JobId)
	is.True(!f.job(t).GameFingerprint.Valid)
	is.True(f.submit(t, f.worker1, jobID, fullResult(3.0, 4.0)).Accepted)
	is.True(!f.served(t).GameChanged)
	is.Equal(f.requestForce(t).Status, pb.RequestAnalysisResponse_ALREADY_REQUESTED)
}
