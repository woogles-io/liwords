package game

import (
	"testing"
	"time"

	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/stores/user"
)

// The site-wide active games listing is served from memory for a few seconds:
// a game created meanwhile appears once it is expired (as a game's end does)
// or stale, and a forced or tournament listing always reads the database.
func TestActiveListIsCachedBriefly(t *testing.T) {
	is := is.New(t)
	ustore, gstore := recreateDB()
	defer gstore.Disconnect()
	defer ustore.(*user.DBStore).Disconnect()
	ctx := testCtx()
	giveLiveGamesRows(t, gstore)

	first, err := gstore.ListActive(ctx, "", false)
	is.NoErr(err)
	n := len(first.GameInfo)

	createGame(ustore, gstore, "cesar", "jesse", 600, is)
	cached, err := gstore.ListActive(ctx, "", false)
	is.NoErr(err)
	is.Equal(len(cached.GameInfo), n) // from memory
	fresh, err := gstore.ListActive(ctx, "", true)
	is.NoErr(err)
	is.Equal(len(fresh.GameInfo), n+1) // bust reads the database

	gstore.ExpireActiveList()
	expired, err := gstore.ListActive(ctx, "", false)
	is.NoErr(err)
	is.Equal(len(expired.GameInfo), n+1)

	createGame(ustore, gstore, "jesse", "mina", 600, is)
	gstore.activeList.Lock()
	gstore.activeList.fetched = time.Now().Add(-activeListTTL)
	gstore.activeList.Unlock()
	stale, err := gstore.ListActive(ctx, "", false)
	is.NoErr(err)
	is.Equal(len(stale.GameInfo), n+2)
}
