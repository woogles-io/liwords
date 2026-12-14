package gameplay

// xwordgame decides every move: it validates and plays it, and the move's
// events -- the same events macondo used to write -- go into the history,
// which is what the players are sent and what is stored.

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/rs/zerolog"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores"
	"github.com/woogles-io/liwords/pkg/xwordbridge"
	"github.com/woogles-io/liwords/pkg/xwordgame"
)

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

// commitReferee writes what xwordgame decided into the game.
func commitReferee(ctx context.Context, entGame *entity.Game, s *xwordgame.State, em *xwordbridge.Emitted) error {
	xwordbridge.Commit(entGame, s, em)
	return nil
}

type timeoutPassKey struct{}

// withTimeoutPass marks the pass liwords makes for a player who ran out of
// time after their opponent went out. xwordgame decides that with
// ApplyTimeout, which passes in that case.
func withTimeoutPass(ctx context.Context) context.Context {
	return context.WithValue(ctx, timeoutPassKey{}, true)
}

func isTimeoutPass(ctx context.Context) bool {
	b, _ := ctx.Value(timeoutPassKey{}).(bool)
	return b
}
