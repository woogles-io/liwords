package league

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/domino14/macondo/gcgio"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/gamestats"
	"github.com/woogles-io/liwords/pkg/stores/models"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

func num(n int32) pgtype.Int4 { return pgtype.Int4{Int32: n, Valid: true} }

// division is a season of one division: alice (1), bob (2) and carol (3),
// and dave (4), who left it. Alice beat bob 450-400; bob beat carol on time,
// behind 300-350.
func division(store *mockLeagueStore) (seasonID, divID uuid.UUID) {
	seasonID, divID = uuid.New(), uuid.New()
	store.divisions[divID] = models.LeagueDivision{Uuid: divID, SeasonID: seasonID, DivisionNumber: 1}
	store.registrations[divID] = []models.GetDivisionRegistrationsRow{
		{UserID: 1, Username: "alice"}, {UserID: 2, Username: "bob"}, {UserID: 3, Username: "carol"}}
	game := func(id string, p0, p1, s0, s1 int32, won0 bool, reason pb.GameEndReason) models.GetDivisionGameResultsRow {
		return models.GetDivisionGameResultsRow{Uuid: pgtype.Text{String: id, Valid: true},
			Player0ID: num(p0), Player1ID: num(p1), Player0Score: s0, Player1Score: s1,
			Player0Won: pgtype.Bool{Bool: won0, Valid: true}, GameEndReason: int16(reason)}
	}
	store.gameResults[divID] = []models.GetDivisionGameResultsRow{
		game("g1", 1, 2, 450, 400, true, pb.GameEndReason_STANDARD),
		game("g2", 2, 3, 300, 350, true, pb.GameEndReason_TIME),
		game("g3", 1, 4, 999, 0, true, pb.GameEndReason_STANDARD),
	}
	return seasonID, divID
}

func standingsByUser(store *mockLeagueStore, divID uuid.UUID) map[int32]models.GetStandingsRow {
	out := map[int32]models.GetStandingsRow{}
	for _, s := range store.standings[divID] {
		out[s.UserID] = s
	}
	return out
}

// Recalculating the results, as canceling a player's results does, takes
// scores, high games and timeouts from them, and keeps what comes from moves.
func TestRecalculateKeepsMoveStats(t *testing.T) {
	store := newMockLeagueStore()
	seasonID, divID := division(store)
	store.standings[divID] = []models.GetStandingsRow{{DivisionID: divID, UserID: 2,
		TotalScore: num(9999), HighGame: num(9999), Timeouts: num(9),
		TotalBingos: num(5), TotalOpponentBingos: num(3), TotalTurns: num(24), HighTurn: num(98),
		BlanksPlayed: num(2), TotalTilesPlayed: num(101), TotalOpponentTilesPlayed: num(97)}}

	require.NoError(t, NewStandingsManager(store).RecalculateAndSaveStandings(context.Background(), seasonID))

	got := standingsByUser(store, divID)
	bob := got[2]
	assert.Equal(t, num(700), bob.TotalScore)
	assert.Equal(t, num(800), bob.TotalOpponentScore)
	assert.Equal(t, num(400), bob.HighGame)
	assert.Equal(t, num(0), bob.Timeouts)
	assert.Equal(t, num(5), bob.TotalBingos)
	assert.Equal(t, num(3), bob.TotalOpponentBingos)
	assert.Equal(t, num(24), bob.TotalTurns)
	assert.Equal(t, num(98), bob.HighTurn)
	assert.Equal(t, num(2), bob.BlanksPlayed)
	assert.Equal(t, num(101), bob.TotalTilesPlayed)
	assert.Equal(t, num(97), bob.TotalOpponentTilesPlayed)
	assert.Equal(t, num(1), got[3].Timeouts) // carol, who had no standing yet
	assert.Equal(t, num(0), got[3].TotalBingos)
	assert.Equal(t, num(450), got[1].TotalScore) // not the game with dave
}

type fakeSource struct {
	stats   map[string]map[int32]gamestats.PlayerGame
	err     error
	players []int32
	games   []string
}

func (f *fakeSource) DivisionGames(_ context.Context, _ uuid.UUID, players []int32, _ time.Time,
	games []string) (map[string]map[int32]gamestats.PlayerGame, error) {
	f.players, f.games = players, games
	return f.stats, f.err
}

func TestRecalculateExtendedStats(t *testing.T) {
	ctx := context.Background()
	store := newMockLeagueStore()
	seasonID, divID := division(store)
	sm := NewStandingsManager(store)
	require.NoError(t, sm.RecalculateAndSaveStandings(ctx, seasonID))
	before := standingsByUser(store, divID)

	// Nothing is saved if the stats can't be read.
	require.Error(t, sm.RecalculateSeasonExtendedStats(ctx, seasonID, &fakeSource{err: errors.New("down")}))
	assert.Equal(t, before, standingsByUser(store, divID))

	src := &fakeSource{stats: map[string]map[int32]gamestats.PlayerGame{
		"g1": {1: {Bingos: 2, Turns: 12, HighTurn: 80, TilesPlayed: 50, BlanksPlayed: 1},
			2: {Bingos: 1, Turns: 11, HighTurn: 70, TilesPlayed: 48, BlanksPlayed: 1}},
		"g2": {2: {Bingos: 3, Turns: 13, HighTurn: 90, TilesPlayed: 51, BlanksPlayed: 2},
			3: {Bingos: 0, Turns: 13, HighTurn: 40, TilesPlayed: 47}},
	}}
	require.NoError(t, sm.RecalculateSeasonExtendedStats(ctx, seasonID, src))
	assert.Equal(t, []int32{1, 2, 3}, src.players)
	assert.Equal(t, []string{"g1", "g2"}, src.games)

	bob := standingsByUser(store, divID)[2]
	assert.Equal(t, num(4), bob.TotalBingos)
	assert.Equal(t, num(2), bob.TotalOpponentBingos)
	assert.Equal(t, num(24), bob.TotalTurns)
	assert.Equal(t, num(90), bob.HighTurn)
	assert.Equal(t, num(3), bob.BlanksPlayed)
	assert.Equal(t, num(99), bob.TotalTilesPlayed)
	assert.Equal(t, num(97), bob.TotalOpponentTilesPlayed)
	assert.Equal(t, num(700), bob.TotalScore)
	assert.Equal(t, num(400), bob.HighGame)
	assert.Equal(t, before[2].Wins, bob.Wins)
	assert.Equal(t, before[2].Spread, bob.Spread)
}

// A finished game's stats for the standings, the same the old stats module
// had for this game (pkg/gamestats/testdata/old_stats.json).
func TestExtractGameStats(t *testing.T) {
	cfg := config.DefaultConfig()
	h, err := gcgio.ParseGCG(cfg.MacondoConfig(), "../gamestats/testdata/all_triple_letters_covered.gcg")
	require.NoError(t, err)
	g := &entity.Game{
		GameReq: &entity.GameRequest{GameRequest: &pb.GameRequest{Lexicon: "CSW19",
			Rules:         &pb.GameRules{BoardLayoutName: entity.CrosswordGame, LetterDistributionName: "english", VariantName: "classic"},
			ChallengeRule: macondopb.ChallengeRule_FIVE_POINT, InitialTimeSeconds: 1500}},
		GameEndReason: pb.GameEndReason_TIME, WinnerIdx: 0, LoserIdx: 1, PlayerDBIDs: [2]uint{7, 8},
	}
	g.SetHistory(h)
	p0, p1 := extractGameStats(g, cfg.WGLConfig())
	assert.Equal(t, GameStats{Score: 478, HighGame: 478, Bingos: 3, Turns: 13, HighTurn: 83, BlanksPlayed: 2, TilesPlayed: 53}, p0)
	assert.Equal(t, GameStats{Score: 337, HighGame: 337, Bingos: 1, Turns: 12, HighTurn: 72, TilesPlayed: 46, TimedOut: true}, p1)

	// Without what the move stats need, the result still counts.
	g.GameReq.Rules.LetterDistributionName = "nonesuch"
	p0, _ = extractGameStats(g, cfg.WGLConfig())
	assert.Equal(t, GameStats{Score: 478, HighGame: 478}, p0)
}
