package league

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/matryer/is"
	"go.opentelemetry.io/otel/attribute"

	"github.com/woogles-io/liwords/pkg/push"
	"github.com/woogles-io/liwords/pkg/stores/models"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

func TestTallySeasonGames(t *testing.T) {
	is := is.New(t)
	game := func(id string, p0, p1 int32) models.GetDivisionGamePlayersRow {
		return models.GetDivisionGamePlayersRow{Uuid: pgtype.Text{String: id, Valid: true},
			Player0ID: pgtype.Int4{Int32: p0, Valid: true}, Player1ID: pgtype.Int4{Int32: p1, Valid: true}}
	}
	byID := map[int32]string{1: "a", 2: "b", 3: "c"}
	got := tallySeasonGames(byID, []models.GetDivisionGamePlayersRow{
		game("g1", 2, 1), // b moves first
		game("g2", 1, 3), // a moves first
		game("g3", 3, 2), // c moves first
		game("g4", 9, 1), // someone not registered any more
	})
	is.Equal(len(got), 3)
	is.Equal(*got["a"], seasonGames{games: 3, yourMove: 1, game: "g2"}) // the one waiting for a
	is.Equal(*got["b"], seasonGames{games: 2, yourMove: 1, game: "g1"})
	is.Equal(*got["c"], seasonGames{games: 2, yourMove: 1, game: "g3"})

	// Nothing waiting for the player: their first game.
	got = tallySeasonGames(byID, []models.GetDivisionGamePlayersRow{game("g5", 2, 1), game("g6", 3, 1)})
	is.Equal(*got["a"], seasonGames{games: 2, yourMove: 0, game: "g5"})
}

func TestSeasonStartedMessage(t *testing.T) {
	is := is.New(t)
	var m map[string]any
	is.NoErr(json.Unmarshal(push.SeasonStartedMessage("g2", "nwl-corres", "NWL Corres", 12, 14, 7), &m))
	is.Equal(m["title"], "NWL Corres season 12 has started")
	is.Equal(m["body"], "You have 14 games, 7 waiting for your move")
	is.Equal(m["url"], "/leagues/nwl-corres")
	is.Equal(m["gameId"], "g2") // what older service workers open
	is.Equal(m["deadline"], float64(0))

	is.NoErr(json.Unmarshal(push.SeasonStartedMessage("g9", "x", "X", 1, 1, 0), &m))
	is.Equal(m["body"], "You have 1 game")
}

// pushRecorder stands in for the web push sender.
type pushRecorder struct {
	mu    sync.Mutex
	calls map[string][][]byte
}

func (r *pushRecorder) Notify(_ context.Context, userUUID string, payload []byte, _ ...attribute.KeyValue) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls[userUUID] = append(r.calls[userUUID], payload)
}

func (r *pushRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, c := range r.calls {
		n += len(c)
	}
	return n
}

// A season start pushes nothing per game; then each player gets one push for
// all their games, once, pointing at a game that waits for their move.
func TestSeasonStartPushesOncePerPlayer(t *testing.T) {
	is := is.New(t)
	ctx, allStores, cfg, ch, _ := setupSeasonStartGames(t)
	pushes := &pushRecorder{calls: map[string][][]byte{}}
	allStores.PushSender = pushes

	leagueID, seasonID, divID := seasonToStart(t, ctx, allStores.LeagueStore)
	ssm := NewSeasonStartManager(allStores.LeagueStore, allStores, cfg,
		&realGameCreator{stores: allStores, cfg: cfg, eventChan: ch})
	ssm.sleep = func(context.Context, time.Duration) error { return nil }
	_, err := ssm.CreateGamesForSeason(ctx, leagueID, seasonID, &pb.LeagueSettings{
		Lexicon:       "CSW21",
		Variant:       "classic",
		ChallengeRule: pb.ChallengeRule_ChallengeRule_FIVE_POINT,
		TimeControl:   &pb.TimeControl{IncrementSeconds: 28800, TimeBankMinutes: 4320},
	}, 0, 0)
	is.NoErr(err)
	is.Equal(pushes.count(), 0) // no game pushed its own start

	slm := NewSeasonLifecycleManager(allStores, RealClock{})
	for range 2 { // the second call writes nothing, and pushes nothing
		_, err := slm.QueueSeasonStartedNotices(ctx, leagueID, seasonID)
		is.NoErr(err)
	}
	is.Equal(len(pushes.calls), startPlayers)
	is.Equal(pushes.count(), startPlayers)

	league, err := allStores.LeagueStore.GetLeagueByUUID(ctx, leagueID)
	is.NoErr(err)
	rows, err := allStores.LeagueStore.GetDivisionGamePlayers(ctx, divID)
	is.NoErr(err)
	regs, err := allStores.LeagueStore.GetDivisionRegistrations(ctx, divID)
	is.NoErr(err)
	idOf := map[string]int32{}
	for _, r := range regs {
		idOf[r.UserUuid] = r.UserID
	}
	firstMover := map[string]int32{} // game -> who moves first
	for _, r := range rows {
		firstMover[r.Uuid.String] = r.Player0ID.Int32
	}
	waiting := 0
	for u, ps := range pushes.calls {
		var m struct {
			GameID, Title, Body, URL string
		}
		is.NoErr(json.Unmarshal(ps[0], &m))
		is.Equal(m.URL, "/leagues/"+league.Slug)
		mover, ok := firstMover[m.GameID]
		is.True(ok) // one of the season's games
		var yourMove int
		_, err := fmt.Sscanf(m.Body, fmt.Sprintf("You have %d games, %%d waiting for your move", startPlayers-1), &yourMove)
		if err == nil {
			is.Equal(mover, idOf[u]) // a game waiting for their move
			waiting += yourMove
		} else {
			is.Equal(m.Body, fmt.Sprintf("You have %d games", startPlayers-1))
		}
	}
	is.Equal(waiting, len(rows)) // every game waits for exactly one player
}
