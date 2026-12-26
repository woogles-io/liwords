package game

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lithammer/shortuuid/v4"
	"github.com/matryer/is"
	"github.com/rs/zerolog/log"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/domino14/macondo/board"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"

	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores/common"
	"github.com/woogles-io/liwords/pkg/stores/user"
	pkguser "github.com/woogles-io/liwords/pkg/user"
	"github.com/woogles-io/liwords/pkg/xwordbridge"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

var pkg = "game"
var DefaultConfig = config.DefaultConfig()

func init() {
	DefaultConfig.DBConnDSN = common.TestingPostgresConnDSN(pkg)
}

// newTestGame deals a new NWL20 game between users, as game creation does,
// with req's settings (its lexicon and rules filled in if it has none).
func newTestGame(users [2]*entity.User, req *pb.GameRequest) *entity.Game {
	if req.Lexicon == "" {
		req.Lexicon = "NWL20"
	}
	if req.Rules == nil {
		req.Rules = &pb.GameRules{BoardLayoutName: board.CrosswordGameLayout, LetterDistributionName: "english"}
	}
	var players []*macondopb.PlayerInfo
	for _, u := range users {
		players = append(players, &macondopb.PlayerInfo{
			Nickname: u.Username,
			UserId:   u.UUID,
			RealName: u.RealName(),
		})
	}
	hist, ref, err := xwordbridge.DealGame(DefaultConfig.MacondoConfig(), req, players)
	if err != nil {
		panic(err)
	}
	return entity.NewGame(hist, ref, req)
}

// playWord plays tiles for the player on turn and stages the move's turn
// rows, as a move does, for the next save to write.
func playWord(t testing.TB, gstore *DBStore, g *entity.Game, coords, tiles string) {
	t.Helper()
	before := len(g.History().Events)
	if err := xwordbridge.PlayWord(g, coords, tiles); err != nil {
		t.Fatal(err)
	}
	if err := gstore.StageTurns(g, before, g.History().Events[before:]); err != nil {
		t.Fatal(err)
	}
}

func userStore(pool *pgxpool.Pool) pkguser.Store {
	ustore, err := user.NewDBStore(pool)
	if err != nil {
		log.Fatal().Err(err).Msg("error")
	}
	return ustore
}

func recreateDB() (pkguser.Store, *DBStore) {
	err := common.RecreateTestDB(pkg)
	if err != nil {
		panic(err)
	}

	pool, err := common.OpenTestingDB(pkg)
	if err != nil {
		panic(err)
	}

	// Crete a user table. Initialize the user store.
	ustore := userStore(pool)
	// Insert a couple of users into the table.

	for _, u := range []*entity.User{
		{Username: "cesar", Email: "cesar@woogles.io", UUID: "mozEwaVMvTfUA2oxZfYN8k"},
		{Username: "mina", Email: "mina@gmail.com", UUID: "iW7AaqNJDuaxgcYnrFfcJF"},
		{Username: "jesse", Email: "jesse@woogles.io", UUID: "3xpEkpRAy3AizbVmDg3kdi"},
	} {
		err = ustore.New(context.Background(), u)
		if err != nil {
			log.Fatal().Err(err).Msg("error")
		}
	}

	cfg := DefaultConfig
	cfg.DBConnDSN = common.TestingPostgresConnDSN(pkg)

	gstore, err := NewDBStore(cfg, ustore, pool)
	if err != nil {
		log.Fatal().Err(err).Msg("error")
	}

	addfakeGames(gstore)
	return ustore, gstore
}

func addfakeGames(gstore *DBStore) {
	protocts, err := os.ReadFile("./testdata/game1/history.json")
	if err != nil {
		panic(err)
	}
	gh := &macondopb.GameHistory{}
	err = protojson.Unmarshal(protocts, gh)
	if err != nil {
		panic(err)
	}

	reqbts := []byte(`{
	"lexicon": "CSW19",
	"rules": {
		"boardLayoutName": "CrosswordGame",
		"letterDistributionName": "english"
	},
	"initialTimeSeconds": 60,
	"challengeRule": "FIVE_POINT"
	}`)
	ctx := context.Background()
	_, err = gstore.dbPool.Exec(ctx, "INSERT INTO games(created_at, updated_at, uuid, "+
		"player0_id, player1_id, timers, started, game_end_reason, winner_idx, loser_idx, "+
		"game_request, last_known_racks) VALUES($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)",
		"2020-07-27 04:33:45.938304+00", "2020-07-27 04:33:45.938304+00",
		"wJxURccCgSAPivUvj4QdYL", 2, 1,
		`{"lu": 1595824425928, "mo": 0, "tr": [60000, 60000], "ts": 1595824425928}`,
		true, 0, 0, 0, reqbts, gh.LastKnownRacks)

	if err != nil {
		log.Fatal().Err(err).Msg("error")
	}
	// Its ongoing row, as every live game has.
	_, err = gstore.dbPool.Exec(ctx, `INSERT INTO ongoing_games (game_uuid, on_turn, lexicon,
		letter_distribution, board_layout, variant, player0_id, player1_id, timers, started,
		score0, score1, tiles_played0, tiles_played1, tiles_unplayed)
		SELECT uuid, 0, 'CSW19', 'english', 'CrosswordGame', 'classic', player0_id, player1_id, timers, true,
		0, 0, 0, 0, 86
		FROM games WHERE uuid = $1`, "wJxURccCgSAPivUvj4QdYL")
	if err != nil {
		log.Fatal().Err(err).Msg("error")
	}
}

func createGame(ustore pkguser.Store, gstore *DBStore, p0, p1 string, initTime int32, is *is.I) *entity.Game {
	u1, err := ustore.Get(context.Background(), p0)
	is.NoErr(err)

	u2, err := ustore.Get(context.Background(), p1)
	is.NoErr(err)

	entGame := newTestGame([2]*entity.User{u1, u2}, &pb.GameRequest{
		InitialTimeSeconds: initTime,
		ChallengeRule:      macondopb.ChallengeRule_FIVE_POINT,
		Rules: &pb.GameRules{
			BoardLayoutName:        "CrosswordGame",
			LetterDistributionName: "english",
		},
	})
	// A short, liwords-style ID.
	entGame.History().Uid = shortuuid.New()[2:10]
	entGame.PlayerDBIDs = [2]uint{u1.ID, u2.ID}
	entGame.StartRatings = [2]string{"1500?", "1500?"} // as game creation sets them
	entGame.ResetTimersAndStart()

	err = gstore.Create(context.Background(), entGame)
	is.NoErr(err)
	return entGame
}

func TestCreate(t *testing.T) {
	log.Info().Msg("TestCreate")
	is := is.New(t)

	ustore, gstore := recreateDB()

	entGame := createGame(ustore, gstore, "cesar", "mina", int32(60), is)

	// Make sure we can fetch the game from the DB.
	log.Debug().Str("entGameID", entGame.GameID()).Msg("trying-to-fetch")
	cpy, err := gstore.Get(context.Background(), entGame.GameID())
	is.NoErr(err)
	is.Equal(cpy.GameID(), entGame.GameID())

	// Clean up connections
	ustore.(*user.DBStore).Disconnect()
	gstore.Disconnect()

}

func TestSet(t *testing.T) {
	log.Info().Msg("TestSet")
	ustore, gstore := recreateDB()

	is := is.New(t)

	// Fetch the game from the backend.
	entGame, err := gstore.Get(context.Background(), "wJxURccCgSAPivUvj4QdYL")
	is.NoErr(err)
	// Make some modification.

	log.Debug().Interface("history", entGame.History()).Msg("test-set")
	is.Equal(entGame.History().ChallengeRule, macondopb.ChallengeRule_FIVE_POINT)
	is.Equal(entGame.NickOnTurn(), "mina")
	is.Equal(len(entGame.History().Events), 0)

	playWord(t, gstore, entGame, "8E", "AGUE")
	// Save it back
	err = gstore.Set(context.Background(), entGame)
	is.NoErr(err)

	// Now, fetch the game again and see if things have updated.
	g, err := gstore.Get(context.Background(), "wJxURccCgSAPivUvj4QdYL")
	is.NoErr(err)
	is.Equal(len(g.History().Events), 1)
	is.Equal(g.NickOnTurn(), "cesar")
	is.Equal(g.RackLettersFor(1), "AEIJVVW")
	// AGUE was worth 10. The spread for cesar is therefore -10.
	is.Equal(g.PointsFor(1)-g.PointsFor(0), -10)

	// Clean up connections
	ustore.(*user.DBStore).Disconnect()
	gstore.Disconnect()
}

func TestGet(t *testing.T) {
	log.Info().Msg("TestGet")
	ustore, gstore := recreateDB()
	is := is.New(t)

	entGame, err := gstore.Get(context.Background(), "wJxURccCgSAPivUvj4QdYL")
	is.NoErr(err)
	log.Info().Interface("entGame history", entGame.History()).Msg("history")

	mina, err := ustore.Get(context.Background(), "mina")
	is.NoErr(err)
	log.Debug().Interface("mina", mina).Msg("playerinfo")

	is.Equal(entGame.GameID(), "wJxURccCgSAPivUvj4QdYL")
	is.Equal(entGame.NickOnTurn(), "mina")
	is.Equal(entGame.PlayerIDOnTurn(), mina.UUID)
	is.Equal(entGame.RackLettersFor(0), "AEEGOUU")
	is.Equal(entGame.RackLettersFor(1), "AEIJVVW")
	is.Equal(entGame.ChallengeRule(), macondopb.ChallengeRule_FIVE_POINT)
	is.Equal(entGame.History().ChallengeRule, macondopb.ChallengeRule_FIVE_POINT)
	// Clean up connections
	ustore.(*user.DBStore).Disconnect()
	gstore.Disconnect()
}

func TestGetAnnotatedGame(t *testing.T) {
	ustore, gstore := recreateDB()
	is := is.New(t)
	ctx := context.Background()

	_, err := gstore.dbPool.Exec(ctx, "UPDATE games SET type = $1 WHERE uuid = $2",
		pb.GameType_ANNOTATED, "wJxURccCgSAPivUvj4QdYL")
	is.NoErr(err)

	_, err = gstore.Get(ctx, "wJxURccCgSAPivUvj4QdYL")
	is.True(errors.Is(err, ErrAnnotatedGame))

	ustore.(*user.DBStore).Disconnect()
	gstore.Disconnect()
}

func TestListActive(t *testing.T) {
	log.Info().Msg("TestListActive")
	ustore, gstore := recreateDB()
	is := is.New(t)

	createGame(ustore, gstore, "cesar", "jesse", int32(120), is)
	createGame(ustore, gstore, "jesse", "mina", int32(240), is)

	// There should be an additional game, so 3 total, from recreateDB()
	// The first game is cesar vs mina. (see TestGet)
	// The fixture game was inserted directly, so it has no ongoing row yet;
	// every live game in production has one.
	saveLiveGames(t, gstore)
	// Its ratings, as game creation keeps them in its ongoing row.
	_, err := gstore.dbPool.Exec(context.Background(), `UPDATE ongoing_games
		SET player0_rating = 1600, player0_provisional = true,
		    player1_rating = 500, player1_provisional = true
		WHERE game_uuid = 'wJxURccCgSAPivUvj4QdYL'`)
	is.NoErr(err)

	games, err := gstore.ListActive(context.Background(), "", true)
	is.NoErr(err)
	is.Equal(len(games.GameInfo), 3)
	// Players as they are now (users), in the order they move, with the
	// ratings the games were made with (their ongoing rows).
	uuid := func(name string) string {
		u, err := ustore.Get(context.Background(), name)
		is.NoErr(err)
		return u.UUID
	}
	players := func(p0, r0, p1, r1 string) []*pb.PlayerInfo {
		return []*pb.PlayerInfo{
			{UserId: uuid(p0), Nickname: p0, Rating: r0, First: true},
			{UserId: uuid(p1), Nickname: p1, Rating: r1},
		}
	}
	is.Equal(games.GameInfo[0].Players, players("mina", "1600?", "cesar", "500?"))
	is.Equal(games.GameInfo[1].Players, players("cesar", "1500?", "jesse", "1500?"))
	is.Equal(games.GameInfo[2].Players, players("jesse", "1500?", "mina", "1500?"))

	is.Equal(games.GameInfo[1].GameRequest.InitialTimeSeconds, int32(120))
	is.Equal(games.GameInfo[1].GameRequest.ChallengeRule, macondopb.ChallengeRule_FIVE_POINT)
	is.True(proto.Equal(games.GameInfo[1].GameRequest.Rules, &pb.GameRules{
		BoardLayoutName:        "CrosswordGame",
		LetterDistributionName: "english",
	}))
	ustore.(*user.DBStore).Disconnect()
	gstore.Disconnect()
}
