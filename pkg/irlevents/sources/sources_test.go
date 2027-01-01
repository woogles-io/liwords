package sources

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/matryer/is"
)

// testClient reads the answers saved in testdata.
func testClient(t *testing.T) *Client {
	mux := http.NewServeMux()
	serve := func(path, file string) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			b, err := os.ReadFile("testdata/" + file)
			if err != nil {
				t.Error(err)
			}
			w.Write(b)
		})
	}
	serve("/recenttourneys.php", "xt_recent.json")
	serve("/upcoming.php", "xt_upcoming.json")
	serve("/api/tournaments/search", "wespa_search.json")
	serve("/api/v2/tournament/1247", "wespa_tournament.json")
	mux.HandleFunc("/tourney.php", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("tourney") == "13376" {
			w.Write([]byte(`{"tourney": {"tourneyid": "13376", "name": "Lake George NY", "date": "Oct 16, 2026",
				"isearlybird": "1", "lexicon": "0", "numplayers": "31", "numdivisions": "5"}}`))
			return
		}
		if r.URL.Query().Get("tourney") != "13377" {
			w.Write([]byte(`{"error": "no tourney with id=1"}`))
			return
		}
		b, _ := os.ReadFile("testdata/xt_tourney.json")
		w.Write(b)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return NewClient(Sites{CrossTablesAPI: srv.URL, WESPA: srv.URL})
}

func TestXTFinished(t *testing.T) {
	is := is.New(t)
	ls, err := testClient(t).XTFinished(context.Background(), time.Now(), time.Now())
	is.NoErr(err)
	is.Equal(len(ls), 6) // each part of Lake George is its own tournament
	is.Equal(ls[0], Listing{Source: XTTourney, ID: "13378", Name: "Lake George NY (CSW)", Start: "2026-10-16", End: "2026-10-16",
		Lexicon: "CSW", Players: 37, Divisions: 2, URL: "https://www.cross-tables.com/tourney/13378"})
	is.Equal(ls[1].Lexicon, "WOW") // WGPO's
}

func TestXTComing(t *testing.T) {
	is := is.New(t)
	day := func(s string) time.Time { d, _ := time.Parse(DateLayout, s); return d }
	ls, err := testClient(t).XTComing(context.Background(), day("2026-12-29"), day("2026-12-30"))
	is.NoErr(err)
	names := []string{}
	for _, l := range ls {
		names = append(names, l.ID+" "+l.Name+" "+l.Lexicon)
	}
	is.Equal(names, []string{
		"6721/17114 Scarsdale, NY NWL",
		"WGPO1304/1304 Palm Springs, CA WOW",
		"WGPO1304/1305 Palm Springs, CA (CSW) CSW",
		"WGPO1304/1307 Palm Springs, CA WOW",
		"WGPO1304/1306 Palm Springs, CA WOW",
		"WGPO1239/1239 New Year's Eve Early Bird WOW",
		"WGPO1239/1240 New Year's Eve Early Bird (CSW) CSW",
	})
}

func TestWESPAFinished(t *testing.T) {
	is := is.New(t)
	ls, err := testClient(t).WESPAFinished(context.Background(), time.Now(), time.Now())
	is.NoErr(err)
	is.Equal(len(ls), 9)
	is.Equal(ls[2], Listing{Source: WESPA, ID: "1247", Name: "Niagara Falls International Open 2024", Start: "2024-05-22",
		End: "2024-05-22", Location: "Canada", Country: "CAN", Lexicon: "CSW", URL: "https://wespa.xerafin.net/tournament.html?id=1247"})
}

func TestByLink(t *testing.T) {
	c := testClient(t)
	for link, want := range map[string]string{
		"https://www.cross-tables.com/tourney/13377":           "xt_tourney:13377",
		"cross-tables.com/tourney.php?t=13377":                 "xt_tourney:13377",
		"https://www.cross-tables.com/entrants/17114":          "xt_upcoming:6721/17114",
		"https://www.cross-tables.com/entrants.php?u=17114":    "xt_upcoming:6721/17114",
		"https://wespa.xerafin.net/tournament.html?id=1247":    "wespa:1247",
		" https://wespa.xerafin.net/tournament.html?id=1247\n": "wespa:1247",
	} {
		l, err := c.ByLink(context.Background(), link)
		if err != nil || l.Key() != want {
			t.Errorf("%q: got %+v, %v, want %s", link, l, err, want)
		}
	}
	for link, want := range map[string]error{
		"https://www.cross-tables.com/tourney/1":        ErrNotFound,
		"https://www.cross-tables.com/tourney/../x":     ErrNotFound,
		"https://www.cross-tables.com/entrants/99":      ErrNotFound,
		"https://example.com/tourney/13377":             ErrUnrecognized,
		"https://wespa.xerafin.net/player.html?id=1247": ErrUnrecognized,
		"http://localhost:8001/tournament.html?id=1247": ErrUnrecognized,
		"": ErrUnrecognized,
	} {
		if _, err := c.ByLink(context.Background(), link); !errors.Is(err, want) {
			t.Errorf("%q: got %v, want %v", link, err, want)
		}
	}
}

func TestFetchWESPAHasDivisionsAndCountry(t *testing.T) {
	is := is.New(t)
	l, err := testClient(t).Fetch(context.Background(), WESPA, "1247")
	is.NoErr(err)
	is.Equal(l.Location, "Canada")
	is.Equal(l.Divisions, 2)
	is.Equal(l.Players, 40)
}

func TestXTNameSaysCSW(t *testing.T) {
	is := is.New(t)
	is.Equal(xtName("Lake George NY", "CSW"), "Lake George NY (CSW)")
	is.Equal(xtName("Lake George NY (CSW)", "CSW"), "Lake George NY (CSW)")
	is.Equal(xtName("Lake George NY", "NWL"), "Lake George NY")
}

func TestFetchXTNamesThePart(t *testing.T) {
	is := is.New(t)
	l, err := testClient(t).Fetch(context.Background(), XTTourney, "13376")
	is.NoErr(err)
	is.Equal(l.Name, "Lake George NY Early Bird")
}

func TestResults(t *testing.T) {
	is := is.New(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/tourney.php" && r.URL.Query().Get("results") == "1" {
			w.Write([]byte(`{"tourney": {"tourneyid": "7", "numgames": "5", "results": [{"playername": "Ann Ash"}, {"playername": "Bo Birch"}]}}`))
			return
		}
		w.Write([]byte(`{"divisions": [{"standings": [{"name": "Ann Ash", "wins": 2.5, "losses": 2.5}]}, {"standings": [{"name": "Bo Birch"}]}]}`))
	}))
	defer srv.Close()
	c := NewClient(Sites{CrossTablesAPI: srv.URL, WESPA: srv.URL})
	for _, source := range []string{XTTourney, WESPA} {
		r, err := c.Results(context.Background(), source, "7")
		is.NoErr(err)
		is.Equal(*r, Results{Players: []string{"Ann Ash", "Bo Birch"}, Games: 5})
	}
}

func TestCountryName(t *testing.T) {
	is := is.New(t)
	for code, want := range map[string]string{"THA": "Thailand", "USA": "United States", "ENG": "England", "LKA": "Sri Lanka",
		"XQZ": "XQZ", "": ""} {
		is.Equal(countryName(code), want)
	}
}

func TestXTLexicon(t *testing.T) {
	is := is.New(t)
	is.Equal(xtLexicon("0", "0"), "NWL") // NASPA's
	is.Equal(xtLexicon("0", "1"), "WOW") // WGPO's
	is.Equal(xtLexicon("1", "1"), "CSW")
}
