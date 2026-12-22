package game

import (
	"context"
	"fmt"
	"sync/atomic"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/jackc/pgx/v5/pgtype"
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
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// A game's history, from its turn rows rather than the history bytea.
//
// A live game, and a finished one until it is archived to S3, loads with a
// history built from what the store keeps besides the bytea: the events from
// its turn rows, the header from its games row (the request and
// last_known_racks), its players from their users and profiles, and the play
// state from its position, or for a finished game its end from the games row
// (winner_idx, the final scores). The players are as they are now (renamed
// users show their new names, real names their current ones), as in every
// game list; quickdata is going away. Archival uploads what this builds.
//
// The bytea is still written, so going back to loading it is a revert. Until
// it stops being written it is also the guard: a game is served from its rows
// only if they agree with the bytea (but for names). If they don't -- turn
// rows gone missing would otherwise load as a board short of moves -- the
// game loads from the bytea, and the difference is logged
// (live-history-mismatch). The two agreed on every live load for days before
// this served anything (#2465). A game whose history can't be built from its
// rows at all loads from the bytea too (live-history-from-bytea).

// historyFromRows builds a game's history from the row its load read: a live
// game's, but for its play state, which comes from the position built from it
// (setLivePlayState), or a finished game's before it is archived (its turn
// rows are kept until then). A finished game's end is what archival records
// (assembleHistory): over, with the winner and the final scores the games row
// keeps.
func historyFromRows(row models.GetGameWithTurnsRow, entGame *entity.Game) (*macondopb.GameHistory, error) {
	if !row.Player0Uuid.Valid || !row.Player1Uuid.Valid {
		return nil, fmt.Errorf("a player is missing")
	}
	if len(row.LastKnownRacks) != xwordgame.MaxPlayers {
		return nil, fmt.Errorf("no last known racks")
	}
	events, err := xwordbridge.DecodeTurns(row.TurnEvents)
	if err != nil {
		return nil, err
	}
	players := []*macondopb.PlayerInfo{
		{Nickname: row.Player0Username.String, UserId: row.Player0Uuid.String,
			RealName: realName(row.Player0FirstName, row.Player0LastName, row.Player0BirthDate)},
		{Nickname: row.Player1Username.String, UserId: row.Player1Uuid.String,
			RealName: realName(row.Player1FirstName, row.Player1LastName, row.Player1BirthDate)},
	}
	h := historyHeader(entGame, players)
	h.Uid = row.Uuid.String
	h.Events = events
	h.LastKnownRacks = append([]string(nil), row.LastKnownRacks...)
	if entGame.GameEndReason != pb.GameEndReason_NONE {
		h.PlayState = macondopb.PlayState_GAME_OVER
		h.Winner = int32(entGame.WinnerIdx)
		h.FinalScores = finalScoresFromEvents(events, entGame.GameEndReason)
	}
	return h, nil
}

// finalScoresFromEvents is a finished game's final scores as ending it
// records them (AddFinalScoresToHistory): each player's score after their
// last event. An aborted or cancelled game records none.
func finalScoresFromEvents(events []*macondopb.GameEvent, reason pb.GameEndReason) []int32 {
	if reason == pb.GameEndReason_ABORTED || reason == pb.GameEndReason_CANCELLED {
		return nil
	}
	scores := make([]int32, xwordgame.MaxPlayers)
	for _, e := range events {
		if int(e.PlayerIndex) < len(scores) {
			scores[e.PlayerIndex] = e.Cumulative
		}
	}
	return scores
}

// realName is a player's real name as a game shows it: none for a child,
// as when the game is made (gameplay.InstantiateNewGame).
func realName(first, last, birthDate pgtype.Text) string {
	u := &entity.User{Profile: &entity.Profile{
		FirstName: first.String, LastName: last.String, BirthDate: birthDate.String}}
	return u.RealNameIfNotYouth()
}

// setLivePlayState sets a live game's play state from its position.
func setLivePlayState(h *macondopb.GameHistory, ref *entity.Referee) error {
	if ref == nil {
		return fmt.Errorf("no position")
	}
	switch ref.State.PlayState {
	case xwordgame.Playing:
		h.PlayState = macondopb.PlayState_PLAYING
	case xwordgame.WaitingForFinalPass:
		h.PlayState = macondopb.PlayState_WAITING_FOR_FINAL_PASS
	default:
		return fmt.Errorf("a live game's position is %v", ref.State.PlayState)
	}
	return nil
}

// liveHistoryDiff is how served differs from stored, the bytea's history, or
// "". The fields archival also normalizes (Version, IdAuth, Description:
// older histories were written without them) are not compared, and of the
// players only who they are and in what order: their names are as they are
// now, where the bytea keeps those the game was made with.
func liveHistoryDiff(served, stored *macondopb.GameHistory) string {
	norm := proto.Clone(stored).(*macondopb.GameHistory)
	norm.Version = served.Version
	norm.IdAuth = served.IdAuth
	norm.Description = served.Description
	b := proto.Clone(served).(*macondopb.GameHistory)
	for _, p := range append(norm.Players, b.Players...) {
		p.Nickname, p.RealName = "", ""
	}
	if proto.Equal(b, norm) {
		return ""
	}
	return cmp.Diff(norm, b, protocmp.Transform(), cmpopts.EquateEmpty())
}

var liveHistoryCheck struct {
	matched, mismatched, failed atomic.Int64
}

// checkLiveHistory compares the history a live game would be served with,
// built from its rows, with the bytea's, while the bytea is written, and says
// whether to serve it. A difference is logged as live-history-mismatch with
// the diff, and the game loads from the bytea; a bytea that can't be read
// leaves the rows' history served. The span says which
// (game.history.shadow).
func checkLiveHistory(ctx context.Context, gameID string, served *macondopb.GameHistory, bytea []byte) bool {
	logger := liveHistoryLogger(ctx)
	result := "match"
	stored := &macondopb.GameHistory{}
	if err := proto.Unmarshal(bytea, stored); err != nil {
		result = "error"
		liveHistoryCheck.failed.Add(1)
		logger.Warn().Err(err).Str("gameID", gameID).Msg("live-history-check-failed")
	} else if diff := liveHistoryDiff(served, stored); diff != "" {
		result = "mismatch"
		liveHistoryCheck.mismatched.Add(1)
		logger.Warn().Str("gameID", gameID).Str("diff", diff).Msg("live-history-mismatch")
	} else {
		liveHistoryCheck.matched.Add(1)
	}
	trace.SpanFromContext(ctx).SetAttributes(attribute.String("game.history.shadow", result))
	return result != "mismatch"
}

// liveHistoryFellBack counts a live game loaded from the bytea because no
// history could be built from its rows.
func liveHistoryFellBack(ctx context.Context, gameID string, err error) {
	liveHistoryCheck.failed.Add(1)
	liveHistoryLogger(ctx).Warn().Err(err).Str("gameID", gameID).Msg("live-history-from-bytea")
	trace.SpanFromContext(ctx).SetAttributes(attribute.String("game.history.shadow", "error"))
}

// liveHistoryLogger is the context's logger, or the global one when the
// context has none: some loads (background jobs) carry no logger, and
// zerolog.Ctx would then drop the line.
func liveHistoryLogger(ctx context.Context) *zerolog.Logger {
	if l := zerolog.Ctx(ctx); l.GetLevel() != zerolog.Disabled {
		return l
	}
	return &log.Logger
}

// LiveHistoryShadowCounts is how many live-game loads' histories, built from
// their rows, matched the bytea's, differed, or fell back to it (or had a
// bytea that couldn't be read), since the process started. Tests fail on any
// but the first.
func LiveHistoryShadowCounts() (matched, mismatched, failed int64) {
	return liveHistoryCheck.matched.Load(), liveHistoryCheck.mismatched.Load(), liveHistoryCheck.failed.Load()
}
