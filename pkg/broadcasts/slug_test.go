package broadcasts

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/woogles-io/liwords/pkg/stores/models"
)

// Slugs are found whatever their case, and can't differ only in case.
func TestSlugIgnoresCase(t *testing.T) {
	pool, q := setupFeedDB(t)
	ctx := context.Background()
	b := createTestBroadcast(t, pool, q, "SATB-2026", "http://unused.invalid/")

	for _, slug := range []string{"SATB-2026", "satb-2026", "Satb-2026"} {
		row, err := q.GetBroadcastBySlug(ctx, slug)
		if err != nil || row.ID != b.id {
			t.Fatalf("GetBroadcastBySlug(%q): row=%+v err=%v", slug, row, err)
		}
	}
	if _, err := q.GetBroadcastVersion(ctx, "satb-2026"); err != nil {
		t.Fatalf("GetBroadcastVersion: %v", err)
	}

	var event uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO irl_events (slug, name, start_date, end_date)
		VALUES ('other', 'Other', '2026-10-16', '2026-10-16') RETURNING uuid`).Scan(&event); err != nil {
		t.Fatal(err)
	}
	_, err := q.CreateBroadcast(ctx, models.CreateBroadcastParams{
		Uuid:                uuid.New(),
		Slug:                "satb-2026",
		Name:                "duplicate",
		Url:                 "http://unused.invalid/",
		UrlFormat:           "tsh_newt_json",
		PollIntervalSeconds: 60,
		Lexicon:             "CSW24",
		LetterDistribution:  "english",
		CreatorID:           b.creatorID,
		EventUuid:           event,
	})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		t.Fatalf("slug differing only in case: err=%v, want a unique violation", err)
	}
}
