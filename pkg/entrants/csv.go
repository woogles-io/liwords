package entrants

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// CSVSource is the Source of an event read from an uploaded file, and its
// list's URL. It is no address, so Fetch can't read it again.
const CSVSource = "csv"

// MaxCSV is the size in bytes of the largest file ParseCSV reads.
const MaxCSV = 256 << 10

// csvColumns are the columns read, by the names they may have.
var csvColumns = map[string]string{
	"name": "name", "player": "name", "player name": "name", "full name": "name",
	"first name": "first", "first": "first", "firstname": "first",
	"last name": "last", "last": "last", "lastname": "last", "surname": "last",
	"rating":   "rating",
	"division": "division", "div": "division",
}

type csvPlayer struct {
	line                   int
	name, rating, division string
}

type csvFile struct {
	has     map[string]bool // columns, by csvColumns' values
	players []csvPlayer     // every row that isn't blank
}

// readCSV reads a list of players whose first row names its columns. Those it
// doesn't know are ignored.
func readCSV(b []byte) (*csvFile, error) {
	b = bytes.TrimPrefix(b, []byte("\ufeff"))
	r := csv.NewReader(bytes.NewReader(b))
	r.FieldsPerRecord = -1
	// Where a comma is the decimal point, spreadsheets separate by semicolons.
	// Rows copied out of one are separated by tabs.
	head, _, _ := bytes.Cut(b, []byte("\n"))
	for _, sep := range ";\t" {
		if bytes.Count(head, []byte(string(sep))) > bytes.Count(head, []byte(string(r.Comma))) {
			r.Comma = sep
		}
	}
	header, err := r.Read()
	if err == io.EOF {
		return nil, errors.New("it is empty")
	}
	if err != nil {
		return nil, err
	}
	f := &csvFile{has: map[string]bool{}}
	col := map[string]int{}
	for i, h := range header {
		c := csvColumns[strings.ToLower(strings.Join(strings.Fields(h), " "))]
		if c != "" && !f.has[c] {
			f.has[c] = true
			col[c] = i
		}
	}
	for {
		row, err := r.Read()
		if err == io.EOF {
			return f, nil
		}
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(strings.Join(row, "")) == "" {
			continue
		}
		cell := func(c string) string {
			if i, ok := col[c]; ok && i < len(row) {
				return strings.TrimSpace(row[i])
			}
			return ""
		}
		p := csvPlayer{name: cell("name"), rating: cell("rating"), division: cell("division")}
		if !f.has["name"] {
			p.name = cell("first") + " " + cell("last")
		}
		p.name = cleanName(p.name)
		p.line, _ = r.FieldPos(0)
		f.players = append(f.players, p)
	}
}

// divisions groups the players by division, in the order they come.
func (f *csvFile) divisions() []Division {
	divs := []Division{}
	index := map[string]int{}
	for _, p := range f.players {
		if p.name == "" {
			continue
		}
		i, ok := index[p.division]
		if !ok {
			i = len(divs)
			index[p.division] = i
			divs = append(divs, Division{Name: p.division})
		}
		divs[i].Players = append(divs[i].Players, Player{Name: p.name, Rating: parseRating(p.rating), Key: nameKey(p.name)})
	}
	return divs
}

// ParseCSV reads the entrants in a file a director made: a row naming the
// columns, then one for each player. It needs a name column, or first and last
// name ones (as in WGPO's files); rating and division ones are optional. It
// refuses what it isn't sure of, since the director can correct the file.
func ParseCSV(file string) (*Event, error) {
	if len(file) > MaxCSV {
		return nil, errors.New("that file is too big to be a list of entrants")
	}
	// A browser reads other encodings, and spreadsheets' own files, as text
	// with replacement characters in it.
	if !utf8.ValidString(file) || strings.ContainsRune(file, utf8.RuneError) || strings.ContainsRune(file, 0) {
		return nil, errors.New("that file can't be read as text. In your spreadsheet, save or download it as CSV (in Excel, as CSV UTF-8)")
	}
	f, err := readCSV([]byte(file))
	if err != nil {
		return nil, fmt.Errorf("that CSV file can't be read: %w", err)
	}
	if !f.has["name"] && !(f.has["first"] && f.has["last"]) {
		return nil, errors.New("the file's first line must name its columns, such as: name,rating,division")
	}
	if len(f.players) == 0 {
		return nil, errors.New("that file has no players in it")
	}
	inDivision := 0
	for _, p := range f.players {
		if p.name == "" {
			return nil, fmt.Errorf("line %d has no name", p.line)
		}
		switch strings.ToLower(p.rating) {
		case "", "-", "unrated":
		default:
			if n, err := strconv.Atoi(p.rating); err != nil || n < 0 || n > maxRating {
				return nil, fmt.Errorf("line %d: %q isn't a rating. Use a whole number, or leave it blank if %s is unrated", p.line, p.rating, p.name)
			}
		}
		if p.division != "" {
			inDivision++
		}
	}
	if inDivision > 0 && inDivision < len(f.players) {
		for _, p := range f.players {
			if p.division == "" {
				return nil, fmt.Errorf("line %d: %s has no division", p.line, p.name)
			}
		}
	}
	divs := f.divisions()
	if len(divs) > maxDivisions {
		return nil, fmt.Errorf("that file has %d divisions, and the most is %d", len(divs), maxDivisions)
	}
	return &Event{Source: CSVSource, Lists: []List{{URL: CSVSource, Suggested: true, Divisions: divs}}}, nil
}
