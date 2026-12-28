package tournament

import (
	"testing"

	"github.com/matryer/is"

	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// A division whose controls no one has set, such as one made by a sync of
// entrants, gives a removed player forfeit losses.
func TestRemovePlayerDefaultResult(t *testing.T) {
	for name, saved := range map[string]*pb.DivisionControls{
		"new":              nil,
		"saved without it": {},
	} {
		t.Run(name, func(t *testing.T) {
			is := is.New(t)
			tc := NewClassicDivision("t", "A")
			if saved != nil {
				tc.DivisionControls = saved
			}
			alice, bob, carol, dave := irlID("Alice"), irlID("Bob"), irlID("Carol"), irlID("Dave")
			_, err := tc.AddPlayers(makeTournamentPersons(map[string]int32{alice: 4, bob: 3, carol: 2, dave: 1}))
			is.NoErr(err)
			_, _, err = tc.SetRoundControls(defaultRoundControls(3))
			is.NoErr(err)
			is.NoErr(tc.StartRound(true))

			_, err = tc.RemovePlayers(&pb.TournamentPersons{Persons: []*pb.TournamentPerson{{Id: dave}}})
			is.NoErr(err)
			pairing, err := tc.getPairing(dave, 1)
			is.NoErr(err)
			is.Equal(pairing.Players[0], pairing.Players[1])
			is.Equal(pairing.Outcomes[0], pb.TournamentGameResult_FORFEIT_LOSS)
			is.Equal(pairing.Games[0].Scores, []int32{0, -50})
		})
	}
}
