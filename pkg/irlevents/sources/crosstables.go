package sources

import (
	"context"
	"net/url"
	"path"
	"strings"
	"time"
)

// xtLexicon is the lexicon of a finished tournament on cross-tables. It says
// only whether that was Collins: if not, WGPO's play WOW, and NASPA's NWL.
func xtLexicon(id, org text) string {
	switch id {
	case "0":
		if org == "1" {
			return "WOW"
		}
		return "NWL"
	case "1":
		return "CSW"
	}
	return ""
}

// xtName tells apart a tournament's parts with different words, as
// cross-tables does in lists, but not where it gives one tournament.
func xtName(name, lexicon string) string {
	name = cleanName(name)
	if lexicon == "CSW" && !strings.Contains(name, "CSW") {
		name += " (CSW)"
	}
	return name
}

func xtTourneyURL(id string) string { return "https://www.cross-tables.com/tourney/" + id }

func (c *Client) xtTourney(ctx context.Context, id string) (*Listing, error) {
	if !digits.MatchString(id) {
		return nil, ErrNotFound
	}
	var r struct {
		Error   string `json:"error"`
		Tourney *struct {
			ID        text   `json:"tourneyid"`
			Name      string `json:"name"`
			Date      string `json:"date"`
			Lexicon   text   `json:"lexicon"`
			Org       text   `json:"org"`
			Players   text   `json:"numplayers"`
			Divisions text   `json:"numdivisions"`
		} `json:"tourney"`
	}
	if err := c.getJSON(ctx, c.sites.CrossTablesAPI+"/tourney.php?tourney="+id, &r); err != nil {
		return nil, err
	}
	// One it doesn't have is answered with an error, and status 200.
	if r.Error != "" || r.Tourney == nil || r.Tourney.Name == "" {
		return nil, ErrNotFound
	}
	t, d := r.Tourney, day(r.Tourney.Date)
	if d == "" {
		return nil, ErrNotFound
	}
	// Only the list says in the name which part of an event it is (early bird,
	// CSW), without which several would look the same.
	on, err := time.Parse(DateLayout, d)
	if err != nil {
		return nil, err
	}
	ls, err := c.XTFinished(ctx, on, on)
	if err != nil {
		return nil, err
	}
	for _, l := range ls {
		if l.ID == id {
			return &l, nil
		}
	}
	return &Listing{Source: XTTourney, ID: id, Name: xtName(t.Name, xtLexicon(t.Lexicon, t.Org)), Start: d, End: d,
		Lexicon: xtLexicon(t.Lexicon, t.Org), Players: t.Players.int(), Divisions: t.Divisions.int(), URL: xtTourneyURL(id)}, nil
}

// XTFinished lists cross-tables' finished tournaments of these days. It gives
// each by the day it began.
func (c *Client) XTFinished(ctx context.Context, from, until time.Time) ([]Listing, error) {
	q := url.Values{"maxcount": {"200"}, "nocount": {"1"},
		"mindate": {from.Format(DateLayout)}, "maxdate": {until.Format(DateLayout)}}
	var r struct {
		Tourneys []struct {
			ID        text   `json:"tourneyid"`
			Name      string `json:"name"`
			Date      string `json:"date"`
			Lexicon   text   `json:"lexiconid"`
			Org       text   `json:"org"`
			Players   text   `json:"numplayers"`
			Divisions text   `json:"numdivs"`
		} `json:"tourneys"`
	}
	if err := c.getJSON(ctx, c.sites.CrossTablesAPI+"/recenttourneys.php?"+q.Encode(), &r); err != nil {
		return nil, err
	}
	ls := []Listing{}
	for _, t := range r.Tourneys {
		d := day(t.Date)
		if d == "" || !digits.MatchString(string(t.ID)) {
			continue
		}
		ls = append(ls, Listing{Source: XTTourney, ID: string(t.ID), Name: xtName(t.Name, xtLexicon(t.Lexicon, t.Org)), Start: d, End: d,
			Lexicon: xtLexicon(t.Lexicon, t.Org), Players: t.Players.int(), Divisions: t.Divisions.int(),
			URL: xtTourneyURL(string(t.ID))})
	}
	return ls, nil
}

// xtCalendar reads cross-tables' calendar of coming tournaments, or with an
// ID, that one. Each part of an event is a listing.
func (c *Client) xtCalendar(ctx context.Context, id string) ([]Listing, error) {
	addr := c.sites.CrossTablesAPI + "/upcoming.php?entrantslists=1"
	// It finds WGPO's events (WGPO1304) only in the whole calendar.
	if digits.MatchString(id) {
		addr += "&ids=" + url.QueryEscape(id)
	}
	var r struct {
		Upcoming []struct {
			ID     text   `json:"upcomingid"`
			Name   string `json:"name"`
			Start  string `json:"startdate"`
			End    string `json:"enddate"`
			Flyer  string `json:"flyerurl"`
			Number text   `json:"entrants"`
			Lists  []struct {
				Title    string `json:"title"`
				URL      string `json:"entrantsurl"`
				Lexicon  string `json:"lexicon"`
				Entrants text   `json:"numentrants"`
			} `json:"elists"`
		} `json:"upcoming"`
	}
	if err := c.getJSON(ctx, addr, &r); err != nil {
		return nil, err
	}
	ls := []Listing{}
	for _, e := range r.Upcoming {
		start, end := day(e.Start), day(e.End)
		// CoCo's events have no ID of cross-tables', just "0".
		if start == "" || e.ID == "" || e.ID == "0" {
			continue
		}
		if end < start {
			end = start
		}
		l := Listing{Source: XTUpcoming, ID: string(e.ID), Name: cleanName(e.Name), Start: start, End: end,
			Players: e.Number.int(), URL: webURL(e.Flyer)}
		if len(e.Lists) == 0 {
			ls = append(ls, l)
		}
		for _, el := range e.Lists {
			list, addr := xtList(el.URL)
			if list == "" {
				continue
			}
			p := l
			p.ID += "/" + list
			p.URL = addr
			p.Players = el.Entrants.int()
			p.Lexicon = strings.ToUpper(el.Lexicon)
			// Named as cross-tables names finished ones.
			if t := cleanName(el.Title); t != "" && t != "Main Event" {
				p.Name += " " + t
			}
			p.Name = xtName(p.Name, p.Lexicon)
			ls = append(ls, p)
		}
	}
	return ls, nil
}

// xtList is the ID of an entrants list, the last part of its address, and the
// address to show for it.
func xtList(addr string) (id, link string) {
	u, err := url.Parse(addr)
	if err != nil {
		return "", ""
	}
	if u.Host == "" {
		if id = u.Query().Get("u"); digits.MatchString(id) {
			return id, "https://www.cross-tables.com/entrants/" + id
		}
		return "", ""
	}
	id = path.Base(strings.TrimSuffix(u.Path, "/"))
	if id == "." || id == "/" {
		return "", ""
	}
	return id, webURL(addr)
}

// webURL is addr if it is a web page's, and safe to link to.
func webURL(addr string) string {
	if u, err := url.Parse(addr); err == nil && u.Host != "" && (u.Scheme == "https" || u.Scheme == "http") {
		return addr
	}
	return ""
}

// XTComing lists the tournaments in cross-tables' calendar on any of these
// days.
func (c *Client) XTComing(ctx context.Context, from, until time.Time) ([]Listing, error) {
	all, err := c.xtCalendar(ctx, "")
	if err != nil {
		return nil, err
	}
	ls := []Listing{}
	for _, l := range all {
		if l.Start <= until.Format(DateLayout) && l.End >= from.Format(DateLayout) {
			ls = append(ls, l)
		}
	}
	return ls, nil
}

func (c *Client) xtUpcomingPart(ctx context.Context, id string) (*Listing, error) {
	event, _, _ := strings.Cut(id, "/")
	return findListing(c.xtCalendar(ctx, event))(func(l Listing) bool { return l.ID == id })
}

func (c *Client) xtUpcomingByList(ctx context.Context, list string) (*Listing, error) {
	return findListing(c.xtCalendar(ctx, ""))(func(l Listing) bool {
		return l.URL == "https://www.cross-tables.com/entrants/"+list
	})
}

func findListing(ls []Listing, err error) func(func(Listing) bool) (*Listing, error) {
	return func(is func(Listing) bool) (*Listing, error) {
		if err != nil {
			return nil, err
		}
		for _, l := range ls {
			if is(l) {
				return &l, nil
			}
		}
		return nil, ErrNotFound
	}
}
