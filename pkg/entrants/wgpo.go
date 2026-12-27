package entrants

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"net/url"
	"strings"

	"github.com/rs/zerolog/log"
)

// wgpoID is the number of the WGPO tournament at an address, or "".
func wgpoID(addr string) string {
	u, err := url.Parse(addr)
	if err != nil || strings.TrimPrefix(u.Hostname(), "www.") != "wordgameplayers.org" {
		return ""
	}
	if m := tourPath.FindStringSubmatch(u.Path); m != nil && digits.MatchString(m[1]) {
		return m[1]
	}
	return ""
}

func wgpoURL(id string) string { return "https://www.wordgameplayers.org/tournaments/" + id + "/" }

func (c *Client) wgpo(ctx context.Context, id string, only []string) (*Event, error) {
	// WGPO's own list says neither the event's name nor its other lists;
	// cross-tables' calendar does, while the event is upcoming.
	name, refs, err := c.calendarEvent(ctx, func(u string) bool { return wgpoID(u) == id })
	if err != nil {
		log.Ctx(ctx).Info().Err(err).Str("id", id).Msg("wgpo-event-not-in-calendar")
		name, refs = "WGPO tournament "+id, nil
	}
	ids := []string{id}
	meta := map[string]xtListRef{}
	for _, r := range refs {
		rid := wgpoID(r.URL)
		if rid == "" {
			continue
		}
		if _, seen := meta[rid]; !seen && rid != id && len(ids) < maxLists {
			ids = append(ids, rid)
		}
		meta[rid] = r
	}

	if len(only) > 0 {
		ids = ids[:0]
		for _, u := range only {
			rid := wgpoID(u)
			if rid == "" {
				return nil, ErrUnrecognized
			}
			ids = append(ids, rid)
		}
	}

	ev := &Event{Source: wgpoURL(id), Name: name}
	for _, i := range ids {
		divs, err := c.wgpoDivisions(ctx, i)
		if err != nil {
			return nil, err
		}
		ev.Lists = append(ev.Lists, List{
			URL:       wgpoURL(i),
			Title:     meta[i].Title,
			Lexicon:   strings.ToUpper(meta[i].Lexicon),
			Divisions: divs,
		})
	}
	suggest(ev.Lists, wgpoURL(id))
	return ev, nil
}

// wgpoDivisions reads a tournament's entrants from the CSV its page offers.
// A tournament WGPO doesn't have is answered with an empty one.
func (c *Client) wgpoDivisions(ctx context.Context, id string) ([]Division, error) {
	b, err := c.get(ctx, c.sites.WGPO+"/tournaments/"+id+"/export/csv")
	if err != nil {
		return nil, err
	}
	r := csv.NewReader(bytes.NewReader(b))
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("WGPO's entrants list %s: %w", id, err)
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("WGPO's entrants list %s is empty", id)
	}
	col := map[string]int{}
	for i, h := range rows[0] {
		col[strings.ToLower(strings.TrimSpace(h))] = i
	}
	for _, h := range []string{"division", "first name", "last name", "rating"} {
		if _, ok := col[h]; !ok {
			return nil, fmt.Errorf("WGPO's entrants list %s has no %q column", id, h)
		}
	}
	divs := []Division{}
	index := map[string]int{}
	for _, row := range rows[1:] {
		if len(row) < len(rows[0]) {
			continue
		}
		name := cleanName(row[col["first name"]] + " " + row[col["last name"]])
		if name == "" {
			continue
		}
		d := strings.TrimSpace(row[col["division"]])
		i, ok := index[d]
		if !ok {
			i = len(divs)
			index[d] = i
			divs = append(divs, Division{Name: d})
		}
		divs[i].Players = append(divs[i].Players, Player{Name: name, Rating: parseRating(row[col["rating"]]), Key: nameKey(name)})
	}
	return divs, nil
}
