package game

import (
	"testing"
	"time"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores/user"
	pkguser "github.com/woogles-io/liwords/pkg/user"
	"github.com/woogles-io/liwords/pkg/xwordbridge"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// newLiveGame creates a game as game creation does, with known racks, and
// returns its ID.
func newLiveGame(t *testing.T, gstore *DBStore, ustore pkguser.Store) string {
	t.Helper()
	is := is.New(t)
	g := createGame(ustore, gstore, "cesar", "jesse", 600, is)
	is.NoErr(xwordbridge.SetRacks(g, "AEEGOUU", "AEIJVVW"))
	is.NoErr(gstore.Set(testCtx(), g))
	return g.GameID()
}

// A live game loads with the history built from its rows, before and after a
// move, with its players' names as they are now.
func TestLiveGameLoadsFromItsRows(t *testing.T) {
	is := is.New(t)
	ustore, gstore := recreateDB()
	defer gstore.Disconnect()
	defer ustore.(*user.DBStore).Disconnect()
	ctx := testCtx()
	liveGID := newLiveGame(t, gstore, ustore)
	cesar, err := ustore.Get(ctx, "cesar")
	is.NoErr(err)
	jesse, err := ustore.Get(ctx, "jesse")
	is.NoErr(err)

	var g *entity.Game
	load := func() {
		g, err = gstore.Get(ctx, liveGID)
		is.NoErr(err)
	}
	load()
	is.Equal(g.History().Players[0].UserId, cesar.UUID)
	is.Equal(g.History().PlayState, macondopb.PlayState_PLAYING)

	playWord(t, gstore, g, "8E", "AGUE")
	is.NoErr(gstore.Set(ctx, g))

	// A renamed user and their real names show as they are now; a child's
	// real name never does.
	_, err = gstore.dbPool.Exec(ctx, `UPDATE users SET username = 'cesar_now' WHERE uuid = $1`, cesar.UUID)
	is.NoErr(err)
	for _, p := range []struct{ uuid, first, last, born string }{
		{cesar.UUID, "César", "D", "2015-03-01"}, // a child
		{jesse.UUID, "Jesse", "Day", "1980-03-01"},
	} {
		_, err = gstore.dbPool.Exec(ctx, `UPDATE profiles SET first_name = $2, last_name = $3, birth_date = $4
			WHERE user_id = (SELECT id FROM users WHERE uuid = $1)`, p.uuid, p.first, p.last, p.born)
		is.NoErr(err)
	}
	load()
	h := g.History()
	is.Equal(len(h.Events), 1)
	is.Equal(h.Players[0].Nickname, "cesar_now")
	is.Equal(h.Players[0].RealName, "")
	is.Equal(h.Players[1].RealName, "Jesse Day")
	is.Equal(g.NickOnTurn(), "jesse")
}

// A game not archived is built from its rows alone: a game that ended before
// anyone moved from its games row; one whose rows can't make a history fails
// to load, and an archived one whose S3 copy can't be read too. Nothing falls
// back to the history bytea.
func TestHistoryHasNoFallback(t *testing.T) {
	is := is.New(t)
	ustore, gstore := recreateDB()
	defer gstore.Disconnect()
	defer ustore.(*user.DBStore).Disconnect()
	ctx := testCtx()

	// Ended before anyone moved: from its games row, its bytea not read
	// (made unreadable here).
	id := newLiveGame(t, gstore, ustore)
	g, err := gstore.Get(ctx, id)
	is.NoErr(err)
	resign(t, gstore, g, 0)
	_, err = gstore.dbPool.Exec(ctx, `UPDATE games SET history = '\x0102' WHERE uuid = $1`, id)
	is.NoErr(err)
	g, err = gstore.Get(ctx, id)
	is.NoErr(err)
	is.Equal(g.History().PlayState, macondopb.PlayState_GAME_OVER)
	is.Equal(len(g.History().Events), 0)
	is.Equal(g.History().Winner, int32(1))

	// No last known racks: no history can be built from its rows.
	id = newLiveGame(t, gstore, ustore)
	g, err = gstore.Get(ctx, id)
	is.NoErr(err)
	playWord(t, gstore, g, "8E", "AGUE")
	is.NoErr(gstore.Set(ctx, g))
	_, err = gstore.dbPool.Exec(ctx, `UPDATE games SET last_known_racks = NULL WHERE uuid = $1`, id)
	is.NoErr(err)
	_, err = gstore.Get(ctx, id)
	is.True(err != nil)
	_, err = gstore.GetHistory(ctx, id) // an error, not an empty history
	is.True(err != nil)

	// Archived, its S3 copy missing.
	_, err = gstore.dbPool.Exec(ctx, `UPDATE games SET history_s3_key = 'no/such/key', game_end_reason = 1
		WHERE uuid = $1`, id)
	is.NoErr(err)
	gstore.SetHistoryFetcher(NewHistoryArchiver("games-bucket", fakeS3(t), gstore))
	_, err = gstore.Get(ctx, id)
	is.True(err != nil)
	_, err = gstore.GetHistory(ctx, id)
	is.True(err != nil)
}

// Saving a game that just ended queues it for the finished-games job, in the
// same transaction; a live game isn't queued, nor is one already archived.
func TestEndingAGameQueuesIt(t *testing.T) {
	is := is.New(t)
	ustore, gstore := recreateDB()
	defer gstore.Disconnect()
	defer ustore.(*user.DBStore).Disconnect()
	ctx := testCtx()

	queued := func(id string) int {
		var n int
		is.NoErr(gstore.dbPool.QueryRow(ctx, `SELECT count(*) FROM finished_games WHERE game_uuid = $1`, id).Scan(&n))
		return n
	}
	updatedAt := func(id string) time.Time {
		var at time.Time
		is.NoErr(gstore.dbPool.QueryRow(ctx, `SELECT updated_at FROM games WHERE uuid = $1`, id).Scan(&at))
		return at
	}
	id := newLiveGame(t, gstore, ustore)
	g, err := gstore.Get(ctx, id)
	is.NoErr(err)
	playWord(t, gstore, g, "8E", "AGUE")
	is.NoErr(gstore.Set(ctx, g))
	is.Equal(queued(id), 0) // live
	live := updatedAt(id)
	time.Sleep(20 * time.Millisecond)
	is.NoErr(gstore.Set(ctx, g))
	is.True(updatedAt(id).After(live)) // a live game's moves with each save

	time.Sleep(20 * time.Millisecond)
	g.SetGameEndReason(pb.GameEndReason_RESIGNED)
	is.NoErr(gstore.Set(ctx, g))
	is.Equal(queued(id), 1)
	ended := updatedAt(id)
	is.True(ended.After(live)) // the save that ends it sets it
	time.Sleep(20 * time.Millisecond)
	is.NoErr(gstore.Set(ctx, g)) // saved again
	is.Equal(queued(id), 1)
	is.True(updatedAt(id).Equal(ended)) // and no later save moves it

	// Done with: archived, its row gone. Saving it again doesn't queue it.
	is.NoErr(gstore.CommitArchival(ctx, id, "archive/"+id, 1))
	_, err = gstore.dbPool.Exec(ctx, `DELETE FROM finished_games WHERE game_uuid = $1`, id)
	is.NoErr(err)
	is.NoErr(gstore.Set(ctx, g))
	is.Equal(queued(id), 0)
}

// Archival records the key and leaves the turn rows: the finished-games job
// deletes them once it is done with the game.
func TestCommitArchivalKeepsTurnRows(t *testing.T) {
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
	is.NoErr(gstore.CommitArchival(ctx, id, "archive/"+id, 1))
	var n int
	var key string
	is.NoErr(gstore.dbPool.QueryRow(ctx, `SELECT count(*) FROM game_turns WHERE game_uuid = $1`, id).Scan(&n))
	is.NoErr(gstore.dbPool.QueryRow(ctx, `SELECT history_s3_key FROM games WHERE uuid = $1`, id).Scan(&key))
	is.Equal(n, 1)
	is.Equal(key, "archive/"+id)
}
