package sources

import (
	"context"
	"net/url"
	"time"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
)

// wespaDateSlack is how many days later WESPA's site is asked for: it gives a
// tournament one date, which for a longer one can be its last.
const wespaDateSlack = 4

// wespaLexicon is that of every tournament WESPA rates.
const wespaLexicon = "CSW"

func (c *Client) wespaTournament(ctx context.Context, id string) (*Listing, error) {
	if !digits.MatchString(id) {
		return nil, ErrNotFound
	}
	var t struct {
		Name      string `json:"name"`
		Date      string `json:"date"`
		Players   text   `json:"total_players"`
		Divisions []struct {
			Name text `json:"name"`
		} `json:"divisions"`
	}
	if err := c.getJSON(ctx, c.sites.WESPA+"/api/v2/tournament/"+id, &t); err != nil {
		return nil, err
	}
	d, err := time.Parse(DateLayout, t.Date)
	if err != nil || t.Name == "" {
		return nil, ErrNotFound
	}
	// Only the search says what country it was in.
	ls, err := c.wespaSearch(ctx, d, d)
	if err != nil {
		return nil, err
	}
	l := Listing{Source: WESPA, ID: id, Name: cleanName(t.Name), Start: t.Date, End: t.Date,
		Lexicon: wespaLexicon, URL: wespaURL(id)}
	for _, found := range ls {
		if found.ID == id {
			l = found
		}
	}
	l.Players, l.Divisions = t.Players.int(), len(t.Divisions)
	return &l, nil
}

// WESPAFinished lists the rated tournaments on WESPA's site of these days.
func (c *Client) WESPAFinished(ctx context.Context, from, until time.Time) ([]Listing, error) {
	return c.wespaSearch(ctx, from, until.AddDate(0, 0, wespaDateSlack))
}

func (c *Client) wespaSearch(ctx context.Context, from, until time.Time) ([]Listing, error) {
	q := url.Values{"from": {from.Format(DateLayout)}, "to": {until.Format(DateLayout)}}
	var r struct {
		Tournaments []struct {
			ID       text    `json:"tourneyid"`
			Name     string  `json:"name"`
			Start    string  `json:"start_date"`
			End      string  `json:"end_date"`
			Country  string  `json:"country"`
			Location *string `json:"location"`
		} `json:"tournaments"`
	}
	if err := c.getJSON(ctx, c.sites.WESPA+"/api/tournaments/search?"+q.Encode(), &r); err != nil {
		return nil, err
	}
	ls := []Listing{}
	for _, t := range r.Tournaments {
		start, end := day(t.Start), day(t.End)
		if start == "" || t.Name == "" || !digits.MatchString(string(t.ID)) {
			continue
		}
		l := Listing{Source: WESPA, ID: string(t.ID), Name: cleanName(t.Name), Start: start, End: max(start, end),
			Location: countryName(t.Country), Country: t.Country, Lexicon: wespaLexicon, URL: wespaURL(string(t.ID))}
		if t.Location != nil && *t.Location != "" {
			l.Location = cleanName(*t.Location + ", " + l.Location)
		}
		ls = append(ls, l)
	}
	return ls, nil
}

// countryName is the name of a country by its code of three letters, or the
// code if it isn't known.
func countryName(code string) string {
	switch code { // these aren't countries to ISO
	case "ENG":
		return "England"
	case "SCO":
		return "Scotland"
	case "WAL":
		return "Wales"
	case "NIR":
		return "Northern Ireland"
	}
	if r, err := language.ParseRegion(code); err == nil {
		if name := display.English.Regions().Name(r); name != "" {
			return name
		}
	}
	return code
}

func wespaURL(id string) string { return "https://wespa.xerafin.net/tournament.html?id=" + id }
