package broadcasts

import (
	"encoding/json"
	"fmt"
	"strings"
)

// FeedParser is the interface for parsing external tournament feed data.
// Currently only tsh_newt_json is implemented.
type FeedParser interface {
	Parse(data []byte) (*FeedData, error)
}

// FeedData is the normalized, format-agnostic result of parsing a tournament feed.
type FeedData struct {
	Players      []FeedPlayer
	TotalRounds  int
	CurrentRound int    // 1-indexed; 0 if tournament hasn't started
	DivisionName string // empty string if single-division feed
}

// FeedPlayer is one player's data from the feed.
type FeedPlayer struct {
	ID     int
	Name   string
	Rating int
	// Per-round data, 0-indexed (round 0 = first round of tournament)
	Scores   []int
	Pairings []int // opponent player ID; 0 = bye/forfeit/unplayed
	Boards   []int // table number per round
	// Going first (1) or second (2) per round; 0 if not available
	P12 []int

	// Only in feeds made from a tournament here: a key that stays the player's
	// if they are renamed, and their record as the tournament has it.
	Key    string      `json:",omitempty"`
	Record *FeedRecord `json:",omitempty"`
}

// FeedRecord is a player's place in the standings, a draw counting as half a
// win and half a loss.
type FeedRecord struct {
	Wins, Losses float64
	Spread       int
	Played       int
}

// RoundPairing describes a single game in a round, derived from feed data.
type RoundPairing struct {
	Round            int
	TableNumber      int
	Player1Name      string
	Player2Name      string
	Player1Score     int
	Player2Score     int
	Player1GoesFirst bool
	Finalized        bool // true if scores are entered
}

// NewFeedParser returns the appropriate parser for the given format string.
func NewFeedParser(format string) (FeedParser, error) {
	switch format {
	case "tsh_newt_json":
		return &TSHNewtParser{}, nil
	default:
		return nil, fmt.Errorf("unknown broadcast_url_format: %q", format)
	}
}

// GetRoundPairings returns all pairings for the given 1-indexed round.
// The slice is deduplicated (each game appears once) and sorted by table number.
func GetRoundPairings(fd *FeedData, round int) []RoundPairing {
	if round < 1 || round > fd.TotalRounds {
		return nil
	}
	r := round - 1 // convert to 0-indexed

	seen := make(map[int]bool) // table number → already added
	var pairings []RoundPairing

	for _, p := range fd.Players {
		if r >= len(p.Pairings) {
			continue
		}
		oppID := p.Pairings[r]
		if oppID == 0 {
			// bye or forfeit — skip for annotation purposes
			continue
		}
		var table int
		if r < len(p.Boards) {
			table = p.Boards[r]
		}
		if table == 0 || seen[table] {
			continue
		}
		seen[table] = true

		// Find opponent
		opp := findPlayer(fd.Players, oppID)
		if opp == nil {
			continue
		}

		var p1Score, p2Score int
		var finalized bool
		if r < len(p.Scores) {
			p1Score = p.Scores[r]
		}
		if r < len(opp.Scores) {
			p2Score = opp.Scores[r]
		}
		// Scores are finalized if both are non-zero (or one was a forfeit)
		finalized = p1Score != 0 || p2Score != 0

		// If P12 data is available and this player goes second, swap so that
		// Player1 is always the player who goes first.
		p1Name, p2Name := p.Name, opp.Name
		s1, s2 := p1Score, p2Score
		if r < len(p.P12) && p.P12[r] == 2 {
			p1Name, p2Name = opp.Name, p.Name
			s1, s2 = p2Score, p1Score
		}

		pairings = append(pairings, RoundPairing{
			Round:            round,
			TableNumber:      table,
			Player1Name:      p1Name,
			Player2Name:      p2Name,
			Player1Score:     s1,
			Player2Score:     s2,
			Player1GoesFirst: true,
			Finalized:        finalized,
		})
	}

	// Sort by table number
	sortRoundPairingsByTable(pairings)
	return pairings
}

// GetAllRoundPairings is like GetRoundPairings but does not skip games where the
// board/table number is absent (table == 0). Deduplication falls back to a
// player-ID pair key when no table number is set. Use this for archive/stats
// views where all games must be enumerated regardless of board assignment.
func GetAllRoundPairings(fd *FeedData, round int) []RoundPairing {
	if round < 1 || round > fd.TotalRounds {
		return nil
	}
	r := round - 1

	type pairKey struct{ lo, hi int }
	seenPair := make(map[pairKey]bool)
	seenTable := make(map[int]bool)
	var pairings []RoundPairing

	for _, p := range fd.Players {
		if r >= len(p.Pairings) {
			continue
		}
		oppID := p.Pairings[r]
		if oppID == 0 {
			continue
		}

		var table int
		if r < len(p.Boards) {
			table = p.Boards[r]
		}

		if table != 0 {
			if seenTable[table] {
				continue
			}
			seenTable[table] = true
		} else {
			lo, hi := p.ID, oppID
			if lo > hi {
				lo, hi = hi, lo
			}
			key := pairKey{lo, hi}
			if seenPair[key] {
				continue
			}
			seenPair[key] = true
		}

		opp := findPlayer(fd.Players, oppID)
		if opp == nil {
			continue
		}

		var p1Score, p2Score int
		if r < len(p.Scores) {
			p1Score = p.Scores[r]
		}
		if r < len(opp.Scores) {
			p2Score = opp.Scores[r]
		}
		p1Name, p2Name := p.Name, opp.Name
		s1, s2 := p1Score, p2Score
		if r < len(p.P12) && p.P12[r] == 2 {
			p1Name, p2Name = opp.Name, p.Name
			s1, s2 = p2Score, p1Score
		}
		pairings = append(pairings, RoundPairing{
			Round:            round,
			TableNumber:      table,
			Player1Name:      p1Name,
			Player2Name:      p2Name,
			Player1Score:     s1,
			Player2Score:     s2,
			Player1GoesFirst: true,
			Finalized:        p1Score != 0 || p2Score != 0,
		})
	}

	sortRoundPairingsByTable(pairings)
	return pairings
}

func findPlayer(players []FeedPlayer, id int) *FeedPlayer {
	for i := range players {
		if players[i].ID == id {
			return &players[i]
		}
	}
	return nil
}

func sortRoundPairingsByTable(pairings []RoundPairing) {
	for i := 1; i < len(pairings); i++ {
		for j := i; j > 0 && pairings[j].TableNumber < pairings[j-1].TableNumber; j-- {
			pairings[j], pairings[j-1] = pairings[j-1], pairings[j]
		}
	}
}

// detectCurrentRound returns the 1-indexed current round.
// It finds the latest scored round, then advances by one if that round
// is fully scored AND the next round already has pairings posted.
// This correctly handles directors who pair rounds in advance.
// Returns 0 if no games have been played and no pairings exist yet.
func detectCurrentRound(players []FeedPlayer) int {
	lastScored := 0
	for _, p := range players {
		for r := len(p.Scores) - 1; r >= 0; r-- {
			if r >= len(p.Pairings) {
				continue
			}
			if p.Pairings[r] != 0 && p.Scores[r] != 0 {
				if r+1 > lastScored {
					lastScored = r + 1
				}
				break
			}
		}
	}
	if lastScored == 0 {
		return 0
	}
	// Check if the last scored round is fully scored (every paired player
	// has a non-zero score). If it is, and the next round has pairings,
	// advance to the next round.
	// A score of 0 is treated as scored when the opponent has a non-zero
	// score — TSH records forfeit losses as 0, same as an unplayed game.
	lastIdx := lastScored - 1 // 0-indexed
	idToIdx := make(map[int]int, len(players))
	for i, p := range players {
		idToIdx[p.ID] = i
	}
	for _, p := range players {
		if lastIdx >= len(p.Pairings) || p.Pairings[lastIdx] == 0 {
			continue
		}
		if lastIdx < len(p.Scores) && p.Scores[lastIdx] != 0 {
			continue
		}
		// Score is 0; check if opponent scored (forfeit loss).
		if oppIdx, ok := idToIdx[p.Pairings[lastIdx]]; ok {
			opp := players[oppIdx]
			if lastIdx < len(opp.Scores) && opp.Scores[lastIdx] != 0 {
				continue
			}
		}
		return lastScored // genuinely unscored game
	}
	nextIdx := lastScored // 0-indexed index of the round after lastScored
	for _, p := range players {
		if nextIdx < len(p.Pairings) && p.Pairings[nextIdx] != 0 {
			return lastScored + 1
		}
	}
	return lastScored
}

// ---- TSH newt={...}; parser ----

// TSHNewtParser parses the tsh tourney.js format.
// It handles both the minified JSON form (newt={...};) and the pretty-printed
// JavaScript object literal form (newt = { key: value, ... };).
type TSHNewtParser struct{}

// tshNewt is the top-level structure of the newt variable.
type tshNewt struct {
	Config    json.RawMessage `json:"config"`
	Divisions []tshDivision   `json:"divisions"`
}

// flexString is a string that unmarshals from either a JSON string or a JSON
// number. Some TSH feeds emit division and player names as numbers (e.g.
// divisions numbered 1, 2, 3 instead of lettered A, B, C), which would
// otherwise fail to unmarshal into a plain string field and abort the whole
// parse.
type flexString string

func (f *flexString) UnmarshalJSON(data []byte) error {
	// Fast path: already a JSON string.
	if len(data) > 0 && data[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		*f = flexString(s)
		return nil
	}
	// Fall back to a number (or any other scalar) and coerce to its literal
	// textual form.
	var n json.Number
	if err := json.Unmarshal(data, &n); err != nil {
		return err
	}
	*f = flexString(n.String())
	return nil
}

type tshDivision struct {
	Name flexString `json:"name"`
	MaxR int        `json:"maxr"` // 0-indexed
	// Players is 1-indexed; index 0 is always null.
	Players []json.RawMessage `json:"players"`
}

// tshPlayer is the per-player structure inside a division.
type tshPlayer struct {
	ID       int        `json:"id"`
	Name     flexString `json:"name"`
	Rating   int        `json:"rating"`
	Scores   []int      `json:"scores"`
	Pairings []int      `json:"pairings"`
	Etc      tshEtc     `json:"etc"`
}

type tshEtc struct {
	Board []int `json:"board"`
	P12   []int `json:"p12"`
}

// parseNewt extracts and unmarshals the tshNewt structure from raw feed bytes.
func (p *TSHNewtParser) parseNewt(data []byte) (*tshNewt, error) {
	jsonBytes, err := extractNewtJSON(data)
	if err != nil {
		return nil, err
	}
	var newt tshNewt
	if err := json.Unmarshal(jsonBytes, &newt); err != nil {
		return nil, fmt.Errorf("tsh parser: unmarshal failed: %w", err)
	}
	if len(newt.Divisions) == 0 {
		return nil, fmt.Errorf("tsh parser: no divisions found")
	}
	return &newt, nil
}

// ListDivisions returns the names of all divisions in the feed (e.g. ["A", "B"]).
func (p *TSHNewtParser) ListDivisions(data []byte) ([]string, error) {
	newt, err := p.parseNewt(data)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(newt.Divisions))
	for i, d := range newt.Divisions {
		names[i] = string(d.Name)
	}
	return names, nil
}

// Parse implements FeedParser for the tsh_newt_json format.
// It parses division 0 (the first/only division in single-division feeds).
// Use ParseDivision to select a specific division by name.
func (p *TSHNewtParser) Parse(data []byte) (*FeedData, error) {
	return p.ParseDivision(data, "")
}

// ParseDivision parses a specific division by name (e.g. "A", "B").
// If divisionName is empty, the first division is used.
func (p *TSHNewtParser) ParseDivision(data []byte, divisionName string) (*FeedData, error) {
	newt, err := p.parseNewt(data)
	if err != nil {
		return nil, err
	}

	var div tshDivision
	if divisionName == "" {
		div = newt.Divisions[0]
	} else {
		found := false
		for _, d := range newt.Divisions {
			if string(d.Name) == divisionName {
				div = d
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("tsh parser: division %q not found", divisionName)
		}
	}

	var players []FeedPlayer
	for _, raw := range div.Players {
		if raw == nil || string(raw) == "null" {
			continue
		}
		var tp tshPlayer
		if err := json.Unmarshal(raw, &tp); err != nil {
			continue
		}
		if tp.ID == 0 {
			continue
		}
		players = append(players, FeedPlayer{
			ID:       tp.ID,
			Name:     normalizePlayerName(string(tp.Name)),
			Rating:   tp.Rating,
			Scores:   tp.Scores,
			Pairings: tp.Pairings,
			Boards:   tp.Etc.Board,
			P12:      tp.Etc.P12,
		})
	}

	// totalRounds: maxr is 0-indexed (the highest round number), so add 1.
	// Expand if any player's pairings slice is longer (handles maxr=0 fixtures).
	totalRounds := div.MaxR + 1
	for _, p := range players {
		if len(p.Pairings) > totalRounds {
			totalRounds = len(p.Pairings)
		}
	}

	currentRound := detectCurrentRound(players)

	return &FeedData{
		Players:      players,
		TotalRounds:  totalRounds,
		CurrentRound: currentRound,
		DivisionName: string(div.Name),
	}, nil
}

// normalizePlayerName trims the name, collapses whitespace runs to a single
// space, and puts exactly one space after each comma ("Last ,First" becomes
// "Last, First"). Names are matched by exact string elsewhere (ratings, OBS
// fields), so a stray-whitespace edit to the .t file mid-event must not change
// the name.
func normalizePlayerName(name string) string {
	name = strings.Join(strings.Fields(name), " ")
	name = strings.ReplaceAll(name, " ,", ",")
	name = strings.ReplaceAll(name, ",", ", ")
	return strings.Join(strings.Fields(name), " ")
}

// extractNewtJSON strips the `newt=...;` JS wrapper and returns valid JSON bytes.
// Handles both `newt={...};` and `var newt={...};` forms.
// The payload is a JS literal rather than strict JSON, so it is also
// normalised: `undefined` becomes `null`, and raw control characters inside
// strings (JS allows a literal tab there, e.g. "Last,<TAB>First" from a
// mistyped .t file; JSON does not) become spaces.
// If the data has no `newt=` prefix it is assumed to already be extracted JSON
// and is returned as-is (after normalisation).
func extractNewtJSON(data []byte) ([]byte, error) {
	s := string(data)

	if idx := strings.Index(s, "newt="); idx != -1 {
		s = s[idx+len("newt="):]
		s = strings.TrimRight(s, " \t\r\n;")
	}

	return jsLiteralToJSON(s), nil
}

// jsLiteralToJSON rewrites the JS-isms TSH emits into valid JSON. It tracks
// whether it is inside a string so that a player named "undefined" is left
// alone.
func jsLiteralToJSON(s string) []byte {
	const undef = "undefined"
	out := make([]byte, 0, len(s))
	inString, escaped := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inString:
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			case c < 0x20:
				c = ' '
			}
		case c == '"':
			inString = true
		case strings.HasPrefix(s[i:], undef):
			out = append(out, "null"...)
			i += len(undef) - 1
			continue
		}
		out = append(out, c)
	}
	return out
}
