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

// A spectator joining a correspondence game gets its history without racks,
// but with how many tiles each player holds; a player gets their own rack
// and no counts. A real-time game's spectators get the racks.
func TestSpectatorJoinGetsRackCounts(t *testing.T) {
	is := is.New(t)
	ctx, _, st, users := readyTestSetup(t)

	sanitized := func(g *entity.Game, viewer string) *pb.GameHistoryRefresher {
		out, err := sanitize(st.UserStore, oneGame{g: g}, nil,
			entity.WrapEvent(g.HistoryRefresherEvent(), pb.MessageType_GAME_HISTORY_REFRESHER), viewer)
		is.NoErr(err)
		return out.Event.(*pb.GameHistoryRefresher)
	}

	corres := readyTestGame(t, ctx, st, users, pb.GameMode_CORRESPONDENCE)
	spec := sanitized(corres, "spectator")
	is.Equal(spec.History.LastKnownRacks, []string{"", ""})
	is.Equal(spec.HiddenRackSizes, []int32{7, 7})
	mine := sanitized(corres, users[0].UUID)
	is.True(mine.History.LastKnownRacks[0] != "" && mine.History.LastKnownRacks[1] == "")
	is.Equal(len(mine.HiddenRackSizes), 0)

	// Fewer tiles on a rack: the count says so.
	is.NoErr(corres.Referee.State.SetRack(1, corres.Referee.State.Rack(1)[:4]))
	is.Equal(sanitized(corres, "spectator").HiddenRackSizes, []int32{7, 4})

	realtime := readyTestGame(t, ctx, st, users, pb.GameMode_REAL_TIME)
	spec = sanitized(realtime, "spectator")
	is.True(spec.History.LastKnownRacks[0] != "" && spec.History.LastKnownRacks[1] != "")
	is.Equal(len(spec.HiddenRackSizes), 0)
}
