package bus

import (
	"context"
	"testing"

	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/gameplay"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// oneGame is a game store with one game in it, as the sanitizer loads it.
type oneGame struct {
	gameplay.GameStore
	g *entity.Game
}

func (s oneGame) Get(context.Context, string) (*entity.Game, error) { return s.g, nil }

// A spectator of a correspondence game sees no racks while its bag has
// tiles, and both once it is empty: each player can then tell the other's
// rack anyway. A player always sees only their own. A real-time game shows
// its spectators the racks throughout.
func TestSpectatorRacksOnceTheBagIsEmpty(t *testing.T) {
	is := is.New(t)
	ctx, _, st, users := readyTestSetup(t)

	racks := func(g *entity.Game, viewer string) []string {
		out, err := sanitize(st.UserStore, oneGame{g: g}, nil,
			entity.WrapEvent(g.HistoryRefresherEvent(), pb.MessageType_GAME_HISTORY_REFRESHER), viewer)
		is.NoErr(err)
		return out.Event.(*pb.GameHistoryRefresher).History.LastKnownRacks
	}
	full := func(r []string) bool { return len(r) == 2 && r[0] != "" && r[1] != "" }

	corres := readyTestGame(t, ctx, st, users, pb.GameMode_CORRESPONDENCE)
	is.True(!corres.BagEmpty())
	is.True(corres.RacksSecret())
	is.Equal(racks(corres, "spectator"), []string{"", ""})
	mine := racks(corres, users[0].UUID)
	is.True(mine[0] != "" && mine[1] == "")

	is.NoErr(corres.Referee.State.SetBagCounts(nil)) // the bag empties
	is.True(corres.BagEmpty())
	is.True(!corres.RacksSecret())
	is.True(full(racks(corres, "spectator")))
	mine = racks(corres, users[0].UUID)
	is.True(mine[0] != "" && mine[1] == "") // a player still gets only their own

	realtime := readyTestGame(t, ctx, st, users, pb.GameMode_REAL_TIME)
	is.True(!realtime.RacksSecret())
	is.True(full(racks(realtime, "spectator")))
}
