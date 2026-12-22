package puzzles

import (
	"context"
	"errors"
	"testing"

	pb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/matryer/is"
	"google.golang.org/protobuf/proto"

	"github.com/woogles-io/liwords/pkg/common"
)

// fetcher is an S3 bucket of one history.
type fetcher struct {
	key  string
	hist *pb.GameHistory
	err  error
	asks int
}

func (f *fetcher) Fetch(_ context.Context, key string) (*pb.GameHistory, error) {
	f.asks++
	if f.err != nil {
		return nil, f.err
	}
	if key != f.key {
		return nil, errors.New("no such key")
	}
	return proto.Clone(f.hist).(*pb.GameHistory), nil
}

// A puzzle's game is read from S3 when it is archived there, and needs no
// history bytea; the bytea is read only when S3 fails or has no copy.
func TestPuzzleFromArchivedGame(t *testing.T) {
	is := is.New(t)
	dbc, _, _ := RecreateDB()
	defer dbc.cleanup()
	pool, ps := dbc.pool, dbc.ps
	ctx := ctxForTests()

	puzzleUUID, _, err := GetNextPuzzleId(ctx, ps, PuzzlerUUID, common.DefaultGameReq.Lexicon)
	is.NoErr(err)
	want, _, _, _, _, _, _, _, err := GetPuzzle(ctx, ps, PuzzlerUUID, puzzleUUID)
	is.NoErr(err)

	var gameID int
	var bytea []byte
	is.NoErr(pool.QueryRow(ctx, `SELECT g.id, g.history FROM puzzles p JOIN games g ON g.id = p.game_id
		WHERE p.uuid = $1`, puzzleUUID).Scan(&gameID, &bytea))
	stored := &pb.GameHistory{}
	is.NoErr(proto.Unmarshal(bytea, stored))
	f := &fetcher{key: "games/2026/12/puzzlegame.json.gz", hist: stored}
	ps.SetHistoryFetcher(f)
	_, err = pool.Exec(ctx, `UPDATE games SET history_s3_key = $2 WHERE id = $1`, gameID, f.key)
	is.NoErr(err)

	// S3 failing: the bytea.
	f.err = errors.New("s3 is down")
	got, _, _, _, _, _, _, _, err := GetPuzzle(ctx, ps, PuzzlerUUID, puzzleUUID)
	is.NoErr(err)
	is.True(proto.Equal(got, want))
	is.Equal(f.asks, 1)

	// From S3, with no bytea at all.
	f.err = nil
	_, err = pool.Exec(ctx, `UPDATE games SET history = NULL WHERE id = $1`, gameID)
	is.NoErr(err)
	got, _, _, _, _, _, _, _, err = GetPuzzle(ctx, ps, PuzzlerUUID, puzzleUUID)
	is.NoErr(err)
	is.True(proto.Equal(got, want))
	is.Equal(f.asks, 2)

	// The answer needs no history.
	ans, _, _, _, req, _, err := ps.GetAnswer(ctx, puzzleUUID)
	is.NoErr(err)
	is.True(ans != nil && req != nil)
	is.Equal(f.asks, 2)
}
