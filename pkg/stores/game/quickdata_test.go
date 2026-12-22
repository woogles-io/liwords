package game

import (
	"testing"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores/user"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// noQuickdata clears every game's quickdata, as it will be once it isn't
// written: nothing that lists or shows a game may need it.
func noQuickdata(t *testing.T, gstore *DBStore) {
	t.Helper()
	if _, err := gstore.dbPool.Exec(testCtx(), `UPDATE games SET quickdata = NULL`); err != nil {
		t.Fatal(err)
	}
}

// The listings and a game's metadata read nothing of quickdata: a live game
// shows its players as they are now with the ratings it was made with, a
// finished one its players in the order they moved -- even where its games
// row has them the other way round, as in some old games -- with the scores
// game_players keeps and no rating.
func TestListingsWithoutQuickdata(t *testing.T) {
	is := is.New(t)
	ustore, gstore := recreateDB()
	defer gstore.Disconnect()
	defer ustore.(*user.DBStore).Disconnect()
	ctx := testCtx()
	cesar, err := ustore.Get(ctx, "cesar")
	is.NoErr(err)
	jesse, err := ustore.Get(ctx, "jesse")
	is.NoErr(err)

	g := createGame(ustore, gstore, "cesar", "jesse", 600, is) // made with ratings 1500?
	id := g.GameID()
	noQuickdata(t, gstore)

	want := []*pb.PlayerInfo{
		{UserId: cesar.UUID, Nickname: "cesar", Rating: "1500?", First: true},
		{UserId: jesse.UUID, Nickname: "jesse", Rating: "1500?"},
	}
	active, err := gstore.ListActive(ctx, "", true)
	is.NoErr(err)
	var listed *pb.GameInfoResponse
	for _, gi := range active.GameInfo {
		if gi.GameId == id {
			listed = gi
		}
	}
	is.True(listed != nil)
	is.Equal(listed.Players, want)
	meta, err := gstore.GetMetadata(ctx, id)
	is.NoErr(err)
	is.Equal(meta.Players, want)

	// It ends, and the players' rows go in, as ending a game does.
	g, err = gstore.Get(ctx, id)
	is.NoErr(err)
	g.SetGameEndReason(pb.GameEndReason_RESIGNED)
	g.SetWinnerIdx(1)
	g.SetLoserIdx(0)
	g.AddFinalScoresToHistory()
	g.History().PlayState = macondopb.PlayState_GAME_OVER
	g.SetPlaying(macondopb.PlayState_GAME_OVER)
	is.NoErr(gstore.Set(ctx, g))
	is.NoErr(gstore.InsertGamePlayers(ctx, g))
	// The official scores: a league penalty changes them in game_players.
	_, err = gstore.dbPool.Exec(ctx, `UPDATE game_players SET score = 7 WHERE game_uuid = $1 AND player_index = 1`, id)
	is.NoErr(err)
	// The games row with its players the other way round.
	_, err = gstore.dbPool.Exec(ctx, `UPDATE games SET player0_id = player1_id, player1_id = player0_id,
		quickdata = NULL WHERE uuid = $1`, id)
	is.NoErr(err)

	finished := []*pb.PlayerInfo{
		{UserId: cesar.UUID, Nickname: "cesar", First: true},
		{UserId: jesse.UUID, Nickname: "jesse"},
	}
	meta, err = gstore.GetMetadata(ctx, id)
	is.NoErr(err)
	is.Equal(meta.Players, finished)
	is.Equal(meta.Scores, []int32{0, 7})
	recent, err := gstore.GetRecentGames(ctx, "jesse", 10, 0)
	is.NoErr(err)
	is.Equal(len(recent.GameInfo), 1)
	is.Equal(recent.GameInfo[0].Players, finished)
	is.Equal(recent.GameInfo[0].Scores, []int32{0, 7})
}

// A live game made by a server still on the old version has its ratings only
// in its quickdata: it loads with them, and its next save puts them in its
// ongoing row, where the listings read them.
func TestStartRatingsFromQuickdataUntilWritten(t *testing.T) {
	is := is.New(t)
	ustore, gstore := recreateDB()
	defer gstore.Disconnect()
	defer ustore.(*user.DBStore).Disconnect()
	ctx := testCtx()

	g := createGame(ustore, gstore, "cesar", "jesse", 600, is)
	// As the old server makes it: ratings in quickdata, none in its row.
	_, err := gstore.dbPool.Exec(ctx, `UPDATE games SET quickdata = jsonb_set(jsonb_set(quickdata,
		'{pi,0,rating}', '"1650"'), '{pi,1,rating}', '"1720?"') WHERE uuid = $1`, g.GameID())
	is.NoErr(err)
	_, err = gstore.dbPool.Exec(ctx, `UPDATE ongoing_games SET player0_rating = NULL, player1_rating = NULL
		WHERE game_uuid = $1`, g.GameID())
	is.NoErr(err)

	var loaded *entity.Game
	loaded, err = gstore.Get(ctx, g.GameID())
	is.NoErr(err)
	is.Equal(loaded.StartRatings, [2]string{"1650", "1720?"})
	is.NoErr(gstore.Set(ctx, loaded))
	var r1 string
	is.NoErr(gstore.dbPool.QueryRow(ctx, `SELECT concat_ws('/', player0_rating, player0_provisional,
		player1_rating, player1_provisional) FROM ongoing_games WHERE game_uuid = $1`, g.GameID()).Scan(&r1))
	is.Equal(r1, "1650/f/1720/t")

	// And once written, a later rating in quickdata changes nothing.
	_, err = gstore.dbPool.Exec(ctx, `UPDATE games SET quickdata = jsonb_set(quickdata, '{pi,0,rating}', '"9"') WHERE uuid = $1`, g.GameID())
	is.NoErr(err)
	loaded, err = gstore.Get(ctx, g.GameID())
	is.NoErr(err)
	is.Equal(loaded.StartRatings[0], "1650")
}

// A rating as a game shows it is kept as its number and whether it was
// provisional, and shown again as it was.
func TestStartRatingRoundTrip(t *testing.T) {
	is := is.New(t)
	for _, c := range []struct {
		shown string
		n     int16
		ok    bool
		prov  bool
	}{
		{"1650", 1650, true, false},
		{"1650?", 1650, true, true},
		{"-40?", -40, true, true},
		{"UnratedAnon", 0, false, false},
		{"", 0, false, false},
	} {
		r, p := startRating(c.shown), provisional(c.shown)
		is.Equal(r.Valid, c.ok)
		is.Equal(r.Int16, c.n)
		is.Equal(p.Valid, c.ok)
		is.Equal(p.Bool, c.prov)
	}
}
