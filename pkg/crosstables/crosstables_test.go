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

// A page of annotated games as cross-tables writes it: two games (one with
// a video), and links to page 2 and to the last page.
const listPage = `<html><body>
<a href='annolistself.php?player=ann&offset=101'>2</a> <a href='annolistself.php?player=ann&offset=1300'>Last</a>
<table id="xtdatatable" class='xtdatatable'> <tbody>
<tr class='headerrow' id='headerrow'> <td class='tdc nobr'>View</td> <td class='tdc nobr'></td> <td class='tdc nobr'>Lexicon</td> <td class='nobr'>Players</td> <td width='70%'>Bingos</td> </tr><tr class='row1' id='row1'><td class='tdc nobr'><a href='annotated.php?u=62113'>View</a></td><td class='tdc nobr'></td><td class='tdc nobr'>NWL23</a></td><td class='nobr'><a href='results.php?p=11'>Ann O&#039;Hara</a> vs. <a href='results.php?p=12'>Bob Day</a></td> <td> <div style="margin-bottom:5px;"> <div class="smallfont"><input type="button" value="Show Bingos"> </div> <div class="alt2" style="margin: 0px; display: inline;"> <div style="display: none;"> LIMBIER,
 CURITEs </div> </div> </div> </td> </tr><tr class='row0' id='row2'><td class='tdc nobr'><a href='annotated.php?u=61723'>View</a></td><td class='tdc nobr'><a href='annotated.php?u=61723'> <img style='vertical-align: middle; height: 16px;' src='i/youtube.png'></a></td><td class='tdc nobr'>CSW24</a></td><td class='nobr'><a href='results.php?p=13'>Cy Ng</a> vs. <a href='results.php?p=11'>Ann O&#039;Hara</a></td> <td> </td> </tr>
</tbody></table></body></html>`

func TestParseList(t *testing.T) {
	is := is.New(t)
	l := parseList(listPage)
	is.Equal(len(l.Games), 2)
	is.Equal(l.Games[0], ListedGame{ID: 62113, Players: [2]string{"Ann O'Hara", "Bob Day"}, Lexicon: "NWL23", Bingos: "LIMBIER, CURITEs"})
	is.Equal(l.Games[1], ListedGame{ID: 61723, Players: [2]string{"Cy Ng", "Ann O'Hara"}, Lexicon: "CSW24", Video: true})
	is.Equal(l.Pages, 14) // the last link's offset, 1300, is in the 14th page (1301 on)
	is.Equal(len(parseList("<html>no games</html>").Games), 0)
	is.Equal(parseList("<html>no games</html>").Pages, 1)
}

func TestParseGamePage(t *testing.T) {
	is := is.New(t)
	page := `<div class='infoblock'>
			Alec Sjoholm <a href='anno.php?p=20978' class='showallanno'>(games)</a> vs. Cesar Del Solar <a href='anno.php?p=13509' class='showallanno'>(games)</a>							 | <a href='tourney.php?t=10791'>30th National Championship</a> (07/20/19) | Round 25
			<p>Dictionary: <b>NWL18</b></p>		</div>`
	lex, players := parseGamePage(page)
	is.Equal(lex, "NWL18")
	is.Equal(players, [2]string{"Alec Sjoholm", "Cesar Del Solar"})

	// No "Dictionary:" line: the one the page's form has selected.
	form := `<select name="dictionary" id="dictionary">
		<option value="">choose a dictionary</option>
		<option value="NWL23"
		       >NWL23</option>
		<option value="TWL06"
		    SELECTED       >TWL06</option>
	</select>`
	lex, _ = parseGamePage(form)
	is.Equal(lex, "TWL06")
	lex, _ = parseGamePage("<html>an old game</html>")
	is.Equal(lex, "")
}

// A game is its page and its GCG, read once and then kept; a game
// cross-tables doesn't have is ErrNotFound; and every request says who it
// is.
func TestGame(t *testing.T) {
	is := is.New(t)
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if r.Header.Get("User-Agent") != userAgent {
			http.Error(w, "who are you?", http.StatusForbidden)
			return
		}
		switch r.URL.RequestURI() {
		case "/annotated.php?u=12345":
			io.WriteString(w, `Ann Ash <a href='anno.php?p=1' class='showallanno'>(games)</a> vs. Bo Day <a href='anno.php?p=2' class='showallanno'>(games)</a>
				<p>Dictionary: <b>NWL23</b></p>`)
		case "/annotated/selfgcg/123/anno12345.gcg":
			io.WriteString(w, "#player1 ann Ann\n#player2 bo Bo\n>ann: QUIXOTE 8D QUIXOTE +130 130\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL)
	ctx := context.Background()

	g, err := c.Game(ctx, 12345)
	is.NoErr(err)
	is.Equal(g.Lexicon, "NWL23")
	is.Equal(g.Players, [2]string{"Ann Ash", "Bo Day"})
	is.Equal(g.GCG, "#player1 ann Ann\n#player2 bo Bo\n>ann: QUIXOTE 8D QUIXOTE +130 130\n")
	is.Equal(asked.Load(), int32(2))

	_, err = c.Game(ctx, 12345)
	is.NoErr(err)
	is.Equal(asked.Load(), int32(2)) // kept

	_, err = c.Game(ctx, 99)
	is.Equal(err != nil, true)
	_, err = c.Game(ctx, 0)
	is.Equal(err, ErrNotFound)
}

// The list asked for: its player, lexicon and offset; and kept a while.
func TestAnnotatedGames(t *testing.T) {
	is := is.New(t)
	var asked string
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		asked = r.URL.RequestURI()
		io.WriteString(w, listPage)
	}))
	defer srv.Close()
	c := NewClient(srv.URL + "/")
	ctx := context.Background()

	l, err := c.AnnotatedGames(ctx, " ann ", "CSW24", 3)
	is.NoErr(err)
	is.Equal(asked, "/annolistself.php?annodictionary=CSW24&offset=201&player=ann")
	is.Equal(l.Page, 3)
	is.Equal(l.Pages, 14)

	_, err = c.AnnotatedGames(ctx, "", "", 0)
	is.NoErr(err)
	is.Equal(asked, "/annolistself.php?annodictionary=any&offset=1")

	_, err = c.AnnotatedGames(ctx, "ann", "CSW24", 3)
	is.NoErr(err)
	is.Equal(n.Load(), int32(2)) // the first list, kept
}
