package entrants

import (
	"strings"
	"testing"

	"github.com/matryer/is"
)

func TestParseCSV(t *testing.T) {
	ann := Player{"Ann Ash", 2010, "name:ann ash"}
	bo := Player{"Bo Day", 0, "name:bo day"}
	for name, c := range map[string]struct {
		file string
		want []Division
	}{
		"ours":           {"name,rating,division\nAnn Ash,2010,1\nBo Day,,2\n", []Division{{Name: "1", Players: []Player{ann}}, {Name: "2", Players: []Player{bo}}}},
		"WGPO's":         {"division,\"first name\",\"last name\",\"is paid\",rating\n1,Ann,Ash,1,2010\n1,Bo,Day,0,0\n", []Division{{Name: "1", Players: []Player{ann, bo}}}},
		"names only":     {"Name\nAnn  Ash", []Division{{Players: []Player{{"Ann Ash", 0, "name:ann ash"}}}}},
		"Excel's":        {"\ufeffDivision;Player Name;Rating\r\nA;Ann Ash;2010\r\n;;\r\nA;Bo Day;unrated\r\n", []Division{{Name: "A", Players: []Player{ann, bo}}}},
		"tabs":           {"name\trating\nAnn Ash\t2010\nBo Day\n", []Division{{Players: []Player{ann, bo}}}},
		"blank division": {"name,division\nBo Day,\n", []Division{{Players: []Player{bo}}}},
	} {
		t.Run(name, func(t *testing.T) {
			is := is.New(t)
			ev, err := ParseCSV(c.file)
			is.NoErr(err)
			is.Equal(ev.Source, CSVSource)
			is.Equal(ev.Lists[0].Divisions, c.want)
		})
	}
}

func TestParseCSVErrors(t *testing.T) {
	for file, want := range map[string]string{
		" ":                                      "first line",
		"Ann Ash,2010,1\n":                       "first line",
		"first name,rating\nAnn,1\n":             "first line",
		"name,rating\n":                          "no players",
		"name,rating\n\nAnn Ash,12a\n":           `line 3: "12a" isn't a rating`,
		"name,rating\nAnn Ash,-5\n":              "isn't a rating",
		"name,rating\nAnn Ash,5\n,6\n":           "line 3 has no name",
		"name,division\nAnn Ash,1\nBo Day,\n":    "line 3: Bo Day has no division",
		"name\n\"Ann Ash\n":                      "can't be read",
		"name\nJos\ufffd\n":                      "CSV UTF-8",
		"PK\x03\x04\x00":                         "CSV UTF-8",
		"name\n" + strings.Repeat("a\n", MaxCSV): "too big",
		"name,division\na,1\nb,2\nc,3\nd,4\ne,5\nf,6\ng,7\nh,8\ni,9\nj,10\nk,11\nl,12\nm,13\n": "13 divisions",
	} {
		_, err := ParseCSV(file)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.40q: got %v, want %q", file, err, want)
		}
	}
}
