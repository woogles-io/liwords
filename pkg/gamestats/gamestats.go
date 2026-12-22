// Package gamestats turns a finished game into the rows of the stats
// database (docs/stats_redesign_plan.md; the tables are
// pkg/stores/clickhouse/migrations/0001_stats.sql): one PlayerGame per player
// and one Turn per event.
//
// Rows is a pure function. The live exporter, the backfill and anything else
// that needs a game's stats call it, so they can't disagree; it reads no
// database and keeps no state. Stats are facts about one game; aggregates
// ("last 100 games", "against this opponent") are computed by queries.
package gamestats

import (
	"errors"
	"fmt"
	"strings"
	"time"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/domino14/word-golib/tilemapping"
	"github.com/google/uuid"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/xwordgame"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// Version is written with every row. Raise it when what Rows computes
// changes: rows with a higher version replace the old ones, so re-exporting a
// game recomputes it.
//
//	1: the first.
//	2: a play challenged off the board no longer counts toward the leads.
const Version uint16 = 2

// Game is what Rows needs to know about a finished game.
type Game struct {
	UUID    string
	History *macondopb.GameHistory
	Request *pb.GameRequest
	// Players in the history's order: users.id, and whether a bot.
	Players [2]Player
	// StartedAt is when the game was created. EndedAt is its last move (its
	// timers' lu), which nothing rewrites: it is in the tables' sorting keys,
	// so it must be the same on every export. Never games.updated_at, which a
	// league penalty changes.
	StartedAt, EndedAt time.Time
	EndReason          pb.GameEndReason
	// Winner is the official result: 0 or 1, or -1 for a draw.
	// ResultAdjusted says it isn't the board's (a league penalty); the scores
	// are always the board's.
	Winner         int
	ResultAdjusted bool
	// Tournament, if any. Round is -1 outside one.
	TournamentID, Division string
	Round                  int
	LeagueSeasonID         *uuid.UUID
	LeagueDivisionID       *uuid.UUID
}

// Player is one of the game's two players.
type Player struct {
	ID    uint32 // users.id
	IsBot bool
}

// Lexicon says whether a word is valid. Rows takes nil when the game's word
// list is gone, and then leaves every play's phony flag unknown.
type Lexicon interface {
	Valid(word string) bool
}

// PlayerGame is a player_games row.
type PlayerGame struct {
	UserID               uint32     `ch:"user_id"`
	EndedAt              time.Time  `ch:"ended_at"`
	GameUUID             string     `ch:"game_uuid"`
	StartedAt            time.Time  `ch:"started_at"`
	IsBot                bool       `ch:"is_bot"`
	OpponentID           uint32     `ch:"opponent_id"`
	OpponentIsBot        bool       `ch:"opponent_is_bot"`
	WentFirst            bool       `ch:"went_first"`
	Score                int16      `ch:"score"`
	OppScore             int16      `ch:"opp_score"`
	Result               string     `ch:"result"` // loss, win, draw
	ResultAdjusted       bool       `ch:"result_adjusted"`
	EndReason            string     `ch:"end_reason"`
	Lexicon              string     `ch:"lexicon"`
	RatingKey            string     `ch:"rating_key"`
	Variant              string     `ch:"variant"`
	TimeControl          string     `ch:"time_control"`
	ChallengeRule        string     `ch:"challenge_rule"`
	Rated                bool       `ch:"rated"`
	GameMode             string     `ch:"game_mode"`
	TournamentID         string     `ch:"tournament_id"`
	Division             string     `ch:"division"`
	Round                int16      `ch:"round"`
	LeagueSeasonID       *uuid.UUID `ch:"league_season_id"`
	LeagueDivisionID     *uuid.UUID `ch:"league_division_id"`
	GameEvents           uint16     `ch:"game_events"`
	Turns                uint16     `ch:"turns"`
	Plays                uint16     `ch:"plays"`
	Exchanges            uint16     `ch:"exchanges"`
	Passes               uint16     `ch:"passes"`
	Bingos               uint16     `ch:"bingos"`
	TilesPlayed          uint16     `ch:"tiles_played"`
	BlanksPlayed         uint16     `ch:"blanks_played"`
	HighTurn             int16      `ch:"high_turn"`
	HighTurnWord         string     `ch:"high_turn_word"`
	PhoniesPlayed        uint16     `ch:"phonies_played"`
	PhoniesChallengedOff uint16     `ch:"phonies_challenged_off"`
	PhonyPoints          int16      `ch:"phony_points"`
	ChallengesMade       uint16     `ch:"challenges_made"`
	ChallengesWon        uint16     `ch:"challenges_won"`
	TimeUsedMs           int64      `ch:"time_used_ms"`
	ClockLeftMs          int64      `ch:"clock_left_ms"`
	WentOut              bool       `ch:"went_out"`
	EndRackPoints        int16      `ch:"end_rack_points"`
	MaxLead              int16      `ch:"max_lead"`
	MaxDeficit           int16      `ch:"max_deficit"`
	StatsVersion         uint16     `ch:"stats_version"`
}

// Turn is a turns row: one event, belonging to the player who made it.
type Turn struct {
	UserID        uint32    `ch:"user_id"`
	EndedAt       time.Time `ch:"ended_at"`
	GameUUID      string    `ch:"game_uuid"`
	TurnIdx       uint16    `ch:"turn_idx"`
	Lexicon       string    `ch:"lexicon"`
	Kind          string    `ch:"kind"`
	Score         int16     `ch:"score"`
	Cumulative    int16     `ch:"cumulative"`
	OppCumulative int16     `ch:"opp_cumulative"`
	Word          string    `ch:"word"`
	WordsFormed   []string  `ch:"words_formed"`
	PhonyWords    []string  `ch:"phony_words"`
	Phony         *bool     `ch:"phony"`
	Challenged    bool      `ch:"challenged"`
	Tiles         string    `ch:"tiles"`
	NTiles        uint8     `ch:"n_tiles"`
	TilesInBag    uint8     `ch:"tiles_in_bag"`
	IsBingo       bool      `ch:"is_bingo"`
	Blanks        uint8     `ch:"blanks"`
	WordLen       uint8     `ch:"word_len"`
	Combinations  uint64    `ch:"combinations"`
	Row           uint8     `ch:"row"`
	Col           uint8     `ch:"col"`
	Vertical      bool      `ch:"vertical"`
	Rack          string    `ch:"rack"`
	MsUsed        int64     `ch:"ms_used"`
	StatsVersion  uint16    `ch:"stats_version"`
}

var kinds = map[macondopb.GameEvent_Type]string{
	macondopb.GameEvent_TILE_PLACEMENT_MOVE:              "play",
	macondopb.GameEvent_EXCHANGE:                         "exchange",
	macondopb.GameEvent_PASS:                             "pass",
	macondopb.GameEvent_CHALLENGE_BONUS:                  "challenge_bonus",
	macondopb.GameEvent_PHONY_TILES_RETURNED:             "phony_returned",
	macondopb.GameEvent_UNSUCCESSFUL_CHALLENGE_TURN_LOSS: "challenge_turn_loss",
	macondopb.GameEvent_END_RACK_PTS:                     "end_rack_points",
	macondopb.GameEvent_END_RACK_PENALTY:                 "end_rack_penalty",
	macondopb.GameEvent_TIME_PENALTY:                     "time_penalty",
	macondopb.GameEvent_CHALLENGE:                        "challenge",
}

// isTurn says whether an event uses up its player's turn: what game_events,
// turns and the clock count.
func isTurn(t macondopb.GameEvent_Type) bool {
	switch t {
	case macondopb.GameEvent_TILE_PLACEMENT_MOVE, macondopb.GameEvent_EXCHANGE,
		macondopb.GameEvent_PASS, macondopb.GameEvent_UNSUCCESSFUL_CHALLENGE_TURN_LOSS:
		return true
	}
	return false
}

// Rows computes a finished game's rows. dist is the game's letter
// distribution; lex says which words are valid, or is nil.
func Rows(g Game, dist *tilemapping.LetterDistribution, lex Lexicon) ([2]PlayerGame, []Turn, error) {
	var pgs [2]PlayerGame
	h, req := g.History, g.Request
	if h == nil || req == nil || dist == nil {
		return pgs, nil, errors.New("gamestats: a game needs its history, request and letter distribution")
	}
	if len(h.Players) != 2 {
		return pgs, nil, fmt.Errorf("gamestats: %d players", len(h.Players))
	}
	timeControl, variant, err := entity.VariantFromGameReq(req)
	if err != nil {
		return pgs, nil, err
	}
	correspondence := req.GameMode == pb.GameMode_CORRESPONDENCE
	tm := dist.TileMapping()
	evts := h.Events

	// The board's scores, and who won on it.
	var scores [2]int32
	if len(h.FinalScores) == 2 {
		scores = [2]int32{h.FinalScores[0], h.FinalScores[1]}
	}
	results := func(winner int) [2]string {
		switch winner {
		case 0:
			return [2]string{"win", "loss"}
		case 1:
			return [2]string{"loss", "win"}
		}
		return [2]string{"draw", "draw"}
	}
	official := results(g.Winner)

	for i := range pgs {
		o := 1 - i
		pgs[i] = PlayerGame{
			UserID:           g.Players[i].ID,
			EndedAt:          g.EndedAt.UTC(),
			GameUUID:         g.UUID,
			StartedAt:        g.StartedAt.UTC(),
			IsBot:            g.Players[i].IsBot,
			OpponentID:       g.Players[o].ID,
			OpponentIsBot:    g.Players[o].IsBot,
			WentFirst:        (i == 0) != h.SecondWentFirst,
			Score:            int16(scores[i]),
			OppScore:         int16(scores[o]),
			Result:           official[i],
			ResultAdjusted:   g.ResultAdjusted,
			EndReason:        strings.ToLower(g.EndReason.String()),
			Lexicon:          req.Lexicon,
			RatingKey:        string(entity.ToVariantKey(req.Lexicon, variant, timeControl)),
			Variant:          string(variant),
			TimeControl:      string(timeControl),
			ChallengeRule:    strings.ToLower(req.ChallengeRule.String()),
			Rated:            req.RatingMode == pb.RatingMode_RATED,
			GameMode:         gameMode(correspondence),
			TournamentID:     g.TournamentID,
			Division:         g.Division,
			Round:            int16(g.Round),
			LeagueSeasonID:   g.LeagueSeasonID,
			LeagueDivisionID: g.LeagueDivisionID,
			StatsVersion:     Version,
		}
	}

	total := int(dist.NumTotalLetters())
	rackSize := xwordgame.RackTileLimit
	if xwordgame.Variant(variant) == xwordgame.VarOMGNums {
		rackSize = xwordgame.OMGNumsRackSize
	}
	onBoard := 0
	var cum [2]int32
	var lastClock [2]int64
	increment := int64(req.IncrementSeconds) * 1000
	for i := range lastClock {
		lastClock[i] = int64(req.InitialTimeSeconds) * 1000
	}
	turns := make([]Turn, 0, len(evts))
	gameEvents := 0
	var hasPlay [2]bool // whether HighTurn is set yet

	for idx, e := range evts {
		p := int(e.PlayerIndex)
		if p != 0 && p != 1 {
			return pgs, nil, fmt.Errorf("gamestats: event %d has player %d", idx, p)
		}
		o := 1 - p
		pg := &pgs[p]
		// What followed: a challenge's result, if any. A CHALLENGE event (a
		// move type in macondo's shell, not in liwords' histories) is passed
		// over.
		var next *macondopb.GameEvent
		for j := idx + 1; j < len(evts); j++ {
			if evts[j].Type != macondopb.GameEvent_CHALLENGE {
				next = evts[j]
				break
			}
		}
		kind, ok := kinds[e.Type]
		if !ok {
			return pgs, nil, fmt.Errorf("gamestats: event %d has type %v", idx, e.Type)
		}
		delta := e.Cumulative - cum[p]
		cum[p] = e.Cumulative
		// Whether the lead after this event counts toward MaxLead and
		// MaxDeficit: not a phony's, which comes off the board.
		countsForLead := true

		t := Turn{
			UserID:        g.Players[p].ID,
			EndedAt:       g.EndedAt.UTC(),
			GameUUID:      g.UUID,
			TurnIdx:       uint16(idx),
			Lexicon:       req.Lexicon,
			Kind:          kind,
			Score:         int16(delta),
			Cumulative:    int16(cum[p]),
			OppCumulative: int16(cum[o]),
			Rack:          e.Rack,
			TilesInBag:    uint8(max(0, total-onBoard-2*rackSize)),
			WordsFormed:   []string{},
			PhonyWords:    []string{},
			StatsVersion:  Version,
		}

		if isTurn(e.Type) {
			gameEvents++
			pg.Turns++
			if !correspondence {
				// MillisRemaining is the clock after the move; a move's time
				// is what it took off, plus the increment it earned.
				used := lastClock[p] - int64(e.MillisRemaining) + increment
				t.MsUsed = max(used, 0)
				lastClock[p] = int64(e.MillisRemaining)
				pg.TimeUsedMs += t.MsUsed
				pg.ClockLeftMs = int64(e.MillisRemaining)
			}
		}

		switch e.Type {
		case macondopb.GameEvent_TILE_PLACEMENT_MOVE:
			challengedOff := next != nil && next.Type == macondopb.GameEvent_PHONY_TILES_RETURNED
			t.Challenged = challengedOff || (next != nil && (next.Type == macondopb.GameEvent_CHALLENGE_BONUS ||
				(next.Type == macondopb.GameEvent_UNSUCCESSFUL_CHALLENGE_TURN_LOSS && int(next.PlayerIndex) == o)))
			if err := describePlay(&t, e, tm, dist, lex); err != nil {
				return pgs, nil, fmt.Errorf("gamestats: event %d: %w", idx, err)
			}
			t.Row, t.Col = uint8(e.Row), uint8(e.Column)
			t.Vertical = e.Direction == macondopb.GameEvent_VERTICAL
			onBoard += int(t.NTiles)
			if t.Phony != nil && *t.Phony {
				pg.PhoniesPlayed++
			}
			if challengedOff {
				countsForLead = false
				pg.PhoniesChallengedOff++
				pgs[o].ChallengesMade++
				pgs[o].ChallengesWon++
				break // the play didn't stand
			}
			if t.Challenged {
				pgs[o].ChallengesMade++ // and lost
			}
			pg.Plays++
			pg.TilesPlayed += uint16(t.NTiles)
			pg.BlanksPlayed += uint16(t.Blanks)
			if t.IsBingo {
				pg.Bingos++
			}
			if t.Phony != nil && *t.Phony {
				pg.PhonyPoints += int16(delta)
			}
			if !hasPlay[p] || int16(delta) > pg.HighTurn {
				pg.HighTurn, pg.HighTurnWord = int16(delta), t.Word
				hasPlay[p] = true
			}
		case macondopb.GameEvent_PHONY_TILES_RETURNED:
			// The play before it, now off the board.
			onBoard -= int(turns[len(turns)-1].NTiles)
		case macondopb.GameEvent_EXCHANGE:
			pg.Exchanges++
			t.Tiles = e.Exchanged
			// Rack letters: there "?5" is a blank and a 5. Nil if unreadable.
			exchanged, _ := tilemapping.ToRackLetters(e.Exchanged, tm)
			t.NTiles = uint8(max(len(exchanged), int(e.NumTilesFromRack)))
		case macondopb.GameEvent_PASS:
			pg.Passes++
		case macondopb.GameEvent_END_RACK_PTS:
			pg.WentOut = true
			pg.EndRackPoints += int16(delta)
			pgs[o].EndRackPoints -= int16(delta)
		case macondopb.GameEvent_END_RACK_PENALTY:
			// After the opponent went out (OMGNums, which moves the rack's
			// points rather than doubling them), these are the points the
			// END_RACK_PTS before it already took from this player.
			if !pgs[o].WentOut {
				pg.EndRackPoints += int16(delta)
			}
		}

		// The lead after the event, for comebacks and blown leads.
		for i := range pgs {
			if !countsForLead {
				break
			}
			lead := int16(cum[i] - cum[1-i])
			pgs[i].MaxLead = max(pgs[i].MaxLead, lead)
			pgs[i].MaxDeficit = max(pgs[i].MaxDeficit, -lead)
		}
		turns = append(turns, t)
	}
	for i := range pgs {
		pgs[i].GameEvents = uint16(gameEvents)
		if correspondence {
			pgs[i].ClockLeftMs = 0
		}
	}
	return pgs, turns, nil
}

func gameMode(correspondence bool) string {
	if correspondence {
		return "correspondence"
	}
	return "realtime"
}

// tileString is s as machine letters, or nil if it isn't in the alphabet.
func tileString(s string, tm *tilemapping.TileMapping) tilemapping.MachineWord {
	mw, err := tilemapping.ToMachineWord(s, tm)
	if err != nil {
		return nil
	}
	return mw
}

// describePlay fills in a tile placement's words, tiles and phoniness.
func describePlay(t *Turn, e *macondopb.GameEvent, tm *tilemapping.TileMapping,
	dist *tilemapping.LetterDistribution, lex Lexicon) error {
	t.Tiles = e.PlayedTiles
	played, err := tilemapping.ToMachineWord(e.PlayedTiles, tm)
	if err != nil {
		return err
	}
	for _, ml := range played {
		if ml == 0 { // played through
			continue
		}
		t.NTiles++
		if ml.IsBlanked() {
			t.Blanks++
		}
	}
	t.IsBingo = e.IsBingo
	if len(e.WordsFormed) > 0 {
		t.WordsFormed = e.WordsFormed
		// The first is the main word (macondo's FormedWords).
		t.Word = e.WordsFormed[0]
		main := tileString(t.Word, tm)
		t.WordLen = uint8(len(main))
		if t.IsBingo && main != nil {
			t.Combinations = Combinations(main, dist)
		}
	}
	if lex != nil {
		phony := false
		for _, w := range t.WordsFormed {
			if !lex.Valid(w) {
				phony = true
				t.PhonyWords = append(t.PhonyWords, w)
			}
		}
		t.Phony = &phony
	}
	return nil
}
