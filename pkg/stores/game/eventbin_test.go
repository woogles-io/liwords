package game

// game_turns rows are written in binary proto only (event_bin), and read
// from it. Older rows have the protojson copy (event) too, which is no longer
// read.

import (
	"context"
	"testing"

	"github.com/matryer/is"
	"google.golang.org/protobuf/proto"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"

	"github.com/woogles-io/liwords/pkg/stores/user"
)

func TestTurnsAreWrittenInBinary(t *testing.T) {
	is := is.New(t)
	ustore, gstore := recreateDB()
	defer gstore.Disconnect()
	defer ustore.(*user.DBStore).Disconnect()
	ctx := context.Background()

	entGame := playOneMove(t, gstore, atomGID, "8E", "AGUE")
	is.NoErr(gstore.Set(ctx, entGame))
	want := entGame.History().Events[0]

	var js *string
	var bin []byte
	is.NoErr(gstore.dbPool.QueryRow(ctx,
		`SELECT event::text, event_bin FROM game_turns WHERE game_uuid = $1 AND turn_idx = 0`,
		atomGID).Scan(&js, &bin))
	is.True(js == nil) // no protojson copy

	fromBin := &macondopb.GameEvent{}
	is.NoErr(proto.Unmarshal(bin, fromBin))
	is.True(proto.Equal(fromBin, want))

	// And the readers are handed the binary copy.
	turns, err := gstore.GetTurns(ctx, atomGID)
	is.NoErr(err)
	is.Equal(len(turns), 1)
	is.Equal(turns[0].Event, bin)
}
