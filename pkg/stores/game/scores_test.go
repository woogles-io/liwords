package game

import (
	"testing"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/matryer/is"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/woogles-io/liwords/pkg/stores/user"
)

// Without the ongoing row's progress, a listing reads the turn rows: each
// player's score is their last event's cumulative, and rows may be binary or,
// for old ones, protojson.
func TestProgressFromTurnsScores(t *testing.T) {
	is := is.New(t)
	bin := func(e *macondopb.GameEvent) []byte {
		b, err := proto.Marshal(e)
		is.NoErr(err)
		return b
	}
	js := func(e *macondopb.GameEvent) []byte {
		b, err := protojson.Marshal(e)
		is.NoErr(err)
		return b
	}
	rows := [][]byte{
		js(&macondopb.GameEvent{PlayerIndex: 0, Cumulative: 30}),
		bin(&macondopb.GameEvent{PlayerIndex: 1, Cumulative: 24}),
		bin(&macondopb.GameEvent{PlayerIndex: 0, Cumulative: 71}),
	}
	scores := func(rows [][]byte) [2]int32 {
		p, err := ProgressFromTurns(rows, nil)
		is.NoErr(err)
		return p.Scores
	}
	is.Equal(scores(rows), [2]int32{71, 24})
	is.Equal(scores(rows[:1]), [2]int32{30, 0}) // player 1 hasn't moved
	is.Equal(scores(nil), [2]int32{0, 0})
	_, err := ProgressFromTurns([][]byte{rows[0], []byte("not an event")}, nil)
	is.True(err != nil)
}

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
// correspondence list reads it there: with the history bytea unreadable, with
// the row's progress cleared (the turn rows instead), and after the fill
// gives it back.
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

	// A row without progress (before its first save since the columns): the
	// list reads the turn rows instead, and gets the same.
	_, err = gstore.dbPool.Exec(ctx, `UPDATE ongoing_games SET score0 = NULL, score1 = NULL, tiles_played0 = NULL,
		tiles_played1 = NULL, tiles_unplayed = NULL WHERE game_uuid = $1`, id)
	is.NoErr(err)
	is.Equal(listed(), scores)

	// The fill gives the row back exactly what the save wrote.
	rep, err := FillOngoingProgress(ctx, gstore.queries, gstore.cfg.WGLConfig(), 10)
	is.NoErr(err)
	is.Equal(rep.Filled, 1)
	is.Equal(readProgress(t, gstore, id), r)
	// And leaves a row with progress alone, even one it would compute
	// differently.
	_, err = gstore.dbPool.Exec(ctx, `UPDATE ongoing_games SET score0 = 999 WHERE game_uuid = $1`, id)
	is.NoErr(err)
	rep, err = FillOngoingProgress(ctx, gstore.queries, gstore.cfg.WGLConfig(), 10)
	is.NoErr(err)
	is.Equal(rep.Read, 0)
	is.Equal(*readProgress(t, gstore, id).s0, int32(999))
}
