package game

// Building xwordgame's position for a loaded game.

import (
	"context"
	"fmt"

	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/rs/zerolog"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/pkg/xwordbridge"
	"github.com/woogles-io/liwords/pkg/xwordgame"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// buildPosition sets entGame.Referee, xwordgame's position and the game's
// rules, for a game whose history is loaded.
//
// A live game's position comes from its turn rows, read in the same statement
// as its games row, when they account for every event in the history;
// otherwise from replaying the history, which holds the same events. A live
// game whose position can't be built at all can't be played, and is an error.
//
// A finished game's comes from replaying its history. If that fails the game
// is still served for reading, with no position: the accessors on
// entity.Game fall back to what the history records.
func (s *DBStore) buildPosition(ctx context.Context, row models.GetGameWithTurnsRow,
	entGame *entity.Game) error {

	log := zerolog.Ctx(ctx)
	span := trace.SpanFromContext(ctx)
	hist := entGame.History()
	spec := specFor(hist, entGame.GameReq)

	if entGame.GameEndReason != pb.GameEndReason_NONE {
		rules, err := xwordbridge.RulesFor(s.cfg.MacondoConfig(), spec)
		if err == nil {
			var res *xwordbridge.ReplayResult
			res, err = xwordbridge.ReplayHistory(hist, rules, nil)
			if err == nil {
				entGame.Referee = &entity.Referee{State: res.State, Rules: rules}
				span.SetAttributes(attribute.String("game.position.source", "history"))
				return nil
			}
		}
		log.Warn().Err(err).Str("gameID", row.Uuid.String).Msg("finished-game-replay-failed")
		span.SetAttributes(attribute.String("game.position.source", "none"))
		return nil
	}

	rules, err := xwordbridge.RulesForLive(s.cfg.MacondoConfig(), spec)
	if err != nil {
		return fmt.Errorf("game %s: rules: %w", row.Uuid.String, err)
	}
	st, why := fromTurnRows(row, hist, rules)
	source := "turns"
	if st == nil {
		// Never seen in production since every live game has had turn rows
		// (checked 2026-12-13), so it is logged: it means rows went missing.
		log.Warn().Str("gameID", row.Uuid.String).Str("reason", why).Msg("game-position-from-history")
		res, err := xwordbridge.ReplayHistory(hist, rules, nil)
		if err != nil {
			return fmt.Errorf("game %s: no position (turn rows: %s; history: %w)", row.Uuid.String, why, err)
		}
		st, source = res.State, "history"
	}
	span.SetAttributes(attribute.String("game.position.source", source))
	entGame.Referee = &entity.Referee{State: st, Rules: rules}
	return nil
}

// fromTurnRows rebuilds a live game's position from its turn rows, or says
// why it can't.
func fromTurnRows(row models.GetGameWithTurnsRow, hist *macondopb.GameHistory,
	rules *xwordgame.Rules) (*xwordgame.State, string) {

	if len(row.LastKnownRacks) != xwordgame.MaxPlayers {
		return nil, "no last known racks"
	}
	events, err := xwordbridge.DecodeTurns(row.TurnEvents)
	if err != nil {
		return nil, "decoding turns: " + err.Error()
	}
	if len(events) != len(hist.Events) {
		return nil, fmt.Sprintf("%d turn rows for %d events", len(events), len(hist.Events))
	}
	if xwordbridge.HasTerminalEvent(events) {
		return nil, "terminal event in the turns of a live game"
	}
	res, err := xwordbridge.StateFromTurns(xwordbridge.TurnsInput{
		Events:         events,
		LastKnownRacks: append([]string(nil), row.LastKnownRacks...),
	}, rules, nil)
	if err != nil {
		return nil, "rebuilding from turns: " + err.Error()
	}
	return res.State, ""
}

// specFor is a game's rules by name: from its history, then its request for
// what a history from before a field existed leaves out, then macondo's
// defaults.
func specFor(hist *macondopb.GameHistory, req *entity.GameRequest) xwordbridge.RulesSpec {
	spec := xwordbridge.RulesSpec{
		Lexicon:            hist.Lexicon,
		BoardLayout:        hist.BoardLayout,
		LetterDistribution: hist.LetterDistribution,
		Variant:            hist.Variant,
		ChallengeRule:      hist.ChallengeRule,
	}
	if req != nil && req.GameRequest != nil {
		if spec.Lexicon == "" {
			spec.Lexicon = req.Lexicon
		}
		if r := req.Rules; r != nil {
			if spec.BoardLayout == "" {
				spec.BoardLayout = r.BoardLayoutName
			}
			if spec.LetterDistribution == "" {
				spec.LetterDistribution = r.LetterDistributionName
			}
			if spec.Variant == "" {
				spec.Variant = r.VariantName
			}
		}
	}
	return spec.Defaults()
}
