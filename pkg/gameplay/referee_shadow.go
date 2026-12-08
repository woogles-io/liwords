package gameplay

// The referee shadow (SHADOW_REFEREE): xwordgame decides every move macondo
// decides, and every disagreement is logged. Phase 1 of
// docs/mikado/referee_phase1_plan.md. Nothing it decides is served.
//
// Each hook captures, on the move's own goroutine and under the game's lock,
// copies of everything the comparison needs -- the position before, what was
// asked, and what macondo then did -- and hands them to a background
// goroutine. The comparison never touches the live game, and a panic in it is
// recovered (safego).
//
// What is compared, for each move:
//   - whether the client's move parses to the move macondo made;
//   - whether both engines accept or both reject it;
//   - the position after it, once xwordgame holds the tiles macondo drew
//     (compare around the draw, xwordbridge.AdoptDraw);
//   - every event macondo wrote, field for field, and the history's play
//     state, last known rack, final scores and winner.
//
// Challenges, timeouts, resignations, time penalties and the final result are
// compared the same way. Endings decided by the server rather than the rules
// (aborted, adjudicated, cancelled games) are counted as skipped.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	macondoconfig "github.com/domino14/macondo/config"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/domino14/macondo/move"
	"github.com/domino14/word-golib/tilemapping"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"google.golang.org/protobuf/proto"

	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/safego"
	"github.com/woogles-io/liwords/pkg/xwordbridge"
	"github.com/woogles-io/liwords/pkg/xwordgame"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// refShadow is one comparison: the copies captured on the move's goroutine.
type refShadow struct {
	ctx    context.Context
	gameID string
	mcfg   *macondoconfig.Config
	spec   xwordbridge.RulesSpec
	kind   string

	before *xwordgame.State
	// move is what macondo was asked to play, nil if the client's move did
	// not parse; client is what the client sent, nil for a bot.
	move   *xwordgame.Move
	client *pb.ClientGameplayEvent
	millis int32
	// timeoutPass is a pass liwords made for a player out of time.
	timeoutPass bool

	// What macondo did.
	theirErr    error
	theirEvents []*macondopb.GameEvent
	theirAfter  *xwordgame.State
	theirHist   histFields

	// Challenges: the history before it, and what the client was told.
	hist          *macondopb.GameHistory
	theirValid    bool
	theirReturned string

	// Endings.
	endReason pb.GameEndReason
	loser     int
	decided   int8
}

// histFields are the history-level fields a move can change.
type histFields struct {
	playState      macondopb.PlayState
	lastKnownRacks []string
	finalScores    []int32
	winner         int32
}

func histFieldsOf(h *macondopb.GameHistory) histFields {
	return histFields{
		playState:      h.PlayState,
		lastKnownRacks: slices.Clone(h.LastKnownRacks),
		finalScores:    slices.Clone(h.FinalScores),
		winner:         h.Winner,
	}
}

func cloneEvents(evts []*macondopb.GameEvent) []*macondopb.GameEvent {
	out := make([]*macondopb.GameEvent, len(evts))
	for i, e := range evts {
		out[i] = proto.Clone(e).(*macondopb.GameEvent)
	}
	return out
}

type clientEventKey struct{}

// withClientEvent carries the move a client sent to PlayMove, so the shadow
// can check that it parses to the move macondo made. Bots' moves have none.
func withClientEvent(ctx context.Context, cge *pb.ClientGameplayEvent) context.Context {
	return context.WithValue(ctx, clientEventKey{}, cge)
}

func clientEventFrom(ctx context.Context) *pb.ClientGameplayEvent {
	cge, _ := ctx.Value(clientEventKey{}).(*pb.ClientGameplayEvent)
	return cge
}

type timeoutPassKey struct{}

// withTimeoutPass marks the pass liwords makes for a player who ran out of
// time after their opponent went out. xwordgame decides that with
// ApplyTimeout, which passes in that case, so the shadow asks it that way.
func withTimeoutPass(ctx context.Context) context.Context {
	return context.WithValue(ctx, timeoutPassKey{}, true)
}

func isTimeoutPass(ctx context.Context) bool {
	b, _ := ctx.Value(timeoutPassKey{}).(bool)
	return b
}

// newRefShadow starts a comparison for g, or returns nil when the shadow is
// off or the position can't be read.
func newRefShadow(ctx context.Context, g *entity.Game, kind string) *refShadow {
	cfg, err := config.Ctx(ctx)
	if err != nil || !cfg.ShadowReferee {
		return nil
	}
	// When xwordgame decides the game, macondo decides nothing to compare a
	// move or challenge against. Endings are liwords code either way.
	if g.Referee != nil && kind != "ending" {
		return nil
	}
	before, err := xwordbridge.StateFromGame(&g.Game)
	if err != nil {
		refCounts.add(kind, g.ChallengeRule(), xwordbridge.SpecFromHistory(g.History()).Variant, outcomeSkipped)
		return nil
	}
	l := zerolog.Ctx(ctx).With().Str("gameID", g.GameID()).Logger()
	return &refShadow{
		ctx:    l.WithContext(context.WithoutCancel(ctx)),
		gameID: g.GameID(),
		mcfg:   cfg.MacondoConfig(),
		spec:   xwordbridge.SpecFromHistory(g.History()),
		kind:   kind,
		before: before,
	}
}

func moveKind(m *move.Move) string {
	switch m.Action() {
	case move.MoveTypePlay:
		return "play"
	case move.MoveTypeExchange:
		return "exchange"
	case move.MoveTypePass:
		return "pass"
	case move.MoveTypeChallenge:
		return "challenge"
	}
	return "other"
}

// beginMoveShadow captures a move before macondo decides it.
func beginMoveShadow(ctx context.Context, g *entity.Game, m *move.Move, millis int) *refShadow {
	sh := newRefShadow(ctx, g, moveKind(m))
	if sh == nil {
		return nil
	}
	sh.millis = int32(millis)
	sh.client = clientEventFrom(ctx)
	if m.Action() == move.MoveTypePass && isTimeoutPass(ctx) {
		sh.timeoutPass = true
		sh.kind = "timeout-pass"
	}
	xm, err := xwordbridge.MoveFromMacondo(m)
	if err != nil {
		sh.count(outcomeSkipped)
		return nil
	}
	sh.move = xm
	return sh
}

// shadowUnparsedMove compares a client move macondo refused to parse: we must
// refuse it too, at parsing or after.
func shadowUnparsedMove(ctx context.Context, g *entity.Game, cge *pb.ClientGameplayEvent, err error) {
	kind := strings.ToLower(cge.Type.String())
	if cge.Type == pb.ClientGameplayEvent_TILE_PLACEMENT {
		kind = "play"
	}
	sh := newRefShadow(ctx, g, kind)
	if sh == nil {
		return
	}
	sh.client = cge
	sh.theirErr = err
	sh.spawn(sh.compareMove)
}

// rejected finishes a move macondo refused.
func (sh *refShadow) rejected(err error) {
	if sh == nil {
		return
	}
	sh.theirErr = err
	sh.spawn(sh.compareMove)
}

// played finishes a move macondo made, whose events start at firstEvent.
func (sh *refShadow) played(g *entity.Game, firstEvent int) {
	if sh == nil {
		return
	}
	if !sh.captureAfter(g, firstEvent) {
		return
	}
	sh.spawn(sh.compareMove)
}

func (sh *refShadow) captureAfter(g *entity.Game, firstEvent int) bool {
	after, err := xwordbridge.StateFromGame(&g.Game)
	if err != nil {
		sh.count(outcomeSkipped)
		return false
	}
	sh.theirAfter = after
	sh.theirEvents = cloneEvents(g.History().Events[firstEvent:])
	sh.theirHist = histFieldsOf(g.History())
	return true
}

// refShadowInFlight counts comparisons still running, so tests can wait for
// them.
var refShadowInFlight sync.WaitGroup

func (sh *refShadow) spawn(f func()) {
	refShadowInFlight.Add(1)
	safego.Go(sh.ctx, "referee-shadow", func() {
		defer refShadowInFlight.Done()
		f()
	}, func(any) { sh.count(outcomeErrored) })
}

func (sh *refShadow) rules() (*xwordgame.Rules, bool) {
	r, err := xwordbridge.RulesForLive(sh.mcfg, sh.spec)
	if err != nil {
		zerolog.Ctx(sh.ctx).Warn().Err(err).Str("kind", sh.kind).Msg("referee-shadow-no-rules")
		sh.count(outcomeSkipped)
		return nil, false
	}
	return r, true
}

// compareMove decides a tile play, pass or exchange with xwordgame and
// compares everything macondo did.
func (sh *refShadow) compareMove() {
	r, ok := sh.rules()
	if !ok {
		return
	}
	alph := r.LetterDistribution.TileMapping()
	var diffs []string

	m := sh.move
	var ourErr error
	if sh.client != nil {
		parsed, err := xwordbridge.MoveFromClient(sh.before, sh.client, alph)
		switch {
		case err != nil && m != nil:
			diffs = append(diffs, fmt.Sprintf("parse: macondo parsed the client's move, ours failed: %v", err))
		case err == nil && m != nil && !sameMove(parsed, m):
			diffs = append(diffs, fmt.Sprintf("parse: ours %+v, macondo %+v", *parsed, *m))
		}
		if m == nil {
			m, ourErr = parsed, err
		}
	}

	s := sh.before.Clone()
	var res *xwordgame.ApplyResult
	switch {
	case ourErr != nil:
	case sh.timeoutPass:
		res, ourErr = s.ApplyTimeout(r, int(s.OnTurn))
	default:
		res, ourErr = s.ApplyMove(r, nil, m)
	}
	if (ourErr == nil) != (sh.theirErr == nil) {
		diffs = append(diffs, fmt.Sprintf("decision: ours %v, macondo %v", errOrOK(ourErr), errOrOK(sh.theirErr)))
		sh.report(diffs)
		return
	}
	if ourErr != nil {
		sh.report(diffs) // both refused
		return
	}

	theirRacks := [xwordgame.MaxPlayers][]tilemapping.MachineLetter{sh.theirAfter.Rack(0), sh.theirAfter.Rack(1)}
	if err := xwordbridge.AdoptDraw(s, theirRacks, res, r.LetterDistribution); err != nil {
		diffs = append(diffs, "draw: "+err.Error())
		sh.report(diffs)
		return
	}
	diffs = append(diffs, stateDiffs(s, sh.theirAfter)...)

	em, err := xwordbridge.MoveEvents(sh.before, s, m, res, alph, sh.millis)
	if err != nil {
		diffs = append(diffs, "events: "+err.Error())
	} else {
		diffs = append(diffs, emittedDiffs(em, sh.theirEvents, sh.theirHist, res.GameOver)...)
	}
	sh.report(diffs)
}

// beginChallengeShadow captures a challenge of the last play before macondo
// decides it.
func beginChallengeShadow(ctx context.Context, g *entity.Game, millis int) *refShadow {
	sh := newRefShadow(ctx, g, "challenge")
	if sh == nil {
		return nil
	}
	sh.millis = int32(millis)
	sh.hist = proto.Clone(g.History()).(*macondopb.GameHistory)
	return sh
}

// challenged finishes a challenge macondo decided (valid: the play stood),
// whose events start at firstEvent; returned is what the client was told
// went back to the bag.
func (sh *refShadow) challenged(g *entity.Game, firstEvent int, valid bool, returned string, err error) {
	if sh == nil {
		return
	}
	sh.theirErr = err
	sh.theirValid = valid
	sh.theirReturned = returned
	if err == nil && !sh.captureAfter(g, firstEvent) {
		return
	}
	sh.spawn(sh.compareChallenge)
}

func (sh *refShadow) compareChallenge() {
	r, ok := sh.rules()
	if !ok {
		return
	}
	alph := r.LetterDistribution.TileMapping()
	var diffs []string

	play := sh.hist.Events[len(sh.hist.Events)-1]
	prev, err := xwordbridge.PositionBeforeLastPlay(sh.hist, r, sh.before)
	if err != nil {
		diffs = append(diffs, "position before the play: "+err.Error())
		sh.report(diffs)
		return
	}
	s := sh.before.Clone()
	out, ourErr := s.AdjudicateChallenge(xwordgame.ChallengeParams{Rules: r, Prev: prev})
	if (ourErr == nil) != (sh.theirErr == nil) {
		diffs = append(diffs, fmt.Sprintf("decision: ours %v, macondo %v", errOrOK(ourErr), errOrOK(sh.theirErr)))
		sh.report(diffs)
		return
	}
	if ourErr != nil {
		sh.report(diffs)
		return
	}
	if out.PlayLegal != sh.theirValid {
		diffs = append(diffs, fmt.Sprintf("verdict: ours legal=%v, macondo %v", out.PlayLegal, sh.theirValid))
		sh.report(diffs)
		return
	}
	if out.PhonyReturned && out.TripleChallenge {
		// macondo takes a phony back by restoring a backup, and in a game it
		// rebuilt from history -- every game liwords loads -- the backup holds
		// the challenger's rack as the rebuild guessed it. Under every other
		// rule it then sets both racks from the history's last known racks;
		// under the triple rule it doesn't (game/challenge.go), so its racks
		// and bag are wrong in memory, though the history it keeps is right.
		// Compare the racks with that history instead, and leave out the bag.
		diffs = append(diffs, stateDiffs(s, sh.theirAfter, "rack[0]", "rack[1]", "bag")...)
		for p, want := range sh.theirHist.lastKnownRacks {
			if got := rackLetters(s, p, alph); p < xwordgame.MaxPlayers && got != want {
				diffs = append(diffs, fmt.Sprintf("last known rack %d: ours %q, macondo's history %q", p, got, want))
			}
		}
	} else {
		diffs = append(diffs, stateDiffs(s, sh.theirAfter)...)
	}

	if out.PhonyReturned && !out.TripleChallenge {
		pm, err := xwordbridge.MoveFromEvent(prev, play, alph)
		if err != nil {
			diffs = append(diffs, "returned tiles: "+err.Error())
		} else if got := xwordbridge.ReturnedTiles(prev, sh.before, int(out.Challengee), pm, alph); got != sh.theirReturned {
			diffs = append(diffs, fmt.Sprintf("returned tiles: ours %q, liwords %q", got, sh.theirReturned))
		}
	}
	em := xwordbridge.ChallengeEvents(sh.before, s, play, out, alph, sh.millis)
	diffs = append(diffs, emittedDiffs(em, sh.theirEvents, sh.theirHist, out.GameOver)...)
	sh.report(diffs)
}

// beginEndingShadow captures a game's end before liwords charges time
// penalties and settles the winner.
func beginEndingShadow(ctx context.Context, g *entity.Game) *refShadow {
	sh := newRefShadow(ctx, g, "ending")
	if sh == nil {
		return nil
	}
	sh.endReason = g.GameEndReason
	sh.loser = g.LoserIdx
	sh.decided = -1
	switch g.GameEndReason {
	case pb.GameEndReason_TIME, pb.GameEndReason_RESIGNED:
		sh.decided = int8(g.WinnerIdx)
		sh.kind = strings.ToLower(g.GameEndReason.String())
	case pb.GameEndReason_TRIPLE_CHALLENGE:
		sh.decided = int8(g.History().Winner)
	case pb.GameEndReason_NONE, pb.GameEndReason_STANDARD, pb.GameEndReason_CONSECUTIVE_ZEROES:
	default:
		// Aborted, adjudicated, cancelled: endings xwordgame does not model.
		sh.count(outcomeSkipped)
		return nil
	}
	return sh
}

// ended finishes a game's end: the penalty events start at firstPenalty.
func (sh *refShadow) ended(g *entity.Game, firstPenalty int) {
	if sh == nil {
		return
	}
	sh.theirEvents = cloneEvents(g.History().Events[firstPenalty:])
	sh.theirHist = histFieldsOf(g.History())
	sh.spawn(sh.compareEnding)
}

func (sh *refShadow) compareEnding() {
	r, ok := sh.rules()
	if !ok {
		return
	}
	alph := r.LetterDistribution.TileMapping()
	var diffs []string
	s := sh.before.Clone()

	var res *xwordgame.ApplyResult
	var err error
	switch sh.endReason {
	case pb.GameEndReason_TIME:
		res, err = s.ApplyTimeout(r, sh.loser)
	case pb.GameEndReason_RESIGNED:
		res, err = s.ApplyResignation(r, sh.loser)
	}
	switch {
	case err != nil:
		diffs = append(diffs, sh.kind+": "+err.Error())
	case res != nil && (!res.GameOver || int(res.Winner) != 1-sh.loser):
		diffs = append(diffs, fmt.Sprintf("%s: game over %v, winner %d; liwords: player %d lost",
			sh.kind, res.GameOver, res.Winner, sh.loser))
	}
	// The penalties' sizes are liwords' policy; what xwordgame owns is
	// applying them and what follows.
	var ours []*macondopb.GameEvent
	for _, e := range sh.theirEvents {
		if e.Type != macondopb.GameEvent_TIME_PENALTY {
			continue
		}
		p := int(e.PlayerIndex)
		if _, err := s.ApplyTimePenalty(r, p, e.LostScore); err != nil {
			diffs = append(diffs, "time penalty: "+err.Error())
			continue
		}
		ours = append(ours, xwordbridge.TimePenaltyEvent(s, p, e.LostScore, e.MillisRemaining, alph))
	}
	diffs = append(diffs, eventDiffs(ours, sh.theirEvents)...)
	scores, winner := xwordbridge.FinalResult(s, sh.decided)
	if !slices.Equal(scores, sh.theirHist.finalScores) || winner != sh.theirHist.winner {
		diffs = append(diffs, fmt.Sprintf("final: ours %v winner %d, liwords %v winner %d",
			scores, winner, sh.theirHist.finalScores, sh.theirHist.winner))
	}
	sh.report(diffs)
}

func rackLetters(s *xwordgame.State, p int, alph *tilemapping.TileMapping) string {
	return tilemapping.MachineWord(s.Rack(p)).UserVisible(alph)
}

func sameMove(a, b *xwordgame.Move) bool {
	return a.Type == b.Type && slices.Equal(a.Tiles, b.Tiles) &&
		(a.Type != xwordgame.MoveTypePlay || a.Row == b.Row && a.Col == b.Col && a.Vertical == b.Vertical)
}

func errOrOK(err error) string {
	if err == nil {
		return "accepted"
	}
	return "refused (" + err.Error() + ")"
}

// stateDiffs compares the positions after a move, less two fields macondo
// gets wrong in games it rebuilt from history, which is every game liwords
// loads (xwordbridge/quirks.go):
//   - per-player turn counts: its rebuild counts only exchanges, and taking a
//     phony back restores a backup of them;
//   - the words a play formed, once the game is over: xwordgame clears them
//     as part of ending it, macondo keeps them, and neither means anything.
//
// skip names further fields to leave out.
func stateDiffs(ours, theirs *xwordgame.State, skip ...string) []string {
	var out []string
	for _, d := range xwordbridge.CompareStates(ours, theirs) {
		if slices.Contains(skip, d.Field) || strings.HasPrefix(d.Field, "turns[") ||
			d.Field == "lastWordsFormed" && ours.PlayState == xwordgame.GameOver {
			continue
		}
		out = append(out, "state "+d.String())
	}
	return out
}

func eventDiffs(ours, theirs []*macondopb.GameEvent) []string {
	if len(ours) != len(theirs) {
		return []string{fmt.Sprintf("events: ours %v, macondo %v", ours, theirs)}
	}
	var out []string
	for i := range ours {
		if !proto.Equal(ours[i], theirs[i]) {
			out = append(out, fmt.Sprintf("event %d: ours {%v}, macondo {%v}", i, ours[i], theirs[i]))
		}
	}
	return out
}

func emittedDiffs(em *xwordbridge.Emitted, theirs []*macondopb.GameEvent, h histFields, gameOver bool) []string {
	out := eventDiffs(em.Events, theirs)
	if em.PlayState != h.playState {
		out = append(out, fmt.Sprintf("play state: ours %v, macondo %v", em.PlayState, h.playState))
	}
	if p := em.LastKnownRackPlayer; p >= 0 && p < len(h.lastKnownRacks) && em.LastKnownRack != h.lastKnownRacks[p] {
		out = append(out, fmt.Sprintf("last known rack %d: ours %q, macondo %q", p, em.LastKnownRack, h.lastKnownRacks[p]))
	}
	if gameOver && (!slices.Equal(em.FinalScores, h.finalScores) || em.Winner != h.winner) {
		out = append(out, fmt.Sprintf("final: ours %v winner %d, macondo %v winner %d",
			em.FinalScores, em.Winner, h.finalScores, h.winner))
	}
	return out
}

func (sh *refShadow) report(diffs []string) {
	if len(diffs) == 0 {
		sh.count(outcomeOK)
		return
	}
	sh.count(outcomeMismatch)
	zerolog.Ctx(sh.ctx).Error().
		Str("kind", sh.kind).
		Str("rule", sh.spec.ChallengeRule.String()).
		Str("variant", sh.spec.Variant).
		Str("lexicon", sh.spec.Lexicon).
		Strs("diffs", diffs).
		Msg("referee-shadow-mismatch")
}

func (sh *refShadow) count(o outcome) {
	refCounts.add(sh.kind, sh.spec.ChallengeRule, sh.spec.Variant, o)
}

type outcome int

const (
	outcomeOK outcome = iota
	outcomeMismatch
	outcomeSkipped
	outcomeErrored
	numOutcomes
)

// refShadowCounts counts comparisons by move kind, challenge rule and
// variant ("play/void/wordsmog"), so
// "no mismatches" can be read against how many challenges, timeouts and
// endings were actually compared.
type refShadowCounts struct {
	mu sync.Mutex
	m  map[string]*[numOutcomes]atomic.Int64
}

var refCounts = refShadowCounts{m: map[string]*[numOutcomes]atomic.Int64{}}

func (c *refShadowCounts) add(kind string, rule macondopb.ChallengeRule, variant string, o outcome) {
	key := kind + "/" + strings.ToLower(rule.String()) + "/" + variant
	c.mu.Lock()
	n, ok := c.m[key]
	if !ok {
		n = new([numOutcomes]atomic.Int64)
		c.m[key] = n
	}
	c.mu.Unlock()
	n[o].Add(1)
}

// take returns the counts so far and starts them again.
func (c *refShadowCounts) take() map[string][numOutcomes]int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string][numOutcomes]int64, len(c.m))
	for k, n := range c.m {
		var v [numOutcomes]int64
		for o := range v {
			v[o] = n[o].Swap(0)
		}
		out[k] = v
	}
	return out
}

// RunRefereeShadowSummary logs, once per interval, what the referee shadow
// compared and concluded, one line per move kind, challenge rule and variant
// ("referee-shadow-summary"). It returns when ctx is done, or straight away
// if the shadow is off.
func RunRefereeShadowSummary(ctx context.Context, cfg *config.Config, every time.Duration) {
	if !cfg.ShadowReferee {
		return
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			for key, n := range refCounts.take() {
				if n == ([numOutcomes]int64{}) {
					continue
				}
				log.Info().
					Str("shadow", "referee").
					Str("period", every.String()).
					Str("key", key).
					Int64("ok", n[outcomeOK]).
					Int64("mismatch", n[outcomeMismatch]).
					Int64("skipped", n[outcomeSkipped]).
					Int64("errored", n[outcomeErrored]).
					Msg("referee-shadow-summary")
			}
		}
	}
}
