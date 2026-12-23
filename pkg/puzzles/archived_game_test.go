package puzzles

import (
	"context"
	"errors"
	"sync"
	"testing"

	pb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/matryer/is"
	"google.golang.org/protobuf/proto"

	"github.com/woogles-io/liwords/pkg/common"
)

// archive stands in for the S3 bucket of game histories: the test setup
// archives each puzzle game there, as finished games are.
type archive struct {
	mu    sync.Mutex
	hists map[string]*pb.GameHistory
	err   error
	asks  int
}

func (a *archive) put(key string, h *pb.GameHistory) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.hists[key] = proto.Clone(h).(*pb.GameHistory)
}

func (a *archive) Fetch(_ context.Context, key string) (*pb.GameHistory, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asks++
	if a.err != nil {
		return nil, a.err
	}
	h, ok := a.hists[key]
	if !ok {
		return nil, errors.New("no such key")
	}
	return proto.Clone(h).(*pb.GameHistory), nil
}

// A puzzle's game is read from S3, never from the history bytea: with S3
// failing, the puzzle fails, and no attempt is recorded (which would hide it
// from the user); a game not archived has no history to give.
func TestPuzzleFromArchivedGame(t *testing.T) {
	is := is.New(t)
	dbc, _, _ := RecreateDB()
	defer dbc.cleanup()
	pool, ps, a := dbc.pool, dbc.ps, dbc.archive
	ctx := ctxForTests()

	puzzleUUID, _, err := GetNextPuzzleId(ctx, ps, PuzzlerUUID, common.DefaultGameReq.Lexicon)
	is.NoErr(err)
	attempts := func() (n int) {
		is.NoErr(pool.QueryRow(ctx, `SELECT count(*) FROM puzzle_attempts a JOIN puzzles p ON p.id = a.puzzle_id
			WHERE p.uuid = $1`, puzzleUUID).Scan(&n))
		return n
	}
	var key string
	is.NoErr(pool.QueryRow(ctx, `SELECT g.history_s3_key FROM puzzles p JOIN games g ON g.id = p.game_id
		WHERE p.uuid = $1`, puzzleUUID).Scan(&key))
	a.mu.Lock()
	stored := a.hists[key]
	a.mu.Unlock()
	is.True(stored != nil)

	// S3 failing: an error, and no attempt.
	a.err = errors.New("s3 is down")
	asked := a.asks
	_, _, _, _, _, _, _, _, err = GetPuzzle(ctx, ps, PuzzlerUUID, puzzleUUID)
	is.True(err != nil)
	is.Equal(a.asks, asked+1)
	is.Equal(attempts(), 0)

	// From S3: the game up to the puzzle's turn.
	a.err = nil
	got, _, _, _, _, _, _, _, err := GetPuzzle(ctx, ps, PuzzlerUUID, puzzleUUID)
	is.NoErr(err)
	is.True(len(got.Events) < len(stored.Events))
	for i, e := range got.Events {
		is.True(proto.Equal(e, stored.Events[i]))
	}
	is.Equal(attempts(), 1)

	// The answer needs no history.
	asked = a.asks
	ans, _, _, _, req, _, err := ps.GetAnswer(ctx, puzzleUUID)
	is.NoErr(err)
	is.True(ans != nil && req != nil)
	is.Equal(a.asks, asked)

	// Not archived: no history, though the bytea were there.
	_, err = pool.Exec(ctx, `UPDATE games SET history_s3_key = NULL WHERE history_s3_key = $1`, key)
	is.NoErr(err)
	_, _, _, _, _, _, _, _, err = GetPuzzle(ctx, ps, PuzzlerUUID, puzzleUUID)
	is.True(err != nil)
}
