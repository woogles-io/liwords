package clickhouse

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/domino14/macondo/gcgio"
	"github.com/domino14/word-golib/tilemapping"
	"github.com/google/uuid"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/gamestats"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
)

// pkg/gamestats' rows go into the tables as they are: every column has its
// field, of a type the driver takes.
func TestGameStatsRowsFitTheTables(t *testing.T) {
	is := is.New(t)
	ctx := context.Background()
	if os.Getenv("MACONDO_DATA_PATH") == "" {
		t.Skip("needs MACONDO_DATA_PATH for the fixture's lexicon")
	}
	db := testDB(t)
	_, err := Migrate(ctx, db)
	is.NoErr(err)

	cfg := config.DefaultConfig()
	h, err := gcgio.ParseGCG(cfg.MacondoConfig(), "../../gamestats/testdata/josh_nationals_round_18.gcg")
	is.NoErr(err)
	ld, err := tilemapping.GetDistribution(cfg.WGLConfig(), "english")
	is.NoErr(err)
	season, div := uuid.New(), uuid.New()
	end := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	pgs, turns, err := gamestats.Rows(gamestats.Game{
		UUID: "g1", History: h,
		Request: &pb.GameRequest{Lexicon: "CSW19", ChallengeRule: macondopb.ChallengeRule_FIVE_POINT,
			Rules: &pb.GameRules{BoardLayoutName: entity.CrosswordGame, LetterDistributionName: "english",
				VariantName: "classic"}, InitialTimeSeconds: 1500},
		Players:   [2]gamestats.Player{{ID: 7}, {ID: 8, IsBot: true}},
		StartedAt: end.Add(-time.Hour), EndedAt: end, EndReason: pb.GameEndReason_STANDARD,
		Winner: 1, Round: 3, TournamentID: "t1", Division: "A",
		LeagueSeasonID: &season, LeagueDivisionID: &div,
	}, ld, gamestats.LoadLexicon(cfg.WGLConfig(), "CSW19", "classic"))
	is.NoErr(err)

	is.NoErr(db.Insert(ctx, `INSERT INTO player_games`, len(pgs), func(b driver.Batch) error {
		for i := range pgs {
			if err := b.AppendStruct(&pgs[i]); err != nil {
				return err
			}
		}
		return nil
	}))
	is.NoErr(db.Insert(ctx, `INSERT INTO turns`, len(turns), func(b driver.Batch) error {
		for i := range turns {
			if err := b.AppendStruct(&turns[i]); err != nil {
				return err
			}
		}
		return nil
	}))

	var back []gamestats.PlayerGame
	is.NoErr(db.Select(ctx, &back, `SELECT * FROM player_games FINAL ORDER BY user_id`))
	is.Equal(len(back), 2)
	is.Equal(back[1].Bingos, pgs[1].Bingos)
	is.Equal(back[1].HighTurnWord, pgs[1].HighTurnWord)
	is.Equal(back[1].Result, "win")
	is.Equal(*back[0].LeagueSeasonID, season)
	is.Equal(back[0].EndedAt, end)

	var n uint64
	var phonies uint64
	is.NoErr(db.QueryRow(ctx, `SELECT count(), countIf(phony) FROM turns FINAL`).Scan(&n, &phonies))
	is.Equal(n, uint64(len(turns)))
	is.True(phonies > 0) // the game has a phony challenged off
}
