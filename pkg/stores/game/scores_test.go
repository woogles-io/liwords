package game

import (
	"testing"

	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/stores/user"
)

type progressRow struct {
	s0, s1     *int32
	p0, p1, un *int16
}

func readProgress(t *testing.T, gstore *DBStore, id string) progressRow {
	t.Helper()
	var r progressRow
	if err := gstore.dbPool.QueryRow(testCtx(), `SELECT score0, score1, tiles_played0, tiles_played1, tiles_unplayed
		FROM ongoing_games WHERE game_uuid = $1`, id).Scan(&r.s0, &r.s1, &r.p0, &r.p1, &r.un); err != nil {
		t.Fatal(err)
	}
	return r
}

// A save writes the game's progress to its ongoing row, and the
// correspondence list reads it there, with the history bytea unreadable.
func TestOngoingProgress(t *testing.T) {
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
	mover := int(g.History().Events[0].PlayerIndex)
	want := g.History().Events[0].Cumulative
	is.True(want > 0)

	// Written by the save, and the same as the position says: the tiles not
	// on the board are the bag and both racks.
	r := readProgress(t, gstore, id)
	is.True(r.s0 != nil && r.un != nil)
	is.Equal([2]int32{*r.s0, *r.s1}[mover], want)
	is.Equal([2]int16{*r.p0, *r.p1}[mover], int16(4)) // AGUE
	is.Equal([2]int16{*r.p0, *r.p1}[1-mover], int16(0))
	st := g.Referee.State
	is.Equal(int(*r.un), st.TilesRemaining()+len(st.Rack(0))+len(st.Rack(1)))
	is.Equal(int(*r.un)+int(*r.p0)+int(*r.p1), 100) // English

	_, err = gstore.dbPool.Exec(ctx, `UPDATE ongoing_games SET game_mode = 1 WHERE game_uuid = $1`, id)
	is.NoErr(err)
	_, err = gstore.dbPool.Exec(ctx, `UPDATE games SET history = '\x0102' WHERE uuid = $1`, id)
	is.NoErr(err)
	moverID := g.History().Players[mover].UserId
	listed := func() []int32 {
		resp, err := gstore.ListActiveCorrespondenceForUser(ctx, moverID)
		is.NoErr(err)
		is.Equal(len(resp.GameInfo), 1)
		return resp.GameInfo[0].Scores
	}
	scores := listed()
	is.Equal(scores[mover], want)
	is.Equal(scores[1-mover], int32(0))

	// The columns are NOT NULL: nothing can leave a live game without its
	// progress.
	_, err = gstore.dbPool.Exec(ctx, `UPDATE ongoing_games SET score0 = NULL WHERE game_uuid = $1`, id)
	is.True(err != nil)

	// And a save that has no position to take it from refuses, rather than
	// writing a row without it.
	g.Referee = nil
	_, err = ongoingParams(g)
	is.True(err != nil)
}
