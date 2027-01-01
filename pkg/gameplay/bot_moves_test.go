package gameplay_test

import (
	"fmt"
	"testing"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/domino14/word-golib/tilemapping"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/gameplay"
	"github.com/woogles-io/liwords/pkg/xwordgame"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// Every kind of move a bot sends reaches PlayMove, the way the bus hands it
// over, and is played under every challenge rule: a play, a pass, an exchange,
// and a challenge of a good play and of a phony. A bot's challenge once went
// to xwordgame as if it were a move, which refuses it, and the bot couldn't
// move.
func TestBotMovesUnderEveryChallengeRule(t *testing.T) {
	banjo := []byte{2, 1, 14, 10, 15}          // BANJO
	banjoer := []byte{2, 1, 14, 10, 15, 5, 18} // BANJOER, a phony
	const jesse, cesar = 0, 1

	type want struct {
		refused bool
		last    macondopb.GameEvent_Type
		bonus   int32
		end     pb.GameEndReason // for a game that ends
		onTurn  int              // who moves next, unless the game is over
		over    bool             // and then who won
		winner  int32
	}
	type botMove struct {
		name   string
		phony  bool // the play before it is BANJOER, not BANJO
		move   func(alph *tilemapping.TileMapping) *xwordgame.Move
		expect func(rule macondopb.ChallengeRule) want
	}
	challenge := func(*tilemapping.TileMapping) *xwordgame.Move { return xwordgame.NewChallengeMove() }
	moves := []botMove{
		{"a play", false, func(alph *tilemapping.TileMapping) *xwordgame.Move {
			s, _ := tilemapping.ToMachineWord("S", alph)
			// BANJOS: an S at I8, BANJO played through.
			return xwordgame.NewPlacementMove(7, 3, false, tilemapping.MachineWord{0, 0, 0, 0, 0, s[0]})
		}, func(macondopb.ChallengeRule) want {
			return want{last: macondopb.GameEvent_TILE_PLACEMENT_MOVE, onTurn: jesse}
		}},
		{"a pass", false, func(*tilemapping.TileMapping) *xwordgame.Move { return xwordgame.NewPassMove() },
			func(macondopb.ChallengeRule) want { return want{last: macondopb.GameEvent_PASS, onTurn: jesse} }},
		{"an exchange", false, func(alph *tilemapping.TileMapping) *xwordgame.Move {
			yyz, _ := tilemapping.ToMachineWord("YYZ", alph)
			return xwordgame.NewExchangeMove(yyz)
		}, func(macondopb.ChallengeRule) want { return want{last: macondopb.GameEvent_EXCHANGE, onTurn: jesse} }},
		{"a challenge of a good play", false, challenge, func(rule macondopb.ChallengeRule) want {
			switch rule {
			case macondopb.ChallengeRule_VOID:
				return want{refused: true}
			case macondopb.ChallengeRule_SINGLE:
				return want{last: macondopb.GameEvent_CHALLENGE_BONUS, onTurn: cesar}
			case macondopb.ChallengeRule_FIVE_POINT:
				return want{last: macondopb.GameEvent_CHALLENGE_BONUS, bonus: 5, onTurn: cesar}
			case macondopb.ChallengeRule_TEN_POINT:
				return want{last: macondopb.GameEvent_CHALLENGE_BONUS, bonus: 10, onTurn: cesar}
			case macondopb.ChallengeRule_DOUBLE:
				return want{last: macondopb.GameEvent_UNSUCCESSFUL_CHALLENGE_TURN_LOSS, onTurn: jesse}
			default: // TRIPLE: a wrong challenge loses the game, and adds no event
				return want{last: macondopb.GameEvent_TILE_PLACEMENT_MOVE, over: true, winner: jesse,
					end: pb.GameEndReason_TRIPLE_CHALLENGE}
			}
		}},
		{"a challenge of a phony", true, challenge, func(rule macondopb.ChallengeRule) want {
			if rule == macondopb.ChallengeRule_TRIPLE { // a right challenge wins it
				return want{last: macondopb.GameEvent_PHONY_TILES_RETURNED, over: true, winner: cesar,
					end: pb.GameEndReason_TRIPLE_CHALLENGE}
			}
			return want{last: macondopb.GameEvent_PHONY_TILES_RETURNED, onTurn: cesar}
		}},
	}
	for _, rule := range []macondopb.ChallengeRule{
		macondopb.ChallengeRule_VOID, macondopb.ChallengeRule_SINGLE, macondopb.ChallengeRule_DOUBLE,
		macondopb.ChallengeRule_FIVE_POINT, macondopb.ChallengeRule_TEN_POINT, macondopb.ChallengeRule_TRIPLE,
	} {
		for _, bm := range moves {
			if bm.phony && rule == macondopb.ChallengeRule_VOID {
				continue // a phony can't be played under void
			}
			t.Run(fmt.Sprintf("%s/%s", rule, bm.name), func(t *testing.T) {
				is := is.New(t)
				ctx := ctxForTests()
				// The rule goes in the request, as a real game's does: liwords
				// reads it from there, xwordgame from the history.
				gs := setupNewGame(func(gr *pb.GameRequest) { gr.ChallengeRule = rule })
				defer func() {
					gs.cancel()
					<-gs.donechan
					teardownGame(gs)
				}()
				setRacks(t, gs.g, "ABEJNOR", "AGLSYYZ")
				is.NoErr(gs.stores.GameStore.Set(ctx, gs.g))

				first := banjo
				if bm.phony {
					first = banjoer
				}
				gs.nower.Sleep(1000)
				_, err := gameplay.HandleEvent(ctx, gs.stores, jesseID, &pb.ClientGameplayEvent{
					Type: pb.ClientGameplayEvent_TILE_PLACEMENT, GameId: gs.g.GameID(),
					PositionCoords: "8D", MachineLetters: first,
				})
				is.NoErr(err)

				// As the bus does with a bot's move: under the lock, on the
				// game as loaded.
				gameLock, err := gs.stores.GameStore.LockGame(ctx, gs.g.GameID())
				is.NoErr(err)
				locked := true
				unlock := func() {
					if locked {
						gameLock.Unlock(ctx)
						locked = false
					}
				}
				defer unlock() // a failure below would otherwise hang teardown
				g := gs.reload(t)
				onTurn := g.PlayerOnTurn()
				is.Equal(g.PlayerIDOnTurn(), cesarID)
				gs.nower.Sleep(1000)
				err = gameplay.PlayMove(ctx, g, gs.stores, cesarID, onTurn, g.TimeRemaining(onTurn),
					bm.move(g.Alphabet()))
				w := bm.expect(rule)
				if w.refused {
					unlock()
					is.True(err != nil)
					return
				}
				is.NoErr(err)
				is.NoErr(gs.stores.GameStore.Set(ctx, g))
				unlock()

				after := gs.reload(t)
				evts := after.History().Events
				// The last event of the move; a game that ended adds its end-rack
				// events after it, so look past those.
				i := len(evts) - 1
				for i > 0 && (evts[i].Type == macondopb.GameEvent_END_RACK_PTS ||
					evts[i].Type == macondopb.GameEvent_END_RACK_PENALTY) {
					i--
				}
				is.Equal(evts[i].Type, w.last)
				is.Equal(evts[i].Bonus, w.bonus)
				if w.over {
					is.Equal(after.Playing(), macondopb.PlayState_GAME_OVER)
					is.Equal(after.History().Winner, w.winner)
					is.Equal(after.GameEndReason, w.end)
					return
				}
				is.Equal(after.Playing(), macondopb.PlayState_PLAYING)
				is.Equal(after.PlayerOnTurn(), w.onTurn)
			})
		}
	}
}
