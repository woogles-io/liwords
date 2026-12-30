package irlevents

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/woogles-io/liwords/pkg/irlevents/sources"
	"github.com/woogles-io/liwords/pkg/stores/models"
)

const (
	// maxSyncs caps the events one run of SyncRecent reads.
	maxSyncs = 100
	// syncPause is between the requests a run makes of other sites.
	syncPause = 2 * time.Second
)

// SyncRecent brings recent and coming synced events up to date with their
// sources, and finds the results of those that were in cross-tables'
// calendar, and the same tournaments on the other rating site. A job; its schedule is in cmd/liwords-api/jobs.go.
func (s *Service) SyncRecent(ctx context.Context) error {
	due, err := s.queries.IRLEventSourcesToSync(ctx, maxSyncs)
	if err != nil {
		return err
	}
	for _, src := range due {
		if err := s.syncSource(ctx, src); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			log.Ctx(ctx).Err(err).Str("source", src.Source).Str("id", src.ExternalID).Msg("irl-event-sync")
		}
		if src.Source == sources.WooglesTournament {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.syncPause):
		}
	}
	return nil
}

func (s *Service) syncSource(ctx context.Context, src models.IrlEventSource) error {
	var last sources.Listing
	if err := json.Unmarshal(src.Data, &last); err != nil {
		return err
	}
	l, err := s.fetch(ctx, src.Source, src.ExternalID)
	if err != nil {
		// The event stays as last read: a calendar drops what is over.
		if rerr := s.queries.RecordIRLEventSourceError(ctx, models.RecordIRLEventSourceErrorParams{
			ID: src.ID, LastError: err.Error()}); rerr != nil {
			return rerr
		}
		if !errors.Is(err, sources.ErrNotFound) {
			return err
		}
	} else if err := s.saveListing(ctx, src, *l); err != nil {
		return err
	} else {
		last = *l
	}
	if src.Source == sources.XTUpcoming && last.Start <= s.now().UTC().Format(sources.DateLayout) {
		return s.findResults(ctx, src.EventID, last)
	}
	return s.addTwin(ctx, last)
}

// saveListing stores what was read, and gives it to the event if the source is
// still its primary one.
func (s *Service) saveListing(ctx context.Context, src models.IrlEventSource, l sources.Listing) error {
	data, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(q *models.Queries) error {
		// A merge can have moved the source to another event meanwhile.
		id, err := q.GetIRLEventIDBySource(ctx, models.GetIRLEventIDBySourceParams{Source: src.Source, ExternalID: src.ExternalID})
		if err != nil {
			return err
		}
		if _, err := q.LockIRLEvent(ctx, id); err != nil {
			return err
		}
		if err := q.SaveIRLEventSource(ctx, models.SaveIRLEventSourceParams{Source: src.Source, ExternalID: src.ExternalID,
			Url: l.URL, Data: data}); err != nil {
			return err
		}
		p, err := primarySource(ctx, q, id)
		if err != nil || p == nil || p.ID != src.ID {
			return err
		}
		return applyListing(ctx, q, id, l)
	})
}

// findResults adds the results of an event that was in cross-tables' calendar,
// if just one finished tournament fits it. Otherwise a moderator matches it.
func (s *Service) findResults(ctx context.Context, id int64, announced sources.Listing) error {
	start, err := time.Parse(sources.DateLayout, announced.Start)
	if err != nil {
		return err
	}
	end, err := time.Parse(sources.DateLayout, announced.End)
	if err != nil {
		return err
	}
	finished, err := s.sites.XTFinished(ctx, start.AddDate(0, 0, -1), end.AddDate(0, 0, 1))
	if err != nil {
		return err
	}
	var fit []sources.Listing
	for _, l := range finished {
		if samePart(announced, l) {
			fit = append(fit, l)
		}
	}
	if len(fit) != 1 {
		return nil
	}
	return s.inTx(ctx, func(q *models.Queries) error {
		if _, err := q.LockIRLEvent(ctx, id); err != nil {
			return err
		}
		other, err := addSource(ctx, q, id, fit[0])
		if err != nil || other == 0 {
			return err
		}
		return merge(ctx, q, id, other)
	})
}

var partWords = regexp.MustCompile(`\b(main event|early ?birds?|late ?birds?|csw|nwl|wow)\b`)

// samePart tells if a finished tournament is one announced in the calendar:
// the same place, lexicon and part (main event, early bird).
func samePart(a, b sources.Listing) bool {
	part := func(l sources.Listing) (place, bird string) {
		n := normalName(l.Name)
		for _, w := range []string{"early", "late"} {
			if regexp.MustCompile(`\b` + w + ` ?birds?\b`).MatchString(n) {
				bird = w
			}
		}
		return strings.Join(strings.Fields(partWords.ReplaceAllString(n, " ")), " "), bird
	}
	ap, ab := part(a)
	bp, bb := part(b)
	return ap == bp && ab == bb && a.Lexicon == b.Lexicon
}
