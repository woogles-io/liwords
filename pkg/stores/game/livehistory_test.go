package game

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/matryer/is"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/woogles-io/liwords/pkg/stores/common"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/pkg/stores/user"
	pkguser "github.com/woogles-io/liwords/pkg/user"
	"github.com/woogles-io/liwords/pkg/xwordbridge"
)

// newLiveGame creates a game as game creation does, with known racks, and
// returns its ID.
func newLiveGame(t *testing.T, gstore *DBStore, ustore pkguser.Store) string {
	t.Helper()
	is := is.New(t)
	g := createGame(ustore, gstore, "cesar", "jesse", 600, is)
	is.NoErr(xwordbridge.SetRacks(g, "AEEGOUU", "AEIJVVW"))
	is.NoErr(gstore.Set(testCtx(), g))
	return g.GameID()
}

// A live game's history built from its turn rows and games row is the one its
// bytea holds, before and after a move, and every load checks it.
func TestLiveHistoryMatchesTheBytea(t *testing.T) {
	is := is.New(t)
	ustore, gstore := recreateDB()
	defer gstore.Disconnect()
	defer ustore.(*user.DBStore).Disconnect()
	ctx := testCtx()
	liveGID := newLiveGame(t, gstore, ustore)

	matches := func() {
		t.Helper()
		matched, mismatched, failed := LiveHistoryShadowCounts()
		g, err := gstore.Get(ctx, liveGID)
		is.NoErr(err)
		m, mm, f := LiveHistoryShadowCounts()

		row, err := gstore.queries.GetGameWithTurns(ctx, models.GetGameWithTurnsParams{
			WithTurns: true, Uuid: common.ToPGTypeText(liveGID)})
		is.NoErr(err)
		built, err := liveHistory(row, g)
		is.NoErr(err)
		if d := liveHistoryDiff(built, g.History()); d != "" {
			t.Fatalf("differs:\n%s", d)
		}
		is.Equal(len(built.Events), len(g.History().Events))
		is.Equal([3]int64{m - matched, mm - mismatched, f - failed}, [3]int64{1, 0, 0})
	}
	matches()

	g, err := gstore.Get(ctx, liveGID)
	is.NoErr(err)
	playWord(t, gstore, g, "8E", "AGUE")
	is.NoErr(gstore.Set(ctx, g))
	matches()
}

// A games row that disagrees with the bytea is caught: here, its players the
// other way round.
func TestLiveHistoryCatchesADifference(t *testing.T) {
	is := is.New(t)
	ustore, gstore := recreateDB()
	defer gstore.Disconnect()
	defer ustore.(*user.DBStore).Disconnect()
	ctx := testCtx()
	liveGID := newLiveGame(t, gstore, ustore)

	g, err := gstore.Get(ctx, liveGID)
	is.NoErr(err)
	playWord(t, gstore, g, "8E", "AGUE")
	is.NoErr(gstore.Set(ctx, g))
	_, err = gstore.dbPool.Exec(ctx,
		`UPDATE games SET player0_id = player1_id, player1_id = player0_id WHERE uuid = $1`, liveGID)
	is.NoErr(err)

	_, mismatched, _ := LiveHistoryShadowCounts()
	_, err = gstore.Get(ctx, liveGID)
	is.NoErr(err) // the bytea's history is still what loads
	_, mm, _ := LiveHistoryShadowCounts()
	is.Equal(mm-mismatched, int64(1))
}

// A load whose context carries no logger (a background job) still logs a
// mismatch, through the global logger.
func TestShadowLogsWithoutAContextLogger(t *testing.T) {
	is := is.New(t)
	var buf bytes.Buffer
	saved := log.Logger
	log.Logger = zerolog.New(&buf)
	defer func() { log.Logger = saved }()

	shadowLogger(context.Background()).Warn().Msg("live-history-mismatch")
	is.True(strings.Contains(buf.String(), "live-history-mismatch"))

	// A context's own logger is used when there is one.
	var own bytes.Buffer
	ctx := zerolog.New(&own).WithContext(context.Background())
	shadowLogger(ctx).Warn().Msg("live-history-mismatch")
	is.True(strings.Contains(own.String(), "live-history-mismatch"))
}

// With the stats export on, archival leaves a finished game's turn rows for
// the export, which reads them and then deletes them; without it, archival
// deletes them as it always did.
func TestArchivalKeepsTurnRowsForTheStatsExport(t *testing.T) {
	is := is.New(t)
	ustore, gstore := recreateDB()
	defer gstore.Disconnect()
	defer ustore.(*user.DBStore).Disconnect()
	ctx := testCtx()

	rows := func(id string) (n int, key string) {
		is.NoErr(gstore.dbPool.QueryRow(ctx, `SELECT count(*) FROM game_turns WHERE game_uuid = $1`, id).Scan(&n))
		is.NoErr(gstore.dbPool.QueryRow(ctx, `SELECT coalesce(history_s3_key, '') FROM games WHERE uuid = $1`, id).Scan(&key))
		return n, key
	}
	for _, keep := range []bool{false, true} {
		id := newLiveGame(t, gstore, ustore)
		g, err := gstore.Get(ctx, id)
		is.NoErr(err)
		playWord(t, gstore, g, "8E", "AGUE")
		is.NoErr(gstore.Set(ctx, g))
		gstore.SetKeepTurnsForStats(keep)
		is.NoErr(gstore.CommitArchival(ctx, id, "archive/"+id, 1))
		n, key := rows(id)
		is.Equal(key, "archive/"+id)
		if keep {
			is.Equal(n, 1)
		} else {
			is.Equal(n, 0)
		}
	}
}
