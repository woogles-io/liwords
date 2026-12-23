package finishedgames

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	wglconfig "github.com/domino14/word-golib/config"
	"github.com/domino14/word-golib/tilemapping"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"google.golang.org/protobuf/proto"

	"github.com/woogles-io/liwords/pkg/gamestats"
	"github.com/woogles-io/liwords/pkg/stores/clickhouse"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/pkg/xwordbridge"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// Stats computes and writes finished games' stats rows: the finished_games
// job's, and the backfill's (cmd/backfill-stats). Not safe for concurrent
// use: give each goroutine its own.
type Stats struct {
	ch       *clickhouse.DB
	wgl      *wglconfig.Config
	lexicons map[string]gamestats.Lexicon // by lexicon/variant; nil: word list gone
}

// NewStats writes to ch, reading word lists and letter distributions with wgl.
func NewStats(ch *clickhouse.DB, wgl *wglconfig.Config) *Stats {
	return &Stats{ch: ch, wgl: wgl, lexicons: map[string]gamestats.Lexicon{}}
}

// Rows is a game's stats rows, or why it has none (casual, unfinished...).
func (s *Stats) Rows(g models.GamesForStatsRow) ([]gamestats.PlayerGame, []gamestats.Turn, string, error) {
	return s.RowsFrom(g, nil)
}

// RowsFrom is Rows, with archived the game's history from S3 for a game that
// has neither turn rows nor a history bytea (one requeued after its turn rows
// were deleted, once the bytea isn't written). nil without one.
func (s *Stats) RowsFrom(g models.GamesForStatsRow, archived *macondopb.GameHistory) ([]gamestats.PlayerGame, []gamestats.Turn, string, error) {
	in, why := s.gameInput(g, archived)
	if why != "" {
		return nil, nil, why, nil
	}
	pgs, turns, err := gamestats.Rows(in, s.distribution(in.Request), s.lexicon(in.Request))
	if err != nil {
		return nil, nil, "", err
	}
	return pgs[:], turns, "", nil
}

// gameInput is what gamestats.Rows needs of a game, or why the game has no
// stats.
func (s *Stats) gameInput(g models.GamesForStatsRow, archived *macondopb.GameHistory) (gamestats.Game, string) {
	reason := pb.GameEndReason(g.GameEndReason.Int32)
	req := g.GameRequest.GameRequest
	switch {
	case pb.GameType(g.Type.Int32) != pb.GameType_NATIVE:
		return gamestats.Game{}, "not-native"
	case reason == pb.GameEndReason_NONE:
		return gamestats.Game{}, "not-finished"
	case reason == pb.GameEndReason_ABORTED:
		return gamestats.Game{}, "aborted"
	case reason == pb.GameEndReason_CANCELLED:
		return gamestats.Game{}, "cancelled"
	case req == nil:
		return gamestats.Game{}, "no-request"
	case req.RatingMode != pb.RatingMode_RATED:
		return gamestats.Game{}, "casual" // only rated games' stats are kept
	}
	p0 := gamestats.Player{ID: uint32(g.Player0ID), IsBot: g.Player0Bot}
	p1 := gamestats.Player{ID: uint32(g.Player1ID), IsBot: g.Player1Bot}
	var h *macondopb.GameHistory
	var players [2]gamestats.Player
	key := g.HistoryS3Key.String
	unarchived := !g.HistoryS3Key.Valid || key == "" || key == "0"
	switch {
	// With turn rows; or with none, no bytea and no archive yet: a game that
	// ended before anyone moved, saved with config:history-bytea off (a game
	// with moves keeps its turn rows until it is archived).
	case len(g.TurnEvents) > 0 || (len(g.History) == 0 && archived == nil && unarchived):
		events, err := xwordbridge.DecodeTurns(g.TurnEvents)
		if err != nil {
			return gamestats.Game{}, "bad-turns"
		}
		// A game with turn rows is a recent one, whose games row has its
		// players in the history's order, the first to move first.
		h = &macondopb.GameHistory{
			Players:     []*macondopb.PlayerInfo{{UserId: g.Player0Uuid}, {UserId: g.Player1Uuid}},
			Events:      events,
			FinalScores: finalScores(events),
		}
		players = [2]gamestats.Player{p0, p1}
	case len(g.History) > 0 || archived != nil:
		if archived != nil && len(g.History) == 0 {
			h = proto.Clone(archived).(*macondopb.GameHistory)
		} else {
			h = &macondopb.GameHistory{}
			if err := proto.Unmarshal(g.History, h); err != nil {
				return gamestats.Game{}, "bad-history"
			}
		}
		if len(h.Players) != 2 {
			return gamestats.Game{}, "bad-history"
		}
		// games.player0_id is not always the history's first player in old
		// games, so players are matched by their UUIDs.
		byUUID := map[string]gamestats.Player{g.Player0Uuid: p0, g.Player1Uuid: p1}
		for i, p := range h.Players {
			pl, ok := byUUID[p.UserId]
			if !ok {
				return gamestats.Game{}, "unknown-player"
			}
			players[i] = pl
		}
		if len(h.FinalScores) != 2 {
			h.FinalScores = finalScores(h.Events)
		}
	default:
		return gamestats.Game{}, "no-history"
	}
	winner := boardWinner(h.FinalScores)
	if g.WinnerIdx.Valid {
		winner = int(g.WinnerIdx.Int32)
	}
	in := gamestats.Game{
		UUID:      g.Uuid.String,
		History:   h,
		Request:   req,
		Players:   players,
		StartedAt: g.CreatedAt.Time,
		EndedAt:   endedAt(g),
		EndReason: reason,
		Winner:    winner,
		// game_players keeps the official scores, which only a league penalty
		// makes differ from the board's.
		ResultAdjusted: adjusted(g, players, h.FinalScores),
		TournamentID:   g.TournamentID.String,
		Round:          -1,
	}
	if in.TournamentID != "" {
		in.Division, in.Round = g.TournamentData.Division, g.TournamentData.Round
	}
	if g.SeasonID.Valid {
		id := uuid.UUID(g.SeasonID.Bytes)
		in.LeagueSeasonID = &id
	}
	if g.LeagueDivisionID.Valid {
		id := uuid.UUID(g.LeagueDivisionID.Bytes)
		in.LeagueDivisionID = &id
	}
	return in, ""
}

// finalScores is each player's last running total.
func finalScores(events []*macondopb.GameEvent) []int32 {
	scores := make([]int32, 2)
	for _, e := range events {
		if e.PlayerIndex < 2 {
			scores[e.PlayerIndex] = e.Cumulative
		}
	}
	return scores
}

// boardWinner is who won on the board: 0 or 1, or -1 for a draw.
func boardWinner(scores []int32) int {
	switch {
	case scores[0] > scores[1]:
		return 0
	case scores[1] > scores[0]:
		return 1
	}
	return -1
}

// adjusted says whether a game's official scores (game_players) differ from
// the board's: a league penalty.
func adjusted(g models.GamesForStatsRow, players [2]gamestats.Player, board []int32) bool {
	official := map[uint32]pgtype.Int4{
		uint32(g.Player0ID): g.Player0OfficialScore,
		uint32(g.Player1ID): g.Player1OfficialScore,
	}
	for i, p := range players {
		if s := official[p.ID]; s.Valid && s.Int32 != board[i] {
			return true
		}
	}
	return false
}

// endedAt is when the server ended the game: games.updated_at, written by
// the save that ended it. Not the timers' last update, which is the last
// move: a game lost on time or forfeited ends minutes, or for
// correspondence days, after it. It is in the tables' sorting keys, so it
// must not change when a game is exported again: once a native game has
// ended, a save keeps its updated_at (UpdateGame), and a league penalty
// leaves it (PenalizePlayerSeasonGames). The last move only for a row
// without updated_at.
func endedAt(g models.GamesForStatsRow) time.Time {
	if g.UpdatedAt.Valid {
		return g.UpdatedAt.Time.UTC()
	}
	return time.UnixMilli(g.Timers.TimeOfLastUpdate).UTC()
}

func (s *Stats) distribution(req *pb.GameRequest) *tilemapping.LetterDistribution {
	name := "english"
	if req.Rules != nil && req.Rules.LetterDistributionName != "" {
		name = strings.ToLower(req.Rules.LetterDistributionName)
	}
	ld, err := tilemapping.GetDistribution(s.wgl, name)
	if err != nil {
		return nil // gamestats.Rows refuses it, and the game is logged
	}
	return ld
}

func (s *Stats) lexicon(req *pb.GameRequest) gamestats.Lexicon {
	variant := ""
	if req.Rules != nil {
		variant = req.Rules.VariantName
	}
	key := req.Lexicon + "/" + variant
	lex, ok := s.lexicons[key]
	if !ok {
		lex = gamestats.LoadLexicon(s.wgl, req.Lexicon, variant)
		s.lexicons[key] = lex
	}
	return lex
}

// Insert writes stats rows, in one batch per table.
func (s *Stats) Insert(ctx context.Context, pgs []gamestats.PlayerGame, turns []gamestats.Turn) error {
	if len(pgs) > 0 {
		if err := s.ch.Insert(ctx, `INSERT INTO player_games`, len(pgs), func(b driver.Batch) error {
			for i := range pgs {
				if err := b.AppendStruct(&pgs[i]); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return fmt.Errorf("player_games: %w", err)
		}
	}
	if len(turns) > 0 {
		if err := s.ch.Insert(ctx, `INSERT INTO turns`, len(turns), func(b driver.Batch) error {
			for i := range turns {
				if err := b.AppendStruct(&turns[i]); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return fmt.Errorf("turns: %w", err)
		}
	}
	return nil
}
