package game

import (
	"context"
	"fmt"

	"github.com/domino14/word-golib/tilemapping"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/rs/zerolog/log"

	wglconfig "github.com/domino14/word-golib/config"

	"github.com/woogles-io/liwords/pkg/stores/models"
)

// FillReport is what FillOngoingProgress did.
type FillReport struct {
	Read, Filled, Skipped int // Skipped: saved meanwhile, or unreadable
}

// FillOngoingProgress gives every live game whose ongoing row has no progress
// yet the progress its turn rows say (cmd/fill-ongoing-progress), batch rows
// at a time. A game saved meanwhile wrote its own, which is kept.
func FillOngoingProgress(ctx context.Context, q *models.Queries, wgl *wglconfig.Config, batch int32) (FillReport, error) {
	var rep FillReport
	dists := map[string]*tilemapping.LetterDistribution{}
	after := ""
	for {
		rows, err := q.ListOngoingWithoutProgress(ctx, models.ListOngoingWithoutProgressParams{After: after, MaxGames: batch})
		if err != nil {
			return rep, err
		}
		if len(rows) == 0 {
			return rep, nil
		}
		for _, r := range rows {
			after = r.GameUuid
			rep.Read++
			dist, ok := dists[r.LetterDistribution]
			if !ok {
				if dist, err = tilemapping.GetDistribution(wgl, r.LetterDistribution); err != nil {
					log.Warn().Err(err).Str("gameID", r.GameUuid).Msg("fill-progress-distribution")
					rep.Skipped++
					continue
				}
				dists[r.LetterDistribution] = dist
			}
			p, err := ProgressFromTurns(r.TurnEvents, dist)
			if err != nil {
				log.Warn().Err(err).Str("gameID", r.GameUuid).Msg("fill-progress-turns")
				rep.Skipped++
				continue
			}
			n, err := q.SetOngoingProgress(ctx, models.SetOngoingProgressParams{
				GameUuid:      r.GameUuid,
				Score0:        pgtype.Int4{Int32: p.Scores[0], Valid: true},
				Score1:        pgtype.Int4{Int32: p.Scores[1], Valid: true},
				TilesPlayed0:  pgtype.Int2{Int16: int16(p.TilesPlayed[0]), Valid: true},
				TilesPlayed1:  pgtype.Int2{Int16: int16(p.TilesPlayed[1]), Valid: true},
				TilesUnplayed: pgtype.Int2{Int16: int16(p.TilesUnplayed), Valid: true},
			})
			if err != nil {
				return rep, fmt.Errorf("game %s: %w", r.GameUuid, err)
			}
			if n == 0 {
				rep.Skipped++
				continue
			}
			rep.Filled++
		}
	}
}
