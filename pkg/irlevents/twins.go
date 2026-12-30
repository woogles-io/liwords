package irlevents

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/woogles-io/liwords/pkg/irlevents/sources"
	"github.com/woogles-io/liwords/pkg/stores/models"
)

// Tournaments of North America that use Collins are on both cross-tables and
// WESPA's site, usually under names that say nothing of each other ("Atlantic
// City, NJ" and "Boards on the Boardwalk"). What they share is who played.

const (
	// twinDays is how long after its first day, which cross-tables gives, a
	// tournament's last can be, which WESPA gives.
	twinDays = 6
	// fewPlayers is how many don't tell a tournament apart by themselves: the
	// same two can play several matches in a weekend.
	fewPlayers = 3
	// twinWait caps how long somebody who picks an event waits for this. The
	// daily sync looks again.
	twinWait = 10 * time.Second
)

// sameResults tells if two tournaments had the same players, but for a few
// whom the sites name differently. If they are very few, all must be the same,
// and so must the number of games. That isn't asked of others, as the sites can
// count games differently.
func sameResults(x, y *sources.Results) bool {
	a, b := x.Players, y.Players
	if len(a) != len(b) || len(a) < 2 {
		return false
	}
	key := func(name string) string { // "Nwali, Enoch" is "Enoch Nwali"
		words := strings.Fields(normalName(name))
		sort.Strings(words)
		return strings.Join(words, " ")
	}
	left := map[string]int{}
	for _, n := range a {
		left[key(n)]++
	}
	same := 0
	for _, n := range b {
		if k := key(n); left[k] > 0 {
			left[k]--
			same++
		}
	}
	if len(a) <= fewPlayers {
		return same == len(a) && x.Games > 0 && x.Games == y.Games
	}
	return same*5 >= len(a)*4
}

// findTwin finds a cross-tables tournament on WESPA's site, or the other way
// round. It is nil if there is none, or more than one fits.
func (s *Service) findTwin(ctx context.Context, l sources.Listing) (*sources.Listing, error) {
	if l.Lexicon != "CSW" {
		return nil, nil
	}
	northAmerican := func(w sources.Listing) bool {
		return strings.HasSuffix(w.Location, "USA") || strings.HasSuffix(w.Location, "CAN")
	}
	var near []sources.Listing
	switch l.Source {
	case sources.XTTourney:
		start, err := time.Parse(sources.DateLayout, l.Start)
		if err != nil {
			return nil, err
		}
		last := start.AddDate(0, 0, twinDays)
		ls, err := s.sites.WESPAFinished(ctx, start, last)
		if err != nil {
			return nil, err
		}
		for _, w := range ls {
			if northAmerican(w) && w.End >= l.Start && w.End <= last.Format(sources.DateLayout) {
				near = append(near, w)
			}
		}
	case sources.WESPA:
		if !northAmerican(l) {
			return nil, nil
		}
		end, err := time.Parse(sources.DateLayout, l.End)
		if err != nil {
			return nil, err
		}
		ls, err := s.sites.XTFinished(ctx, end.AddDate(0, 0, -twinDays), end)
		if err != nil {
			return nil, err
		}
		for _, x := range ls {
			if x.Lexicon == "CSW" && x.Players == l.Players {
				near = append(near, x)
			}
		}
	}
	if len(near) == 0 {
		return nil, nil
	}
	ours, err := s.sites.Results(ctx, l.Source, l.ID)
	if err != nil {
		return nil, err
	}
	var twin *sources.Listing
	for _, n := range near {
		theirs, err := s.sites.Results(ctx, n.Source, n.ID)
		if err != nil {
			return nil, err
		}
		if !sameResults(ours, theirs) {
			continue
		}
		if twin != nil {
			return nil, nil
		}
		twin = &n
	}
	return twin, nil
}

// addTwin gives the event of a listing its twin on the other site, if it has
// none yet. If the twin has an event too, the newer goes into the older.
func (s *Service) addTwin(ctx context.Context, l sources.Listing) error {
	other := map[string]string{sources.XTTourney: sources.WESPA, sources.WESPA: sources.XTTourney}[l.Source]
	if other == "" {
		return nil
	}
	bySource := models.GetIRLEventIDBySourceParams{Source: l.Source, ExternalID: l.ID}
	id, err := s.queries.GetIRLEventIDBySource(ctx, bySource)
	if err != nil {
		return err
	}
	has, err := s.queries.GetIRLEventSources(ctx, id)
	if err != nil {
		return err
	}
	for _, src := range has {
		if src.Source == other {
			return nil
		}
	}
	twin, err := s.findTwin(ctx, l)
	if err != nil || twin == nil {
		return err
	}
	return s.inTx(ctx, func(q *models.Queries) error {
		// A merge can have moved the listing meanwhile.
		id, err := q.GetIRLEventIDBySource(ctx, bySource)
		if err != nil {
			return err
		}
		if _, err := q.LockIRLEvent(ctx, id); err != nil {
			return err
		}
		theirs, err := addSource(ctx, q, id, *twin)
		if err != nil || theirs == 0 {
			return err
		}
		return merge(ctx, q, max(id, theirs), min(id, theirs))
	})
}

// pickedTwin is addTwin for somebody who picked or matched an event, and is
// waiting: whatever goes wrong, they have it. It returns the one the listing is in afterwards.
func (s *Service) pickedTwin(ctx context.Context, id int64, l sources.Listing) int64 {
	wait, cancel := context.WithTimeout(ctx, twinWait)
	defer cancel()
	if err := s.addTwin(wait, l); err != nil {
		log.Ctx(ctx).Err(err).Str("source", l.Source).Str("id", l.ID).Msg("irl-event-twin")
	}
	if now, err := s.queries.GetIRLEventIDBySource(ctx, models.GetIRLEventIDBySourceParams{
		Source: l.Source, ExternalID: l.ID}); err == nil {
		return now
	}
	return id
}
