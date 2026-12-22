package xwordbridge

// Turning xwordgame's results into the GameEvents liwords stores.
//
// Every event in game_turns, every S3 archive and every client's view of a
// game is a macondo GameEvent, and these are the events xwordgame's moves are
// written as. They are the events macondo wrote, field for field -- the phase 1
// shadow checked that on live traffic -- so a history means the same thing
// whichever engine decided its moves.
//
// The emitter reads the position before and after the move, because events
// carry running totals and racks at points in between. When the move drew
// tiles, "after" must hold the racks the game will actually continue with.

import (
	"fmt"
	"strconv"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/domino14/word-golib/tilemapping"

	"github.com/woogles-io/liwords/pkg/xwordgame"
)

// Emitted is what a move adds to a game's history: its events, in order, and
// the history-level fields it changes.
type Emitted struct {
	Events []*macondopb.GameEvent

	// LastKnownRack is the mover's rack after a play or an exchange, which
	// the history keeps as LastKnownRacks[LastKnownRackPlayer]; -1 when the
	// move does not set it.
	LastKnownRackPlayer int
	LastKnownRack       string

	PlayState macondopb.PlayState
	// FinalScores and Winner are set when the game ended: Winner is the
	// higher score, or -1 for a tie, unless the ending decided it.
	FinalScores []int32
	Winner      int32
}

// MoveEvents is what macondo writes for a tile play, pass or exchange that
// moved the game from before to after with result res.
func MoveEvents(before, after *xwordgame.State, m *xwordgame.Move, res *xwordgame.ApplyResult,
	alph *tilemapping.TileMapping, millis int32) (*Emitted, error) {

	p := int(before.OnTurn)
	out := &Emitted{LastKnownRackPlayer: -1, PlayState: playStateToMacondo(after.PlayState)}
	evt := &macondopb.GameEvent{
		PlayerIndex:     uint32(p),
		Cumulative:      before.Scores[p] + res.Score,
		Rack:            rackString(before, p, alph),
		MillisRemaining: millis,
	}

	switch m.Type {
	case xwordgame.MoveTypePlay:
		evt.Type = macondopb.GameEvent_TILE_PLACEMENT_MOVE
		evt.Position = BoardCoords(m.Row, m.Col, m.Vertical)
		evt.PlayedTiles = m.Tiles.UserVisiblePlayedTiles(alph)
		evt.Score = res.Score
		evt.IsBingo = res.Bingo
		evt.NumTilesFromRack = uint32(m.TilesPlayed())
		evt.Row, evt.Column = int32(m.Row), int32(m.Col)
		evt.Direction = macondopb.GameEvent_HORIZONTAL
		if m.Vertical {
			evt.Direction = macondopb.GameEvent_VERTICAL
		}
		evt.WordsFormed = visibleWords(res.WordsFormed, alph)
		out.LastKnownRackPlayer, out.LastKnownRack = p, rackString(after, p, alph)

	case xwordgame.MoveTypePass:
		evt.Type = macondopb.GameEvent_PASS

	case xwordgame.MoveTypeExchange:
		evt.Type = macondopb.GameEvent_EXCHANGE
		evt.Exchanged = m.Tiles.UserVisible(alph)
		evt.NumTilesFromRack = uint32(len(m.Tiles))
		out.LastKnownRackPlayer, out.LastKnownRack = p, rackString(after, p, alph)

	default:
		return nil, fmt.Errorf("xwordbridge: %s is not a move MoveEvents writes", m.Type)
	}
	out.Events = append(out.Events, evt)
	scores := before.Scores
	scores[p] += res.Score
	out.Events = append(out.Events, endingEvents(scores, after, p,
		res.EndRackBonusPlayer, res.EndRackBonus, res.EndRackTransferred, res.ScorelessPenalties, alph)...)
	if res.GameOver {
		out.setFinal(after, res.Winner)
	}
	return out, nil
}

// endingEvents are the end-of-game adjustments a move triggered, in the order
// macondo writes them: the rack bonus to the player who went out, and what the
// other player lost for that rack if the rules transfer it; or a rack penalty
// for each player, the mover first. score is each player's total
// before the adjustments.
func endingEvents(score [xwordgame.MaxPlayers]int32, after *xwordgame.State, mover int,
	bonusPlayer int8, bonus int32, transferred bool, penalties *[xwordgame.MaxPlayers]int32,
	alph *tilemapping.TileMapping) []*macondopb.GameEvent {

	var evts []*macondopb.GameEvent
	if bonusPlayer >= 0 {
		b := int(bonusPlayer)
		evts = append(evts, &macondopb.GameEvent{
			Type:          macondopb.GameEvent_END_RACK_PTS,
			PlayerIndex:   uint32(b),
			Cumulative:    score[b] + bonus,
			Rack:          rackString(after, 1-b, alph),
			EndRackPoints: bonus,
		})
		if transferred {
			evts = append(evts, &macondopb.GameEvent{
				Type:        macondopb.GameEvent_END_RACK_PENALTY,
				PlayerIndex: uint32(1 - b),
				Cumulative:  score[1-b] - bonus,
				Rack:        rackString(after, 1-b, alph),
				LostScore:   bonus,
			})
		}
	}
	if penalties != nil {
		for _, q := range []int{mover, 1 - mover} {
			evts = append(evts, &macondopb.GameEvent{
				Type:        macondopb.GameEvent_END_RACK_PENALTY,
				PlayerIndex: uint32(q),
				Cumulative:  score[q] - penalties[q],
				Rack:        rackString(after, q, alph),
				LostScore:   penalties[q],
			})
		}
	}
	return evts
}

// ChallengeEvents is what macondo writes when a challenge of play -- the
// challenged play's event, as written -- moved the game from before to after
// with outcome out. millis is the challenger's time remaining.
//
//   - Under the triple rule the challenge ends the game: a phony comes off the
//     board, and the winner is whoever was right.
//   - Otherwise a phony comes off the board (PHONY_TILES_RETURNED), which is a
//     scoreless turn for the challenger and can end the game on six of them.
//   - A wrong challenge costs the challenger their turn under the double rule
//     (UNSUCCESSFUL_CHALLENGE_TURN_LOSS), and otherwise pays the challengee a
//     bonus (CHALLENGE_BONUS, including the single rule's zero).
//   - If the challengee had gone out, a wrong challenge ends the game with
//     their rack bonus.
func ChallengeEvents(before, after *xwordgame.State, play *macondopb.GameEvent,
	out *xwordgame.ChallengeOutcome, alph *tilemapping.TileMapping, millis int32) *Emitted {

	em := &Emitted{LastKnownRackPlayer: -1, PlayState: playStateToMacondo(after.PlayState)}
	challenger, challengee := int(out.Challenger), int(out.Challengee)

	if out.PhonyReturned {
		em.Events = append(em.Events, &macondopb.GameEvent{
			Type:            macondopb.GameEvent_PHONY_TILES_RETURNED,
			PlayerIndex:     play.PlayerIndex,
			LostScore:       play.Score,
			Cumulative:      play.Cumulative - play.Score,
			Rack:            play.Rack,
			PlayedTiles:     play.PlayedTiles,
			MillisRemaining: millis,
		})
		em.LastKnownRackPlayer, em.LastKnownRack = challengee, play.Rack
	}
	switch {
	case out.TripleChallenge:
		// Nothing more is written: the challenge itself decided the game.
	case out.TurnLoss:
		em.Events = append(em.Events, &macondopb.GameEvent{
			Type:            macondopb.GameEvent_UNSUCCESSFUL_CHALLENGE_TURN_LOSS,
			PlayerIndex:     uint32(challenger),
			Cumulative:      before.Scores[challenger],
			Rack:            rackString(before, challenger, alph),
			MillisRemaining: millis,
		})
	case out.PlayLegal:
		em.Events = append(em.Events, &macondopb.GameEvent{
			Type:            macondopb.GameEvent_CHALLENGE_BONUS,
			PlayerIndex:     play.PlayerIndex,
			Rack:            rackString(before, challengee, alph),
			Bonus:           out.BonusPoints,
			Cumulative:      play.Cumulative + out.BonusPoints,
			MillisRemaining: millis,
		})
	}

	// The scores the ending adjustments start from: where the challenge left
	// them, before any.
	scores := after.Scores
	if out.EndRackBonusPlayer >= 0 {
		scores[out.EndRackBonusPlayer] -= out.EndRackBonus
		if out.EndRackTransferred {
			scores[1-out.EndRackBonusPlayer] += out.EndRackBonus
		}
	}
	if out.ScorelessPenalties != nil {
		for q := range scores {
			scores[q] += out.ScorelessPenalties[q]
		}
	}
	em.Events = append(em.Events, endingEvents(scores, after, challenger,
		out.EndRackBonusPlayer, out.EndRackBonus, out.EndRackTransferred, out.ScorelessPenalties, alph)...)
	if out.GameOver {
		em.setFinal(after, out.Winner)
	}
	return em
}

// TimePenaltyEvent is the TIME_PENALTY event liwords writes when a game ends
// with player over time, after xwordgame's ApplyTimePenalty took points off
// their score: after is the position with the penalty applied, and millis is
// how far over they went (negative).
func TimePenaltyEvent(after *xwordgame.State, player int, points int32, millis int32,
	alph *tilemapping.TileMapping) *macondopb.GameEvent {
	return &macondopb.GameEvent{
		Type:            macondopb.GameEvent_TIME_PENALTY,
		PlayerIndex:     uint32(player),
		Rack:            rackString(after, player, alph),
		LostScore:       points,
		Cumulative:      after.Scores[player],
		MillisRemaining: millis,
	}
}

// FinalResult is a finished game's final scores and winner, as the history
// records them once every adjustment, time penalties included, is in. decided
// is the winner the ending chose -- the opponent of a player who timed out,
// say -- or -1 to let the scores decide (-1 again for a tie).
func FinalResult(after *xwordgame.State, decided int8) (scores []int32, winner int32) {
	e := &Emitted{}
	e.setFinal(after, decided)
	return e.FinalScores, e.Winner
}

// setFinal records a finished game's scores and winner. decided is the winner
// the ending chose, or -1 to let the scores decide.
func (e *Emitted) setFinal(after *xwordgame.State, decided int8) {
	e.FinalScores = []int32{after.Scores[0], after.Scores[1]}
	switch {
	case decided >= 0:
		e.Winner = int32(decided)
	case after.Scores[0] > after.Scores[1]:
		e.Winner = 0
	case after.Scores[0] < after.Scores[1]:
		e.Winner = 1
	default:
		e.Winner = -1
	}
}

// BoardCoords writes coordinates as macondo and the client do: "8H" for a
// play across from row 8, column H; "H8" for a play down. The inverse of
// ParseCoords.
func BoardCoords(row, col int, vertical bool) string {
	r, c := strconv.Itoa(row+1), string(rune('A'+col))
	if vertical {
		return c + r
	}
	return r + c
}

func rackString(s *xwordgame.State, p int, alph *tilemapping.TileMapping) string {
	return tilemapping.MachineWord(s.Rack(p)).UserVisible(alph)
}

func visibleWords(words []tilemapping.MachineWord, alph *tilemapping.TileMapping) []string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = w.UserVisible(alph)
	}
	return out
}

func playStateToMacondo(ps xwordgame.PlayState) macondopb.PlayState {
	switch ps {
	case xwordgame.WaitingForFinalPass:
		return macondopb.PlayState_WAITING_FOR_FINAL_PASS
	case xwordgame.GameOver:
		return macondopb.PlayState_GAME_OVER
	}
	return macondopb.PlayState_PLAYING
}
