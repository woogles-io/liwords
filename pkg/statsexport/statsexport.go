// Package statsexport keeps the stats database (ClickHouse) up to date, as
// two scheduled jobs (cmd/liwords-api/jobs.go):
//
//   - stats_export: finished rated games, from game_players.updated_at, which
//     is written when a game ends and again when a league penalty changes its
//     result. Each run reads what changed since its watermark, computes the
//     rows (pkg/gamestats) from the games' turn rows, inserts them, and only
//     then moves the watermark. Nothing is written at game end for it.
//
// A finished game's turn rows are what the export reads, so with the export
// on archival leaves them (DBStore.SetKeepTurnsForStats), and each run
// deletes those of games that are archived and that it has read -- whose
// game_players rows are all at or before its watermark. Casual games are
// passed over, so their rows go the same way. Only a game whose rows were
// deleted before the export read it -- one that finished before the export
// started -- is read from the history bytea.
//   - rating_export: the ratings outbox, written with each new rating
//     (UserStore.UpdateRatings). Each run moves the oldest rows to
//     rating_history and deletes them once ClickHouse has them.
//
// Both are safe to run twice: a row written again replaces itself in
// ClickHouse. So a run cut off anywhere, or ClickHouse being down, delays
// rows and loses none. Older games come from the backfill (planned).
package statsexport

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	wglconfig "github.com/domino14/word-golib/config"
	"github.com/domino14/word-golib/tilemapping"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/rs/zerolog/log"
	"google.golang.org/protobuf/proto"

	"github.com/woogles-io/liwords/pkg/gamestats"
	"github.com/woogles-io/liwords/pkg/stores/clickhouse"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/pkg/xwordbridge"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

const (
	// overlap is how far before its watermark each run reads again. A game's
	// game_players rows can commit a moment after the time they carry; a
	// transaction a few seconds old is the worst seen, so five minutes misses
	// nothing, and re-exporting the few games in it is harmless.
	overlap = 5 * time.Minute
	// maxGames and maxRatings bound one run; the next run takes the rest.
	maxGames   = 2000
	maxRatings = 5000

	statsWatermark = "stats_export"
)

// Queries is what the export reads from Postgres.
type Queries interface {
	GamesChangedSince(ctx context.Context, arg models.GamesChangedSinceParams) ([]models.GamesChangedSinceRow, error)
	GamesForStats(ctx context.Context, uuids []string) ([]models.GamesForStatsRow, error)
	DeleteReadArchivedTurns(ctx context.Context, arg models.DeleteReadArchivedTurnsParams) (int64, error)
	DeleteAllReadArchivedTurns(ctx context.Context, readThrough pgtype.Timestamptz) (int64, error)
	RatingOutboxBatch(ctx context.Context, maxRows int32) ([]models.RatingOutboxBatchRow, error)
	DeleteRatingOutbox(ctx context.Context, ids []int64) (int64, error)
}

// Exporter runs the two exports.
type Exporter struct {
	q   Queries
	ch  *clickhouse.DB
	wgl *wglconfig.Config
	now func() time.Time

	lexicons map[string]gamestats.Lexicon // by lexicon/variant; nil: word list gone

	// lastFullFree is when this process last freed turn rows of every read,
	// archived game rather than of the hour's (freeTurns).
	lastFullFree time.Time
}

// New makes an exporter writing to ch, which may be nil (no stats database):
// both exports then do nothing.
func New(q Queries, ch *clickhouse.DB, wgl *wglconfig.Config) *Exporter {
	return &Exporter{q: q, ch: ch, wgl: wgl, now: time.Now, lexicons: map[string]gamestats.Lexicon{}}
}

// ready says whether there's a stats database whose tables exist yet.
func (e *Exporter) ready() bool {
	return e.ch != nil && e.ch.Migrated()
}

// ExportStats is the stats_export job.
func (e *Exporter) ExportStats(ctx context.Context) error {
	if !e.ready() {
		return nil
	}
	mark, err := e.watermark(ctx, statsWatermark)
	if err != nil {
		return err
	}
	changed, err := e.q.GamesChangedSince(ctx, models.GamesChangedSinceParams{
		Since:    pgtype.Timestamptz{Time: mark.Add(-overlap), Valid: true},
		MaxGames: maxGames,
	})
	if err != nil {
		return err
	}
	if len(changed) == 0 {
		return e.freeTurns(ctx, mark)
	}
	ids := make([]string, len(changed))
	for i, c := range changed {
		ids[i] = c.GameUuid
	}
	games, err := e.q.GamesForStats(ctx, ids)
	if err != nil {
		return err
	}
	var (
		pgs     []gamestats.PlayerGame
		turns   []gamestats.Turn
		skipped = map[string]int{}
	)
	for _, g := range games {
		in, why := e.gameInput(g)
		if why != "" {
			skipped[why]++
			continue
		}
		p, t, err := gamestats.Rows(in, e.distribution(in.Request), e.lexicon(in.Request))
		if err != nil {
			// One bad game mustn't stop the rest: it is logged, and the
			// backfill can be rerun for it once fixed.
			log.Err(err).Str("gameID", g.Uuid.String).Msg("stats-export-game-failed")
			skipped["error"]++
			continue
		}
		pgs = append(pgs, p[:]...)
		turns = append(turns, t...)
	}
	if err := e.insert(ctx, pgs, turns); err != nil {
		return err
	}
	if latest := changed[len(changed)-1].ChangedAt.Time; latest.After(mark) {
		if err := e.setWatermark(ctx, statsWatermark, latest); err != nil {
			return err
		}
		mark = latest
	}
	log.Info().Int("games", len(pgs)/2).Int("turns", len(turns)).Interface("skipped", skipped).
		Time("watermark", mark).Msg("stats-exported")
	return e.freeTurns(ctx, mark)
}

// freeTurns deletes the turn rows of archived games read through mark. Every
// run does, changed games or not: a game read before it was archived is
// freed by a later run. Each run looks at the games read in the hour before
// mark; once an hour, at every finished game that still has turn rows, which
// catches one archived later than that.
func (e *Exporter) freeTurns(ctx context.Context, mark time.Time) error {
	through := pgtype.Timestamptz{Time: mark, Valid: true}
	var n int64
	var err error
	if now := e.now(); now.Sub(e.lastFullFree) >= time.Hour {
		e.lastFullFree = now
		n, err = e.q.DeleteAllReadArchivedTurns(ctx, through)
	} else {
		n, err = e.q.DeleteReadArchivedTurns(ctx, models.DeleteReadArchivedTurnsParams{
			ReadSince: pgtype.Timestamptz{Time: mark.Add(-time.Hour), Valid: true}, ReadThrough: through})
	}
	if err != nil {
		return err
	}
	if n > 0 {
		log.Debug().Int64("rows", n).Msg("stats-export-freed-turns")
	}
	return nil
}

// gameInput is what gamestats.Rows needs of a game, or why the game has no
// stats.
func (e *Exporter) gameInput(g models.GamesForStatsRow) (gamestats.Game, string) {
	reason := pb.GameEndReason(g.GameEndReason.Int32)
	req := g.GameRequest.GameRequest
	switch {
	case pb.GameType(g.Type.Int32) != pb.GameType_NATIVE:
		return gamestats.Game{}, "not-native"
	case reason == pb.GameEndReason_NONE:
		return gamestats.Game{}, "not-finished"
	case reason == pb.GameEndReason_ABORTED || reason == pb.GameEndReason_CANCELLED:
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
	switch {
	case len(g.TurnEvents) > 0:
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
	case len(g.History) > 0:
		h = &macondopb.GameHistory{}
		if err := proto.Unmarshal(g.History, h); err != nil || len(h.Players) != 2 {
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

// endedAt is a game's last move, which nothing rewrites (it is in the
// tables' sorting keys); games.updated_at only if the timers lack it.
func endedAt(g models.GamesForStatsRow) time.Time {
	if g.Timers.TimeOfLastUpdate > 0 {
		return time.UnixMilli(g.Timers.TimeOfLastUpdate).UTC()
	}
	return g.UpdatedAt.Time.UTC()
}

func (e *Exporter) distribution(req *pb.GameRequest) *tilemapping.LetterDistribution {
	name := "english"
	if req.Rules != nil && req.Rules.LetterDistributionName != "" {
		name = strings.ToLower(req.Rules.LetterDistributionName)
	}
	ld, err := tilemapping.GetDistribution(e.wgl, name)
	if err != nil {
		return nil // gamestats.Rows refuses it, and the game is logged
	}
	return ld
}

func (e *Exporter) lexicon(req *pb.GameRequest) gamestats.Lexicon {
	variant := ""
	if req.Rules != nil {
		variant = req.Rules.VariantName
	}
	key := req.Lexicon + "/" + variant
	lex, ok := e.lexicons[key]
	if !ok {
		lex = gamestats.LoadLexicon(e.wgl, req.Lexicon, variant)
		e.lexicons[key] = lex
	}
	return lex
}

func (e *Exporter) insert(ctx context.Context, pgs []gamestats.PlayerGame, turns []gamestats.Turn) error {
	if len(pgs) > 0 {
		if err := e.ch.Insert(ctx, `INSERT INTO player_games`, len(pgs), func(b driver.Batch) error {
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
		if err := e.ch.Insert(ctx, `INSERT INTO turns`, len(turns), func(b driver.Batch) error {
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

// watermark is how far the named export has got. A new export starts a
// minute back from now: older games are the backfill's.
func (e *Exporter) watermark(ctx context.Context, name string) (time.Time, error) {
	var marks []struct {
		Watermark time.Time `ch:"watermark"`
	}
	if err := e.ch.Select(ctx, &marks,
		`SELECT watermark FROM export_state FINAL WHERE name = ?`, name); err != nil {
		return time.Time{}, err
	}
	if len(marks) == 0 {
		return e.now().Add(-time.Minute).UTC(), nil
	}
	return marks[0].Watermark.UTC(), nil
}

func (e *Exporter) setWatermark(ctx context.Context, name string, t time.Time) error {
	return e.ch.Exec(ctx, `INSERT INTO export_state (name, watermark, updated_at) VALUES (?, ?, ?)`,
		name, t.UTC(), e.now().UTC())
}

// ratingRow is a rating_history row.
type ratingRow struct {
	UserID          uint32    `ch:"user_id"`
	SystemVersion   uint16    `ch:"system_version"`
	RatingKey       string    `ch:"rating_key"`
	GameUUID        string    `ch:"game_uuid"`
	TS              time.Time `ch:"ts"`
	Lexicon         string    `ch:"lexicon"`
	Variant         string    `ch:"variant"`
	TimeControl     string    `ch:"time_control"`
	RatingBefore    float32   `ch:"rating_before"`
	RatingAfter     float32   `ch:"rating_after"`
	RDAfter         *float32  `ch:"rd_after"`
	VolatilityAfter *float32  `ch:"volatility_after"`
}

// ExportRatings is the rating_export job: it moves the oldest outbox rows
// to rating_history, then deletes them. If it is cut off between the two,
// the next run sends them again, and they replace themselves.
func (e *Exporter) ExportRatings(ctx context.Context) error {
	if !e.ready() {
		return nil
	}
	rows, err := e.q.RatingOutboxBatch(ctx, maxRatings)
	if err != nil || len(rows) == 0 {
		return err
	}
	ids := make([]int64, len(rows))
	out := make([]ratingRow, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
		rd, vol := float32(r.RdAfter), float32(r.VolatilityAfter)
		out[i] = ratingRow{
			UserID: uint32(r.UserID), SystemVersion: uint16(r.SystemVersion), RatingKey: r.RatingKey,
			GameUUID: r.GameUuid, TS: r.EndedAt.Time.UTC(), Lexicon: r.Lexicon, Variant: r.Variant,
			TimeControl: r.TimeControl, RatingBefore: float32(r.RatingBefore),
			RatingAfter: float32(r.RatingAfter), RDAfter: &rd, VolatilityAfter: &vol,
		}
	}
	if err := e.ch.Insert(ctx, `INSERT INTO rating_history`, len(out), func(b driver.Batch) error {
		for i := range out {
			if err := b.AppendStruct(&out[i]); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return fmt.Errorf("rating_history: %w", err)
	}
	deleted, err := e.q.DeleteRatingOutbox(ctx, ids)
	if err != nil {
		return err
	}
	if deleted != int64(len(ids)) {
		return errors.New("rating outbox: rows went missing between reading and deleting them")
	}
	log.Info().Int("ratings", len(out)).Msg("ratings-exported")
	return nil
}
