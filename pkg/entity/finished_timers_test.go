package entity

import (
	"testing"
	"time"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/matryer/is"

	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

func TestFinishedTimers(t *testing.T) {
	ev := func(ty macondopb.GameEvent_Type, p uint32, left int32) *macondopb.GameEvent {
		return &macondopb.GameEvent{Type: ty, PlayerIndex: p, MillisRemaining: left}
	}
	const (
		play    = macondopb.GameEvent_TILE_PLACEMENT_MOVE
		phony   = macondopb.GameEvent_PHONY_TILES_RETURNED
		rackPts = macondopb.GameEvent_END_RACK_PTS
	)
	start := time.UnixMilli(1_700_000_000_000)
	fiveMin := &pb.GameRequest{InitialTimeSeconds: 300, MaxOvertimeMinutes: 1}
	withInc := &pb.GameRequest{InitialTimeSeconds: 300, IncrementSeconds: 5, MaxOvertimeMinutes: 1}
	corres := &pb.GameRequest{InitialTimeSeconds: 1000, IncrementSeconds: 1000,
		TimeBankMinutes: 10, GameMode: pb.GameMode_CORRESPONDENCE}

	for _, c := range []struct {
		name   string
		req    *pb.GameRequest
		events []*macondopb.GameEvent
		reason pb.GameEndReason
		loser  int
		after  time.Duration // how long after the start it ended
		want   []int
		bank   []int64
	}{
		{name: "no moves", req: fiveMin, reason: pb.GameEndReason_FORCE_FORFEIT, want: []int{300_000, 300_000}},
		{name: "last clocks", req: fiveMin, reason: pb.GameEndReason_STANDARD,
			events: []*macondopb.GameEvent{ev(play, 0, 290_000), ev(play, 1, 280_000), ev(play, 0, 200_000), ev(rackPts, 0, 0)},
			want:   []int{200_000, 280_000}},
		{name: "increment", req: withInc, reason: pb.GameEndReason_STANDARD,
			events: []*macondopb.GameEvent{ev(play, 0, 290_000), ev(play, 1, 280_000)},
			want:   []int{295_000, 285_000}},
		{name: "a phony names the challenged player with the challenger's clock", req: fiveMin,
			reason: pb.GameEndReason_STANDARD,
			events: []*macondopb.GameEvent{ev(play, 0, 290_000), ev(phony, 0, 250_000), ev(play, 1, 240_000)},
			want:   []int{290_000, 240_000}},
		{name: "lost on time", req: fiveMin, reason: pb.GameEndReason_TIME, loser: 1, after: time.Hour,
			events: []*macondopb.GameEvent{ev(play, 0, 290_000)},
			want:   []int{290_000, -60_000}},
		{name: "the resigner's clock ran until they resigned", req: fiveMin, reason: pb.GameEndReason_RESIGNED,
			loser: 1, after: 40 * time.Second, // 10 s for the first move, then 30
			events: []*macondopb.GameEvent{ev(play, 0, 290_000)},
			want:   []int{290_000, 270_000}},
		{name: "resigning adds the increment, as a move does", req: withInc, reason: pb.GameEndReason_RESIGNED,
			loser: 1, after: 40 * time.Second,
			events: []*macondopb.GameEvent{ev(play, 0, 290_000)},
			want:   []int{295_000, 275_000}},
		{name: "so does a triple challenge, which the challenger thought about", req: withInc,
			reason: pb.GameEndReason_TRIPLE_CHALLENGE, loser: 1, after: 40 * time.Second,
			events: []*macondopb.GameEvent{ev(play, 0, 290_000)},
			want:   []int{295_000, 275_000}},
		{name: "correspondence: resigning after an overrun costs time bank", req: corres,
			reason: pb.GameEndReason_RESIGNED, loser: 1, after: (995 + 1000 + 60) * time.Second,
			events: []*macondopb.GameEvent{ev(play, 0, 5_000)},
			want:   []int{1_000_000, 1_000_000}, bank: []int64{600_000, 540_000}},
		{name: "correspondence: the clock resets, an overrun comes out of the bank", req: corres,
			reason: pb.GameEndReason_STANDARD,
			events: []*macondopb.GameEvent{ev(play, 0, 5_000), ev(play, 1, -90_000), ev(play, 0, 0), ev(play, 1, -900_000)},
			want:   []int{1_000_000, 1_000_000}, bank: []int64{600_000, 0}},
	} {
		t.Run(c.name, func(t *testing.T) {
			is := is.New(t)
			got := FinishedTimers(c.req, c.events, c.reason, c.loser, start, start.Add(c.after))
			is.Equal(got.TimeRemaining, c.want)
			is.Equal(got.TimeBank, c.bank)
			is.Equal(got.TimeStarted, start.UnixMilli())
		})
	}
	// Nothing to go on: still two clocks.
	is.New(t).Equal(FinishedTimers(nil, nil, pb.GameEndReason_STANDARD, 0, time.Time{}, start).TimeRemaining, []int{0, 0})
}
