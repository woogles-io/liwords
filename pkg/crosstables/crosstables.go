// Package crosstables talks to cross-tables.com, the North American
// crossword game ratings and results site: its annotated games for now.
//
// It is a guest there: it says who it is, keeps what it has read for a
// while rather than asking again, reads only the pages it needs, and caps
// what it reads.
package crosstables

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/golang-lru/v2/expirable"
)

// Site is cross-tables' address.
const Site = "https://www.cross-tables.com/"

// PerPage is how many games a page of cross-tables' annotated games lists.
const PerPage = 100

const (
	userAgent = "Woogles (https://woogles.io)"
	// The most a page or GCG is read up to: an annotated game's page is
	// tens of KB, a list of a hundred games a few hundred.
	maxBody = 4 << 20
	// How long a game or a list is kept. An annotated game can be edited,
	// so not for long; a list gains games as they are posted.
	gameTTL = 10 * time.Minute
	listTTL = 2 * time.Minute
)

// ErrNotFound: cross-tables has no such game.
var ErrNotFound = errors.New("cross-tables has no such game")

// Client reads cross-tables.
type Client struct {
	site  string
	http  *http.Client
	games *expirable.LRU[int, *Game]
	lists *expirable.LRU[string, *List]
}

// NewClient reads the site at site (Site, or a test's server).
func NewClient(site string) *Client {
	return &Client{
		site:  strings.TrimSuffix(site, "/") + "/",
		http:  &http.Client{Timeout: 20 * time.Second},
		games: expirable.NewLRU[int, *Game](500, nil, gameTTL),
		lists: expirable.NewLRU[string, *List](200, nil, listTTL),
	}
}

// Game is an annotated game on cross-tables.
type Game struct {
	ID int
	// GCG is its GCG, as cross-tables has it: often without the lexicon,
	// and with the players' nicknames.
	GCG string
	// Lexicon is the dictionary its page says it's played in ("" if the
	// page couldn't be read): cross-tables goes by it, whatever the GCG
	// says.
	Lexicon string
	// Players are the players' names on its page ("" where unknown).
	Players [2]string
}

// Game reads an annotated game: its GCG, and from its page its lexicon and
// players' names. A page that can't be read leaves those empty.
func (c *Client) Game(ctx context.Context, id int) (*Game, error) {
	if id <= 0 {
		return nil, ErrNotFound
	}
	if g, ok := c.games.Get(id); ok {
		return g, nil
	}
	g := &Game{ID: id}
	if page, err := c.get(ctx, "annotated.php?u="+strconv.Itoa(id)); err == nil {
		g.Lexicon, g.Players = parseGamePage(page)
	}
	gcg, err := c.get(ctx, fmt.Sprintf("annotated/selfgcg/%d/anno%d.gcg", id/100, id))
	if err != nil {
		return nil, fmt.Errorf("cross-tables game %d: %w", id, err)
	}
	g.GCG = gcg
	c.games.Add(id, g)
	return g, nil
}

// ListedGame is a game in a list of annotated games.
type ListedGame struct {
	ID      int
	Lexicon string
	Players [2]string
	// Bingos are the bingos the list shows for it, as one line.
	Bingos string
	Video  bool
}

// List is a page of cross-tables' annotated games, newest first.
type List struct {
	Games []ListedGame
	Page  int
	// Pages is how many pages there are, as far as the page's links say.
	Pages int
}

// AnnotatedGames lists a page of annotated games: those of a player (part
// of a name, either player's; "" anyone's), in a lexicon ("" any), the
// page counted from 1.
func (c *Client) AnnotatedGames(ctx context.Context, player, lexicon string, page int) (*List, error) {
	page = max(page, 1)
	q := url.Values{}
	q.Set("annodictionary", "any")
	if lexicon = strings.TrimSpace(lexicon); lexicon != "" {
		q.Set("annodictionary", lexicon)
	}
	if player = strings.TrimSpace(player); player != "" {
		q.Set("player", player)
	}
	q.Set("offset", strconv.Itoa((page-1)*PerPage+1))
	key := q.Encode()
	if l, ok := c.lists.Get(key); ok {
		return l, nil
	}
	body, err := c.get(ctx, "annolistself.php?"+key)
	if err != nil {
		return nil, fmt.Errorf("cross-tables' annotated games: %w", err)
	}
	l := parseList(body)
	l.Page = page
	l.Pages = max(l.Pages, page)
	if len(l.Games) == 0 {
		l.Pages = min(l.Pages, page)
	}
	c.lists.Add(key, l)
	return l, nil
}

// get reads a page of the site.
func (c *Client) get(ctx context.Context, path string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.site+path, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", ErrNotFound
	}
	if resp.StatusCode >= 400 {
		return "", errors.New(resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxBody {
		return "", errors.New("the page is too big")
	}
	return string(b), nil
}

var (
	gameDictRe     = regexp.MustCompile(`Dictionary:\s*<b>\s*([A-Za-z0-9_]+)\s*</b>`)
	gameSelectedRe = regexp.MustCompile(`(?s)<select name="dictionary"[^>]*>.*?<option value="([A-Za-z0-9_]+)"\s+SELECTED`)
	gamePlayerRe   = regexp.MustCompile(`([^<>]+?)\s*<a href='anno\.php\?p=\d+' class='showallanno'>`)
)

// parseGamePage reads an annotated game's page (annotated.php?u=): its
// "Dictionary:" (or the dictionary its form has selected), and the
// players' names before their "(games)" links.
func parseGamePage(page string) (lexicon string, players [2]string) {
	if m := gameDictRe.FindStringSubmatch(page); m != nil {
		lexicon = strings.ToUpper(m[1])
	} else if m := gameSelectedRe.FindStringSubmatch(page); m != nil {
		lexicon = strings.ToUpper(m[1])
	}
	for i, m := range gamePlayerRe.FindAllStringSubmatch(page, 2) {
		name := strings.TrimSpace(html.UnescapeString(m[1]))
		players[i] = strings.TrimSpace(strings.TrimPrefix(name, "vs."))
	}
	return lexicon, players
}

var (
	listRowRe    = regexp.MustCompile(`(?s)<tr class='row\d' id='row\d+'>(.*?)</tr>`)
	listGameRe   = regexp.MustCompile(`annotated\.php\?u=(\d+)'>View</a>`)
	listLexRe    = regexp.MustCompile(`View</a></td><td class='tdc nobr'>.*?</td><td class='tdc nobr'>\s*([A-Za-z0-9_]*)`)
	listNameRe   = regexp.MustCompile(`results\.php\?p=\d+'>([^<]*)</a>`)
	listBingosRe = regexp.MustCompile(`(?s)<div style="display: none;">(.*?)</div>`)
	listOffsetRe = regexp.MustCompile(`annolistself\.php\?[^'"]*offset=(\d+)`)
)

// parseList reads a page of annotated games (annolistself.php): each row's
// game, lexicon, players, bingos and whether it has a video; and, from the
// links to the other pages, how many pages there are. A page starts at an
// offset counted from 1 (1, 101, 201...), but the link to the last page may
// start a game sooner, so a link's offset counts the page it falls in,
// rounded up.
func parseList(page string) *List {
	l := &List{Games: []ListedGame{}, Pages: 1}
	for _, row := range listRowRe.FindAllStringSubmatch(page, -1) {
		r := row[1]
		m := listGameRe.FindStringSubmatch(r)
		if m == nil {
			continue
		}
		id, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		g := ListedGame{ID: id, Video: strings.Contains(r, "youtube.png")}
		if m := listLexRe.FindStringSubmatch(r); m != nil {
			g.Lexicon = m[1]
		}
		for i, n := range listNameRe.FindAllStringSubmatch(r, 2) {
			g.Players[i] = strings.TrimSpace(html.UnescapeString(n[1]))
		}
		if m := listBingosRe.FindStringSubmatch(r); m != nil {
			g.Bingos = strings.Join(strings.Fields(html.UnescapeString(m[1])), " ")
		}
		l.Games = append(l.Games, g)
	}
	for _, m := range listOffsetRe.FindAllStringSubmatch(page, -1) {
		if o, err := strconv.Atoi(m[1]); err == nil && o > 0 {
			l.Pages = max(l.Pages, (o-1+PerPage-1)/PerPage+1)
		}
	}
	return l
}
