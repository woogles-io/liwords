package crosstables

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/matryer/is"
)

// A fake cross-tables: its API (annotated.php, recentanno.php) and its
// function that gives GCGs; it answers only those who say who they are.
func fakeCrossTables(t *testing.T, asked *[]string, n *atomic.Int32) *Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		*asked = append(*asked, r.URL.RequestURI())
		if r.Header.Get("User-Agent") != userAgent {
			http.Error(w, "who are you?", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/api/annotated.php":
			switch r.URL.Query().Get("annotatedid") {
			case "12345":
				io.WriteString(w, `{"source": "x", "lexicon": "nwl23", "player1name": "Ann Ash", "player2name": "Bo Day", "gamehistory": "CisaB0FC"}`)
			case "77":
				http.Error(w, "down", http.StatusBadGateway)
			case "88":
				io.WriteString(w, `{"classic": true, "lexicon": "TWL06", "player1name": "Cy Ng", "player2name": "Di Ox"}`)
			default:
				io.WriteString(w, `{"error": "error: no annotated game with id=99"}`)
			}
		case "/api/recentanno.php":
			io.WriteString(w, `{"anno": [
				{"id": "62113", "player1name": "Ann O'Hara", "player1id": "11", "player2name": "Bob Day", "player2id": "12", "bingos": "LIMBIER, CURITEs", "lexicon": "NWL23", "videourl": ""},
				{"id": "61723", "player1name": "Cy Ng", "player1id": "13", "player2name": "Ann O'Hara", "player2id": "11", "bingos": "", "lexicon": "CSW24", "videourl": "https://youtu.be/x"}],
				"overallcount": "1271"}`)
		case "/fn/annotatedGcg":
			switch r.URL.RawQuery {
			case "id=12345", "id=77", "classic=1&id=88":
				io.WriteString(w, "#player1 ann Ann\n#player2 bo Bo\n>ann: QUIXOTE 8D QUIXOTE +130 130\n")
			default:
				http.Error(w, "No .gcg file for this game", http.StatusNotFound)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL+"/api", srv.URL+"/fn")
}

// A game: its lexicon and players' names from the API, its GCG from its
// function (a "classic" game's asked for as one's); kept a while. A game the API doesn't know isn't found; one it
// can't say of goes by its GCG.
func TestGame(t *testing.T) {
	is := is.New(t)
	var asked []string
	var n atomic.Int32
	c := fakeCrossTables(t, &asked, &n)
	ctx := context.Background()

	g, err := c.Game(ctx, 12345)
	is.NoErr(err)
	is.Equal(asked, []string{"/api/annotated.php?annotatedid=12345", "/fn/annotatedGcg?id=12345"})
	is.Equal(g.Lexicon, "NWL23")
	is.Equal(g.Players, [2]string{"Ann Ash", "Bo Day"})
	is.Equal(g.GCG, "#player1 ann Ann\n#player2 bo Bo\n>ann: QUIXOTE 8D QUIXOTE +130 130\n")

	_, err = c.Game(ctx, 12345)
	is.NoErr(err)
	is.Equal(n.Load(), int32(2)) // kept

	g, err = c.Game(ctx, 88)
	is.NoErr(err)
	is.Equal(g.Lexicon, "TWL06")
	is.Equal(asked[len(asked)-1], "/fn/annotatedGcg?classic=1&id=88")

	g, err = c.Game(ctx, 77)
	is.NoErr(err)
	is.Equal(g.Lexicon, "")
	is.Equal(g.Players, [2]string{})

	_, err = c.Game(ctx, 99)
	is.Equal(err, ErrNotFound)
	_, err = c.Game(ctx, 0)
	is.Equal(err, ErrNotFound)
}

// The list asked for: its player (part of a name), lexicon and offset,
// its pages from the games there are; and kept a while.
func TestAnnotatedGames(t *testing.T) {
	is := is.New(t)
	var asked []string
	var n atomic.Int32
	c := fakeCrossTables(t, &asked, &n)
	ctx := context.Background()

	l, err := c.AnnotatedGames(ctx, " ann ", "CSW24", 3)
	is.NoErr(err)
	is.Equal(asked[0], "/api/recentanno.php?lexicon=CSW24&maxcount=100&offset=200&playernamefragment=ann")
	is.Equal(l.Page, 3)
	is.Equal(l.Pages, 13) // 1,271 games, 100 a page
	is.Equal(l.Games[0], ListedGame{ID: 62113, Lexicon: "NWL23", Players: [2]string{"Ann O'Hara", "Bob Day"}, Bingos: "LIMBIER, CURITEs"})
	is.Equal(l.Games[1], ListedGame{ID: 61723, Lexicon: "CSW24", Players: [2]string{"Cy Ng", "Ann O'Hara"}, Video: true})

	_, err = c.AnnotatedGames(ctx, "", "", 0)
	is.NoErr(err)
	is.Equal(asked[1], "/api/recentanno.php?maxcount=100&offset=0")

	_, err = c.AnnotatedGames(ctx, "ann", "CSW24", 3)
	is.NoErr(err)
	is.Equal(n.Load(), int32(2)) // the first list, kept
}
