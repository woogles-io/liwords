package statsservice

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/ClickHouse/clickhouse-go/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/woogles-io/liwords/pkg/apiserver"
	pb "github.com/woogles-io/liwords/rpc/api/proto/stats_service"
)

const (
	wordPageSize = 50
	// searchBudget is how long a search looks before it returns what it has
	// and a cursor to carry on from.
	searchBudget = 1500 * time.Millisecond
	// maxSearchMonths is the most months one query looks at.
	maxSearchMonths = 6
	// allMonths is more months than there are.
	allMonths = 1200
)

// Games before this month aren't on the site.
var firstMonth = time.Date(2020, 8, 1, 0, 0, 0, 0, time.UTC)

// wordCursor is where a search is up to. Plays go newest first: Month is the
// month to look at next, and Before, if set, the last play returned from it.
type wordCursor struct {
	Month  string      `json:"m"`
	Before *playCursor `json:"b,omitempty"`
}

type playCursor struct {
	EndedAt int64  `json:"t"`
	Game    string `json:"g"`
	Turn    uint16 `json:"n"`
}

func (c wordCursor) encode() string {
	b, _ := json.Marshal(c) // strings and numbers: can't fail
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s string) (month time.Time, before *playCursor, err error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return month, nil, err
	}
	var c wordCursor
	if err := json.Unmarshal(b, &c); err != nil {
		return month, nil, err
	}
	month, err = time.Parse("2006-01", c.Month)
	return month, c.Before, err
}

// The tiles of more than one letter, which words have in [brackets].
var (
	spanishTiles = strings.NewReplacer("CH", "[CH]", "LL", "[LL]", "RR", "[RR]")
	catalanTiles = strings.NewReplacer("L·L", "[L·L]", "NY", "[NY]", "QU", "[QU]")
)

// spellings are the ways a typed word may be stored.
func spellings(typed string) ([]string, error) {
	word := strings.ToUpper(strings.TrimSpace(typed))
	n := utf8.RuneCountInString(word)
	if n < 2 || n > 25 {
		return nil, apiserver.InvalidArg("search for a word of 2 to 25 letters")
	}
	for _, r := range word {
		if !unicode.IsLetter(r) && r != '·' && r != '[' && r != ']' {
			return nil, apiserver.InvalidArg("search for a word: letters only")
		}
	}
	out := []string{word}
	if strings.Contains(word, "[") {
		return out, nil
	}
	for _, tiles := range []*strings.Replacer{spanishTiles, catalanTiles} {
		if w := tiles.Replace(word); w != word {
			out = append(out, w)
		}
	}
	return out, nil
}

type wordRow struct {
	UserID   uint32    `ch:"user_id"`
	Word     string    `ch:"word"`
	Score    int16     `ch:"score"`
	GameUUID string    `ch:"game_uuid"`
	EndedAt  time.Time `ch:"ended_at"`
	TurnIdx  uint16    `ch:"turn_idx"`
	Lexicon  string    `ch:"lexicon"`
	Phony    bool      `ch:"is_phony"`
}

// SearchWord goes back through the months until it has a page. The table is
// by player, so everyone's plays of a word are all over it: a common word
// fills a page from its newest month, and a rare one can skip most blocks
// (the bloom filter on word). It never counts all the plays, which would mean
// reading every month. One player's plays it searches all at once.
func (s *Service) SearchWord(ctx context.Context, r *connect.Request[pb.SearchWordRequest],
) (*connect.Response[pb.SearchWordResponse], error) {
	if err := s.login(ctx); err != nil {
		return nil, err
	}
	words, err := spellings(r.Msg.Word)
	if err != nil {
		return nil, err
	}
	size := int(r.Msg.PageSize)
	if size <= 0 || size > wordPageSize {
		size = wordPageSize
	}
	now := s.now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	var before *playCursor
	if r.Msg.Cursor != "" {
		if month, before, err = decodeCursor(r.Msg.Cursor); err != nil || month.After(now) {
			return nil, apiserver.InvalidArg("bad cursor")
		}
	}

	where, months := `kind = 'play'`, 1
	var args []any
	if r.Msg.Username != "" {
		p, err := s.subject(ctx, r.Msg.Username)
		if err != nil {
			return nil, err
		}
		if !p.user.IsBot {
			// The table is by player: all of one's plays are quick to read.
			months = allMonths
		}
		where += ` AND user_id = ? AND ended_at > ? AND hasAny(words_formed, ?)`
		args = append(args, p.id, p.since, clickhouse.ArraySet(anys(words)))
	} else {
		where += ` AND word IN ?`
		args = append(args, clickhouse.GroupSet{Value: anys(words)})
		if !r.Msg.IncludeBots {
			bots, err := s.botIDs(ctx)
			if err != nil {
				return nil, apiserver.InternalErr(err)
			}
			if len(bots) > 0 {
				where += ` AND user_id NOT IN ?`
				args = append(args, clickhouse.GroupSet{Value: anys(bots)})
			}
		}
	}
	if r.Msg.Lexicon != "" {
		where += ` AND lexicon = ?`
		args = append(args, r.Msg.Lexicon)
	}

	release, err := s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	resp := &pb.SearchWordResponse{}
	var found []wordRow
	deadline := time.Now().Add(searchBudget)
	for !month.Before(firstMonth) {
		first := month.AddDate(0, 1-months, 0)
		if first.Before(firstMonth) {
			first = firstMonth
		}
		q := `SELECT user_id, word, score, game_uuid, ended_at, turn_idx, toString(lexicon) AS lexicon,
				ifNull(phony, false) AS is_phony
			FROM turns WHERE ` + where + ` AND ended_at >= ? AND ended_at < ?`
		qargs := append(append([]any{}, args...), first, month.AddDate(0, 1, 0))
		if before != nil {
			q += ` AND (ended_at, game_uuid, turn_idx) < (?, ?, ?)`
			qargs = append(qargs, time.Unix(before.EndedAt, 0).UTC(), before.Game, before.Turn)
		}
		// BY drops the copies of a row written again and not merged yet.
		q += ` ORDER BY ended_at DESC, game_uuid DESC, turn_idx DESC LIMIT 1 BY game_uuid, turn_idx LIMIT ?`
		qargs = append(qargs, size-len(found))
		var rows []wordRow
		if err := s.ch.Select(ctx, &rows, q, qargs...); err != nil {
			return nil, failed(ctx, "search-word", err)
		}
		found = append(found, rows...)
		if len(found) >= size {
			last := found[len(found)-1]
			at := last.EndedAt.UTC()
			resp.NextCursor = wordCursor{Month: at.Format("2006-01"),
				Before: &playCursor{EndedAt: at.Unix(), Game: last.GameUUID, Turn: last.TurnIdx}}.encode()
			resp.SearchedBackTo = timestamppb.New(at)
			break
		}
		resp.SearchedBackTo = timestamppb.New(first)
		month, before = first.AddDate(0, -1, 0), nil
		if month.Before(firstMonth) {
			break
		}
		if time.Now().After(deadline) {
			resp.NextCursor = wordCursor{Month: month.Format("2006-01")}.encode()
			break
		}
		// The month wasn't enough, so the word isn't common: look at more
		// at once, which the bloom filter keeps cheap.
		months = min(months*2, maxSearchMonths)
	}

	ids := make([]uint32, len(found))
	for i := range found {
		ids[i] = found[i].UserID
	}
	names, err := s.players(ctx, ids...)
	if err != nil {
		return nil, apiserver.InternalErr(err)
	}
	for _, f := range found {
		p := names[f.UserID]
		if p.hidden {
			continue
		}
		resp.Plays = append(resp.Plays, &pb.WordPlay{Player: p.player, Lexicon: f.Lexicon, Phony: f.Phony,
			Play: playRef(f.Word, f.Score, f.GameUUID, f.EndedAt, f.TurnIdx)})
	}
	return connect.NewResponse(resp), nil
}

func anys[T any](xs []T) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}
