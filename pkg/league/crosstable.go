package league

import (
	"context"
	"fmt"

	"connectrpc.com/connect"
	"github.com/domino14/word-golib/tilemapping"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/config"
	gamestore "github.com/woogles-io/liwords/pkg/stores/game"
	"github.com/woogles-io/liwords/pkg/stores/models"
	ipc "github.com/woogles-io/liwords/rpc/api/proto/ipc"
	pb "github.com/woogles-io/liwords/rpc/api/proto/league_service"
)

// crosstableGame converts one division game row for the cross-table: final
// scores for a finished game; for one in progress, its running scores and the
// tiles not yet played (from its turn rows).
func crosstableGame(cfg *config.Config, row models.GetDivisionCrosstableGamesRow) *pb.CrosstableGame {
	g := &pb.CrosstableGame{
		GameId:        row.GameUuid.String,
		Player0UserId: row.Player0Uuid,
		Player1UserId: row.Player1Uuid,
		Player0Score:  row.Player0Score,
		Player1Score:  row.Player1Score,
		GameEndReason: ipc.GameEndReason(row.GameEndReason.Int32),
		WinnerIndex:   -1,
		PlayerOnTurn:  -1,
	}
	if g.GameEndReason == ipc.GameEndReason_NONE {
		pr, tiles := gamestore.LiveProgress(row.LiveScore0, row.LiveScore1, pgtype.Int2{Int16: 0, Valid: true},
			pgtype.Int2{Int16: 0, Valid: true}, row.TilesUnplayed, row.TurnEvents, distribution(cfg, row.LetterDistribution))
		g.Player0Score, g.Player1Score = pr.Scores[0], pr.Scores[1]
		if row.PlayerOnTurn.Valid {
			g.PlayerOnTurn = row.PlayerOnTurn.Int32
		}
		if tiles {
			g.TilesUnplayed = &pr.TilesUnplayed
		}
	} else if row.WinnerIdx.Valid && (row.WinnerIdx.Int32 == 0 || row.WinnerIdx.Int32 == 1) {
		g.WinnerIndex = row.WinnerIdx.Int32
	}
	return g
}

// distribution loads a letter distribution for LiveProgress's fallback.
func distribution(cfg *config.Config, name string) func() (*tilemapping.LetterDistribution, error) {
	if cfg == nil || name == "" {
		return nil
	}
	return func() (*tilemapping.LetterDistribution, error) {
		return tilemapping.GetDistribution(cfg.WGLConfig(), name)
	}
}

func (ls *LeagueService) GetDivisionCrosstable(
	ctx context.Context,
	req *connect.Request[pb.DivisionRequest],
) (*connect.Response[pb.DivisionCrosstableResponse], error) {
	divisionID, err := uuid.Parse(req.Msg.DivisionId)
	if err != nil {
		return nil, apiserver.InvalidArg("invalid division_id")
	}
	rows, err := ls.store.GetDivisionCrosstableGames(ctx, divisionID)
	if err != nil {
		return nil, apiserver.InternalErr(fmt.Errorf("failed to get division games: %w", err))
	}
	games := make([]*pb.CrosstableGame, len(rows))
	for i, row := range rows {
		games[i] = crosstableGame(ls.cfg, row)
	}
	return connect.NewResponse(&pb.DivisionCrosstableResponse{Games: games}), nil
}
