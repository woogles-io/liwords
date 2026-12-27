package entrants

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/matryer/is"
)

const xtLists = `"elists": [
	{"title": "Early Bird", "entrantsurl": "\/entrants.php?u=9", "lexicon": "NWL"},
	{"title": "Main Event", "entrantsurl": "\/entrants.php?u=10", "lexicon": "NWL"},
	{"title": "Main Event", "entrantsurl": "\/entrants.php?u=11", "lexicon": "CSW"}]`

// fakeSites answers as each site does, by path.
func fakeSites(t *testing.T) *Client {
	pages := map[string]string{
		"/xt/entrants.php?entrantslist=9": `{"entrants": {"mastername": "Stamford, CT", "divisions": [], ` + xtLists + `}}`,
		"/xt/entrants.php?entrantslist=10": `{"entrants": {"mastername": "Stamford, CT", "divisions": [
			{"division": 1, "range": "1400+", "entrants": [{"name": "Ann  Ash", "playerid": "53", "rating": "2035"}, {"name": "Bo: Day", "rating": 0}]},
			{"division": "B", "range": "+", "entrants": [{"name": "Cy Ng", "playerid": "1000001", "rating": null}]}], ` + xtLists + `}}`,
		"/xt/entrants.php?entrantslist=11": `{"entrants": {"mastername": "Stamford, CT", "divisions": [
			{"division": 1, "range": "", "entrants": [{"name": "Di Ox", "rating": "1793"}]}], ` + xtLists + `}}`,
		"/xt/entrants.php?entrantslist=404": `{"entrants": {"id": "404", "mastername": null, "dates": "Dec 31, 1969", "divisions": null}}`,
		"/xt/upcoming.php?entrantslists=1": `{"upcoming": [{"name": "New Year's Eve", "elists": [
			{"title": "Main Event", "entrantsurl": "https:\/\/www.wordgameplayers.org\/tournaments\/21\/", "lexicon": "WOW"},
			{"title": "Main Event", "entrantsurl": "https:\/\/www.wordgameplayers.org\/tournaments\/22\/", "lexicon": "CSW"}]}]}`,
		"/wgpo/tournaments/21/export/csv": "division,\"first name\",\"last name\",\"is paid\",rating\n1,Ann,Ash,1,2010\n2,Alice,\"Van Doren\",0,874\n",
		"/wgpo/tournaments/22/export/csv": "division,\"first name\",\"last name\",\"is paid\",rating\n1,Di,Ox,1,1199\n",
		"/wgpo/tournaments/30/export/csv": "division,\"first name\",\"last name\",\"is paid\",rating\n",
		"/coco/tournaments/hood-river":    `<iframe src="https://baxter.cocoscrabble.org/tournaments/hood/division/a/entrants/embed/">`,
		"/coco/tournaments/no-list":       `<p>Soon</p>`,
		"/baxter/tournaments/hood/": `<title>Hood River Open - Baxter</title>
			<a href="/tournaments/hood/division/a/standings/">Division A</a> <a href="/tournaments/hood/division/a/">x</a>
			<a href="/tournaments/hood/division/b/standings/">Division B</a> <a href="/tournaments/other/division/c/">C</a>`,
		"/baxter/tournaments/hood/division/a/entrants/embed/": `<table><tr><th>#</th></tr><tr><td class="num entrant-number">1.</td><td>
			Eric Fox </td><td class="num"><span class="rating-wespa"> 1716 </span></td></tr></table>`,
		"/baxter/tournaments/hood/division/b/entrants/embed/": `<table></table>`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != userAgent {
			http.Error(w, "who are you?", http.StatusForbidden)
			return
		}
		if p, ok := pages[r.URL.RequestURI()]; ok {
			io.WriteString(w, p)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return NewClient(Sites{srv.URL + "/xt", srv.URL + "/wgpo", srv.URL + "/coco", srv.URL + "/baxter"})
}

func TestCrossTables(t *testing.T) {
	c := fakeSites(t)
	for _, source := range []string{"10", " https://www.cross-tables.com/entrants/10 ", "cross-tables.com/entrants.php?u=10",
		"javascript://cross-tables.com/entrants/10?%0aalert(1)"} {
		t.Run(source, func(t *testing.T) {
			is := is.New(t)
			ev, err := c.Fetch(context.Background(), source, nil)
			is.NoErr(err)
			is.Equal(ev.Name, "Stamford, CT")
			is.Equal(ev.Source, "https://www.cross-tables.com/entrants/10")
			is.Equal(len(ev.Lists), 3)
			is.Equal([]bool{ev.Lists[0].Suggested, ev.Lists[1].Suggested, ev.Lists[2].Suggested}, []bool{true, false, true}) // the one asked for is first
			is.Equal(ev.Lists[0].Divisions, []Division{
				{Name: "1", Range: "1400+", Players: []Player{{"Ann Ash", 2035, "xt:53"}, {"Bo Day", 0, "name:bo day"}}},
				{Name: "B", Players: []Player{{"Cy Ng", 0, "name:cy ng"}}},
			})
			is.Equal(ev.Lists[2].Lexicon, "CSW")
			is.Equal(ev.Lists[2].Divisions[0].Players, []Player{{"Di Ox", 1793, "name:di ox"}})
		})
	}
}

func TestWGPO(t *testing.T) {
	is := is.New(t)
	c := fakeSites(t)
	ev, err := c.Fetch(context.Background(), "https://wordgameplayers.org/tournaments/22/", nil)
	is.NoErr(err)
	is.Equal(ev.Name, "New Year's Eve")
	is.Equal(len(ev.Lists), 2) // the one asked for is first
	is.Equal(ev.Lists[0].Lexicon, "CSW")
	is.True(ev.Lists[0].Suggested && ev.Lists[1].Suggested)
	is.Equal(ev.Lists[1].Divisions, []Division{
		{Name: "1", Players: []Player{{"Ann Ash", 2010, "name:ann ash"}}},
		{Name: "2", Players: []Player{{"Alice Van Doren", 874, "name:alice van doren"}}},
	})

	// One not in the calendar, without entrants.
	ev, err = c.Fetch(context.Background(), "https://www.wordgameplayers.org/tournaments/30/", nil)
	is.NoErr(err)
	is.Equal(len(ev.Lists), 1)
	is.Equal(len(ev.Lists[0].Divisions), 0)
}

func TestCoCo(t *testing.T) {
	c := fakeSites(t)
	for _, source := range []string{"https://www.cocoscrabble.org/tournaments/hood-river", "https://baxter.cocoscrabble.org/tournaments/hood/division/a/standings/"} {
		t.Run(source, func(t *testing.T) {
			is := is.New(t)
			ev, err := c.Fetch(context.Background(), source, nil)
			is.NoErr(err)
			is.Equal(ev.Name, "Hood River Open")
			is.Equal(ev.Lists[0].Divisions, []Division{{Name: "Division A", Players: []Player{{"Eric Fox", 1716, "name:eric fox"}}}})
		})
	}
	_, err := c.Fetch(context.Background(), "https://www.cocoscrabble.org/tournaments/no-list", nil)
	is.New(t).True(err != nil)
}

func TestNotFoundAndUnrecognized(t *testing.T) {
	is := is.New(t)
	c := fakeSites(t)
	for _, s := range []string{"404", "https://www.cocoscrabble.org/tournaments/nope"} {
		_, err := c.Fetch(context.Background(), s, nil)
		is.Equal(err, ErrNotFound)
	}
	for _, s := range []string{"", "http://localhost/entrants/10", "https://cross-tables.com.evil.com/entrants/10",
		"https://www.cross-tables.com/", "https://www.wordgameplayers.org/tournaments/a/", "https://www.cocoscrabble.org/tournaments/..%2Fx"} {
		_, err := c.Fetch(context.Background(), s, nil)
		is.Equal(err, ErrUnrecognized)
	}
}

// A lexicon with several lists of the same title has other tournaments', so
// none of them is suggested.
func TestSuggest(t *testing.T) {
	is := is.New(t)
	ls := []List{{URL: "a", Title: "Main Event", Lexicon: "WOW"}, {Title: "Main Event", Lexicon: "CSW"},
		{Title: "Main Event", Lexicon: "CSW"}, {Title: "Main Event", Lexicon: "WOW"}}
	suggest(ls, "a")
	is.Equal([]bool{ls[0].Suggested, ls[1].Suggested, ls[2].Suggested, ls[3].Suggested}, []bool{true, false, false, false})
}

// Only the lists chosen are read, and one that can't be read fails the lot.
func TestOnly(t *testing.T) {
	is := is.New(t)
	c := fakeSites(t)
	ev, err := c.Fetch(context.Background(), "10", []string{"https://www.cross-tables.com/entrants/11"})
	is.NoErr(err)
	is.Equal(len(ev.Lists), 1)
	is.Equal(ev.Lists[0].Lexicon, "CSW")
	_, err = c.Fetch(context.Background(), "10", []string{"https://www.cross-tables.com/entrants/10", "https://www.cross-tables.com/entrants/404"})
	is.Equal(err, ErrNotFound)
	_, err = c.Fetch(context.Background(), "10", []string{"http://localhost/11"})
	is.Equal(err, ErrUnrecognized)
	ev, err = c.Fetch(context.Background(), "https://www.wordgameplayers.org/tournaments/21/", []string{"https://www.wordgameplayers.org/tournaments/22/"})
	is.NoErr(err)
	is.Equal(len(ev.Lists), 1)
	is.Equal(ev.Lists[0].Lexicon, "CSW")
}
