// Package crosstables talks to cross-tables.com, the North American
// crossword game ratings and results site: its annotated games for now,
// through its JSON API (https://api.cross-tables.com/; the list's filters
// and annotated.php are those cross-tables' own pages use), and their GCGs,
// from the function its pages give them by (annotatedGcg).
//
// It is a guest there: it says who it is, keeps what it has read for a
// while rather than asking again, reads only what it needs, and caps what
// it reads.
package crosstables

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/golang-lru/v2/expirable"
)

// API is cross-tables' API's address, and Functions its functions', where
// its games' GCGs are.
const (
	API       = "https://api.cross-tables.com/"
	Functions = "https://us-central1-xt-firebase.cloudfunctions.net/"
)

// PerPage is how many games a page of cross-tables' annotated games lists
// (the API gives at most 200 at a time).
const PerPage = 100

const (
	userAgent = "Woogles (https://woogles.io)"
	// The most an answer or a GCG is read up to: a list of a hundred games
	// is tens of KB, an annotated game's answer a few.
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
	api       string
	functions string
	http      *http.Client
	games     *expirable.LRU[int, *Game]
	lists     *expirable.LRU[string, *List]
}

// NewClient reads cross-tables' API at api and its functions at functions
// (API and Functions, or a test's server).
func NewClient(api, functions string) *Client {
	return &Client{
		api:       strings.TrimSuffix(api, "/") + "/",
		functions: strings.TrimSuffix(functions, "/") + "/",
		http:      &http.Client{Timeout: 20 * time.Second},
		games:     expirable.NewLRU[int, *Game](500, nil, gameTTL),
		lists:     expirable.NewLRU[string, *List](200, nil, listTTL),
	}
}

// Game is an annotated game on cross-tables.
type Game struct {
	ID int
	// GCG is its GCG, as cross-tables has it: often without the lexicon,
	// and with the players' nicknames.
	GCG string
	// Lexicon is the dictionary cross-tables says it's played in ("" if
	// the API couldn't say): cross-tables goes by it, whatever the GCG
	// says.
	Lexicon string
	// Players are the players' names ("" where unknown).
	Players [2]string
}

// Game reads an annotated game: from the API its lexicon and players'
// names, and its GCG. An API that can't say leaves those empty.
func (c *Client) Game(ctx context.Context, id int) (*Game, error) {
	if id <= 0 {
		return nil, ErrNotFound
	}
	if g, ok := c.games.Get(id); ok {
		return g, nil
	}
	g := &Game{ID: id}
	var info struct {
		Error   string `json:"error"`
		Lexicon string `json:"lexicon"`
		Player1 string `json:"player1name"`
		Player2 string `json:"player2name"`
		Classic bool   `json:"classic"`
	}
	if err := c.getJSON(ctx, "annotated.php?annotatedid="+strconv.Itoa(id), &info); err == nil {
		if strings.Contains(info.Error, "no annotated game") {
			return nil, ErrNotFound
		}
		g.Lexicon = strings.ToUpper(strings.TrimSpace(info.Lexicon))
		g.Players = [2]string{strings.TrimSpace(info.Player1), strings.TrimSpace(info.Player2)}
	}
	// A "classic" game's GCG is asked for as one's, as its page does.
	q := url.Values{}
	q.Set("id", strconv.Itoa(id))
	if info.Classic {
		q.Set("classic", "1")
	}
	gcg, err := c.get(ctx, c.functions+"annotatedGcg?"+q.Encode())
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
	// Pages is how many pages there are.
	Pages int
}

// AnnotatedGames lists a page of annotated games: those of a player (part
// of a name, either player's; "" anyone's), in a lexicon ("" any), the
// page counted from 1.
func (c *Client) AnnotatedGames(ctx context.Context, player, lexicon string, page int) (*List, error) {
	page = max(page, 1)
	q := url.Values{}
	q.Set("maxcount", strconv.Itoa(PerPage))
	q.Set("offset", strconv.Itoa((page-1)*PerPage))
	if lexicon = strings.TrimSpace(lexicon); lexicon != "" {
		q.Set("lexicon", lexicon)
	}
	if player = strings.TrimSpace(player); player != "" {
		q.Set("playernamefragment", player)
	}
	key := q.Encode()
	if l, ok := c.lists.Get(key); ok {
		return l, nil
	}
	var r struct {
		Anno []struct {
			ID      string `json:"id"`
			Player1 string `json:"player1name"`
			Player2 string `json:"player2name"`
			Bingos  string `json:"bingos"`
			Lexicon string `json:"lexicon"`
			Video   string `json:"videourl"`
		} `json:"anno"`
		Count string `json:"overallcount"`
	}
	if err := c.getJSON(ctx, "recentanno.php?"+key, &r); err != nil {
		return nil, fmt.Errorf("cross-tables' annotated games: %w", err)
	}
	count, _ := strconv.Atoi(r.Count)
	l := &List{Games: []ListedGame{}, Page: page, Pages: max(1, (count+PerPage-1)/PerPage)}
	for _, a := range r.Anno {
		id, err := strconv.Atoi(a.ID)
		if err != nil {
			continue
		}
		l.Games = append(l.Games, ListedGame{ID: id, Lexicon: a.Lexicon, Players: [2]string{a.Player1, a.Player2},
			Bingos: a.Bingos, Video: a.Video != ""})
	}
	c.lists.Add(key, l)
	return l, nil
}

// getJSON reads an answer of the API into out.
func (c *Client) getJSON(ctx context.Context, path string, out any) error {
	body, err := c.get(ctx, c.api+path)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(body), out)
}

// get reads what is at url.
func (c *Client) get(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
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
		return "", errors.New("the answer is too big")
	}
	return string(b), nil
}
