package gameplay_test

import (
	"testing"
	"time"

	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/gameplay"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// With ratings paused, a rated game still ends, but nobody's rating changes.
func TestPausedRatingsSkipRating(t *testing.T) {
	is := is.New(t)
	gs := setupNewGame(func(gr *pb.GameRequest) { gr.RatingMode = pb.RatingMode_RATED })
	defer teardownGame(gs)
	ctx := ctxForTests()
	is.NoErr(gs.stores.ConfigStore.SetRatingSystemSetting(ctx, "paused"))
	gameplay.SetRatingSystemSettings(gs.stores.ConfigStore)
	defer gameplay.SetRatingSystemSettings(nil)

	const jesse = "3xpEkpRAy3AizbVmDg3kdi"
	key, err := gs.g.RatingKey()
	is.NoErr(err)
	u, err := gs.stores.UserStore.GetByUUID(ctx, jesse)
	is.NoErr(err)
	before, hadRating := u.Profile.Ratings.Data[key]

	_, err = gameplay.HandleEvent(ctx, gs.stores, jesse, &pb.ClientGameplayEvent{
		Type: pb.ClientGameplayEvent_RESIGN, GameId: gs.g.GameID(),
	})
	is.NoErr(err)
	ended, err := gs.stores.GameStore.Get(ctx, gs.g.GameID())
	is.NoErr(err)
	is.Equal(ended.GameEndReason, pb.GameEndReason_RESIGNED)
	is.Equal(len(ended.Quickdata.NewRatings), 0)

	u, err = gs.stores.UserStore.GetByUUID(ctx, jesse)
	is.NoErr(err)
	after, hasRating := u.Profile.Ratings.Data[key]
	is.Equal(hasRating, hadRating)
	is.Equal(after, before)
	var outbox int
	is.NoErr(gs.stores.DBPool.QueryRow(ctx, `SELECT count(*) FROM rating_outbox WHERE game_uuid = $1`,
		gs.g.GameID()).Scan(&outbox))
	is.Equal(outbox, 0) // nothing rated, nothing for the rating history

	gs.cancel()
	<-gs.donechan
}

// A rated game's rating changes go to the ratings outbox with the ratings,
// for the rating history: one row per player, as quickdata records them.
func TestRatedGameEndFillsTheRatingOutbox(t *testing.T) {
	is := is.New(t)
	gs := setupNewGame(func(gr *pb.GameRequest) { gr.RatingMode = pb.RatingMode_RATED })
	defer teardownGame(gs)
	ctx := ctxForTests()
	const jesse = "3xpEkpRAy3AizbVmDg3kdi"
	key, err := gs.g.RatingKey()
	is.NoErr(err)

	before := time.Now().Truncate(time.Second)
	_, err = gameplay.HandleEvent(ctx, gs.stores, jesse, &pb.ClientGameplayEvent{
		Type: pb.ClientGameplayEvent_RESIGN, GameId: gs.g.GameID(),
	})
	is.NoErr(err)
	after := time.Now()
	ended, err := gs.stores.GameStore.Get(ctx, gs.g.GameID())
	is.NoErr(err)
	is.Equal(len(ended.Quickdata.NewRatings), 2)

	rows, err := gs.stores.DBPool.Query(ctx, `SELECT u.uuid, o.system_version, o.rating_key, o.lexicon,
		o.rating_before, o.rating_after, o.ended_at FROM rating_outbox o JOIN users u ON u.id = o.user_id
		WHERE o.game_uuid = $1`, gs.g.GameID())
	is.NoErr(err)
	got := map[string][2]float64{}
	for rows.Next() {
		var uuid, k, lex string
		var sys int16
		var b, a float64
		var endedAt time.Time
		is.NoErr(rows.Scan(&uuid, &sys, &k, &lex, &b, &a, &endedAt))
		// When the game ended: not 1970 (seconds read as milliseconds).
		is.True(!endedAt.Before(before) && !endedAt.After(after))
		is.Equal(sys, int16(1)) // the system rating games now (no setting: v1)
		is.Equal(k, string(key))
		is.Equal(lex, gs.g.GameReq.Lexicon)
		got[uuid] = [2]float64{b, a}
	}
	is.Equal(len(got), 2)
	for i, p := range ended.History().Players {
		is.Equal(got[p.UserId], [2]float64{ended.Quickdata.OriginalRatings[i], ended.Quickdata.NewRatings[i]})
	}
	is.True(got[jesse][1] < got[jesse][0]) // the one who resigned lost points

	gs.cancel()
	<-gs.donechan
}
