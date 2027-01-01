// Package xwordbridge connects xwordgame to the way liwords stores and runs a
// game.
//
// liwords records a game as macondo's GameHistory: a header and an event log.
// xwordgame knows nothing of it -- it depends only on word-golib, so it can
// become a standalone module -- and this package is where the two meet:
//
//   - Rules from the names a game stores (rules.go).
//   - A position from the event log: ReplayHistory replays a whole history,
//     and StateFromTurns replays the game_turns rows of a live game
//     (replay.go, fromturns.go).
//   - Events from a move: MoveEvents, ChallengeEvents and the rest write what
//     xwordgame decided back into the history (emit.go, challenge.go).
//   - Moves from what a client or a bot sends (client.go, MoveFromEvent).
//   - Dealing, playing and committing moves on an entity.Game (game.go).
//
// It began as the bridge that compared xwordgame with macondo while liwords
// moved its games over; that comparison is gone, and the name is what is left
// of it.
package xwordbridge
