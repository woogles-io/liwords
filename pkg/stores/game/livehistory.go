package game

import (
	"context"
	"fmt"
	"sync/atomic"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/testing/protocmp"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/pkg/xwordbridge"
	"github.com/woogles-io/liwords/pkg/xwordgame"
)

// A live game's history without the history bytea.
//
// Loading a live game still reads its GameHistory -- events and header -- from
// games.history; the turn rows only build its position. Before the bytea can
// stop being written, a live game's history has to come from what the store
// keeps besides it: the events from its turn rows, the header from the games
// row (the request and last_known_racks) and its players' users, and the play
// state from the position. The players come from users, not quickdata, which
// is going away.
//
// Archival already builds a finished game's history this way and checks it
// against the bytea (verifyHistory). This checks the rest, on every load of a
// live game: what only a live game has (its play state while playing or
// waiting for the final pass, no winner or final scores yet), and the last
// known racks, which archival copies from the bytea instead of building. It
// serves nothing: the bytea's history is what the game loads with.
//
// Players' real names are not built: only the bytea keeps the snapshot taken
// when the game was made, and nothing about a live game reads them. They are
// left out of the comparison.

// liveHistory builds a live game's history from the row its load read: its
// turn rows, games row and players. The position must be built
// (entGame.Referee), from the same turn rows.
func liveHistory(row models.GetGameWithTurnsRow, entGame *entity.Game) (*macondopb.GameHistory, error) {
	if entGame.Referee == nil {
		return nil, fmt.Errorf("no position")
	}
	if !row.Player0Uuid.Valid || !row.Player1Uuid.Valid {
		return nil, fmt.Errorf("a player is missing")
	}
	events, err := xwordbridge.DecodeTurns(row.TurnEvents)
	if err != nil {
		return nil, err
	}
	players := []*macondopb.PlayerInfo{
		{Nickname: row.Player0Username.String, UserId: row.Player0Uuid.String},
		{Nickname: row.Player1Username.String, UserId: row.Player1Uuid.String},
	}
	h := historyHeader(entGame, players)
	h.Uid = row.Uuid.String
	h.Events = events
	h.LastKnownRacks = row.LastKnownRacks
	switch entGame.Referee.State.PlayState {
	case xwordgame.Playing:
		h.PlayState = macondopb.PlayState_PLAYING
	case xwordgame.WaitingForFinalPass:
		h.PlayState = macondopb.PlayState_WAITING_FOR_FINAL_PASS
	default:
		return nil, fmt.Errorf("a live game's position is %v", entGame.Referee.State.PlayState)
	}
	return h, nil
}

// liveHistoryDiff is how built differs from stored, the history the game
// loaded with, or "". The fields archival also normalizes (Version, IdAuth,
// Description: older histories were written without them) are not compared,
// and of the players only who they are and in what order: their names are
// users' names now, where the bytea keeps those the game was made with.
func liveHistoryDiff(built, stored *macondopb.GameHistory) string {
	norm := proto.Clone(stored).(*macondopb.GameHistory)
	norm.Version = built.Version
	norm.IdAuth = built.IdAuth
	norm.Description = built.Description
	b := proto.Clone(built).(*macondopb.GameHistory)
	for _, p := range append(norm.Players, b.Players...) {
		p.Nickname, p.RealName = "", ""
	}
	if proto.Equal(b, norm) {
		return ""
	}
	return cmp.Diff(norm, b, protocmp.Transform(), cmpopts.EquateEmpty())
}

var liveHistoryShadow struct {
	matched, mismatched, failed atomic.Int64
}

// shadowLiveHistory compares a live game's history built without the bytea
// with the one it loaded with. A difference is logged as live-history-mismatch
// with the diff; the span says which (game.history.shadow).
func shadowLiveHistory(ctx context.Context, row models.GetGameWithTurnsRow, entGame *entity.Game) {
	logger := shadowLogger(ctx)
	result := "match"
	built, err := liveHistory(row, entGame)
	switch {
	case err != nil:
		result = "error"
		liveHistoryShadow.failed.Add(1)
		logger.Warn().Err(err).Str("gameID", row.Uuid.String).Msg("live-history-shadow-failed")
	default:
		if diff := liveHistoryDiff(built, entGame.History()); diff != "" {
			result = "mismatch"
			liveHistoryShadow.mismatched.Add(1)
			logger.Warn().Str("gameID", row.Uuid.String).Str("diff", diff).Msg("live-history-mismatch")
		} else {
			liveHistoryShadow.matched.Add(1)
		}
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.String("game.history.shadow", result))
}

// LiveHistoryShadowCounts is how many live-game loads' histories built without
// the bytea matched it, differed, or couldn't be built, since the process
// started. Tests fail on any but the first.
// shadowLogger is the context's logger, or the global one when the context
// has none: some loads (background jobs) carry no logger, and zerolog.Ctx
// would then drop the line.
func shadowLogger(ctx context.Context) *zerolog.Logger {
	if l := zerolog.Ctx(ctx); l.GetLevel() != zerolog.Disabled {
		return l
	}
	return &log.Logger
}

func LiveHistoryShadowCounts() (matched, mismatched, failed int64) {
	return liveHistoryShadow.matched.Load(), liveHistoryShadow.mismatched.Load(), liveHistoryShadow.failed.Load()
}
