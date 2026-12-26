package league

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/stores/models"
	ipc "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

func TestCrosstableGame(t *testing.T) {
	is := is.New(t)

	finished := crosstableGame(models.GetDivisionCrosstableGamesRow{
		GameUuid:      pgtype.Text{String: "f", Valid: true},
		GameEndReason: pgtype.Int4{Int32: int32(ipc.GameEndReason_STANDARD), Valid: true},
		WinnerIdx:     pgtype.Int4{Int32: 1, Valid: true},
		PlayerOnTurn:  pgtype.Int2{Int16: 0, Valid: true},
		Player0Score:  350,
		Player1Score:  420,
	})
	is.Equal(finished.WinnerIndex, int32(1))
	is.Equal(finished.PlayerOnTurn, int32(-1))
	is.Equal(finished.Player1Score, int32(420))
	is.True(finished.TilesUnplayed == nil)

	draw := crosstableGame(models.GetDivisionCrosstableGamesRow{
		GameEndReason: pgtype.Int4{Int32: int32(ipc.GameEndReason_STANDARD), Valid: true},
		WinnerIdx:     pgtype.Int4{Int32: -1, Valid: true},
	})
	is.Equal(draw.WinnerIndex, int32(-1))

	// A live game: its ongoing row's progress.
	stored := crosstableGame(models.GetDivisionCrosstableGamesRow{
		GameEndReason: pgtype.Int4{Int32: 0, Valid: true},
		PlayerOnTurn:  pgtype.Int2{Int16: 1, Valid: true},
		LiveScore0:    pgtype.Int4{Int32: 120, Valid: true},
		LiveScore1:    pgtype.Int4{Int32: 98, Valid: true},
		TilesUnplayed: pgtype.Int2{Int16: 61, Valid: true},
	})
	is.Equal([2]int32{stored.Player0Score, stored.Player1Score}, [2]int32{120, 98})
	is.True(stored.TilesUnplayed != nil)
	is.Equal(*stored.TilesUnplayed, int32(61))
	is.Equal(stored.WinnerIndex, int32(-1))
	is.Equal(stored.PlayerOnTurn, int32(1))

	// Live in games but its ongoing row already gone (it ended a moment
	// ago): no running scores or tiles.
	ending := crosstableGame(models.GetDivisionCrosstableGamesRow{
		GameEndReason: pgtype.Int4{Int32: 0, Valid: true},
		Player0Score:  0,
	})
	is.True(ending.TilesUnplayed == nil)
}
