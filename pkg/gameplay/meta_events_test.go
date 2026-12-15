package gameplay_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/lithammer/shortuuid/v4"
	"github.com/matryer/is"
	"github.com/rs/zerolog/log"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"

	"github.com/woogles-io/liwords/pkg/gameplay"
)

func TestHandleAbort(t *testing.T) {
	is := is.New(t)
	gsetup := setupNewGame()
	evtID := shortuuid.New()

	// Jesse requests an abort.
	metaEvt := &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_REQUEST_ABORT,
		PlayerId:    "3xpEkpRAy3AizbVmDg3kdi", // "jesse"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err := gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)

	is.NoErr(err)

	// Cesar accepts the abort
	metaEvt = &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_ABORT_ACCEPTED,
		PlayerId:    "xjCWug7EZtDxDHX5fRZTLo", // "cesar4"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err = gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)
	is.NoErr(err)

	gsetup.cancel()
	<-gsetup.donechan

	// expected events: game history, request abort, game deletion (from lobby),
	// game ended event, active game entry, abort accepted
	log.Debug().Interface("evts", gsetup.consumer.evts).Msg("evts")
	is.Equal(len(gsetup.consumer.evts), 6)
	is.Equal(gsetup.reload(t).Playing(), macondopb.PlayState_GAME_OVER)

	teardownGame(gsetup)
}

// Once a game is further along than AbortDisallowTurns, it can't be
// cancelled.
func TestHandleAbortTooManyTurns(t *testing.T) {
	is := is.New(t)
	ctx := context.Background()
	gsetup := setupNewGame()
	defer teardownGame(gsetup)
	setRacks(t, gsetup.g, "ACDEILT", "BEGHMOS")
	is.NoErr(gsetup.stores.GameStore.Set(ctx, gsetup.g))

	// Eight events, never six scoreless in a row: CAT, four passes, CATS,
	// two more passes.
	place := func(coords string, letters ...byte) *pb.ClientGameplayEvent {
		return &pb.ClientGameplayEvent{Type: pb.ClientGameplayEvent_TILE_PLACEMENT,
			PositionCoords: coords, MachineLetters: letters}
	}
	pass := &pb.ClientGameplayEvent{Type: pb.ClientGameplayEvent_PASS}
	jesse, cesar := "3xpEkpRAy3AizbVmDg3kdi", "xjCWug7EZtDxDHX5fRZTLo"
	for _, m := range []struct {
		user string
		cge  *pb.ClientGameplayEvent
	}{
		{jesse, place("8G", 3, 1, 20)}, // CAT
		{cesar, pass}, {jesse, pass}, {cesar, pass}, {jesse, pass},
		{cesar, place("8G", 0, 0, 0, 19)}, // CATS
		{jesse, pass}, {cesar, pass},
	} {
		cge := proto.Clone(m.cge).(*pb.ClientGameplayEvent)
		cge.GameId = gsetup.g.GameID()
		gsetup.nower.Sleep(1000)
		_, err := gameplay.HandleEvent(ctx, gsetup.stores, m.user, cge)
		is.NoErr(err)
	}
	g := gsetup.reload(t)
	is.True(len(g.History().Events) > gameplay.AbortDisallowTurns)

	// Jesse requests an abort.
	err := gameplay.HandleMetaEvent(ctx, &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_REQUEST_ABORT,
		PlayerId:    jesse,
		GameId:      gsetup.g.GameID(),
		OrigEventId: shortuuid.New(),
	}, gsetup.consumer.ch, gsetup.stores)
	is.Equal(err, gameplay.ErrTooManyTurns)

	// Nothing changed: no request pending, the game as it was.
	after := gsetup.reload(t)
	is.Equal(len(after.History().Events), len(g.History().Events))
	is.Equal(len(after.MetaEvents.Events), 0)
	is.Equal(after.Playing(), macondopb.PlayState_PLAYING)

	gsetup.cancel()
	<-gsetup.donechan
}

func TestHandleAbortAcceptWrongId(t *testing.T) {
	is := is.New(t)
	gsetup := setupNewGame()
	evtID := shortuuid.New()

	// Jesse requests an abort.
	metaEvt := &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_REQUEST_ABORT,
		PlayerId:    "3xpEkpRAy3AizbVmDg3kdi", // "jesse"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err := gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)

	is.NoErr(err)

	// Cesar accepts the abort but passes in a wrong event id.
	metaEvt = &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_ABORT_ACCEPTED,
		PlayerId:    "xjCWug7EZtDxDHX5fRZTLo", // "cesar4"
		GameId:      gsetup.g.GameID(),
		OrigEventId: "FOOBAR",
	}

	err = gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)
	is.Equal(err, gameplay.ErrNoMatchingEvent)

	gsetup.cancel()
	<-gsetup.donechan

	// expected events: game history, request abort
	log.Debug().Interface("evts", gsetup.consumer.evts).Msg("evts")
	is.Equal(len(gsetup.consumer.evts), 2)

	teardownGame(gsetup)
}

func TestHandleAbortDeny(t *testing.T) {
	is := is.New(t)
	gsetup := setupNewGame()
	evtID := shortuuid.New()

	// Jesse requests an abort.
	metaEvt := &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_REQUEST_ABORT,
		PlayerId:    "3xpEkpRAy3AizbVmDg3kdi", // "jesse"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err := gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)

	is.NoErr(err)

	// Cesar denies the abort.
	metaEvt = &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_ABORT_DENIED,
		PlayerId:    "xjCWug7EZtDxDHX5fRZTLo", // "cesar4"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err = gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)
	is.NoErr(err)

	gsetup.cancel()
	<-gsetup.donechan

	// expected events: game history, request abort, deny abort
	log.Debug().Interface("evts", gsetup.consumer.evts).Msg("evts")
	is.Equal(len(gsetup.consumer.evts), 3)

	teardownGame(gsetup)
}

func TestHandleTooManyAborts(t *testing.T) {
	is := is.New(t)
	gsetup := setupNewGame()
	evtID := shortuuid.New()

	// Jesse requests an abort.
	metaEvt := &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_REQUEST_ABORT,
		PlayerId:    "3xpEkpRAy3AizbVmDg3kdi", // "jesse"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err := gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)

	is.NoErr(err)

	// Cesar denies the abort.
	metaEvt = &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_ABORT_DENIED,
		PlayerId:    "xjCWug7EZtDxDHX5fRZTLo", // "cesar4"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err = gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)
	is.NoErr(err)

	// Jesse requests an abort again.
	metaEvt = &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_REQUEST_ABORT,
		PlayerId:    "3xpEkpRAy3AizbVmDg3kdi", // "jesse"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err = gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)
	is.Equal(err, gameplay.ErrTooManyAborts)

	gsetup.cancel()
	<-gsetup.donechan

	// expected events: game history, request abort, deny abort. The second
	// request never gets sent.
	log.Debug().Interface("evts", gsetup.consumer.evts).Msg("evts")
	is.Equal(len(gsetup.consumer.evts), 3)

	teardownGame(gsetup)
}

func TestHandleAbortTooLate(t *testing.T) {
	is := is.New(t)
	gsetup := setupNewGame()
	evtID := shortuuid.New()

	// cesar4 requests an abort after waiting too long.
	// jesse's timer has been running this whole time.
	// Sleep almost 25 minutes (the full time)
	gsetup.nower.Sleep((25*60 - 10) * 1000)

	metaEvt := &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_REQUEST_ABORT,
		PlayerId:    "xjCWug7EZtDxDHX5fRZTLo", // "cesar4"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err := gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)

	is.Equal(err, gameplay.ErrPleaseWaitToEnd)

	gsetup.cancel()
	<-gsetup.donechan

	// expected events: game history
	log.Debug().Interface("evts", gsetup.consumer.evts).Msg("evts")
	is.Equal(len(gsetup.consumer.evts), 1)

	teardownGame(gsetup)
}

func TestHandleAbortAutoaccept(t *testing.T) {
	is := is.New(t)
	gsetup := setupNewGame()
	evtID := shortuuid.New()

	metaEvt := &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_REQUEST_ABORT,
		PlayerId:    "xjCWug7EZtDxDHX5fRZTLo", // "cesar4"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err := gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)

	is.NoErr(err)

	// Sleep 61 seconds
	gsetup.nower.Sleep(61 * 1000)

	metaEvt = &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_TIMER_EXPIRED,
		PlayerId:    "xjCWug7EZtDxDHX5fRZTLo", // "cesar4"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err = gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)
	is.NoErr(err)

	gsetup.cancel()
	<-gsetup.donechan

	// expected events: game history, request abort, game deletion (from lobby),
	// game ended event, active game entry
	log.Debug().Interface("evts", gsetup.consumer.evts).Msg("evts")
	is.Equal(len(gsetup.consumer.evts), 5)

	teardownGame(gsetup)
}

func TestHandleAbortAutoacceptTooEarly(t *testing.T) {
	is := is.New(t)
	gsetup := setupNewGame()
	evtID := shortuuid.New()

	metaEvt := &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_REQUEST_ABORT,
		PlayerId:    "xjCWug7EZtDxDHX5fRZTLo", // "cesar4"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err := gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)

	is.NoErr(err)

	// Sleep 59 seconds
	gsetup.nower.Sleep(59 * 1000)

	metaEvt = &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_TIMER_EXPIRED,
		PlayerId:    "xjCWug7EZtDxDHX5fRZTLo", // "cesar4"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err = gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)
	is.Equal(err, gameplay.ErrMetaEventExpirationIncorrect)

	gsetup.cancel()
	<-gsetup.donechan

	// expected events: game history, request abort
	// this game wasn't aborted (this really shouldn't happen in the front end tho)
	log.Debug().Interface("evts", gsetup.consumer.evts).Msg("evts")
	is.Equal(len(gsetup.consumer.evts), 2)

	teardownGame(gsetup)
}

func TestHandleAbortDenyThenAccept(t *testing.T) {
	is := is.New(t)
	gsetup := setupNewGame()
	evtID := shortuuid.New()

	// Jesse requests an abort.
	metaEvt := &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_REQUEST_ABORT,
		PlayerId:    "3xpEkpRAy3AizbVmDg3kdi", // "jesse"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err := gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)

	is.NoErr(err)

	// Cesar denies the abort
	metaEvt = &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_ABORT_DENIED,
		PlayerId:    "xjCWug7EZtDxDHX5fRZTLo", // "cesar4"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err = gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)
	is.NoErr(err)

	gsetup.nower.Sleep(120 * 1000)
	// Now cesar is losing, can he accept an abort he denied? What a cheater!
	metaEvt = &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_ABORT_ACCEPTED,
		PlayerId:    "xjCWug7EZtDxDHX5fRZTLo", // "cesar4"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err = gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)
	is.Equal(err, gameplay.ErrNoMatchingEvent)

	gsetup.cancel()
	<-gsetup.donechan

	// expected events: game history, request abort, deny abort
	log.Debug().Interface("evts", gsetup.consumer.evts).Msg("evts")
	is.Equal(len(gsetup.consumer.evts), 3)

	teardownGame(gsetup)
}

// Both aborting can just be handled by the front-end accepting an outstanding
// abort request.
// func TestBothAbort(t *testing.T) {
// 	is := is.New(t)
// 	gsetup := setupNewGame()

// 	// Jesse requests an abort.
// 	metaEvt := &pb.GameMetaEvent{
// 		Timestamp:   timestamppb.New(time.Now()),
// 		Type:        pb.GameMetaEvent_REQUEST_ABORT,
// 		PlayerId:    "3xpEkpRAy3AizbVmDg3kdi", // "jesse"
// 		GameId:      gsetup.g.GameID(),
// 		OrigEventId: shortuuid.New(),
// 	}

// 	err := gameplay.HandleMetaEvent(context.Background(), metaEvt,
// 		gsetup.consumer.ch, gsetup.gstore, gsetup.ustore, gsetup.nstore, gsetup.lstore,
// 		gsetup.tstore)

// 	is.NoErr(err)

// 	// At nearly the same time cesar4 requests an abort. The abort should
// 	// just go through.
// 	metaEvt = &pb.GameMetaEvent{
// 		Timestamp:   timestamppb.New(time.Now()),
// 		Type:        pb.GameMetaEvent_REQUEST_ABORT,
// 		PlayerId:    "xjCWug7EZtDxDHX5fRZTLo", // "jesse"
// 		GameId:      gsetup.g.GameID(),
// 		OrigEventId: shortuuid.New(),
// 	}
// 	err = gameplay.HandleMetaEvent(context.Background(), metaEvt,
// 		gsetup.consumer.ch, gsetup.gstore, gsetup.ustore, gsetup.nstore, gsetup.lstore,
// 		gsetup.tstore)

// 	is.NoErr(err)

// 	gsetup.cancel()
// 	<-gsetup.donechan

// 	// expected events: game history, request abort, request abort, game deletion (from lobby),
// 	// game ended event, abort accepted
// 	log.Debug().Interface("evts", gsetup.consumer.evts).Msg("evts")
// 	is.Equal(len(gsetup.consumer.evts), 6)
// 	is.Equal(gsetup.reload(t).Playing(), macondopb.PlayState_GAME_OVER)

// 	teardownGame(gsetup)
// }

// Test that making a play auto-answers/cancels a nudge.
// XXX: Should this also be done only on the front end?
// It's a pain to do this on the backend.
// func TestPlayCancelsNudge(t *testing.T) {
// 	is := is.New(t)
// 	gsetup := setupNewGame()
// 	evtID := shortuuid.New()

// 	metaEvt := &pb.GameMetaEvent{
// 		Timestamp:   timestamppb.New(time.Now()),
// 		Type:        pb.GameMetaEvent_REQUEST_ADJUDICATION,
// 		PlayerId:    "xjCWug7EZtDxDHX5fRZTLo", // "cesar4"
// 		GameId:      gsetup.g.GameID(),
// 		OrigEventId: evtID,
// 	}

// 	err := gameplay.HandleMetaEvent(context.Background(), metaEvt,
// 		gsetup.consumer.ch, gsetup.gstore, gsetup.ustore, gsetup.nstore, gsetup.lstore,
// 		gsetup.tstore)

// 	is.NoErr(err)

// 	// Jesse makes a play instead of answering the adjudication.
// 	cge := &pb.ClientGameplayEvent{
// 		Type:           pb.ClientGameplayEvent_TILE_PLACEMENT,
// 		GameId:         gsetup.g.GameID(),
// 		PositionCoords: "8D",
// 		Tiles:          "BANJO",
// 	}
// 	gsetup.g.SetRacksForBoth([]*alphabet.Rack{
// 		alphabet.RackFromString("AGLSYYZ", gsetup.g.Alphabet()),
// 		alphabet.RackFromString("ABEJNOR", gsetup.g.Alphabet()),
// 	})
// 	// "jesse" plays a word after some time
// 	gsetup.nower.Sleep(3750) // 3.75 secs
// 	_, err = gameplay.HandleEvent(context.Background(), gsetup.gstore, gsetup.ustore,
// 		gsetup.lstore, gsetup.tstore, "3xpEkpRAy3AizbVmDg3kdi", cge)
// 	is.NoErr(err)
// 	// Sleep longer than the nudge interval of seconds
// 	gsetup.nower.Sleep(180 * 1000)

// 	metaEvt = &pb.GameMetaEvent{
// 		Timestamp:   timestamppb.New(time.Now()),
// 		Type:        pb.GameMetaEvent_TIMER_EXPIRED,
// 		PlayerId:    "xjCWug7EZtDxDHX5fRZTLo", // "cesar4"
// 		GameId:      gsetup.g.GameID(),
// 		OrigEventId: evtID,
// 	}

// 	err = gameplay.HandleMetaEvent(context.Background(), metaEvt,
// 		gsetup.consumer.ch, gsetup.gstore, gsetup.ustore, gsetup.nstore, gsetup.lstore,
// 		gsetup.tstore)
// 	is.NoErr(err)

// 	gsetup.cancel()
// 	<-gsetup.donechan

// 	// expected events: game history, request abort, game deletion (from lobby),
// 	// game ended event
// 	log.Debug().Interface("evts", gsetup.consumer.evts).Msg("evts")
// 	is.Equal(len(gsetup.consumer.evts), 4)

// 	teardownGame(gsetup)
// }

func TestNudgeTimeRestrictions(t *testing.T) {
	is := is.New(t)
	gsetup := setupNewGame(
		WithIncrementSeconds(0),
		WithMaxOvertimeMinutes(2),
		WithInitialTimeSeconds(15),
	)
	evtID := shortuuid.New()

	metaEvt := &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_REQUEST_ADJUDICATION,
		PlayerId:    "xjCWug7EZtDxDHX5fRZTLo", // "cesar4"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	// No error: there are 2 minutes and 15 seconds left,
	// accounting for overtime
	err := gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)
	is.NoErr(err)

	// Jesse dismisses the nudge
	metaEvt = &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_ADJUDICATION_DENIED,
		PlayerId:    "3xpEkpRAy3AizbVmDg3kdi", // "jesse"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}
	err = gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)
	is.NoErr(err)

	// Sleep 16 seconds, leading to 1 minute and 59 seconds left
	// and invalidating the nudge
	gsetup.nower.Sleep(16 * 1000)
	metaEvt = &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_REQUEST_ADJUDICATION,
		PlayerId:    "xjCWug7EZtDxDHX5fRZTLo", // "cesar4"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}
	err = gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)
	is.Equal(err, gameplay.ErrPleaseWaitToEnd)

	gsetup.cancel()
	<-gsetup.donechan

	teardownGame(gsetup)
}

// test disallow abort AND adjudication to be sent

func TestDisallowAbortAndAdjudication(t *testing.T) {
	is := is.New(t)
	gsetup := setupNewGame()

	// Jesse requests an abort.
	metaEvt := &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_REQUEST_ABORT,
		PlayerId:    "3xpEkpRAy3AizbVmDg3kdi", // "jesse"
		GameId:      gsetup.g.GameID(),
		OrigEventId: shortuuid.New(),
	}

	err := gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)

	is.NoErr(err)

	// Jesse requests an adjudication
	metaEvt = &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_REQUEST_ADJUDICATION,
		PlayerId:    "3xpEkpRAy3AizbVmDg3kdi",
		GameId:      gsetup.g.GameID(),
		OrigEventId: shortuuid.New(),
	}

	err = gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)
	is.Equal(err, gameplay.ErrAlreadyOutstandingRequest)

	gsetup.cancel()
	<-gsetup.donechan

	// expected events: game history, request abort
	log.Debug().Interface("evts", gsetup.consumer.evts).Msg("evts")
	is.Equal(len(gsetup.consumer.evts), 2)
	is.Equal(gsetup.reload(t).Playing(), macondopb.PlayState_PLAYING)

	teardownGame(gsetup)
}

func TestDisallowAnonymousAbortCreation(t *testing.T) {
	is := is.New(t)
	gsetup := setupNewGame()

	evtID := shortuuid.New()
	// troll requests an abort.
	metaEvt := &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_REQUEST_ABORT,
		PlayerId:    "ANON_TROLL!",
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err := gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)

	is.Equal(err, gameplay.ErrNotAllowed)

	gsetup.cancel()
	<-gsetup.donechan

	is.Equal(gsetup.reload(t).Playing(), macondopb.PlayState_PLAYING)

	// expected events: game history
	log.Debug().Interface("evts", gsetup.consumer.evts).Msg("evts")
	is.Equal(len(gsetup.consumer.evts), 1)

	teardownGame(gsetup)
}

func TestDisallowAnonymousAbortAcceptance(t *testing.T) {
	is := is.New(t)
	gsetup := setupNewGame()

	evtID := shortuuid.New()
	// Jesse requests an abort.
	metaEvt := &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_REQUEST_ABORT,
		PlayerId:    "3xpEkpRAy3AizbVmDg3kdi", // "jesse"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err := gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)

	is.NoErr(err)

	// Some rando accepts the abort
	metaEvt = &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_ABORT_ACCEPTED,
		PlayerId:    "ANONYMOUS-TROLL?",
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err = gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)
	is.Equal(err, gameplay.ErrNotAllowed)

	gsetup.cancel()
	<-gsetup.donechan

	is.Equal(gsetup.reload(t).Playing(), macondopb.PlayState_PLAYING)

	// expected events: game history, request abort
	log.Debug().Interface("evts", gsetup.consumer.evts).Msg("evts")
	is.Equal(len(gsetup.consumer.evts), 2)

	teardownGame(gsetup)
}

func TestDisallowSamePlayerAbortAcceptance(t *testing.T) {
	is := is.New(t)
	gsetup := setupNewGame()

	evtID := shortuuid.New()
	// Jesse requests an abort.
	metaEvt := &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_REQUEST_ABORT,
		PlayerId:    "3xpEkpRAy3AizbVmDg3kdi", // "jesse"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err := gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)

	is.NoErr(err)

	// Jesse accepts the abort
	metaEvt = &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_ABORT_ACCEPTED,
		PlayerId:    "3xpEkpRAy3AizbVmDg3kdi", // "jesse"
		GameId:      gsetup.g.GameID(),
		OrigEventId: evtID,
	}

	err = gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)
	is.Equal(err, gameplay.ErrCannotAcceptOwnEvents)

	gsetup.cancel()
	<-gsetup.donechan

	is.Equal(gsetup.reload(t).Playing(), macondopb.PlayState_PLAYING)

	// expected events: game history, request abort
	log.Debug().Interface("evts", gsetup.consumer.evts).Msg("evts")
	is.Equal(len(gsetup.consumer.evts), 2)

	teardownGame(gsetup)
}

func TestAddTimeDoesNotBroadcastRacksToGameChannel(t *testing.T) {
	is := is.New(t)
	gsetup := setupNewGame()
	// Add-time is now gated to casual games, so make this one casual; otherwise
	// the ADD_TIME event is rejected and no history refresher is broadcast.
	gsetup.g.GameReq.RatingMode = pb.RatingMode_CASUAL
	// And save it: HandleMetaEvent reads the game from the store, not from here.
	is.NoErr(gsetup.stores.GameStore.Set(context.Background(), gsetup.g))

	// Jesse adds time to their opponent.
	opponentIdx := -1
	for i, p := range gsetup.g.History().Players {
		if p.UserId != "3xpEkpRAy3AizbVmDg3kdi" {
			opponentIdx = i
		}
	}
	opponentTimeBefore := gsetup.g.TimeRemaining(opponentIdx)

	metaEvt := &pb.GameMetaEvent{
		Timestamp:   timestamppb.New(time.Now()),
		Type:        pb.GameMetaEvent_ADD_TIME,
		PlayerId:    "3xpEkpRAy3AizbVmDg3kdi", // "jesse"
		GameId:      gsetup.g.GameID(),
		OrigEventId: shortuuid.New(),
	}

	err := gameplay.HandleMetaEvent(context.Background(), metaEvt,
		gsetup.consumer.ch, gsetup.stores)
	is.NoErr(err)

	gsetup.cancel()
	<-gsetup.donechan

	is.Equal(gsetup.reload(t).TimeRemaining(opponentIdx), opponentTimeBefore+15000)

	// History refreshers contain both players' racks. They must never be
	// published to the plain game channel, which is unsanitized; they should
	// go to each player's user channel (sanitized by the bus) and to gametv.
	refresherCt := 0
	for _, evt := range gsetup.consumer.evts {
		if evt.Type != pb.MessageType_GAME_HISTORY_REFRESHER {
			continue
		}
		refresherCt++
		userAudiences := 0
		for _, aud := range evt.Audience() {
			is.True(!strings.HasPrefix(aud, "game."))
			if strings.HasPrefix(aud, "user.") {
				userAudiences++
			}
		}
		is.Equal(userAudiences, 2)
	}
	// one refresher from StartGame, one from the ADD_TIME event.
	is.Equal(refresherCt, 2)

	teardownGame(gsetup)
}

func TestHandleAddTimeRejectedInRatedGame(t *testing.T) {
	is := is.New(t)
	gsetup := setupNewGame()
	// The default test game is rated: add-time must be rejected server-side.
	is.Equal(gsetup.g.GameReq.RatingMode, pb.RatingMode_RATED)
	err := gameplay.HandleMetaEvent(context.Background(), &pb.GameMetaEvent{
		Timestamp: timestamppb.New(time.Now()),
		Type:      pb.GameMetaEvent_ADD_TIME,
		PlayerId:  "3xpEkpRAy3AizbVmDg3kdi", // "jesse"
		GameId:    gsetup.g.GameID(),
	}, gsetup.consumer.ch, gsetup.stores)
	is.Equal(err, gameplay.ErrNotAllowed)
	gsetup.cancel()
	<-gsetup.donechan
	teardownGame(gsetup)
}
