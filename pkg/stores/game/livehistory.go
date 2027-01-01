package game

import (
	"fmt"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/jackc/pgx/v5/pgtype"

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
// It is the only source for such a game: the history bytea is no longer
// read. It was checked against the bytea on every live load from 2026-12-21
// (#2484) until the bytea stopped being read, and never differed. A finished
// game with no turn rows (it ended before anyone moved) wasn't checked: it
// loaded from the bytea then, and now from its games row alone.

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
