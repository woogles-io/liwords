package gameplay_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/matryer/is"
	"github.com/rs/zerolog/log"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/gameplay"
	"github.com/woogles-io/liwords/pkg/stores"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

var pkg = "gameplay_test"

func ctxForTests() context.Context {
	ctx := context.Background()
	ctx = log.Logger.WithContext(ctx)
	ctx = DefaultConfig.WithContext(ctx)
	return ctx
}

// func gameStore(userStore pkguser.Store) (*config.Config, *game.Cache) {
// 	cfg := DefaultConfig
// 	cfg.DBConnDSN = common.TestingPostgresConnDSN(pkg)

// 	tmp, err := game.NewDBStore(&cfg, userStore)
// 	if err != nil {
// 		log.Fatal().Err(err).Msg("error")
// 	}
// 	gameStore := game.NewCache(tmp)
// 	return &cfg, gameStore
// }

// func tournamentStore(cfg *config.Config, gs *game.Cache) tournament.TournamentStore {
// 	tmp, err := ts.NewDBStore(cfg, gs)
// 	if err != nil {
// 		log.Fatal().Err(err).Msg("error")
// 	}
// 	tournamentStore := ts.NewCache(tmp)
// 	return tournamentStore
// }

type evtConsumer struct {
	evts []*entity.EventWrapper
	ch   chan *entity.EventWrapper
}

func (ec *evtConsumer) consumeEventChan(ctx context.Context,
	ch chan *entity.EventWrapper,
	done chan bool) {

	ec.ch = ch

	defer func() { done <- true }()
	for {
		select {
		case msg := <-ch:
			ec.evts = append(ec.evts, msg)
		case <-ctx.Done():
			return
		}
	}
}

type TestGameOption func(*pb.GameRequest)

func WithIncrementSeconds(seconds int32) TestGameOption {
	return func(gr *pb.GameRequest) {
		gr.IncrementSeconds = seconds
	}
}

func WithMaxOvertimeMinutes(minutes int32) TestGameOption {
	return func(gr *pb.GameRequest) {
		gr.MaxOvertimeMinutes = minutes
	}
}

func WithInitialTimeSeconds(seconds int32) TestGameOption {
	return func(gr *pb.GameRequest) {
		gr.InitialTimeSeconds = seconds
	}
}

func makeGame(cfg *config.Config, stores *stores.Stores, opts ...TestGameOption) (
	*entity.Game, *entity.FakeNower, context.CancelFunc, chan bool, *evtConsumer) {

	ctx := ctxForTests()
	cesar, _ := stores.UserStore.Get(ctx, "cesar4")
	jesse, _ := stores.UserStore.Get(ctx, "jesse")
	// see the gameReq in game_stats_test.go in this package
	gr := proto.Clone(gameReq).(*pb.GameRequest)

	gr.IncrementSeconds = 5
	gr.MaxOvertimeMinutes = 0

	// Apply any custom options
	for _, opt := range opts {
		opt(gr)
	}

	g, _ := gameplay.InstantiateNewGame(ctx, stores.GameStore, cfg, [2]*entity.User{jesse, cesar},
		gr, nil)

	ch := make(chan *entity.EventWrapper)
	donechan := make(chan bool)
	consumer := &evtConsumer{}
	stores.GameStore.SetGameEventChan(ch)

	cctx, cancel := context.WithCancel(ctx)
	go consumer.consumeEventChan(cctx, ch, donechan)

	nower := entity.NewFakeNower(1234)
	g.SetTimerModule(nower)
	// Games are no longer held in memory, so every load builds a fresh entity
	// and installs a timer module from this factory. Without it a reloaded game
	// gets a real clock and the fake one only ever applies to the copy the test
	// happens to hold.
	stores.GameStore.SetTimerModuleCreator(func() entity.Nower {
		return nower
	})

	gameplay.StartGame(ctx, stores, ch, g)

	return g, nower, cancel, donechan, consumer
}

func TestInitializeGame(t *testing.T) {
	is := is.New(t)
	gs := setupNewGame()

	is.Equal(gs.g.PlayerOnTurn(), 0)
	gs.cancel()
	<-gs.donechan
	// It should just be a single GameHistory event.
	is.Equal(len(gs.consumer.evts), 1)
	teardownGame(gs)
}

func TestWrongTurn(t *testing.T) {
	is := is.New(t)
	gs := setupNewGame()

	is.Equal(gs.g.PlayerOnTurn(), 0)

	cge := &pb.ClientGameplayEvent{
		Type:           pb.ClientGameplayEvent_TILE_PLACEMENT,
		GameId:         gs.g.GameID(),
		PositionCoords: "8D",
		MachineLetters: []byte{2, 1, 14, 10, 15},
	}
	ctx := ctxForTests()
	// User ID below is "cesar4" who's not on turn.
	_, err := gameplay.HandleEvent(ctx, gs.stores, "xjCWug7EZtDxDHX5fRZTLo", cge)

	is.Equal(err.Error(), "player not on turn")

	gs.cancel()
	<-gs.donechan
	// It should just be a single GameHistory event.
	is.Equal(len(gs.consumer.evts), 1)
	teardownGame(gs)
}

func Test5ptBadWord(t *testing.T) {
	is := is.New(t)
	gs := setupNewGame()

	ctx := ctxForTests()

	cge := &pb.ClientGameplayEvent{
		Type:           pb.ClientGameplayEvent_TILE_PLACEMENT,
		GameId:         gs.g.GameID(),
		PositionCoords: "8D",
		MachineLetters: []byte{2, 1, 14, 10, 15},
	}
	setRacks(t, gs.g, "ABEJNOR", "AGLSYYZ")
	// Save them: HandleEvent loads its own copy of the game, and these racks
	// only exist in this one until they are written.
	is.NoErr(gs.stores.GameStore.Set(ctx, gs.g))
	// "jesse" plays a word after some time
	gs.nower.Sleep(3750) // 3.75 secs
	_, err := gameplay.HandleEvent(ctx, gs.stores, "3xpEkpRAy3AizbVmDg3kdi", cge)

	is.NoErr(err)

	// Kill the go-routine and let's see the events.
	gs.cancel()
	<-gs.donechan

	is.Equal(len(gs.consumer.evts), 2)
	// get some fields to make sure the move was played properly.
	evt := gs.consumer.evts[1].Event.(*pb.ServerGameplayEvent)
	is.Equal(evt.Event.Score, int32(34))
	is.Equal(evt.UserId, "3xpEkpRAy3AizbVmDg3kdi")
	// starting time is 25*60 secs, plus a 5-second increment, and they spent 3750 ms on the move.
	// TimeRemaining is in ms.
	is.Equal(evt.TimeRemaining, int32((25*60000)+1250))

	teardownGame(gs)
}

func TestDoubleChallengeBadWord(t *testing.T) {
	is := is.New(t)
	gs := setupNewGame(withChallengeRule(macondopb.ChallengeRule_DOUBLE))
	ctx := ctxForTests()

	cge := &pb.ClientGameplayEvent{
		Type:           pb.ClientGameplayEvent_TILE_PLACEMENT,
		GameId:         gs.g.GameID(),
		PositionCoords: "8D",
		MachineLetters: []byte{2, 1, 14, 10, 15, 5, 18}, // BANJOER
	}
	is.NoErr(gs.stores.GameStore.Set(ctx, gs.g))
	setRacks(t, gs.g, "ABEJNOR", "AGLSYYZ")
	// Save them: HandleEvent loads its own copy of the game, and these racks
	// only exist in this one until they are written.
	is.NoErr(gs.stores.GameStore.Set(ctx, gs.g))
	// "jesse" plays a word after some time
	gs.nower.Sleep(3750) // 3.75 secs
	_, err := gameplay.HandleEvent(ctx, gs.stores, "3xpEkpRAy3AizbVmDg3kdi", cge)

	is.NoErr(err)
	// "cesar4" waits a while before challenging this very plausible word.
	gs.nower.Sleep(7620)
	_, err = gameplay.HandleEvent(ctx, gs.stores,
		"xjCWug7EZtDxDHX5fRZTLo", &pb.ClientGameplayEvent{
			Type:   pb.ClientGameplayEvent_CHALLENGE_PLAY,
			GameId: gs.g.GameID(),
		})
	is.NoErr(err)

	// Kill the go-routine and let's see the events.
	gs.cancel()
	<-gs.donechan
	log.Info().Interface("evts", gs.consumer.evts).Msg("evts")
	// evts: history, banjoer*, challenge, its line in the players' and the
	// observers' chats (only with a Redis to store them in), and
	// phony_tiles_returned
	is.True(len(gs.consumer.evts) >= 4)
	// get some fields to make sure the move was played properly.
	evt := gs.consumer.evts[1].Event.(*pb.ServerGameplayEvent)
	is.Equal(evt.Event.Score, int32(88))
	is.Equal(evt.UserId, "3xpEkpRAy3AizbVmDg3kdi")
	is.Equal(evt.TimeRemaining, int32((25*60000)+1250))
	sge := gs.consumer.evts[2].Event.(*pb.ServerChallengeResultEvent)
	is.Equal(sge.Valid, false)
	is.Equal(sge.PostedToChat, os.Getenv("REDIS_URL") != "")
	rest := gs.consumer.evts[3:]
	if sge.PostedToChat {
		for _, channel := range []string{"chat.game.", "chat.gametv."} {
			cm := rest[0].Event.(*pb.ChatMessage)
			is.Equal(cm.Channel, channel+gs.g.GameID())
			is.Equal(cm.UserId, "")
			is.True(strings.HasPrefix(cm.Message,
				"Play was challenged off the board! Returned tiles: "))
			rest = rest[1:]
		}
	}
	is.Equal(len(rest), 1)
	evt = rest[0].Event.(*pb.ServerGameplayEvent)
	is.Equal(evt.Event.LostScore, int32(88))
	is.Equal(evt.Event.Type, macondopb.GameEvent_PHONY_TILES_RETURNED)
	// Time remaining here is for the person who made the challenge.
	// We don't give them their time back. They get time back after they
	// make some valid move, after challenging the play off.
	is.Equal(evt.TimeRemaining, int32((25*60000)-7620))

	teardownGame(gs)
}

func loadGameForTest(testid string, t *testing.T) *gamesetup {
	pool, stores, _ := recreateDB()
	ctx := context.Background()

	testdataDir := filepath.Join(".", "testdata", testid)
	historyPath := filepath.Join(testdataDir, "history.json")
	historyBytes, err := os.ReadFile(historyPath)
	if err != nil {
		t.Fatalf("failed to read history.json: %v", err)
	}
	hist := &macondopb.GameHistory{}
	if err := protojson.Unmarshal(historyBytes, hist); err != nil {
		t.Fatalf("failed to unmarshal history.json: %v", err)
	}
	bpb, err := proto.Marshal(hist)
	if err != nil {
		t.Fatalf("failed to marshal history.json: %v", err)
	}

	// The players are the history's, as in any game.
	_, err = pool.Exec(ctx, `INSERT INTO games(uuid, timers, player0_id, player1_id, started, game_end_reason, type, game_request, history, quickdata)
	VALUES ($1, $2, (SELECT id FROM users WHERE uuid = $3), (SELECT id FROM users WHERE uuid = $4), $5, $6, $7, $8, $9, $10)`,
		"98uhDKtp", `{
        "lu": 1707439121587,
        "mo": 1,
        "tr": [
            200000,
            3599676
        ],
        "ts": 1707435505427
    }`, hist.Players[0].UserId, hist.Players[1].UserId, true, 0, 0, `{
        "rules": {
            "boardLayoutName": "CrosswordGame",
            "letterDistributionName": "english",
            "variantName": "`+hist.Variant+`"
        },
        "lexicon": "CSW21",
        "requestId": "KKaVaNtAc6byE3tJXzLrP8",
        "playerVsBot": true,
        "challengeRule": "`+hist.ChallengeRule.String()+`",
        "originalRequestId": "KKaVaNtAc6byE3tJXzLrP8",
        "initialTimeSeconds": 3600,
        "maxOvertimeMinutes": 1
    }`,
		bpb, `{}`)
	if err != nil {
		t.Fatalf("failed to insert game: %v", err)
	}
	// What a game played on Woogles has stored: a turn row per event, and
	// the racks each player holds now. A live game's position is built from
	// these when it loads.
	if err := stores.GameStore.AppendTurns(ctx, "98uhDKtp", 0, hist.Events); err != nil {
		t.Fatalf("failed to write turn rows: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE games SET last_known_racks = $1 WHERE uuid = $2`,
		hist.LastKnownRacks, "98uhDKtp"); err != nil {
		t.Fatalf("failed to set last known racks: %v", err)
	}

	entGame, err := stores.GameStore.Get(ctx, "98uhDKtp")
	if err != nil {
		t.Fatalf("failed to get game: %v", err)
	}

	ch := make(chan *entity.EventWrapper)
	donechan := make(chan bool)
	consumer := &evtConsumer{}
	stores.GameStore.SetGameEventChan(ch)

	cctx, cancel := context.WithCancel(ctx)
	go consumer.consumeEventChan(cctx, ch, donechan)

	nower := entity.NewFakeNower(1707439121587)
	entGame.SetTimerModule(nower)
	entGame.RegisterChangeHook(ch)

	// set the timer module factory for the game store
	stores.GameStore.SetTimerModuleCreator(func() entity.Nower {
		return nower
	})

	return &gamesetup{
		entGame, nower, cancel, donechan, consumer, stores,
	}
}

func TestEndOfGameChallengeBadWord(t *testing.T) {
	is := is.New(t)
	gs := loadGameForTest("game3", t)
	ctx := ctxForTests()

	// "jesse" plays a word after some time
	gs.nower.Sleep(3750) // 3.75 secs

	cge := &pb.ClientGameplayEvent{
		Type:           pb.ClientGameplayEvent_TILE_PLACEMENT,
		GameId:         gs.g.GameID(),
		PositionCoords: "1A",
		MachineLetters: []byte{18, 9, 16, 21, 18, 9 | 0x80, 1, 0}, // RIPURiA(N)*
	}

	entGame, err := gameplay.HandleEvent(ctx, gs.stores, "xjCWug7EZtDxDHX5fRZTLo", cge)
	is.NoErr(err)
	// Use what the store handed back. Games are no longer shared in memory, so
	// gs.g is a different object that HandleEvent never touched -- the rest of
	// this test already works this way.
	gs.g = entGame
	is.Equal(gs.g.Playing(), macondopb.PlayState_WAITING_FOR_FINAL_PASS)
	is.Equal(gs.g.History().PlayState, macondopb.PlayState_WAITING_FOR_FINAL_PASS)

	// And it must survive a reload, which is the whole point: this is the state
	// the May 2026 incident destroyed.
	reloaded, err := gs.stores.GameStore.Get(ctx, gs.g.GameID())
	is.NoErr(err)
	is.Equal(reloaded.Playing(), macondopb.PlayState_WAITING_FOR_FINAL_PASS)
	is.Equal(reloaded.History().PlayState, macondopb.PlayState_WAITING_FOR_FINAL_PASS)

	//  "mina" HastyBot waits a while before challenging this very plausible word.
	gs.nower.Sleep(7620)
	// unload the game to simulate a restart
	gs.stores.GameStore.Unload(ctx, gs.g.GameID())

	entGame, err = gameplay.HandleEvent(ctx, gs.stores,
		"qUQkST8CendYA3baHNoPjk", &pb.ClientGameplayEvent{
			Type:   pb.ClientGameplayEvent_CHALLENGE_PLAY,
			GameId: gs.g.GameID(),
		})
	is.NoErr(err)
	// Update gs.g with the freshly loaded game
	gs.g = entGame
	is.Equal(gs.g.Playing(), macondopb.PlayState_PLAYING)
	is.Equal(gs.g.History().PlayState, macondopb.PlayState_PLAYING)

	gs.nower.Sleep(1000)
	// unload the game to simulate a restart
	gs.stores.GameStore.Unload(ctx, gs.g.GameID())

	cge2 := &pb.ClientGameplayEvent{
		Type:           pb.ClientGameplayEvent_TILE_PLACEMENT,
		GameId:         gs.g.GameID(),
		PositionCoords: "N6",
		MachineLetters: []byte{4, 5, 2, 1, 20, 5}, // DEBATE
	}

	entGame, err = gameplay.HandleEvent(ctx, gs.stores, "qUQkST8CendYA3baHNoPjk", cge2)
	is.NoErr(err)
	gs.g = entGame
	is.Equal(gs.g.Playing(), macondopb.PlayState_PLAYING)
	is.Equal(gs.g.History().PlayState, macondopb.PlayState_PLAYING)
	// unload the game to simulate a restart
	gs.stores.GameStore.Unload(ctx, gs.g.GameID())

	cge3 := &pb.ClientGameplayEvent{
		Type:           pb.ClientGameplayEvent_TILE_PLACEMENT,
		GameId:         gs.g.GameID(),
		PositionCoords: "9M",
		MachineLetters: []byte{16, 0}, // P(A)
	}

	entGame, err = gameplay.HandleEvent(ctx, gs.stores, "xjCWug7EZtDxDHX5fRZTLo", cge3)
	is.NoErr(err)
	gs.g = entGame
	is.Equal(gs.g.Playing(), macondopb.PlayState_PLAYING)
	is.Equal(gs.g.History().PlayState, macondopb.PlayState_PLAYING)

	// unload the game to simulate a restart
	gs.stores.GameStore.Unload(ctx, gs.g.GameID())

	cge4 := &pb.ClientGameplayEvent{
		Type:           pb.ClientGameplayEvent_TILE_PLACEMENT,
		GameId:         gs.g.GameID(),
		PositionCoords: "8N",
		MachineLetters: []byte{0, 9}, // (B)I
	}

	entGame, err = gameplay.HandleEvent(ctx, gs.stores, "qUQkST8CendYA3baHNoPjk", cge4)
	is.NoErr(err)
	gs.g = entGame
	is.Equal(gs.g.Playing(), macondopb.PlayState_WAITING_FOR_FINAL_PASS)
	is.Equal(gs.g.History().PlayState, macondopb.PlayState_WAITING_FOR_FINAL_PASS)

	entGame, err = gameplay.HandleEvent(ctx, gs.stores, "xjCWug7EZtDxDHX5fRZTLo",
		&pb.ClientGameplayEvent{
			Type:   pb.ClientGameplayEvent_PASS,
			GameId: gs.g.GameID(),
		})
	is.NoErr(err)
	gs.g = entGame
	is.Equal(gs.g.Playing(), macondopb.PlayState_GAME_OVER)
	is.Equal(gs.g.GameEndReason, pb.GameEndReason_STANDARD)

	// Kill the go-routine and let's see the events.
	gs.cancel()
	<-gs.donechan
	log.Info().Interface("evts", gs.consumer.evts).Msg("evts")

	for idx, evt := range gs.consumer.evts {
		log.Info().Int("idx", idx).Interface("evt", evt).Msg("evt")
	}

	teardownGame(gs)
}

func TestDoubleChallengeGoodWord(t *testing.T) {
	is := is.New(t)
	ctx := ctxForTests()

	gs := setupNewGame(withChallengeRule(macondopb.ChallengeRule_DOUBLE))

	cge := &pb.ClientGameplayEvent{
		Type:           pb.ClientGameplayEvent_TILE_PLACEMENT,
		GameId:         gs.g.GameID(),
		PositionCoords: "8D",
		MachineLetters: []byte{2, 1, 14, 10, 15},
	}
	is.NoErr(gs.stores.GameStore.Set(ctx, gs.g))
	setRacks(t, gs.g, "ABEJNOR", "AGLSYYZ")
	// Save them: HandleEvent loads its own copy of the game, and these racks
	// only exist in this one until they are written.
	is.NoErr(gs.stores.GameStore.Set(ctx, gs.g))
	// "jesse" plays a word after some time
	gs.nower.Sleep(3750) // 3.75 secs
	_, err := gameplay.HandleEvent(ctx, gs.stores, "3xpEkpRAy3AizbVmDg3kdi", cge)

	is.NoErr(err)
	// "cesar4" waits a while before challenging BANJO for some reason.
	gs.nower.Sleep(7620)
	_, err = gameplay.HandleEvent(ctx, gs.stores,
		"xjCWug7EZtDxDHX5fRZTLo", &pb.ClientGameplayEvent{
			Type:   pb.ClientGameplayEvent_CHALLENGE_PLAY,
			GameId: gs.g.GameID(),
		})
	is.NoErr(err)

	// Kill the go-routine and let's see the events.
	gs.cancel()
	<-gs.donechan
	log.Info().Interface("evts", gs.consumer.evts).Msg("evts")
	// evts: history, banjo, challenge, its line in the players' and the
	// observers' chats (only with a Redis to store them in), and
	// unsuccessful_chall_turn_loss
	is.True(len(gs.consumer.evts) >= 4)
	// get some fields to make sure the move was played properly.
	evt := gs.consumer.evts[1].Event.(*pb.ServerGameplayEvent)
	is.Equal(evt.Event.Score, int32(34))
	is.Equal(evt.UserId, "3xpEkpRAy3AizbVmDg3kdi")
	is.Equal(evt.TimeRemaining, int32((25*60000)+1250))
	sge := gs.consumer.evts[2].Event.(*pb.ServerChallengeResultEvent)
	is.Equal(sge.Valid, true)
	is.Equal(sge.PostedToChat, os.Getenv("REDIS_URL") != "")
	rest := gs.consumer.evts[3:]
	if sge.PostedToChat {
		for _, channel := range []string{"chat.game.", "chat.gametv."} {
			cm := rest[0].Event.(*pb.ChatMessage)
			is.Equal(cm.Channel, channel+gs.g.GameID())
			is.Equal(cm.UserId, "")
			is.Equal(cm.Message, "Challenged play was valid")
			rest = rest[1:]
		}
	}
	is.Equal(len(rest), 1)
	evt = rest[0].Event.(*pb.ServerGameplayEvent)
	is.Equal(evt.Event.Type, macondopb.GameEvent_UNSUCCESSFUL_CHALLENGE_TURN_LOSS)
	// Time remaining here is for the person who made the challenge.
	// They lose their turn but still get 5 seconds back.
	is.Equal(evt.TimeRemaining, int32((25*60000)-2620))

	teardownGame(gs)
}

// A game's end is recorded without quickdata: its players' scores and the
// rematch request in game_players, its final scores in the history, and its
// players, in the order they moved, in its metadata (no rating: it's over).
func TestGameEndWithoutQuickdata(t *testing.T) {
	is := is.New(t)
	ctx := ctxForTests()

	gs := setupNewGame(withChallengeRule(macondopb.ChallengeRule_TRIPLE))

	cge1 := &pb.ClientGameplayEvent{
		Type:           pb.ClientGameplayEvent_TILE_PLACEMENT,
		GameId:         gs.g.GameID(),
		PositionCoords: "8D",
		MachineLetters: []byte{2, 1, 14, 10, 15}, // BANJO
	}
	cge2 := &pb.ClientGameplayEvent{
		Type:           pb.ClientGameplayEvent_TILE_PLACEMENT,
		GameId:         gs.g.GameID(),
		PositionCoords: "I8",
		MachineLetters: []byte{19, 25, 26, 25, 7, 1, 12}, // SYZYGAL
	}
	is.NoErr(gs.stores.GameStore.Set(ctx, gs.g))
	setRacks(t, gs.g, "ABEJNOR", "AGLSYYZ")
	// Save them: HandleEvent loads its own copy of the game, and these racks
	// only exist in this one until they are written.
	is.NoErr(gs.stores.GameStore.Set(ctx, gs.g))
	// "jesse" plays a word after some time
	gs.nower.Sleep(3750) // 3.75 secs
	_, err := gameplay.HandleEvent(ctx, gs.stores, "3xpEkpRAy3AizbVmDg3kdi", cge1)

	is.NoErr(err)

	// "cesar4" plays a word after some time
	gs.nower.Sleep(4750) // 4.75 secs
	_, err = gameplay.HandleEvent(ctx, gs.stores, "xjCWug7EZtDxDHX5fRZTLo", cge2)

	is.NoErr(err)

	// "jesse" waits a while before challenging SYZYGAL for some reason.
	gs.nower.Sleep(7620)
	entGame, err := gameplay.HandleEvent(ctx, gs.stores,
		"3xpEkpRAy3AizbVmDg3kdi", &pb.ClientGameplayEvent{
			Type:   pb.ClientGameplayEvent_CHALLENGE_PLAY,
			GameId: gs.g.GameID(),
		})
	is.NoErr(err)

	is.Equal(entGame.History().FinalScores, []int32{34, 93})
	var scores [2]int32
	var origReq [2]string
	rows, err := gs.stores.DBPool.Query(ctx, `SELECT player_index, score, original_request_id
		FROM game_players WHERE game_uuid = $1`, gs.g.GameID())
	is.NoErr(err)
	n := 0
	for rows.Next() {
		var idx int16
		var score int32
		var orig string
		is.NoErr(rows.Scan(&idx, &score, &orig))
		scores[idx], origReq[idx] = score, orig
		n++
	}
	is.Equal(n, 2)
	is.Equal(scores, [2]int32{34, 93})
	is.Equal(origReq, [2]string{gameReq.OriginalRequestId, gameReq.OriginalRequestId})
	meta, err := gs.stores.GameStore.GetMetadata(ctx, gs.g.GameID())
	is.NoErr(err)
	is.Equal(meta.Players, []*pb.PlayerInfo{
		{UserId: "3xpEkpRAy3AizbVmDg3kdi", Nickname: "jesse", First: true},
		{UserId: "xjCWug7EZtDxDHX5fRZTLo", Nickname: "cesar4"},
	})
	is.Equal(meta.Scores, []int32{34, 93})
	var qd *string
	is.NoErr(gs.stores.DBPool.QueryRow(ctx, `SELECT quickdata::text FROM games WHERE uuid = $1`,
		gs.g.GameID()).Scan(&qd))
	is.True(qd == nil) // not written

	// Kill the go-routine
	gs.cancel()
	<-gs.donechan

	teardownGame(gs)
}
