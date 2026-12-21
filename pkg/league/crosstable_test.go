package league

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/matryer/is"
	"google.golang.org/protobuf/proto"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/stores/models"
	ipc "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

func TestCrosstableGame(t *testing.T) {
	is := is.New(t)
	cfg := config.DefaultConfig()

	finished := crosstableGame(cfg, models.GetDivisionCrosstableGamesRow{
		GameUuid:      pgtype.Text{String: "f", Valid: true},
		GameEndReason: pgtype.Int4{Int32: int32(ipc.GameEndReason_STANDARD), Valid: true},
		WinnerIdx:     pgtype.Int4{Int32: 1, Valid: true},
		PlayerOnTurn:  pgtype.Int4{Int32: 0, Valid: true},
		Player0Score:  350,
		Player1Score:  420,
	})
	is.Equal(finished.WinnerIndex, int32(1))
	is.Equal(finished.PlayerOnTurn, int32(-1))
	is.Equal(finished.Player1Score, int32(420))
	is.True(finished.TilesUnplayed == nil)

	draw := crosstableGame(cfg, models.GetDivisionCrosstableGamesRow{
		GameEndReason: pgtype.Int4{Int32: int32(ipc.GameEndReason_STANDARD), Valid: true},
		WinnerIdx:     pgtype.Int4{Int32: -1, Valid: true},
	})
	is.Equal(draw.WinnerIndex, int32(-1))

	live := crosstableGame(cfg, models.GetDivisionCrosstableGamesRow{
		GameEndReason: pgtype.Int4{Int32: 0, Valid: true},
		PlayerOnTurn:  pgtype.Int4{Int32: 1, Valid: true},
		TurnEvents: turnRows(t,
			&macondopb.GameEvent{PlayerIndex: 0, Cumulative: 30},
			&macondopb.GameEvent{PlayerIndex: 1, Cumulative: 24},
			&macondopb.GameEvent{PlayerIndex: 0, Cumulative: 71}),
	})
	is.Equal(live.Player0Score, int32(71))
	is.Equal(live.Player1Score, int32(24))
	is.Equal(live.WinnerIndex, int32(-1))
	is.Equal(live.PlayerOnTurn, int32(1))
	// no letter distribution to count the tiles by
	is.True(live.TilesUnplayed == nil)

	// BANJO, then six tiles through the board's A: 89 of English's 100 are
	// still in the bag or on a rack.
	counted := crosstableGame(cfg, models.GetDivisionCrosstableGamesRow{
		GameEndReason: pgtype.Int4{Int32: 0, Valid: true},
		PlayerOnTurn:  pgtype.Int4{Int32: 0, Valid: true},
		TurnEvents: turnRows(t,
			&macondopb.GameEvent{Type: macondopb.GameEvent_TILE_PLACEMENT_MOVE, PlayerIndex: 0, PlayedTiles: "BANJO", Cumulative: 40},
			&macondopb.GameEvent{Type: macondopb.GameEvent_TILE_PLACEMENT_MOVE, PlayerIndex: 1, PlayedTiles: "BU.sUTI", Cumulative: 70}),
		LetterDistribution: "english",
	})
	is.True(counted.TilesUnplayed != nil)
	is.Equal(*counted.TilesUnplayed, int32(89))

	// The ongoing row's progress, when it has it: no turn rows needed.
	stored := crosstableGame(cfg, models.GetDivisionCrosstableGamesRow{
		GameEndReason: pgtype.Int4{Int32: 0, Valid: true},
		LiveScore0:    pgtype.Int4{Int32: 120, Valid: true},
		LiveScore1:    pgtype.Int4{Int32: 98, Valid: true},
		TilesUnplayed: pgtype.Int2{Int16: 61, Valid: true},
	})
	is.Equal([2]int32{stored.Player0Score, stored.Player1Score}, [2]int32{120, 98})
	is.True(stored.TilesUnplayed != nil)
	is.Equal(*stored.TilesUnplayed, int32(61))
}

// turnRows is a live game's turn rows as GetDivisionCrosstableGames and its
// like return them: each event, binary.
func turnRows(t *testing.T, events ...*macondopb.GameEvent) [][]byte {
	t.Helper()
	rows := make([][]byte, len(events))
	for i, e := range events {
		b, err := proto.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		rows[i] = b
	}
	return rows
}
