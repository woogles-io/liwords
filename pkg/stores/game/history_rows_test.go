package game

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/matryer/is"
	"google.golang.org/protobuf/proto"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores/user"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// resign ends g with loser resigning, as gameplay ends a game
// (performEndgameDuties), and saves it.
func resign(t *testing.T, gstore *DBStore, g *entity.Game, loser int) {
	t.Helper()
	winner := 1 - loser
	g.SetGameEndReason(pb.GameEndReason_RESIGNED)
	g.SetWinnerIdx(winner)
	g.SetLoserIdx(loser)
	g.AddFinalScoresToHistory()
	g.History().Winner = int32(winner)
	g.Quickdata.FinalScores = g.History().FinalScores
	g.History().PlayState = macondopb.PlayState_GAME_OVER
	g.SetPlaying(macondopb.PlayState_GAME_OVER)
	if err := gstore.Set(testCtx(), g); err != nil {
		t.Fatal(err)
	}
}

// fakeS3 is a bucket in memory: what is PUT can be GET.
func fakeS3(t *testing.T) *s3.Client {
	t.Helper()
	var objects sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			objects.Store(r.URL.Path, b)
		case http.MethodGet:
			v, ok := objects.Load(r.URL.Path)
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			b := v.([]byte)
			w.Header().Set("Content-Length", fmt.Sprint(len(b)))
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(b)-1, len(b)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.Copy(w, bytes.NewReader(b))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return s3.New(s3.Options{
		Region:       "us-east-1",
		BaseEndpoint: aws.String(srv.URL),
		UsePathStyle: true,
		Credentials:  credentials.NewStaticCredentialsProvider("k", "s", ""),
	})
}

// A finished game not archived yet loads from its rows, as a live one does:
// over, with its winner and final scores, and checked against the bytea while
// that is written. GetHistory serves the same.
func TestFinishedGameLoadsFromItsRows(t *testing.T) {
	is := is.New(t)
	ustore, gstore := recreateDB()
	defer gstore.Disconnect()
	defer ustore.(*user.DBStore).Disconnect()
	ctx := testCtx()

	id := newLiveGame(t, gstore, ustore)
	g, err := gstore.Get(ctx, id)
	is.NoErr(err)
	playWord(t, gstore, g, "8E", "AGUE")
	is.NoErr(gstore.Set(ctx, g))
	resign(t, gstore, g, 1)
	want := g.History().FinalScores
	is.True(want[0] > 0)

	load := func() {
		g, err = gstore.Get(ctx, id)
		is.NoErr(err)
	}
	is.Equal(counts(load), [3]int64{1, 0, 0}) // from its rows, and the same as the bytea
	h := g.History()
	is.Equal(h.PlayState, macondopb.PlayState_GAME_OVER)
	is.Equal(h.Winner, int32(0))
	is.Equal(h.FinalScores, want)
	is.Equal(len(h.Events), 1)
	is.True(g.Referee != nil)

	served, err := gstore.GetHistory(ctx, id)
	is.NoErr(err)
	is.True(proto.Equal(served, h))

	// With the bytea unreadable, both still serve the game, from its rows.
	_, err = gstore.dbPool.Exec(ctx, `UPDATE games SET history = '\x0102' WHERE uuid = $1`, id)
	is.NoErr(err)
	is.Equal(counts(load), [3]int64{0, 0, 1})
	is.Equal(len(g.History().Events), 1)
	served, err = gstore.GetHistory(ctx, id)
	is.NoErr(err)
	is.Equal(len(served.Events), 1)
	is.Equal(served.FinalScores, want)
}

// Archival needs nothing of the bytea: a finished game whose bytea can't be
// read, and one of whose players has been renamed, archives, and loads back
// from S3 with the names as they were then and its last known racks.
func TestArchiveWithoutTheBytea(t *testing.T) {
	is := is.New(t)
	ustore, gstore := recreateDB()
	defer gstore.Disconnect()
	defer ustore.(*user.DBStore).Disconnect()
	ctx := testCtx()
	archiver := NewHistoryArchiver("games-bucket", fakeS3(t), gstore)
	gstore.SetHistoryFetcher(archiver)

	id := newLiveGame(t, gstore, ustore)
	g, err := gstore.Get(ctx, id)
	is.NoErr(err)
	playWord(t, gstore, g, "8E", "AGUE")
	is.NoErr(gstore.Set(ctx, g))
	resign(t, gstore, g, 0)
	racks := append([]string(nil), g.History().LastKnownRacks...)

	_, err = gstore.dbPool.Exec(ctx, `UPDATE games SET history = '\x0102' WHERE uuid = $1`, id)
	is.NoErr(err)
	_, err = gstore.dbPool.Exec(ctx, `UPDATE users SET username = 'cesar_now' WHERE username = 'cesar'`)
	is.NoErr(err)

	// As the finished_games job does it.
	g, err = gstore.Get(ctx, id)
	is.NoErr(err)
	is.NoErr(archiver.ArchiveAndCleanup(ctx, g))

	var key string
	is.NoErr(gstore.dbPool.QueryRow(ctx, `SELECT history_s3_key FROM games WHERE uuid = $1`, id).Scan(&key))
	is.True(key != "")
	var archived *entity.Game
	is.Equal(counts(func() {
		archived, err = gstore.Get(ctx, id)
		is.NoErr(err)
	}), [3]int64{0, 0, 0}) // from S3: no check
	h := archived.History()
	is.Equal(h.Players[0].Nickname, "cesar_now")
	is.Equal(h.PlayState, macondopb.PlayState_GAME_OVER)
	is.Equal(h.Winner, int32(1))
	is.Equal(h.LastKnownRacks, racks)
	is.Equal(len(h.Events), 1)
	is.Equal(len(archiveContractViolations(h, pb.GameEndReason_RESIGNED)), 0)
}
