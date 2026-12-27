// Package entrants reads who has signed up for an over-the-board tournament
// from the site that lists it, so that a director can import them:
// cross-tables.com (NASPA's tournaments), wordgameplayers.org (WGPO's) and
// cocoscrabble.org (CoCo's). It also reads a CSV file they made (ParseCSV).
//
// These are small sites that are not ours: it says who it is, asks one thing
// at a time, and caps what it reads. The addresses it asks are built here from
// an ID or slug in what the director pasted, never the pasted URL itself.
package entrants

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	userAgent = "Woogles (https://woogles.io)"
	maxBody   = 4 << 20
	// The most lists read for one event, and divisions for one list.
	maxLists     = 8
	maxDivisions = 12
	maxRating    = 10000
)

var (
	// ErrUnrecognized: what was pasted is not an entrants list we can read.
	ErrUnrecognized = errors.New("that isn't an entrants list we can read. Paste a link like https://www.cross-tables.com/entrants/17107")
	// ErrNotFound: the site has no such tournament.
	ErrNotFound = errors.New("that tournament was not found")
)

// Player is an entrant. Rating is 0 if unrated.
type Player struct {
	Name   string
	Rating int
	// Key tells the player apart from others on the site: from their number
	// there if the site gives one, or else from their name.
	Key string
}

func nameKey(name string) string { return "name:" + strings.ToLower(name) }

// Division is a division of a list, by the name its site gives it (often
// just a number).
type Division struct {
	Name string
	// Range describes its ratings, such as "1400+". Often empty.
	Range   string
	Players []Player
}

// List is an entrants list. An event often has several: one per lexicon, and
// ones for its early and late birds.
type List struct {
	URL     string
	Title   string // such as "Main Event"
	Lexicon string // such as "NWL", "CSW" or "WOW"; empty if unknown
	// Suggested: this is the list asked for, or its counterpart in another
	// lexicon.
	Suggested bool
	Divisions []Division
}

// Event is a tournament and its lists.
type Event struct {
	// Source is the address of what was asked for, made here rather than as
	// pasted, so it is safe to link to.
	Source string
	Name   string
	Lists  []List
}

// Sites are the addresses of the sites read (DefaultSites, or a test's).
type Sites struct {
	CrossTablesAPI string
	WGPO           string
	CoCo           string
	Baxter         string // CoCo's tournament software
}

var DefaultSites = Sites{
	CrossTablesAPI: "https://api.cross-tables.com",
	WGPO:           "https://www.wordgameplayers.org",
	CoCo:           "https://www.cocoscrabble.org",
	Baxter:         "https://baxter.cocoscrabble.org",
}

// Client reads entrants lists.
type Client struct {
	sites Sites
	http  *http.Client
}

func NewClient(sites Sites) *Client {
	return &Client{sites: sites, http: &http.Client{Timeout: 15 * time.Second}}
}

var (
	digits   = regexp.MustCompile(`^\d{1,9}$`)
	slug     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,200}$`)
	xtPath   = regexp.MustCompile(`^/entrants/(\d{1,9})/?$`)
	tourPath = regexp.MustCompile(`^/tournaments/([^/]+)(/.*)?$`)
)

// Fetch reads the event that source is a list of: a list's address, or a
// cross-tables list's number. If only has any lists' URLs (as in List.URL), it
// reads just those, in that order, and fails if one can't be read.
func (c *Client) Fetch(ctx context.Context, source string, only []string) (*Event, error) {
	if len(only) > maxLists {
		return nil, fmt.Errorf("at most %d lists can be read at once", maxLists)
	}
	source = strings.TrimSpace(source)
	if digits.MatchString(source) {
		return c.crossTables(ctx, source, only)
	}
	if !strings.Contains(source, "://") {
		source = "https://" + source
	}
	u, err := url.Parse(source)
	if err != nil {
		return nil, ErrUnrecognized
	}
	tournament := ""
	if m := tourPath.FindStringSubmatch(u.Path); m != nil {
		tournament = m[1]
	}
	switch strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.") {
	case "cross-tables.com", "api.cross-tables.com":
		if m := xtPath.FindStringSubmatch(u.Path); m != nil {
			return c.crossTables(ctx, m[1], only)
		}
		if u.Path == "/entrants.php" {
			for _, k := range []string{"u", "entrantslist"} {
				if id := u.Query().Get(k); digits.MatchString(id) {
					return c.crossTables(ctx, id, only)
				}
			}
		}
	case "wordgameplayers.org":
		if digits.MatchString(tournament) {
			return c.wgpo(ctx, tournament, only)
		}
	case "cocoscrabble.org":
		if slug.MatchString(tournament) {
			return c.coco(ctx, tournament)
		}
	case "baxter.cocoscrabble.org":
		if slug.MatchString(tournament) {
			return c.baxter(ctx, tournament)
		}
	}
	return nil, ErrUnrecognized
}

// suggest marks the list asked for as Suggested, and its counterparts: for
// each other lexicon, the list with the same title. If a lexicon has several,
// they are other tournaments the site groups with this one, so none is
// suggested.
func suggest(lists []List, asked string) {
	a := slices.IndexFunc(lists, func(l List) bool { return l.URL == asked })
	if a < 0 {
		return
	}
	lists[a].Suggested = true
	byLexicon := map[string][]int{}
	for i, l := range lists {
		if l.Title == lists[a].Title && l.Lexicon != lists[a].Lexicon {
			byLexicon[l.Lexicon] = append(byLexicon[l.Lexicon], i)
		}
	}
	for _, same := range byLexicon {
		if len(same) == 1 {
			lists[same[0]].Suggested = true
		}
	}
}

// cleanName makes a name one a Woogles tournament takes: single spaces, and
// no colon, which separates a player's token from their name.
func cleanName(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, ":", " ")), " ")
}

func parseRating(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 || n > maxRating {
		return 0
	}
	return n
}

// get reads what is at addr.
func (c *Client) get(ctx context.Context, addr string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s", req.URL.Hostname(), resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxBody {
		return nil, fmt.Errorf("%s answered with too much", req.URL.Hostname())
	}
	return b, nil
}
