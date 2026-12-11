package gameplay

// xwordgame deciding and serving a game's moves (XWORDGAME_REFEREE). Phase 2
// of docs/mikado/referee_phase2_plan.md.
//
// The store sets entity.Game.Referee on load when xwordgame decides the game
// and its position agrees with macondo's. Then xwordgame validates and plays
// each move, writes the move's events into the history -- the same events
// macondo would have written, which the phase 1 shadow checked on real
// traffic -- and macondo's game is rebuilt from that history, so everything
// after the decision (events to clients, turn rows, endings) runs unchanged.

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/rs/zerolog"

	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores"
	gamestore "github.com/woogles-io/liwords/pkg/stores/game"
	"github.com/woogles-io/liwords/pkg/xwordbridge"
	"github.com/woogles-io/liwords/pkg/xwordgame"
)

// refereeDivergences counts moves after which macondo's copy, rebuilt from
// the events xwordgame wrote, disagreed with xwordgame's position.
var refereeDivergences atomic.Int64

// refereeDecisions counts the moves and challenges xwordgame decided and
// served, by kind (refereeKind).
var refereeDecisions sync.Map // string -> *atomic.Int64

func countRefereeDecision(kind string) {
	n, _ := refereeDecisions.LoadOrStore(kind, new(atomic.Int64))
	n.(*atomic.Int64).Add(1)
}

// refereeKind names a decision for the counts: the move's type, a challenge's
// rule, or a timeout's pass.
func refereeKind(m *xwordgame.Move, timeout bool) string {
	if timeout {
		return "timeout-pass"
	}
	return m.Type.String()
}

// playRefereeMove decides a tile play, pass or exchange with xwordgame. A
// pass liwords makes for a player out of time after the opponent went out is
// decided as a timeout (withTimeoutPass).
func playRefereeMove(ctx context.Context, entGame *entity.Game, stores *stores.Stores,
	userID string, onTurn, timeRemaining int, m *xwordgame.Move) error {

	log := zerolog.Ctx(ctx)
	ref := entGame.Referee
	alph := ref.Rules.LetterDistribution.TileMapping()

	before := ref.State
	s := before.Clone()
	var res *xwordgame.ApplyResult
	var err error
	if m.Type == xwordgame.MoveTypePass && isTimeoutPass(ctx) {
		res, err = s.ApplyTimeout(ref.Rules, int(s.OnTurn))
	} else {
		res, err = s.ApplyMove(ref.Rules, nil, m)
	}
	if err != nil {
		var iwe *xwordgame.InvalidWordsError
		if errors.As(err, &iwe) {
			// Every word the play formed, valid and invalid, as the macondo
			// path logs them; the error returned to the client is the
			// refusal itself.
			words := iwe.Visible
			if formed, fwErr := before.FormedWords(m); fwErr == nil {
				words = make([]string, len(formed))
				for i, w := range formed {
					words[i] = w.UserVisible(alph)
				}
			}
			log.Info().Str("gameID", entGame.GameID()).Str("userID", userID).
				Strs("words", words).Err(err).Msg("invalid-word-play")
		}
		return err
	}

	// Register time before the move goes into the history, as the macondo
	// path does, so the turn doesn't switch first.
	entGame.RecordTimeOfMove(onTurn)
	oldTurnLength := len(entGame.History().Events)
	em, err := xwordbridge.MoveEvents(before, s, m, res, alph, int32(timeRemaining))
	if err != nil {
		return err
	}
	if err := commitReferee(ctx, entGame, s, em); err != nil {
		return err
	}
	countRefereeDecision(refereeKind(m, m.Type == xwordgame.MoveTypePass && isTimeoutPass(ctx)))
	return afterMove(ctx, entGame, stores, userID, onTurn, oldTurnLength)
}

// refereeChallenge decides a challenge of the last play with xwordgame. It
// returns whether the play stood, and the tiles that went back to the bag if
// it came off, as ChallengeEvent and calculateReturnedTiles do.
func refereeChallenge(ctx context.Context, entGame *entity.Game, timeRemaining int) (bool, string, error) {
	ref := entGame.Referee
	alph := ref.Rules.LetterDistribution.TileMapping()
	hist := entGame.History()
	play := hist.Events[len(hist.Events)-1]

	prev, err := xwordbridge.PositionBeforeLastPlay(hist, ref.Rules, ref.State)
	if err != nil {
		return false, "", err
	}
	before := ref.State
	s := before.Clone()
	out, err := s.AdjudicateChallenge(xwordgame.ChallengeParams{Rules: ref.Rules, Prev: prev})
	if err != nil {
		return false, "", err
	}
	returned := ""
	if out.PhonyReturned {
		pm, err := xwordbridge.MoveFromEvent(prev, play, alph)
		if err != nil {
			return false, "", err
		}
		returned = xwordbridge.ReturnedTiles(prev, before, int(out.Challengee), pm, alph)
	}
	em := xwordbridge.ChallengeEvents(before, s, play, out, alph, int32(timeRemaining))
	if err := commitReferee(ctx, entGame, s, em); err != nil {
		return false, "", err
	}
	kind := "challenge/" + ref.Rules.ChallengeRule.String()
	if out.PhonyReturned {
		kind += "/phony"
	}
	countRefereeDecision(kind)
	return out.PlayLegal, returned, nil
}

// commitReferee writes what xwordgame decided into the game: the events and
// history fields, xwordgame's new position, and macondo's copy rebuilt from
// the history. It then checks the copy against xwordgame's position.
func commitReferee(ctx context.Context, entGame *entity.Game, s *xwordgame.State, em *xwordbridge.Emitted) error {
	hist := entGame.History()
	hist.Events = append(hist.Events, em.Events...)
	if p := em.LastKnownRackPlayer; p >= 0 && p < len(hist.LastKnownRacks) {
		hist.LastKnownRacks[p] = em.LastKnownRack
	}
	hist.PlayState = em.PlayState
	if em.FinalScores != nil {
		hist.FinalScores = em.FinalScores
		hist.Winner = em.Winner
	}
	entGame.Referee.State = s

	cfg, err := config.Ctx(ctx)
	if err != nil {
		return err
	}
	if err := gamestore.RebuildMacondo(ctx, cfg, entGame); err != nil {
		return err
	}
	// Once a game is over, a rebuild gets two fields wrong that a game played
	// live gets right: it passes the turn after every event, the end-rack ones
	// included, and counts a final pass as scoreless. Whose turn it is still
	// matters then -- handleChallenge charges the challenger's clock by it --
	// so take both from xwordgame, which keeps them as live play does.
	entGame.SetPlayerOnTurn(int(s.OnTurn))
	entGame.SetScorelessTurns(int(s.ScorelessTurns))
	checkServedCopy(ctx, entGame)
	return nil
}

// checkServedCopy compares macondo's copy, which is what the players are sent,
// with xwordgame's position, and logs any disagreement as
// referee-serve-divergence. Nothing is undone: both were built from the same
// events, so a divergence is a rebuild bug to find, not a bad move.
func checkServedCopy(ctx context.Context, entGame *entity.Game) {
	served, err := xwordbridge.StateFromGame(&entGame.Game)
	if err != nil {
		zerolog.Ctx(ctx).Error().Err(err).Str("gameID", entGame.GameID()).Msg("referee-serve-divergence")
		refereeDivergences.Add(1)
		return
	}
	divs := xwordbridge.DivergencesVsReconstruction(entGame.Referee.State, served,
		xwordbridge.ReconstructionOpts{
			LastEvent:         xwordbridge.LastMeaningfulEvent(entGame.History().Events),
			PlayStateReliable: true,
		})
	if len(divs) == 0 {
		return
	}
	refereeDivergences.Add(1)
	parts := make([]string, len(divs))
	for i, d := range divs {
		parts[i] = d.String()
	}
	zerolog.Ctx(ctx).Error().Str("gameID", entGame.GameID()).Strs("diffs", parts).
		Msg("referee-serve-divergence")
}
