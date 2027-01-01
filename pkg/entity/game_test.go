package entity

import (
	"testing"
	"time"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/matryer/is"

	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// newHistory is a game's history before any move: the clock tests need no
// position, only whose turn it is, which a game without one keeps itself.
func newHistory() *macondopb.GameHistory {
	return &macondopb.GameHistory{
		Players: []*macondopb.PlayerInfo{
			{Nickname: "p1", RealName: "Player 1"},
			{Nickname: "p2", RealName: "Player 2"},
		},
		LastKnownRacks: []string{"", ""},
	}
}

func TestTimeCalc(t *testing.T) {
	is := is.New(t)
	g := NewGame(newHistory(), nil, &pb.GameRequest{InitialTimeSeconds: 60, IncrementSeconds: 0})
	g.SetTimerModule(NewFakeNower(1234))
	g.ResetTimersAndStart()

	now := g.nower.Now()
	g.calculateAndSetTimeRemaining(0, now, false)
	g.calculateAndSetTimeRemaining(1, now, false)

	is.Equal(g.TimeRemaining(0), g.TimeRemaining(1))
	is.Equal(g.TimeRemaining(1), 60000)
}

func TestTimeCalcWithSleep(t *testing.T) {
	is := is.New(t)

	g := NewGame(newHistory(), nil, &pb.GameRequest{InitialTimeSeconds: 60, IncrementSeconds: 0})
	nower := NewFakeNower(1234)
	g.SetTimerModule(nower)

	g.ResetTimersAndStart()
	g.SetPlayerOnTurn(1)
	// "sleep" 3520 ms
	nower.Sleep(3520)
	now := nower.Now()
	g.calculateAndSetTimeRemaining(0, now, false)
	g.calculateAndSetTimeRemaining(1, now, false)
	is.Equal(g.TimeRemaining(0), 60000)
	is.Equal(g.TimeRemaining(1), 60000-3520)
}

func TestTimeCalcWithMultipleSleep(t *testing.T) {
	is := is.New(t)

	g := NewGame(newHistory(), nil, &pb.GameRequest{InitialTimeSeconds: 10, IncrementSeconds: 0})
	nower := NewFakeNower(1234)
	g.SetTimerModule(nower)

	g.ResetTimersAndStart()
	// Simulate a few moves:
	g.SetPlayerOnTurn(1)
	nower.Sleep(1520)
	g.RecordTimeOfMove(1)

	g.SetPlayerOnTurn(0)
	nower.Sleep(2233)
	g.RecordTimeOfMove(0)

	g.SetPlayerOnTurn(1)
	nower.Sleep(1122)
	g.RecordTimeOfMove(1)

	g.SetPlayerOnTurn(0)
	nower.Sleep(755)
	time.Sleep(755 * time.Millisecond)
	now := nower.Now()

	g.calculateAndSetTimeRemaining(0, now, false)

	is.Equal(g.TimeRemaining(0), 10000-2233-755)
	is.Equal(g.TimeRemaining(1), 10000-1520-1122)
}

func TestTimeCalcWithMultipleSleepIncrement(t *testing.T) {
	is := is.New(t)

	g := NewGame(newHistory(), nil, &pb.GameRequest{InitialTimeSeconds: 10, IncrementSeconds: 5})
	nower := NewFakeNower(1234)
	g.SetTimerModule(nower)

	g.ResetTimersAndStart()
	// Simulate a few moves:
	g.SetPlayerOnTurn(1)
	nower.Sleep(1520)
	g.RecordTimeOfMove(1)

	g.SetPlayerOnTurn(0)
	nower.Sleep(2233)
	g.RecordTimeOfMove(0)

	g.SetPlayerOnTurn(1)
	nower.Sleep(1122)
	g.RecordTimeOfMove(1)

	g.SetPlayerOnTurn(0)
	nower.Sleep(755)
	now := nower.Now()

	g.calculateAndSetTimeRemaining(0, now, false)

	is.Equal(g.TimeRemaining(0), 10000-2233-755+5000)
	is.Equal(g.TimeRemaining(1), 10000-1520-1122+5000+5000)
}

// A finished game's refresher shows the clocks as they stood at its end: the
// time since is charged to nobody, whoever the history leaves on turn.
func TestRefresherOfAFinishedGameKeepsItsClocks(t *testing.T) {
	is := is.New(t)
	g := NewGame(newHistory(), nil, &pb.GameRequest{InitialTimeSeconds: 60, MaxOvertimeMinutes: 1})
	g.MetaEvents = &MetaEventData{}
	nower := NewFakeNower(1234)
	g.SetTimerModule(nower)
	g.ResetTimersAndStart()
	nower.Sleep(5000)
	g.RecordTimeOfMove(0)
	g.SetGameEndReason(pb.GameEndReason_STANDARD)

	nower.Sleep(24 * 3600 * 1000)
	hre := g.HistoryRefresherEvent()
	is.Equal(hre.TimePlayer1, int32(55000))
	is.Equal(hre.TimePlayer2, int32(60000))
}
