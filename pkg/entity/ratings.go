package entity

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/domino14/macondo/game"
	"github.com/woogles-io/liwords/pkg/glicko"
)

// SingleRating encodes a whole Glicko-225 rating object.
type SingleRating struct {
	Rating          float64 `json:"r"`
	RatingDeviation float64 `json:"rd"`
	Volatility      float64 `json:"v"`
	// This is the last game timestamp for this user for THIS variant:
	LastGameTimestamp int64 `json:"ts"`
}

// Ratings gets stored into a PostgreSQL database.
type Ratings struct {
	Data map[VariantKey]SingleRating
}

type VariantKey string

func NewDefaultRating(lastGameIsNow bool) *SingleRating {
	lastGameTimeStamp := int64(0)
	if lastGameIsNow {
		lastGameTimeStamp = time.Now().Unix()
	}
	return &SingleRating{
		Rating:            float64(glicko.InitialRating),
		RatingDeviation:   float64(glicko.InitialRatingDeviation),
		Volatility:        glicko.InitialVolatility,
		LastGameTimestamp: int64(lastGameTimeStamp),
	}
}

const PuzzleVariant = "puzzle"

func ToVariantKey(lexiconName string, variantName game.Variant, timeControl TimeControl) VariantKey {
	return VariantKey(RatingPool(lexiconName) + "." + string(variantName) + "." + string(timeControl))
}

func LexiconToPuzzleVariantKey(lexicon string) VariantKey {
	return ToVariantKey(lexicon, PuzzleVariant, TCCorres)
}

func (r *Ratings) Value() (driver.Value, error) {
	return json.Marshal(r)
}

func (r *Ratings) Scan(value interface{}) error {
	var b []byte
	switch v := value.(type) {
	case []byte:
		b = v
	case string:
		b = []byte(v)
	case nil:
		*r = Ratings{}
		return nil
	default:
		return fmt.Errorf("unexpected type %T for ratings", value)
	}

	return json.Unmarshal(b, &r)
}

// XXX: Get rid of these when we're no longer using Gorm anywhere.
// PGXV5 should be able to directly scan into these types.
func (r *SingleRating) Value() (driver.Value, error) {
	return json.Marshal(r)
}

func (r *SingleRating) Scan(value interface{}) error {
	var b []byte
	switch v := value.(type) {
	case []byte:
		b = v
	case string:
		b = []byte(v)
	default:
		return fmt.Errorf("unexpected type %T for SingleRating", value)
	}

	return json.Unmarshal(b, &r)

}

// RatingPools names the rating pool of each lexicon family, by the prefix
// every edition's code starts with. All editions of a family share a pool, so
// players keep their rating across editions. The older families' pools are
// named after the edition that was current when the pool was created; saved
// ratings are keyed by those names, so they stay.
//
// A lexicon that matches no prefix is its own pool. Every lexicon offered for
// new games must match one (TestRatingPoolsCoverNewGameLexica), and
// liwords-ui/src/shared/lexica.ts has a copy (TestRatingPoolsMatchFrontend).
var RatingPools = []struct{ Prefix, Pool string }{
	{"NWL", "NWL18"},
	{"CSW", "CSW19"},
	{"NSWL", "NSWL20"},
	{"ECWL", "ECWL"}, // shown as CEL, the Common English List
	{"NSF", "NSF21"},
	{"RD", "RD28"},
	{"FRA", "FRA20"},
	{"DISC", "DISC"},
	{"OSPS", "OSPS"},
	{"FILE", "FILE"},
	{"SLV", "SLV"},
	{"OMGNums", "OMGNums"}, // equations, not words
}

// RatingPool is the rating pool a lexicon's games are rated in.
func RatingPool(lexicon string) string {
	for _, f := range RatingPools {
		if strings.HasPrefix(lexicon, f.Prefix) {
			return f.Pool
		}
	}
	return lexicon
}

// RatedGame is a rated game's change, as UpdateRatings' rate function gives
// it: each player's rating before and after. Before is what the game was
// rated from (for a player new to the pool, the start the rating system
// gave them); After is nil for a player whose rating doesn't change (a bot
// with a fixed rating).
type RatedGame struct {
	Before, After [2]*SingleRating
}

// RatingRecord says which game a rating change is for. UpdateRatings writes
// the change to the ratings outbox with it, in the same transaction, and
// pkg/statsexport moves it to the rating history in ClickHouse.
type RatingRecord struct {
	GameUUID      string
	SystemVersion int
	Lexicon       string
	Variant       string
	TimeControl   string
	EndedAt       time.Time
}
