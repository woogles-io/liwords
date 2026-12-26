package entity

import (
	"time"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"

	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// FinishedTimers is a finished game's clocks as they stood when it ended,
// worked out from its events: a game's clocks are stored only while it is
// live (ongoing_games). An event records how much time its player had left,
// before the increment, so the events are replayed the way the server ran the
// clocks.
//
// Close, not exact, in two cases it has no record of: time a player or a
// league manager added during the game, and the time a player spent on turn
// before resigning or making a triple challenge, as startedAt is only
// approximate.
func FinishedTimers(req *pb.GameRequest, events []*macondopb.GameEvent,
	reason pb.GameEndReason, loserIdx int, startedAt, endedAt time.Time) Timers {

	t := Timers{TimeOfLastUpdate: endedAt.UnixMilli(), TimeRemaining: []int{0, 0}}
	if !startedAt.IsZero() {
		t.TimeStarted = startedAt.UnixMilli()
	}
	if req == nil {
		return t
	}
	initial, increment := int(req.InitialTimeSeconds)*1000, int(req.IncrementSeconds)*1000
	t.TimeRemaining = []int{initial, initial}
	t.MaxOvertime = int(req.MaxOvertimeMinutes)
	t.IncrementSeconds = req.IncrementSeconds
	lowest := -t.MaxOvertime * 60000

	correspondence := req.GameMode == pb.GameMode_CORRESPONDENCE
	if correspondence {
		bank := int64(req.TimeBankMinutes) * 60000
		t.TimeBank = []int64{bank, bank}
		t.ResetToIncrementAfterTurn = true
	}

	onTurn, turnStart := 0, t.TimeStarted
	for _, e := range events {
		p, left := int(e.PlayerIndex), int(e.MillisRemaining)
		if p != 0 && p != 1 {
			continue
		}
		switch e.Type {
		case macondopb.GameEvent_TILE_PLACEMENT_MOVE, macondopb.GameEvent_PASS,
			macondopb.GameEvent_EXCHANGE, macondopb.GameEvent_UNSUCCESSFUL_CHALLENGE_TURN_LOSS:
			turnStart += int64(t.TimeRemaining[p] - left)
			onTurn = 1 - p
			if correspondence {
				// An overrun comes out of the bank; the clock starts afresh.
				if left < 0 {
					t.TimeBank[p] = max(0, t.TimeBank[p]+int64(left))
				}
				t.TimeRemaining[p] = increment
			} else {
				t.TimeRemaining[p] = max(left+increment, lowest)
			}
		}
	}

	switch {
	case reason == pb.GameEndReason_TIME && (loserIdx == 0 || loserIdx == 1):
		t.TimeRemaining[loserIdx] = lowest // as setTimedOut has it
	case (reason == pb.GameEndReason_RESIGNED || reason == pb.GameEndReason_TRIPLE_CHALLENGE) && t.TimeStarted != 0:
		// The clock of whoever was on turn ran until then, and the server took
		// it for a move, with its increment (RecordTimeOfMove).
		spent := max(int(t.TimeOfLastUpdate-turnStart), 0)
		if correspondence {
			t.TimeBank[onTurn] = max(0, t.TimeBank[onTurn]-int64(max(spent-increment, 0)))
			t.TimeRemaining[onTurn] = increment
		} else {
			t.TimeRemaining[onTurn] = max(t.TimeRemaining[onTurn]-spent+increment, lowest)
		}
	}
	return t
}
