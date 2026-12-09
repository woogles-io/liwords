package omgwords

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
	"github.com/woogles-io/liwords/rpc/api/proto/omgwords_service"
)

// editorRequest is one board editor call, as the API logs it
// ("editor-api-request"), without the game and user IDs.
type editorRequest struct {
	Op          string                   `json:"op"`
	EventNumber uint32                   `json:"event_number"`
	Amendment   bool                     `json:"amendment"`
	Racks       [][]byte                 `json:"racks"`
	Player      int                      `json:"player"`
	Event       *ipc.ClientGameplayEvent `json:"event"`
}

// rackLetters renders English machine letters, sorted, with ? for a blank.
func rackLetters(b []byte) string {
	s := []byte{}
	for _, t := range b {
		if t == 0 {
			s = append(s, '?')
		} else {
			s = append(s, 'A'+t-1)
		}
	}
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return string(s)
}

// replayEditorRequests creates an annotated CSW24 game and plays back the
// board editor requests in file, as the API logged them. It returns the
// context to query the game with, the game's ID, and each request's error
// (nil where it was accepted).
func replayEditorRequests(t *testing.T, svc *OMGWordsService, file string) (context.Context, string, []error) {
	is := is.New(t)
	c := make(chan *entity.EventWrapper, 1000)
	svc.SetEventChannel(c)
	go func() {
		for range c {
		}
	}()
	apikey, err := svc.userStore.GetAPIKey(context.Background(), "someuser")
	is.NoErr(err)
	ctx := apiserver.StoreAPIKeyInContext(ctxForTests(), apikey)

	r, err := svc.CreateAnnotatedGame(ctx, connect.NewRequest(&omgwords_service.CreateAnnotatedGameRequest{
		PlayersInfo: []*ipc.PlayerInfo{
			{Nickname: "first", FullName: "First", First: true},
			{Nickname: "second", FullName: "Second"},
		},
		Lexicon:       "CSW24",
		Rules:         &ipc.GameRules{BoardLayoutName: "CrosswordGame", LetterDistributionName: "english", VariantName: "classic"},
		ChallengeRule: ipc.ChallengeRule_ChallengeRule_FIVE_POINT,
	}))
	is.NoErr(err)
	gid := r.Msg.GameId
	users := []string{"internal-first", "internal-second"}

	f, err := os.Open(file)
	is.NoErr(err)
	defer f.Close()
	sc := bufio.NewScanner(f)
	var errs []error
	for n := 1; sc.Scan(); n++ {
		var req editorRequest
		is.NoErr(json.Unmarshal(sc.Bytes(), &req))
		switch req.Op {
		case "set_racks":
			_, err = svc.SetRacks(ctx, connect.NewRequest(&omgwords_service.SetRacksEvent{
				GameId: gid, Racks: req.Racks, EventNumber: req.EventNumber, Amendment: req.Amendment,
			}))
		case "send_game_event":
			req.Event.GameId = gid
			_, err = svc.SendGameEvent(ctx, connect.NewRequest(&omgwords_service.AnnotatedGameEvent{
				Event: req.Event, UserId: users[req.Player], EventNumber: req.EventNumber, Amendment: req.Amendment,
			}))
		default:
			t.Fatalf("request %d: unknown op %q", n, req.Op)
		}
		errs = append(errs, err)
	}
	is.NoErr(sc.Err())
	return ctx, gid, errs
}

// refusedRequests returns the 1-based numbers of the requests that were
// refused.
func refusedRequests(errs []error) []int {
	refused := []int{}
	for i, err := range errs {
		if err != nil {
			refused = append(refused, i+1)
		}
	}
	return refused
}

// eventRacks lists each event as "index type rack".
func eventRacks(t *testing.T, svc *OMGWordsService, ctx context.Context, gid string) []string {
	doc, err := svc.GetGameDocument(ctx, connect.NewRequest(&omgwords_service.GetGameDocumentRequest{GameId: gid}))
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for i, e := range doc.Msg.Events {
		got = append(got, fmt.Sprintf("%d %s %s", i, e.Type, rackLetters(e.Rack)))
	}
	return got
}

// TestEditorReplayKeepsTypedRacks plays back every board editor request an
// annotator made for one game (#2397). They typed AEIINTY and later AEIINOT,
// corrected the moves played from them, inserted a challenge earlier on,
// then typed both racks again. Each correction of a move used to lose an I.
func TestEditorReplayKeepsTypedRacks(t *testing.T) {
	is := is.New(t)
	svc := newService()
	defer func() { cleanupConns(svc) }()
	ctx, gid, errs := replayEditorRequests(t, svc, "testdata/editor_requests_2397.jsonl")
	// Request 54 typed TRTOLLG, with no T left to give; the annotator
	// typed REROLLG next.
	is.Equal(refusedRequests(errs), []int{54})

	got := eventRacks(t, svc, ctx, gid)
	// The racks as saved before the fix, but for events 17 and 19, which had
	// lost an I (AEINTY and AEINOT).
	want := []string{
		"0 TILE_PLACEMENT_MOVE DDIO",
		"1 TILE_PLACEMENT_MOVE AACEETX",
		"2 TILE_PLACEMENT_MOVE EHY",
		"3 TILE_PLACEMENT_MOVE AACCEIT",
		"4 PHONY_TILES_RETURNED AACCEIT",
		"5 TILE_PLACEMENT_MOVE EFZ",
		"6 TILE_PLACEMENT_MOVE AACCEIT",
		"7 TILE_PLACEMENT_MOVE PRT",
		"8 TILE_PLACEMENT_MOVE ?ACEIOT",
		"9 CHALLENGE_BONUS ",
		"10 TILE_PLACEMENT_MOVE FST",
		"11 TILE_PLACEMENT_MOVE ADGLPST",
		"12 TILE_PLACEMENT_MOVE EJ",
		"13 TILE_PLACEMENT_MOVE AEEINPT",
		"14 TILE_PLACEMENT_MOVE TUU",
		"15 TILE_PLACEMENT_MOVE AAEEINT",
		"16 TILE_PLACEMENT_MOVE GORW",
		"17 TILE_PLACEMENT_MOVE AEIINTY",
		"18 TILE_PLACEMENT_MOVE EN",
		"19 TILE_PLACEMENT_MOVE AEIINOT",
		"20 TILE_PLACEMENT_MOVE BRSUV",
		"21 TILE_PLACEMENT_MOVE EEIILNT",
		"22 TILE_PLACEMENT_MOVE EH",
		"23 TILE_PLACEMENT_MOVE ADEILNW",
		"24 TILE_PLACEMENT_MOVE BIO",
		"25 TILE_PLACEMENT_MOVE AEGLLOV",
		"26 TILE_PLACEMENT_MOVE AMT",
		"27 TILE_PLACEMENT_MOVE EGLLORR",
		"28 TILE_PLACEMENT_MOVE EKN",
		"29 TILE_PLACEMENT_MOVE ?GIMNNU",
		"30 PASS AIOQRS",
		"31 END_RACK_PTS AIOQRS",
	}
	is.Equal(got, want)
}

// Correcting a move of an imported GCG keeps the rack the GCG wrote out, but
// forgets an opponent's rack that only held the tiles of the move.
func TestImportedRacksSurviveCorrections(t *testing.T) {
	is := is.New(t)
	svc := newService()
	defer func() { cleanupConns(svc) }()
	c := make(chan *entity.EventWrapper, 100)
	svc.SetEventChannel(c)
	go func() {
		for range c {
		}
	}()
	apikey, err := svc.userStore.GetAPIKey(context.Background(), "someuser")
	is.NoErr(err)
	ctx := apiserver.StoreAPIKeyInContext(ctxForTests(), apikey)

	gcg := "#character-encoding UTF-8\n" +
		"#player1 first First\n" +
		"#player2 second Second\n" +
		">first: AEIINTY 8F TIN +6 6\n" +
		">second: X G7 X. +17 17\n"
	r, err := svc.ImportGCG(ctx, connect.NewRequest(&omgwords_service.ImportGCGRequest{
		Gcg:           gcg,
		Lexicon:       "CSW24",
		Rules:         &ipc.GameRules{BoardLayoutName: "CrosswordGame", LetterDistributionName: "english", VariantName: "classic"},
		ChallengeRule: ipc.ChallengeRule_ChallengeRule_FIVE_POINT,
	}))
	is.NoErr(err)
	gid := r.Msg.GameId

	correct := func(evtNumber uint32, user, pos string, tiles []byte) []string {
		_, err := svc.SendGameEvent(ctx, connect.NewRequest(&omgwords_service.AnnotatedGameEvent{
			Event: &ipc.ClientGameplayEvent{
				Type: ipc.ClientGameplayEvent_TILE_PLACEMENT, GameId: gid, PositionCoords: pos, MachineLetters: tiles,
			},
			UserId: user, EventNumber: evtNumber, Amendment: true,
		}))
		is.NoErr(err)
		doc, err := svc.GetGameDocument(ctx, connect.NewRequest(&omgwords_service.GetGameDocumentRequest{GameId: gid}))
		is.NoErr(err)
		racks := []string{}
		for _, e := range doc.Msg.Events {
			racks = append(racks, rackLetters(e.Rack))
		}
		return racks
	}

	is.Equal(correct(0, "internal-first", "8F", []byte{25, 9, 14}), []string{"AEIINTY", "X"}) // YIN
	is.Equal(correct(1, "internal-second", "G7", []byte{17, 0}), []string{"AEIINTY", "Q"})    // Q.
}

// TestEditorRefusesRacksTooLong plays back the board editor requests of a
// game whose annotator typed a 6-tile rack for a player who held 7, so the
// last play didn't take that player out. Six passes ended the game with the
// last two unseen tiles typed onto that player's rack, and the other
// player's rack typed with 7 tiles when they held 6; both were accepted,
// which left the other player with an empty rack and the game's GCG
// unreadable. A typed rack can't hold more tiles than its player has.
func TestEditorRefusesRacksTooLong(t *testing.T) {
	is := is.New(t)
	svc := newService()
	defer func() { cleanupConns(svc) }()
	ctx, gid, errs := replayEditorRequests(t, svc, "testdata/editor_requests_rack_counts.jsonl")
	// 42 typed a second N, with none left. 50 and 52 typed AE for first,
	// who held 1 tile; 58 typed it again on the end-of-game penalty. 59
	// typed 7 tiles for second, who held 6.
	is.Equal(refusedRequests(errs), []int{42, 50, 52, 58, 59})
	is.True(strings.Contains(errs[49].Error(), "first holds 1 tile at this point in the game, so the rack can't have 2"))
	is.True(strings.Contains(errs[58].Error(), "second holds 6 tiles at this point in the game, so the rack can't have 7"))

	// After the six passes, each player is left with one of A and E.
	doc, err := svc.GetGameDocument(ctx, connect.NewRequest(&omgwords_service.GetGameDocumentRequest{GameId: gid}))
	is.NoErr(err)
	g := doc.Msg
	is.Equal(g.PlayState, ipc.PlayState_GAME_OVER)
	is.Equal(g.EndReason, ipc.GameEndReason_CONSECUTIVE_ZEROES)
	is.Equal(len(g.Events), 39)
	left := []byte{}
	for _, e := range g.Events[37:] {
		is.Equal(e.Type, ipc.GameEvent_END_RACK_PENALTY)
		is.Equal(len(e.Rack), 1)
		is.Equal(e.LostScore, int32(1))
		left = append(left, e.Rack...)
	}
	is.Equal(rackLetters(left), "AE")
	is.Equal(g.CurrentScores, []int32{499, 433})
}

// TestEditorRackCountsCorrected plays back the same game as
// TestEditorRefusesRacksTooLong, typed consistently: first held ?EGMNRT
// before 9M and second AEEELT before I12, so after 6M T.. first holds E,
// and second goes out with K10 A(PER).
func TestEditorRackCountsCorrected(t *testing.T) {
	is := is.New(t)
	svc := newService()
	defer func() { cleanupConns(svc) }()
	ctx, gid, errs := replayEditorRequests(t, svc, "testdata/editor_requests_rack_counts_corrected.jsonl")
	is.Equal(refusedRequests(errs), []int{})

	doc, err := svc.GetGameDocument(ctx, connect.NewRequest(&omgwords_service.GetGameDocumentRequest{GameId: gid}))
	is.NoErr(err)
	g := doc.Msg
	is.Equal(g.PlayState, ipc.PlayState_GAME_OVER)
	is.Equal(g.EndReason, ipc.GameEndReason_STANDARD)
	// 434 + 6 for APER + 2 for first's E.
	is.Equal(g.CurrentScores, []int32{500, 442})
	is.Equal(eventRacks(t, svc, ctx, gid)[26:], []string{
		"26 TILE_PLACEMENT_MOVE ?EGMNRT",
		"27 TILE_PLACEMENT_MOVE AEEELT",
		"28 TILE_PLACEMENT_MOVE ?EGMRT",
		"29 TILE_PLACEMENT_MOVE AET",
		"30 TILE_PLACEMENT_MOVE ET",
		"31 TILE_PLACEMENT_MOVE A",
		"32 PASS E",
		"33 END_RACK_PTS E",
	})
}
