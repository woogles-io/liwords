package finishedgames

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/rs/zerolog/log"
)

// ratingRow is a rating_history row.
type ratingRow struct {
	UserID          uint32    `ch:"user_id"`
	SystemVersion   uint16    `ch:"system_version"`
	RatingKey       string    `ch:"rating_key"`
	GameUUID        string    `ch:"game_uuid"`
	TS              time.Time `ch:"ts"`
	Lexicon         string    `ch:"lexicon"`
	Variant         string    `ch:"variant"`
	TimeControl     string    `ch:"time_control"`
	RatingBefore    float32   `ch:"rating_before"`
	RatingAfter     float32   `ch:"rating_after"`
	RDAfter         *float32  `ch:"rd_after"`
	VolatilityAfter *float32  `ch:"volatility_after"`
}

// ExportRatings is the rating_export job: it moves the oldest outbox rows
// to rating_history, then deletes them. If it is cut off between the two,
// the next run sends them again, and they replace themselves.
func (j *Job) ExportRatings(ctx context.Context) error {
	if !j.exportReady() {
		return nil
	}
	rows, err := j.q.RatingOutboxBatch(ctx, maxRatings)
	if err != nil || len(rows) == 0 {
		return err
	}
	ids := make([]int64, len(rows))
	out := make([]ratingRow, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
		rd, vol := float32(r.RdAfter), float32(r.VolatilityAfter)
		out[i] = ratingRow{
			UserID: uint32(r.UserID), SystemVersion: uint16(r.SystemVersion), RatingKey: r.RatingKey,
			GameUUID: r.GameUuid, TS: r.EndedAt.Time.UTC(), Lexicon: r.Lexicon, Variant: r.Variant,
			TimeControl: r.TimeControl, RatingBefore: float32(r.RatingBefore),
			RatingAfter: float32(r.RatingAfter), RDAfter: &rd, VolatilityAfter: &vol,
		}
	}
	if err := j.ch.Insert(ctx, `INSERT INTO rating_history`, len(out), func(b driver.Batch) error {
		for i := range out {
			if err := b.AppendStruct(&out[i]); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return fmt.Errorf("rating_history: %w", err)
	}
	deleted, err := j.q.DeleteRatingOutbox(ctx, ids)
	if err != nil {
		return err
	}
	if deleted != int64(len(ids)) {
		return errors.New("rating outbox: rows went missing between reading and deleting them")
	}
	log.Info().Int("ratings", len(out)).Msg("ratings-exported")
	return nil
}
