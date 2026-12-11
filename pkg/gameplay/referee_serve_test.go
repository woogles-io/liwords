package gameplay_test

import (
	"context"
	"testing"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/domino14/word-golib/tilemapping"
	"github.com/matryer/is"
	"github.com/rs/zerolog/log"

	"github.com/woogles-io/liwords/pkg/gameplay"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// These run with xwordgame deciding (XWORDGAME_REFEREE=all) whatever mode
// the rest of the package runs in, and cover the decisions the other tests
// don't reach on it: a challenged play standing under every rule, phonies
// under the triple rule, and a timeout after the opponent went out.

// servedCtx is ctxForTests with xwordgame deciding every game, and turn
// rows written as production writes them.
func servedCtx() context.Context {
	c := *DefaultConfig
	c.XwordgameReferee = "all"
	c.DualWriteTurns = true
	return c.WithContext(log.Logger.WithContext(context.Background()))
}

// servedDelta runs f and returns how many decisions of kind xwordgame served
// during it, failing the test if macondo's copy ever disagreed.
func servedDelta(t *testing.T, kind string, f func()) int64 {
	t.Helper()
	before, divBefore := gameplay.RefereeServed()
	f()
	after, divAfter := gameplay.RefereeServed()
	if divAfter != divBefore {
		t.Fatalf("macondo's copy disagreed with xwordgame %d times", divAfter-divBefore)
	}
	return after[kind] - before[kind]
}

func TestXwordgameDecidesChallenges(t *testing.T) {
	for _, c := range []struct {
		rule   macondopb.ChallengeRule
		phony  bool
		last   macondopb.GameEvent_Type
		bonus  int32
		winner int // when the challenge ends the game, else -1
	}{
		{macondopb.ChallengeRule_SINGLE, false, macondopb.GameEvent_CHALLENGE_BONUS, 0, -1},
		{macondopb.ChallengeRule_FIVE_POINT, false, macondopb.GameEvent_CHALLENGE_BONUS, 5, -1},
		{macondopb.ChallengeRule_TEN_POINT, false, macondopb.GameEvent_CHALLENGE_BONUS, 10, -1},
		{macondopb.ChallengeRule_DOUBLE, false, macondopb.GameEvent_UNSUCCESSFUL_CHALLENGE_TURN_LOSS, 0, -1},
		{macondopb.ChallengeRule_TRIPLE, false, macondopb.GameEvent_TILE_PLACEMENT_MOVE, 0, 0},
		{macondopb.ChallengeRule_SINGLE, true, macondopb.GameEvent_PHONY_TILES_RETURNED, 0, -1},
		{macondopb.ChallengeRule_TEN_POINT, true, macondopb.GameEvent_PHONY_TILES_RETURNED, 0, -1},
		{macondopb.ChallengeRule_TRIPLE, true, macondopb.GameEvent_PHONY_TILES_RETURNED, 0, 1},
	} {
		name := c.rule.String()
		kind := "challenge/" + c.rule.String()
		play := []byte{2, 1, 14, 10, 15} // BANJO
		if c.phony {
			name += "/phony"
			kind += "/phony"
			play = []byte{2, 1, 14, 5, 10} // BANEJ
		}
		t.Run(name, func(t *testing.T) {
			is := is.New(t)
			gs := setupNewGame(func(gr *pb.GameRequest) { gr.ChallengeRule = c.rule })
			defer func() {
				gs.cancel()
				<-gs.donechan
				teardownGame(gs)
			}()
			ctx := servedCtx()
			gs.g.SetRacksForBoth([]*tilemapping.Rack{
				tilemapping.RackFromString("ABEJNOR", gs.g.Alphabet()),
				tilemapping.RackFromString("AGLSYYZ", gs.g.Alphabet()),
			})
			is.NoErr(gs.stores.GameStore.Set(ctx, gs.g))

			n := servedDelta(t, kind, func() {
				_, err := gameplay.HandleEvent(ctx, gs.stores, jesseID, &pb.ClientGameplayEvent{
					Type: pb.ClientGameplayEvent_TILE_PLACEMENT, GameId: gs.g.GameID(),
					PositionCoords: "8D", MachineLetters: play,
				})
				is.NoErr(err)
				_, err = gameplay.HandleEvent(ctx, gs.stores, cesarID, &pb.ClientGameplayEvent{
					Type: pb.ClientGameplayEvent_CHALLENGE_PLAY, GameId: gs.g.GameID(),
				})
				is.NoErr(err)
			})
			is.Equal(n, int64(1)) // xwordgame decided the challenge

			g, err := gs.stores.GameStore.Get(ctx, gs.g.GameID())
			is.NoErr(err)
			evts := g.History().Events
			last := evts[len(evts)-1]
			is.Equal(last.Type, c.last)
			if last.Type == macondopb.GameEvent_CHALLENGE_BONUS {
				is.Equal(last.Bonus, c.bonus)
			}
			if c.phony {
				is.Equal(g.PointsFor(0), 0) // the phony's score came back off
			}
			if c.winner >= 0 {
				is.Equal(g.GameEndReason, pb.GameEndReason_TRIPLE_CHALLENGE)
				is.Equal(g.WinnerIdx, c.winner)
			} else {
				is.Equal(g.GameEndReason, pb.GameEndReason_NONE)
			}
		})
	}
}

// Running out of time after the opponent went out is the final pass, decided
// by xwordgame's ApplyTimeout.
func TestXwordgameDecidesATimeoutPass(t *testing.T) {
	is := is.New(t)
	gs := loadGameForTest("game3", t)
	defer func() {
		gs.cancel()
		<-gs.donechan
		teardownGame(gs)
	}()
	ctx := servedCtx()

	n := servedDelta(t, "timeout-pass", func() {
		gs.nower.Sleep(3750)
		_, err := gameplay.HandleEvent(ctx, gs.stores, cesarID, &pb.ClientGameplayEvent{
			Type: pb.ClientGameplayEvent_TILE_PLACEMENT, GameId: gs.g.GameID(),
			PositionCoords: "1A",
			MachineLetters: []byte{18, 9, 16, 21, 18, 9 | 0x80, 1, 0}, // RIPURiA(N), going out
		})
		is.NoErr(err)
		gs.nower.Sleep(30 * 24 * 3600 * 1000)
		is.NoErr(gameplay.TimedOut(ctx, gs.stores, "qUQkST8CendYA3baHNoPjk", gs.g.GameID()))
	})
	is.Equal(n, int64(1))

	g, err := gs.stores.GameStore.Get(ctx, gs.g.GameID())
	is.NoErr(err)
	is.Equal(g.GameEndReason, pb.GameEndReason_STANDARD) // ended by the pass, not on time
	is.Equal(g.History().PlayState, macondopb.PlayState_GAME_OVER)
}

// A wrong challenge of a going-out play under the double rule ends the game,
// and the challenger's clock pays for the time they took to make it. liwords
// works out whose clock that is from whose turn macondo's copy says it is,
// and a copy rebuilt from a finished game's history had that the wrong way
// round, so the other player was charged, overtime penalty included.
func TestXwordgameChargesTheChallengerWhenTheChallengeEndsTheGame(t *testing.T) {
	is := is.New(t)
	gs := loadGameForTest("double_out", t) // jesse (0) has gone out; cesar (1) to pass or challenge
	defer func() {
		gs.cancel()
		<-gs.donechan
		teardownGame(gs)
	}()
	ctx := servedCtx()
	before := gs.g.Timers.TimeRemaining
	jesse, cesar := before[0], before[1]

	n := servedDelta(t, "challenge/DOUBLE", func() {
		gs.nower.Sleep(10000)
		_, err := gameplay.HandleEvent(ctx, gs.stores, cesarID, &pb.ClientGameplayEvent{
			Type: pb.ClientGameplayEvent_CHALLENGE_PLAY, GameId: gs.g.GameID(),
		})
		is.NoErr(err)
	})
	is.Equal(n, int64(1))

	g, err := gs.stores.GameStore.Get(ctx, gs.g.GameID())
	is.NoErr(err)
	is.Equal(g.GameEndReason, pb.GameEndReason_STANDARD)
	is.Equal(g.Timers.TimeRemaining[1], cesar-10000) // the challenger's clock ran
	is.Equal(g.Timers.TimeRemaining[0], jesse)       // the other player's did not
}
