package entity

// The accessors that used to come from macondo's embedded game. They read the
// history and xwordgame's position, which the store keeps in step: every move
// xwordgame decides appends its events to the history and replaces the
// position (see gameplay.commitReferee).

import (
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/domino14/word-golib/tilemapping"
)

// History is the game's event log.
func (g *Game) History() *macondopb.GameHistory {
	return g.history
}

// SetHistory replaces the game's event log. Only the store, loading a game,
// and game creation call it.
func (g *Game) SetHistory(h *macondopb.GameHistory) {
	g.history = h
}

// SetStoredOnTurn records the games row's player_on_turn, for a game loaded
// without a position.
func (g *Game) SetStoredOnTurn(p int) {
	g.storedOnTurn = p
}

// Uid is the game's ID.
func (g *Game) Uid() string {
	return g.history.Uid
}

// Playing is the game's play state, as the history records it.
func (g *Game) Playing() macondopb.PlayState {
	return g.history.PlayState
}

// SetPlaying sets the history's play state. The position's is left alone: it
// is only ever set to GAME_OVER this way, after which nothing reads it to
// decide a move.
func (g *Game) SetPlaying(ps macondopb.PlayState) {
	g.history.PlayState = ps
}

// PlayerOnTurn is the index of the player whose turn it is.
func (g *Game) PlayerOnTurn() int {
	if g.Referee != nil {
		return int(g.Referee.State.OnTurn)
	}
	return g.storedOnTurn
}

// SetPlayerOnTurn sets whose turn it is.
func (g *Game) SetPlayerOnTurn(p int) {
	if g.Referee != nil {
		g.Referee.State.OnTurn = uint8(p)
		return
	}
	g.storedOnTurn = p
}

// PlayerIDOnTurn is the user ID of the player whose turn it is.
func (g *Game) PlayerIDOnTurn() string {
	return g.history.Players[g.PlayerOnTurn()].UserId
}

// NickOnTurn is the nickname of the player whose turn it is.
func (g *Game) NickOnTurn() string {
	return g.history.Players[g.PlayerOnTurn()].Nickname
}

// NumPlayers is always two.
func (g *Game) NumPlayers() int {
	return len(g.history.Players)
}

// PointsFor is player p's score.
func (g *Game) PointsFor(p int) int {
	if g.Referee != nil {
		return int(g.Referee.State.Scores[p])
	}
	return int(recordedScore(g.history, p))
}

// SetPointsFor sets player p's score.
func (g *Game) SetPointsFor(p, points int) {
	if g.Referee != nil {
		g.Referee.State.Scores[p] = int32(points)
	}
}

// RackLettersFor is player p's rack, in the letters players see.
func (g *Game) RackLettersFor(p int) string {
	if g.Referee != nil {
		alph := g.Referee.Rules.LetterDistribution.TileMapping()
		return tilemapping.MachineWord(g.Referee.State.Rack(p)).UserVisible(alph)
	}
	if p < len(g.history.LastKnownRacks) {
		return g.history.LastKnownRacks[p]
	}
	return ""
}

// ScorelessTurns is how many scoreless turns have been played in a row.
func (g *Game) ScorelessTurns() int {
	if g.Referee != nil {
		return int(g.Referee.State.ScorelessTurns)
	}
	return 0
}

// LexiconName is the lexicon the game is played in.
func (g *Game) LexiconName() string {
	if g.history.Lexicon != "" {
		return g.history.Lexicon
	}
	if g.GameReq != nil && g.GameReq.GameRequest != nil {
		return g.GameReq.Lexicon
	}
	return ""
}

// Alphabet is the game's tile mapping, nil without a position.
func (g *Game) Alphabet() *tilemapping.TileMapping {
	if g.Referee == nil {
		return nil
	}
	return g.Referee.Rules.LetterDistribution.TileMapping()
}

// LastEvent is the last event in the history, nil if there is none.
func (g *Game) LastEvent() *macondopb.GameEvent {
	evts := g.history.Events
	if len(evts) == 0 {
		return nil
	}
	return evts[len(evts)-1]
}

// recordedScore is player p's score as the history records it: the final
// score once there is one, otherwise the cumulative score of their last
// event.
func recordedScore(h *macondopb.GameHistory, p int) int32 {
	if p < len(h.FinalScores) {
		return h.FinalScores[p]
	}
	for i := len(h.Events) - 1; i >= 0; i-- {
		if int(h.Events[i].PlayerIndex) == p {
			return h.Events[i].Cumulative
		}
	}
	return 0
}

// AddFinalScoresToHistory records the players' scores as the history's final
// scores, and the winner by them, as macondo did for a game that ended other
// than by play (a timeout, a resignation): the caller then corrects the winner
// for a timeout or resignation.
func (g *Game) AddFinalScoresToHistory() {
	g.history.FinalScores = make([]int32, g.NumPlayers())
	for p := range g.history.FinalScores {
		g.history.FinalScores[p] = int32(g.PointsFor(p))
	}
	switch {
	case g.history.FinalScores[0] > g.history.FinalScores[1]:
		g.history.Winner = 0
	case g.history.FinalScores[0] < g.history.FinalScores[1]:
		g.history.Winner = 1
	default:
		g.history.Winner = -1
	}
}

// BagEmpty is whether the game's bag is empty, as its position says. A game
// without a position says it isn't.
func (g *Game) BagEmpty() bool {
	return g.Referee != nil && g.Referee.State != nil && g.Referee.State.TilesRemaining() == 0
}

// RacksSecret is whether a live game's racks are kept from its spectators:
// a correspondence or league game's, while its bag has tiles. A second
// account watching would otherwise show a player the opponent's rack. Once
// the bag is empty nothing is secret -- each player can tell the other's
// rack from the board, their own rack and the distribution -- so spectators
// see the racks, as in any other game.
func (g *Game) RacksSecret() bool {
	return (g.IsCorrespondence() || g.LeagueID != nil) && !g.BagEmpty()
}
