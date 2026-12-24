package finishedgames

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/stores/models"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// A division's games come from the stats database, and those not in it are
// computed, from turn rows or the S3 copy, to the same numbers.
func TestDivisionGames(t *testing.T) {
	is := is.New(t)
	e := setup(t)
	season, div := e.season(t), uuid.New()
	_, err := e.q.CreateDivision(e.ctx, models.CreateDivisionParams{Uuid: div, SeasonID: season, DivisionNumber: 1})
	is.NoErr(err)
	for _, g := range []testGame{
		{id: "exported", reason: pb.GameEndReason_STANDARD, season: &season},
		{id: "justended", reason: pb.GameEndReason_STANDARD, season: &season, unqueued: true},
		{id: "archived", reason: pb.GameEndReason_STANDARD, season: &season, unqueued: true, archived: true, noTurns: true},
		{id: "casual", reason: pb.GameEndReason_STANDARD, season: &season, unqueued: true, casual: true},
	} {
		e.insert(t, g)
		_, err := e.pool.Exec(e.ctx, `UPDATE games SET league_division_id = $1 WHERE uuid = $2`, div, g.id)
		is.NoErr(err)
	}
	is.NoErr(e.job(e.ch, e.s3).Run(e.ctx))
	is.Equal(len(e.playerGames(t, "exported")), 2)
	is.Equal(len(e.playerGames(t, "justended")), 0)

	alice, bob := e.ids["alice-uuid"], e.ids["bob-uuid"]
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	wanted := []string{"exported", "justended", "archived"}
	l := NewLookup(e.q, e.ch, e.s3, cfg.WGLConfig())
	got, err := l.DivisionGames(e.ctx, div, []int32{alice, bob}, since, wanted)
	is.NoErr(err)
	is.Equal(len(got), 3)
	for _, id := range wanted {
		for _, p := range []int32{alice, bob} {
			a, b := got[id][p], got["exported"][p]
			is.True(a.Turns > 0 && a.TilesPlayed > 0 && a.HighTurn > 0)
			is.Equal([]int{int(a.Turns), int(a.Bingos), int(a.TilesPlayed), int(a.BlanksPlayed), int(a.HighTurn)},
				[]int{int(b.Turns), int(b.Bingos), int(b.TilesPlayed), int(b.BlanksPlayed), int(b.HighTurn)})
		}
	}

	// Without a stats database, from the games alone.
	alone, err := NewLookup(e.q, nil, e.s3, cfg.WGLConfig()).DivisionGames(e.ctx, div, []int32{alice, bob}, since, wanted[1:])
	is.NoErr(err)
	is.Equal(alone["justended"][alice].HighTurn, got["exported"][alice].HighTurn)

	// Never a game silently counted as nothing.
	for _, id := range []string{"casual", "nonesuch"} {
		_, err = l.DivisionGames(e.ctx, div, []int32{alice, bob}, since, []string{id})
		is.True(err != nil)
	}
}
