// Package sources reads tournaments from the sites that list them, for
// Woogles' real-life events (pkg/irlevents).
//
// These are small sites that are not ours. It says who it is, asks one thing
// at a time, only for what somebody is looking for, and caps what it reads.
// The addresses it asks are built here from an ID in what the user pasted,
// never the pasted URL itself.
package sources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The sources an event can have.
const (
	// XTTourney is a finished tournament on cross-tables, by its tourneyid.
	XTTourney = "xt_tourney"
	// XTUpcoming is one part (main event, early bird) of an event in
	// cross-tables' calendar, by the event's ID, a slash, and the ID of the
	// part's entrants list. cross-tables gives its results other IDs.
	XTUpcoming = "xt_upcoming"
	// WESPA is a rated tournament on WESPA's site, by its ID.
	WESPA = "wespa"
	// WooglesTournament is an over-the-board tournament run on Woogles, by
	// its UUID. It is read from our database, not here.
	WooglesTournament = "woogles_tournament"
)

const (
	userAgent = "Woogles (https://woogles.io)"
	maxBody   = 4 << 20
	// DateLayout is how dates are written here.
	DateLayout = "2006-01-02"
)

var (
	ErrNotFound     = errors.New("that tournament was not found")
	ErrUnrecognized = errors.New("that isn't a link to a tournament we can read. Paste one like https://www.cross-tables.com/tourney/13377, https://wespa.xerafin.net/tournament.html?id=1652 or https://woogles.io/tournament/bethel")
)

// Listing is a tournament as its site lists it.
type Listing struct {
	Source   string `json:"source"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Start    string `json:"start"` // DateLayout
	End      string `json:"end"`
	Location string `json:"location,omitempty"`
	// WESPA's code of the country it was in (THA, ENG).
	Country string `json:"country,omitempty"`
	// NWL, WOW or CSW, or empty if the site doesn't say.
	Lexicon   string `json:"lexicon,omitempty"`
	Players   int    `json:"players,omitempty"`
	Divisions int    `json:"divisions,omitempty"`
	URL       string `json:"url,omitempty"`
}

// Key identifies a listing among all sources'.
func (l Listing) Key() string { return l.Source + ":" + l.ID }

// Sites are the addresses of the sites read (DefaultSites, or a test's).
type Sites struct {
	CrossTablesAPI string
	WESPA          string
}

var DefaultSites = Sites{
	CrossTablesAPI: "https://api.cross-tables.com",
	WESPA:          "https://wespa.xerafin.net",
}

// Client reads tournaments from other sites.
type Client struct {
	sites Sites
	http  *http.Client
}

func NewClient(sites Sites) *Client {
	return &Client{sites: sites, http: &http.Client{Timeout: 15 * time.Second}}
}

var digits = regexp.MustCompile(`^\d{1,9}$`)

// Fetch reads one tournament by its source and ID there.
func (c *Client) Fetch(ctx context.Context, source, id string) (*Listing, error) {
	switch source {
	case XTTourney:
		return c.xtTourney(ctx, id)
	case XTUpcoming:
		return c.xtUpcomingPart(ctx, id)
	case WESPA:
		return c.wespaTournament(ctx, id)
	}
	return nil, ErrUnrecognized
}

// Results are who played a finished tournament.
type Results struct {
	Players []string
	Games   int // the most that anybody played
}

// Results reads a finished tournament's. Sources without results have none.
func (c *Client) Results(ctx context.Context, source, id string) (*Results, error) {
	if !digits.MatchString(id) {
		return nil, ErrNotFound
	}
	res := &Results{}
	switch source {
	case XTTourney:
		var r struct {
			Tourney *struct {
				Games   text `json:"numgames"`
				Results []struct {
					Name string `json:"playername"`
				} `json:"results"`
			} `json:"tourney"`
		}
		if err := c.getJSON(ctx, c.sites.CrossTablesAPI+"/tourney.php?results=1&tourney="+id, &r); err != nil {
			return nil, err
		}
		if r.Tourney == nil {
			return nil, ErrNotFound
		}
		res.Games = r.Tourney.Games.int()
		for _, p := range r.Tourney.Results {
			res.Players = append(res.Players, p.Name)
		}
	case WESPA:
		var r struct {
			Divisions []struct {
				Standings []struct {
					Name   string  `json:"name"`
					Wins   float64 `json:"wins"` // a tie is half of each
					Losses float64 `json:"losses"`
				} `json:"standings"`
			} `json:"divisions"`
		}
		if err := c.getJSON(ctx, c.sites.WESPA+"/api/v2/tournament/"+id, &r); err != nil {
			return nil, err
		}
		for _, d := range r.Divisions {
			for _, p := range d.Standings {
				res.Players = append(res.Players, p.Name)
				res.Games = max(res.Games, int(p.Wins+p.Losses))
			}
		}
	}
	return res, nil
}

// WooglesSlug is the slug of the tournament here that a link leads to, or ""
// if it doesn't lead to one.
func WooglesSlug(link string) string {
	link = strings.TrimSpace(link)
	if !strings.Contains(link, "://") {
		link = "https://" + link
	}
	u, err := url.Parse(link)
	if err != nil || strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.") != "woogles.io" {
		return ""
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 || (parts[0] != "tournament" && parts[0] != "club") {
		return ""
	}
	return "/" + parts[0] + "/" + parts[1]
}

// ByLink reads the tournament a link leads to.
func (c *Client) ByLink(ctx context.Context, link string) (*Listing, error) {
	link = strings.TrimSpace(link)
	if !strings.Contains(link, "://") {
		link = "https://" + link
	}
	u, err := url.Parse(link)
	if err != nil {
		return nil, ErrUnrecognized
	}
	q := u.Query()
	switch strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.") {
	case "cross-tables.com", "api.cross-tables.com":
		if u.Path == "/tourney.php" {
			for _, k := range []string{"t", "tourney"} {
				if digits.MatchString(q.Get(k)) {
					return c.xtTourney(ctx, q.Get(k))
				}
			}
		}
		if id, ok := strings.CutPrefix(u.Path, "/tourney/"); ok {
			return c.xtTourney(ctx, strings.Trim(id, "/"))
		}
		id := strings.Trim(strings.TrimPrefix(u.Path, "/entrants/"), "/")
		if u.Path == "/entrants.php" {
			id = q.Get("u")
		}
		if digits.MatchString(id) {
			return c.xtUpcomingByList(ctx, id)
		}
	case "wespa.xerafin.net":
		if digits.MatchString(q.Get("id")) && strings.HasPrefix(u.Path, "/tournament") {
			return c.wespaTournament(ctx, q.Get("id"))
		}
	}
	return nil, ErrUnrecognized
}

// text is a JSON string or number: these sites give some values as either.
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

func (t text) int() int {
	n, _ := strconv.Atoi(string(t))
	return max(n, 0)
}

// day reads a date in one of the ways these sites write them. It is empty if
// there is no day in it.
func day(s string) string {
	for _, layout := range []string{DateLayout, "Jan 2, 2006"} {
		if d, err := time.Parse(layout, strings.TrimSpace(s)); err == nil {
			return d.Format(DateLayout)
		}
	}
	return ""
}

func cleanName(s string) string { return strings.Join(strings.Fields(s), " ") }

func (c *Client) getJSON(ctx context.Context, addr string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", req.URL.Hostname(), resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return err
	}
	if len(b) > maxBody {
		return fmt.Errorf("%s answered with too much", req.URL.Hostname())
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("%s's answer: %w", req.URL.Hostname(), err)
	}
	return nil
}
