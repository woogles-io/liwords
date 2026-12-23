package game

import (
	"context"
	"testing"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/matryer/is"
	"google.golang.org/protobuf/proto"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores/user"
)

// byteaSetting is config:history-bytea, set by the test.
type byteaSetting struct{ v string }

func (b byteaSetting) HistoryByteaSetting(context.Context) (string, error) { return b.v, nil }

// byteaLen is the length of a game's history bytea, 0 for none.
func byteaLen(t *testing.T, gstore *DBStore, id string) int {
	t.Helper()
	var n *int
	if err := gstore.dbPool.QueryRow(testCtx(), `SELECT length(history) FROM games WHERE uuid = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n == nil {
		return 0
	}
	return *n
}

// With config:history-bytea off, no save writes the bytea, and a game needs
// none: live, it loads from its turn rows (and isn't checked against a bytea
// it doesn't have); finished, from its rows until archived, then from S3;
// GetHistory serves it throughout. Turned back on, the next save writes it.
func TestGamesWithoutTheHistoryBytea(t *testing.T) {
	is := is.New(t)
	ustore, gstore := recreateDB()
	defer gstore.Disconnect()
	defer ustore.(*user.DBStore).Disconnect()
	ctx := testCtx()
	archiver := NewHistoryArchiver("games-bucket", fakeS3(t), gstore)
	gstore.SetHistoryFetcher(archiver)
	gstore.SetHistoryByteaSetting(byteaSetting{"off"})

	id := newLiveGame(t, gstore, ustore)
	is.Equal(byteaLen(t, gstore, id), 0)
	var g *entity.Game
	var err error
	load := func() {
		g, err = gstore.Get(ctx, id)
		is.NoErr(err)
	}
	is.Equal(counts(load), [3]int64{0, 0, 0}) // from its rows, nothing to check against
	is.Equal(g.History().PlayState, macondopb.PlayState_PLAYING)

	playWord(t, gstore, g, "8E", "AGUE")
	is.NoErr(gstore.Set(ctx, g))
	is.Equal(byteaLen(t, gstore, id), 0)
	load()
	is.Equal(len(g.History().Events), 1)

	resign(t, gstore, g, 1)
	is.Equal(byteaLen(t, gstore, id), 0)
	load()
	h := g.History()
	is.Equal(h.PlayState, macondopb.PlayState_GAME_OVER)
	is.Equal(len(h.Events), 1)
	is.True(h.FinalScores[0] > 0)
	served, err := gstore.GetHistory(ctx, id)
	is.NoErr(err)
	is.True(proto.Equal(served, h))

	// Archived, and read back from S3.
	is.NoErr(archiver.ArchiveAndCleanup(ctx, g))
	archived, err := gstore.Get(ctx, id)
	is.NoErr(err)
	is.Equal(len(archived.History().Events), 1)
	is.Equal(archived.History().FinalScores, h.FinalScores)

	// A game that ends before anyone moves: its history is its games row's.
	quick := newLiveGame(t, gstore, ustore)
	q, err := gstore.Get(ctx, quick)
	is.NoErr(err)
	resign(t, gstore, q, 0)
	q, err = gstore.Get(ctx, quick)
	is.NoErr(err)
	is.Equal(q.History().PlayState, macondopb.PlayState_GAME_OVER)
	is.Equal(len(q.History().Events), 0)

	// Rows gone and no bytea: nothing to fall back to, so it says so.
	gone := newLiveGame(t, gstore, ustore)
	gg, err := gstore.Get(ctx, gone)
	is.NoErr(err)
	playWord(t, gstore, gg, "8E", "AGUE")
	is.NoErr(gstore.Set(ctx, gg))
	_, err = gstore.dbPool.Exec(ctx, `UPDATE games SET last_known_racks = NULL WHERE uuid = $1`, gone)
	is.NoErr(err)
	_, err = gstore.Get(ctx, gone)
	is.True(err != nil)
	_, err = gstore.GetHistory(ctx, gone) // an error, not an empty history
	is.True(err != nil)

	// Back on (the undo): a game saved without the bytea gets it at its next
	// save, and loads check it again; a new game is written with it.
	undone := newLiveGame(t, gstore, ustore)
	is.Equal(byteaLen(t, gstore, undone), 0)
	gstore.SetHistoryByteaSetting(byteaSetting{"on"})
	u, err := gstore.Get(ctx, undone)
	is.NoErr(err)
	playWord(t, gstore, u, "8E", "AGUE")
	is.NoErr(gstore.Set(ctx, u))
	is.True(byteaLen(t, gstore, undone) > 0)
	is.Equal(counts(func() {
		u, err = gstore.Get(ctx, undone)
		is.NoErr(err)
	}), [3]int64{1, 0, 0})
	is.Equal(len(u.History().Events), 1)
	again := newLiveGame(t, gstore, ustore)
	is.True(byteaLen(t, gstore, again) > 0)

	// Off mid-game: a game with a bytea saves without it, and loads from
	// its rows with nothing to check.
	gstore.SetHistoryByteaSetting(byteaSetting{"off"})
	a, err := gstore.Get(ctx, again)
	is.NoErr(err)
	playWord(t, gstore, a, "8E", "AGUE")
	is.NoErr(gstore.Set(ctx, a))
	is.Equal(byteaLen(t, gstore, again), 0)
	is.Equal(counts(func() {
		a, err = gstore.Get(ctx, again)
		is.NoErr(err)
	}), [3]int64{0, 0, 0})
	is.Equal(len(a.History().Events), 1)
}
