package entrants

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// text is a JSON string or number: cross-tables gives a division's name, and
// some numbers, as either.
type text string

func (t *text) UnmarshalJSON(b []byte) error {
	var s *string
	if json.Unmarshal(b, &s) == nil {
		if s != nil {
			*t = text(*s)
		}
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*t = text(n)
	return nil
}

type xtListRef struct {
	Title   string `json:"title"`
	URL     string `json:"entrantsurl"`
	Lexicon string `json:"lexicon"`
}

// id is the list's number, if cross-tables has the list itself.
func (r xtListRef) id() string {
	u, err := url.Parse(r.URL)
	if err != nil || u.Host != "" || u.Path != "/entrants.php" {
		return ""
	}
	if id := u.Query().Get("u"); digits.MatchString(id) {
		return id
	}
	return ""
}

type xtEntrants struct {
	Name      string      `json:"mastername"`
	Type      string      `json:"tourneytype"`
	Lists     []xtListRef `json:"elists"`
	Divisions []struct {
		Name     text   `json:"division"`
		Range    string `json:"range"`
		Entrants []struct {
			Name   string `json:"name"`
			ID     text   `json:"playerid"`
			Rating text   `json:"rating"`
		} `json:"entrants"`
	} `json:"divisions"`
}

func (c *Client) crossTablesList(ctx context.Context, id string) (*xtEntrants, error) {
	b, err := c.get(ctx, c.sites.CrossTablesAPI+"/entrants.php?entrantslist="+id)
	if err != nil {
		return nil, err
	}
	var r struct {
		Error    string      `json:"error"`
		Entrants *xtEntrants `json:"entrants"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("cross-tables' entrants list %s: %w", id, err)
	}
	// A list it doesn't have is answered with an empty one.
	if r.Error != "" || r.Entrants == nil || r.Entrants.Name == "" {
		return nil, ErrNotFound
	}
	return r.Entrants, nil
}

// xtListURL is the address of a list, and xtListID its number from that.
func xtListURL(id string) string { return "https://www.cross-tables.com/entrants/" + id }

func xtListID(addr string) string {
	id, ok := strings.CutPrefix(addr, xtListURL(""))
	if !ok || !digits.MatchString(id) {
		return ""
	}
	return id
}

// xtPlayerKey is from the player's number, unless a director typed them in by
// hand, without a record on the site (0, or a million and up).
func xtPlayerKey(id, name string) string {
	if n, err := strconv.Atoi(id); err == nil && n > 0 && n < 1_000_000 {
		return "xt:" + id
	}
	return nameKey(name)
}

func (c *Client) crossTables(ctx context.Context, id string, only []string) (*Event, error) {
	first, err := c.crossTablesList(ctx, id)
	if err != nil {
		return nil, err
	}
	known := map[string]xtListRef{id: {Title: first.Type}}
	ids := []string{id}
	for _, r := range first.Lists {
		if rid := r.id(); rid != "" {
			if _, seen := known[rid]; !seen && len(ids) < maxLists {
				ids = append(ids, rid)
			}
			known[rid] = r
		}
	}
	if len(only) > 0 {
		ids = ids[:0]
		for _, u := range only {
			rid := xtListID(u)
			if rid == "" {
				return nil, ErrUnrecognized
			}
			ids = append(ids, rid)
		}
	}

	ev := &Event{Source: xtListURL(id), Name: first.Name}
	for _, i := range ids {
		e := first
		if i != id {
			if e, err = c.crossTablesList(ctx, i); err != nil {
				return nil, err
			}
		}
		l := List{URL: xtListURL(i), Title: known[i].Title, Lexicon: strings.ToUpper(known[i].Lexicon)}
		for _, d := range e.Divisions {
			div := Division{Name: string(d.Name), Range: strings.TrimSpace(d.Range)}
			// Without rating cutoffs, it is just "+" or "under".
			if !strings.ContainsAny(div.Range, "0123456789") {
				div.Range = ""
			}
			for _, p := range d.Entrants {
				if name := cleanName(p.Name); name != "" {
					div.Players = append(div.Players, Player{
						Name: name, Rating: parseRating(string(p.Rating)), Key: xtPlayerKey(string(p.ID), name)})
				}
			}
			if len(div.Players) > 0 {
				l.Divisions = append(l.Divisions, div)
			}
		}
		ev.Lists = append(ev.Lists, l)
	}
	suggest(ev.Lists, xtListURL(id))
	return ev, nil
}

// calendarEvent finds an event in cross-tables' calendar of upcoming
// tournaments by the address of one of its lists.
func (c *Client) calendarEvent(ctx context.Context, has func(listURL string) bool) (string, []xtListRef, error) {
	b, err := c.get(ctx, c.sites.CrossTablesAPI+"/upcoming.php?entrantslists=1")
	if err != nil {
		return "", nil, err
	}
	var r struct {
		Upcoming []struct {
			Name  string      `json:"name"`
			Lists []xtListRef `json:"elists"`
		} `json:"upcoming"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return "", nil, err
	}
	for _, e := range r.Upcoming {
		for _, l := range e.Lists {
			if has(l.URL) {
				return e.Name, e.Lists, nil
			}
		}
	}
	return "", nil, ErrNotFound
}
