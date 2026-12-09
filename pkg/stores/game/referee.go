package game

// Loading xwordgame's position for a game it decides (XWORDGAME_REFEREE,
// docs/mikado/referee_phase2_plan.md).

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/rs/zerolog"

	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/pkg/xwordbridge"
	"github.com/woogles-io/liwords/pkg/xwordgame"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// refereeFor builds xwordgame's position for a live game it decides, from
// the game's turn rows -- read in the same statement as its games row -- or
// returns nil, and macondo decides this move as it always did.
//
// It serves only a position it can vouch for: one rebuilt from turn rows that
// account for every event in the history, and that agrees with the macondo
// game just rebuilt from the history, field by field (the comparison the load
// shadow has made on every load). Anything else -- rules that don't load,
// rows missing or torn, a disagreement -- is logged as referee-load-fallback
// with the reason.
func (s *DBStore) refereeFor(ctx context.Context, g models.Game, turnRows [][]byte,
	entGame *entity.Game) *entity.Referee {

	cfg, err := config.Ctx(ctx)
	if err != nil || entGame.GameEndReason != pb.GameEndReason_NONE ||
		!cfg.RefereeServes(entGame.IsCorrespondence()) {
		return nil
	}
	ref, why := s.buildReferee(g, turnRows, entGame)
	if ref == nil {
		refereeFallbacks.Add(1)
		zerolog.Ctx(ctx).Warn().Str("gameID", g.Uuid.String).Str("reason", why).
			Msg("referee-load-fallback")
	}
	return ref
}

var refereeFallbacks atomic.Int64

// RefereeFallbacks is how many loads of a game xwordgame was to decide fell
// back to macondo, since the process started.
func RefereeFallbacks() int64 { return refereeFallbacks.Load() }

func (s *DBStore) buildReferee(g models.Game, turnRows [][]byte, entGame *entity.Game) (*entity.Referee, string) {
	if len(g.LastKnownRacks) != xwordgame.MaxPlayers {
		return nil, "no last known racks"
	}
	hist := entGame.History()
	spec := xwordbridge.SpecFromHistory(hist)
	if spec.Lexicon == "" && entGame.GameReq != nil {
		spec.Lexicon = entGame.GameReq.Lexicon
	}
	rules, err := xwordbridge.RulesForLive(s.cfg.MacondoConfig(), spec)
	if err != nil {
		return nil, "rules: " + err.Error()
	}
	events, err := xwordbridge.DecodeTurns(turnRows)
	if err != nil {
		return nil, "decoding turns: " + err.Error()
	}
	if len(events) != len(hist.Events) {
		// Expected for games already under way when dual-write began, and
		// for a read landing between the two commits of a move.
		return nil, fmt.Sprintf("%d turn rows for %d events", len(events), len(hist.Events))
	}
	if xwordbridge.HasTerminalEvent(events) {
		return nil, "terminal event in the turns of a live game"
	}
	res, err := xwordbridge.StateFromTurns(xwordbridge.TurnsInput{
		Events:         events,
		LastKnownRacks: append([]string(nil), g.LastKnownRacks...),
		GameEnded:      false,
	}, rules, nil)
	if err != nil {
		return nil, "rebuilding from turns: " + err.Error()
	}
	served, err := xwordbridge.StateFromGame(&entGame.Game)
	if err != nil {
		return nil, "reading macondo's position: " + err.Error()
	}
	if divs := xwordbridge.DivergencesVsReconstruction(res.State, served,
		xwordbridge.ReconstructionOpts{
			LastEvent:         xwordbridge.LastMeaningfulEvent(events),
			PlayStateReliable: true,
		}); len(divs) > 0 {
		parts := make([]string, len(divs))
		for i, d := range divs {
			parts[i] = d.String()
		}
		return nil, "disagrees with macondo: " + strings.Join(parts, "; ")
	}
	return &entity.Referee{State: res.State, Rules: rules}, ""
}
