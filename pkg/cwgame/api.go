package cwgame

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/lithammer/shortuuid/v4"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/samber/lo"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	wglconfig "github.com/domino14/word-golib/config"
	"github.com/domino14/word-golib/kwg"
	"github.com/domino14/word-golib/tilemapping"
	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/cwgame/board"
	"github.com/woogles-io/liwords/pkg/cwgame/tiles"
	"github.com/woogles-io/liwords/pkg/omgwords/stores"
	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

var (
	errGameNotActive             = errors.New("game not active")
	errNotOnTurn                 = errors.New("not on turn")
	errOnlyPassOrChallenge       = errors.New("can only pass or challenge")
	errExchangeNotPermitted      = errors.New("you can only exchange with 7 or more tiles in the bag")
	errMoveTypeNotUserInputtable = errors.New("that move type is not available")
	errStartNotPermitted         = errors.New("game has already been started")
	errUnmatchedGameId           = errors.New("game ids do not match")
	errPlayerNotInGame           = errors.New("player not in this game")
)

var reVertical, reHorizontal *regexp.Regexp

type RackAssignBehavior int

const (
	// NeverAssignEmpty does not assign empty racks
	NeverAssignEmpty RackAssignBehavior = iota
	// AlwaysAssignEmpty always assigns empty racks
	AlwaysAssignEmpty
	// AssignEmptyIfUnambiguous assigns empty racks if they're the only thing
	// they can be. For example, if we assign a rack of 5 letters to player 1,
	// and there are only 6 unassigned letters left, all 6 of these letters
	// will be assigned to player 2. If there were 8 letters left, none of them
	// would be assigned to player 2.
	AssignEmptyIfUnambiguous
)

func init() {
	reVertical = regexp.MustCompile(`^(?P<col>[A-Z])(?P<row>[0-9]+)$`)
	reHorizontal = regexp.MustCompile(`^(?P<row>[0-9]+)(?P<col>[A-Z])$`)
}

// NewGame creates a new GameDocument. The playerinfo array contains
// the players, which must be in order of who goes first!
func NewGame(cfg *wglconfig.Config, rules *GameRules, playerinfo []*ipc.GameDocument_MinimalPlayerInfo) (*ipc.GameDocument, error) {
	// try to instantiate all aspects of the game from the given rules.

	dist, err := tilemapping.GetDistribution(cfg, rules.distname)
	if err != nil {
		return nil, err
	}
	_, err = kwg.GetKWG(cfg, rules.lexicon)
	if err != nil {
		return nil, err
	}
	layout, err := board.GetBoardLayout(rules.boardLayout)
	if err != nil {
		return nil, err
	}
	uniqueUserIds := make(map[string]bool)
	for _, u := range playerinfo {
		uniqueUserIds[u.UserId] = true
	}
	if len(uniqueUserIds) != len(playerinfo) {
		return nil, errors.New("user IDs must be unique")
	}
	if len(rules.secondsPerPlayer) != len(playerinfo) {
		return nil, errors.New("must have a time remaining per player")
	}

	timeRemaining := make([]int64, len(playerinfo))
	for i, t := range rules.secondsPerPlayer {
		timeRemaining[i] = int64(t * 1000)
	}

	gdoc := &ipc.GameDocument{
		Uid:                shortuuid.New(),
		Events:             make([]*ipc.GameEvent, 0),
		Players:            playerinfo,
		Lexicon:            rules.lexicon,
		Version:            stores.CurrentGameDocumentVersion,
		Variant:            string(rules.variant),
		BoardLayout:        rules.boardLayout,
		LetterDistribution: rules.distname,
		Racks:              make([][]byte, len(playerinfo)),
		Type:               ipc.GameType_NATIVE,
		CreatedAt:          timestamppb.Now(),
		Board:              board.NewBoard(layout),
		Bag:                tiles.TileBag(dist),
		PlayerOnTurn:       0, // player-on-turn always start as 0
		CurrentScores:      make([]int32, len(playerinfo)),
		Timers: &ipc.Timers{
			TimeRemaining:    timeRemaining,
			MaxOvertime:      int32(rules.maxOvertimeMins),
			IncrementSeconds: int32(rules.incrementSeconds),
			Untimed:          rules.untimed,
		},
		PlayState:     ipc.PlayState_UNSTARTED,
		ChallengeRule: rules.challengeRule,
	}

	return gdoc, nil
}

func StartGame(ctx context.Context, cfg *wglconfig.Config, gdoc *ipc.GameDocument) error {
	if gdoc.PlayState != ipc.PlayState_UNSTARTED {
		return errStartNotPermitted
	}

	// Use TileInventory to draw initial racks with validation
	inv := NewTileInventory(gdoc, cfg)
	for idx := range gdoc.Players {
		_, err := inv.DrawToFillRack(idx)
		if err != nil {
			return err
		}
	}

	resetTimersAndStart(gdoc, globalNower)
	// Outside of this:
	// XXX: send changes to channel(s); see StartGame in gameplay package.
	// XXX: outside of this, send rematch event
	// XXX: potentially send bot move request?
	return nil
}

// enhanceBagError converts technical bag errors into user-friendly messages
func enhanceBagError(cfg *wglconfig.Config, gdoc *ipc.GameDocument, err error) error {
	errMsg := err.Error()

	// Check if this is an "opponent doesn't have needed tiles" error from rack inference
	if strings.Contains(errMsg, "opponent doesn't have needed tiles") {
		// The real error is in the wrapped message after the colon
		// e.g., "opponent doesn't have needed tiles [16 14 9]: rack doesn't contain tiles to move: tile 9 not in rack"
		// We want to extract the actual missing tile (9) not all the tiles that were attempted ([16 14 9])

		// Try to extract the actual missing tile from "tile X not in rack"
		var tileNum int
		tileIdx := strings.LastIndex(errMsg, "tile ")
		if tileIdx >= 0 {
			_, parseErr := fmt.Sscanf(errMsg[tileIdx:], "tile %d not in rack", &tileNum)
			if parseErr == nil {
				// Get the letter distribution to convert machine letter to user letter
				dist, distErr := tilemapping.NamedLetterDistribution(cfg, gdoc.LetterDistribution)
				if distErr == nil {
					tm := dist.TileMapping()
					ml := tilemapping.MachineLetter(tileNum)
					var userLetter string
					if tileNum == 0 {
						userLetter = "blank"
					} else {
						userLetter = tm.Letter(ml)
					}
					return fmt.Errorf("the tile %s is not available - it may already be on the board or in use", userLetter)
				}
			}
		}
	}

	// Check if this is a "tried to remove tile X from bag" error
	if strings.Contains(errMsg, "tried to remove tile") && strings.Contains(errMsg, "from bag that was not there") {
		// Extract the tile number from the error message using a more flexible pattern
		// that works with wrapped errors
		var tileNum int
		startIdx := strings.Index(errMsg, "tried to remove tile")
		if startIdx >= 0 {
			// Scan from where the pattern starts
			_, parseErr := fmt.Sscanf(errMsg[startIdx:], "tried to remove tile %d from bag that was not there", &tileNum)
			if parseErr == nil {
				// Get the letter distribution to convert machine letter to user letter
				dist, distErr := tilemapping.NamedLetterDistribution(cfg, gdoc.LetterDistribution)
				if distErr == nil {
					tm := dist.TileMapping()
					ml := tilemapping.MachineLetter(tileNum)
					userLetter := tm.Letter(ml)
					return fmt.Errorf("your rack could not be set, you tried to add a tile (%s) that is not in the bag", userLetter)
				}
			}
		}
	}
	// If we can't enhance the error, return it as-is
	return err
}

// enhanceRackError converts technical rack validation errors into user-friendly messages
func enhanceRackError(cfg *wglconfig.Config, gdoc *ipc.GameDocument, err error) error {
	errMsg := err.Error()
	// Check if this is a "tile X not in rack" error (new format from Leave function)
	// or "tile in play but not in rack: X" error (old format)
	if strings.Contains(errMsg, "not in rack") {
		// Try new format first: "tile X not in rack"
		var tileNum int
		var parseErr error
		startIdx := strings.Index(errMsg, "tile ")
		if startIdx >= 0 {
			_, parseErr = fmt.Sscanf(errMsg[startIdx:], "tile %d not in rack", &tileNum)
		}

		// If that didn't work, try old format: "tile in play but not in rack: X"
		if parseErr != nil {
			startIdx = strings.Index(errMsg, "tile in play but not in rack:")
			if startIdx >= 0 {
				_, parseErr = fmt.Sscanf(errMsg[startIdx:], "tile in play but not in rack: %d", &tileNum)
			}
		}

		if parseErr == nil {
			// Get the letter distribution to convert machine letter to user letter
			dist, distErr := tilemapping.NamedLetterDistribution(cfg, gdoc.LetterDistribution)
			if distErr == nil {
				tm := dist.TileMapping()
				ml := tilemapping.MachineLetter(tileNum)
				userLetter := tm.Letter(ml)
				// Special case for blank (MachineLetter 0)
				if tileNum == 0 {
					return fmt.Errorf("you tried to play a blank that is not in your rack")
				}
				return fmt.Errorf("you tried to play a tile (%s) that is not in your rack", userLetter)
			}
		}
	}
	// If we can't enhance the error, return it as-is
	return err
}

// InferRackForPlay infers the minimum rack required for a tile placement move.
// It analyzes the playedTiles array to identify which tiles must have come from the rack
// (vs "through tiles" that were already on the board, marked as MachineLetter 0).
// This allows entering plays without setting the rack first.
func InferRackForPlay(gdoc *ipc.GameDocument, row, col int, dir ipc.GameEvent_Direction,
	playedTiles []tilemapping.MachineLetter) ([]byte, error) {

	// Build list of tiles that must have come from the rack
	var rackTiles []tilemapping.MachineLetter

	// The frontend sends MachineLetter = 0 as a marker for through-tiles.
	// Only non-zero values are tiles that came from the rack.
	// Special case: designated blanks (high bit set) came from blank tiles in rack.
	for _, ml := range playedTiles {
		if ml == 0 {
			// This is a through-tile marker (tile was already on the board)
			// Skip it - didn't come from rack
		} else if ml&0x80 != 0 {
			// This is a designated blank (e.g., 0x81 for blank-A)
			// The rack tile was a blank (MachineLetter 0)
			rackTiles = append(rackTiles, tilemapping.MachineLetter(0))
		} else {
			// Regular tile
			rackTiles = append(rackTiles, ml)
		}
	}

	// Convert to byte array
	return tilemapping.MachineWord(rackTiles).ToByteArr(), nil
}

// AssignRacks assigns racks to the players. If assignEmpty is true, it will
// assign a random rack to any players with empty racks in the racks array.
func AssignRacks(cfg *wglconfig.Config, gdoc *ipc.GameDocument, racks [][]byte, assignEmpty RackAssignBehavior) error {
	if len(racks) != len(gdoc.Players) {
		return errors.New("racks length must match players length")
	}

	// Log existing racks being put back
	for i := range gdoc.Players {
		if len(gdoc.Racks[i]) > 0 {
			log.Debug().Interface("rack", gdoc.Racks[i]).Int("player", i).Msg("throwing in rack for player")
		}
	}

	// Create TileInventory to manage all tile movements
	inv := NewTileInventory(gdoc, cfg)

	// Set all racks at once. Borrowing also keeps the racks not being set.
	// Annotated racks hold only known tiles, so they are always kept, even in
	// replay; other games keep putting every rack back, as a safeguard.
	allowBorrowing := assignEmpty == AlwaysAssignEmpty || gdoc.Type == ipc.GameType_ANNOTATED
	if err := inv.SetAllRacks(racks, allowBorrowing); err != nil {
		return enhanceBagError(cfg, gdoc, err)
	}
	if gdoc.Type == ipc.GameType_ANNOTATED {
		// Unknown tiles stay in the unseen pool; see annotated.go.
		return resolveKnownRacks(cfg, gdoc)
	}

	// Track which racks are empty or partial
	empties := []int{}
	partials := []int{}
	for i, r := range racks {
		if len(r) == 0 {
			empties = append(empties, i)
		} else if len(r) < RackTileLimit {
			partials = append(partials, i)
		}
	}

	// Determine if we should fill empty racks
	bagWillBeEmpty := tiles.InBag(gdoc.Bag) <= len(empties)*RackTileLimit

	// Conditionally draw new tiles for empty and partial racks
	if assignEmpty == AlwaysAssignEmpty ||
		(assignEmpty == AssignEmptyIfUnambiguous && bagWillBeEmpty) {

		// Fill empty racks
		for _, i := range empties {
			_, err := inv.DrawToFillRack(i)
			if err != nil {
				return err
			}
		}

		// Top up partial racks to 7 tiles
		for _, i := range partials {
			_, err := inv.DrawToFillRack(i)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

// ReplayEvents plays the events on the game document. For simplicity,
// assume these events replace every event in the game document; i.e.,
// initialize from scratch.
func ReplayEvents(ctx context.Context, cfg *wglconfig.Config, gdoc *ipc.GameDocument, evts []*ipc.GameEvent, rememberRacks bool) error {
	dist, err := tilemapping.GetDistribution(cfg, gdoc.LetterDistribution)
	if err != nil {
		return err
	}

	layout, err := board.GetBoardLayout(gdoc.BoardLayout)
	if err != nil {
		return err
	}

	gdoc.PlayState = ipc.PlayState_PLAYING
	gdoc.Winner = 0
	gdoc.EndReason = ipc.GameEndReason_NONE
	gdoc.CurrentScores = make([]int32, len(gdoc.Players))
	gdoc.Events = []*ipc.GameEvent{}
	gdoc.Board = board.NewBoard(layout)
	gdoc.Bag = tiles.TileBag(dist)
	gdoc.ScorelessTurns = 0
	gdoc.PlayerOnTurn = 0
	// The end-rack event is regenerated by endRackCalcs; note where the last one
	// is so we can tell a full game from a replayed prefix.
	lastEndRack := -1
	for i, evt := range evts {
		if evt.Type == ipc.GameEvent_END_RACK_PTS {
			lastEndRack = i
		}
	}
	// The player whose placement went out, tracked as we replay. Racks are not
	// a reliable source for this mid-replay, and the events come from an
	// untrusted GCG, so take it from the play that ended the game.
	wentOut := -1
	var savedRacks [][]byte
	if rememberRacks {
		savedRacks = gdoc.Racks
	}
	savedTimers := proto.Clone(gdoc.Timers)
	gdoc.Racks = make([][]byte, len(gdoc.Players))
	// Replaying events is not as simple as just calling playMove with the event.
	// Because of the randomness factor, the drawn tiles after each play/exchange
	// etc won't be the same. We have to set the racks manually before each play.
	for idx, evt := range evts {
		if evt.Type == ipc.GameEvent_END_RACK_PTS || evt.Type == ipc.GameEvent_END_RACK_PENALTY {
			// don't append this. This event should be automatically generated
			// and appended by the regular gameplay events.
			// END_RACK_PTS is generated by endRackCalcs when a player goes out.
			// END_RACK_PENALTY is generated by handleConsecutiveScorelessTurns.
			continue
		}
		toAssign := make([][]byte, len(gdoc.Players))
		toAssign[evt.PlayerIndex] = evt.Rack

		err = AssignRacks(cfg, gdoc, toAssign, AssignEmptyIfUnambiguous)
		if err != nil {
			return err
		}

		gdoc.PlayerOnTurn = evt.PlayerIndex

		switch evt.Type {
		case ipc.GameEvent_TILE_PLACEMENT_MOVE,
			ipc.GameEvent_EXCHANGE,
			ipc.GameEvent_PASS, ipc.GameEvent_UNSUCCESSFUL_CHALLENGE_TURN_LOSS:

			if idx+1 <= len(evts)-1 {
				if evt.Type == ipc.GameEvent_TILE_PLACEMENT_MOVE &&
					evts[idx+1].Type == ipc.GameEvent_PHONY_TILES_RETURNED {

					// In this case, do not play the move since it will be
					// taken back. No need to calculate the bag/board for this event.
					// We still want to append the event, however.
					gdoc.Events = append(gdoc.Events, evt)
					break
					// Go on to the next event.

				}
			}

			tr := evt.MillisRemaining
			// Use playMove to just play the event. This should apply all relevant
			// changes to the doc (scores, keeping track of scoreless turns, etc)
			err = withFilledRacks(cfg, gdoc, func() error {
				return playMove(ctx, gdoc, evt, int64(tr))
			})
			if err != nil {
				return err
			}
			if gdoc.PlayState == ipc.PlayState_WAITING_FOR_FINAL_PASS {
				wentOut = int(evt.PlayerIndex)
			}

		case ipc.GameEvent_TIME_PENALTY:
			applyTimePenalty(gdoc, evt)

		default:
			// If it's another type of game event, all we care about is the cumulative
			// score.
			gdoc.CurrentScores[evt.PlayerIndex] = evt.Cumulative
			gdoc.Events = append(gdoc.Events, evt)

			// An unsuccessful challenge of a play that went out ends the game,
			// as in challengeEvent; there is no final pass to replay. Only do
			// this if the end-rack event is still to come; otherwise we are
			// replaying a prefix of the game (an editor amendment) and the
			// caller is going to add more events.
			if evt.Type == ipc.GameEvent_CHALLENGE_BONUS &&
				gdoc.PlayState == ipc.PlayState_WAITING_FOR_FINAL_PASS &&
				idx < lastEndRack {
				if wentOut < 0 {
					return errors.New("waiting for final pass but no play went out")
				}
				// As in challengeEvent, the challenger is left on turn. This
				// must happen before the game is over, since the assignment is
				// skipped once it is.
				if err := assignTurnToNextNonquitter(gdoc, uint32(wentOut)); err != nil {
					return err
				}
				if err := endGameAfterGoingOut(gdoc, dist, wentOut); err != nil {
					return err
				}
			}

			// XXX not handling 6-consecutive zeroes case
		}
	}
	// At the end, make sure to set the racks to whatever they are in the doc.
	// log.Debug().Interface("savedRacks", savedRacks).Msg("call-assign-racks")
	if rememberRacks {
		err = AssignRacks(cfg, gdoc, savedRacks, AssignEmptyIfUnambiguous)
		if err != nil {
			return err
		}
	}

	gdoc.Timers = savedTimers.(*ipc.Timers)
	// Based on the very last game event, we may potentially have to change
	// the "on-turn" player.
	if len(evts) > 0 {
		switch evts[len(evts)-1].Type {
		// If it's one of the four types handled above, we already changed the turn.

		case ipc.GameEvent_PHONY_TILES_RETURNED,
			ipc.GameEvent_CHALLENGE_BONUS:
			// Switch the turn.
			err = assignTurnToNextNonquitter(gdoc, gdoc.PlayerOnTurn)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

// ProcessGameplayEvent processes a ClientGameplayEvent submitted by userID.
// The game document is also passed in; the caller should take care to load it
// from wherever. This function can modify the document in-place. The caller
// should be responsible for saving it back to whatever store is required if
// there is no error.
func ProcessGameplayEvent(ctx context.Context, cfg *wglconfig.Config, evt *ipc.ClientGameplayEvent,
	userID string, gdoc *ipc.GameDocument) error {

	log := zerolog.Ctx(ctx)

	if evt.Type == ipc.ClientGameplayEvent_TIME_PENALTY {
		if evt.GameId != gdoc.GetUid() {
			return errUnmatchedGameId
		}
		return processTimePenalty(gdoc, evt)
	}
	if gdoc.PlayState == ipc.PlayState_GAME_OVER {
		return errGameNotActive
	}
	if evt.GameId != gdoc.GetUid() {
		return errUnmatchedGameId
	}
	onTurn := gdoc.PlayerOnTurn

	if evt.Type != ipc.ClientGameplayEvent_RESIGN && gdoc.Players[onTurn].UserId != userID {
		return errNotOnTurn
	}
	tr := getTimeRemaining(gdoc, globalNower, onTurn)
	log.Debug().Interface("cge", evt).Int64("now", globalNower.Now()).Int64("time-remaining", tr).Msg("process-gameplay-event")

	if !(gdoc.PlayState == ipc.PlayState_WAITING_FOR_FINAL_PASS &&
		evt.Type == ipc.ClientGameplayEvent_PASS) && timeRanOut(gdoc, globalNower, onTurn) {

		log.Debug().Msg("got-move-too-late")

		// If an ending game gets "challenge" just before "timed out",
		// ignore the challenge, pass instead.
		if gdoc.PlayState == ipc.PlayState_WAITING_FOR_FINAL_PASS {
			log.Debug().Msg("timed out, so passing instead of processing the submitted move")
			evt = &ipc.ClientGameplayEvent{
				Type:   ipc.ClientGameplayEvent_PASS,
				GameId: evt.GameId,
			}
		} else {
			return setTimedOut(ctx, gdoc, onTurn)
		}
	}

	if evt.Type == ipc.ClientGameplayEvent_RESIGN {
		_, resigneridx, found := lo.FindIndexOf(gdoc.Players, func(p *ipc.GameDocument_MinimalPlayerInfo) bool {
			return p.UserId == userID
		})
		if !found {
			return errPlayerNotInGame
		}

		recordTimeOfMove(gdoc, globalNower, onTurn, false)
		gdoc.Events = append(gdoc.Events, &ipc.GameEvent{
			Type:            ipc.GameEvent_RESIGNED,
			PlayerIndex:     uint32(resigneridx),
			MillisRemaining: int32(gdoc.Timers.TimeRemaining[resigneridx]),
		})
		gdoc.Players[resigneridx].Quit = true
		winner, found := findOnlyNonquitter(gdoc)
		if found {
			gdoc.Winner = int32(winner)
			gdoc.EndReason = ipc.GameEndReason_RESIGNED
			gdoc.PlayState = ipc.PlayState_GAME_OVER

			// XXX perform endgame duties -- this is definitely outside the scope
			// of this package.
		} else {
			// assign next turn
			err := assignTurnToNextNonquitter(gdoc, onTurn)
			if err != nil {
				return err
			}
		}

	} else {
		// convt to internal move
		gevt, err := clientEventToGameEvent(cfg, evt, gdoc)
		if err != nil {
			return err
		}
		// At this point, we have validated the play can be made from
		// the player's rack, but we haven't validated the play itself
		// (adherence to rules, valid words if applicable, etc)

		err = withFilledRacks(cfg, gdoc, func() error {
			return playMove(ctx, gdoc, gevt, tr)
		})
		if err != nil {
			return err
		}
	}

	return nil
}

// ApplyEventInEditorMode applies a previously-saved GameEvent to the document
// in a lenient "editor mode". This is used when re-applying events after an
// amendment. It's more forgiving than ProcessGameplayEvent - it won't fail on
// rack validation issues, and will attempt to make the event work.
func ApplyEventInEditorMode(ctx context.Context, cfg *wglconfig.Config,
	gdoc *ipc.GameDocument, gevt *ipc.GameEvent) error {

	log := zerolog.Ctx(ctx)
	log.Debug().Interface("gevt", gevt).Msg("apply-event-editor-mode")

	// Skip auto-generated events that should be regenerated during replay
	// END_RACK_PTS is generated by endRackCalcs when a player goes out
	// END_RACK_PENALTY is generated by handleConsecutiveScorelessTurns
	if gevt.Type == ipc.GameEvent_END_RACK_PTS || gevt.Type == ipc.GameEvent_END_RACK_PENALTY {
		log.Debug().Str("event_type", gevt.Type.String()).Msg("skipping auto-generated event")
		return nil
	}

	// Get the config from context for functions that need it
	localCfg, err := config.Ctx(ctx)
	if err != nil {
		return fmt.Errorf("config error: %w", err)
	}

	// Assign the rack from the event if available
	if len(gevt.Rack) > 0 {
		racks := make([][]byte, len(gdoc.Players))
		racks[gevt.PlayerIndex] = gevt.Rack
		err := AssignRacks(cfg, gdoc, racks, AssignEmptyIfUnambiguous)
		if err != nil {
			return fmt.Errorf("rack assignment failed: %w", err)
		}
	}

	// Set player on turn to match the event
	gdoc.PlayerOnTurn = gevt.PlayerIndex

	// Get time remaining from event or use current
	tr := int64(gevt.MillisRemaining)
	if tr == 0 {
		tr = gdoc.Timers.TimeRemaining[gdoc.PlayerOnTurn]
	}

	// Handle different event types
	switch gevt.Type {
	case ipc.GameEvent_TILE_PLACEMENT_MOVE,
		ipc.GameEvent_PASS,
		ipc.GameEvent_UNSUCCESSFUL_CHALLENGE_TURN_LOSS,
		ipc.GameEvent_EXCHANGE:
		// Use playMove which handles these event types
		err := withFilledRacks(cfg, gdoc, func() error {
			return playMove(ctx, gdoc, gevt, tr)
		})
		if err != nil {
			return fmt.Errorf("playMove failed: %w", err)
		}

	case ipc.GameEvent_CHALLENGE_BONUS:
		// CHALLENGE_BONUS events are generated when a challenge is unsuccessful
		// They reference the previously played TILE_PLACEMENT that was challenged
		// If the previous event is not a TILE_PLACEMENT, this bonus is orphaned
		// (the play it referenced was amended away) and should be skipped
		if len(gdoc.Events) > 0 {
			prevEvt := gdoc.Events[len(gdoc.Events)-1]
			if prevEvt.Type != ipc.GameEvent_TILE_PLACEMENT_MOVE {
				log.Debug().
					Str("event_type", gevt.Type.String()).
					Str("prev_event_type", prevEvt.Type.String()).
					Msg("skipping orphaned CHALLENGE_BONUS - previous event is not a tile placement")
				return nil
			}
		} else {
			// No events yet - this bonus can't be valid
			log.Debug().Str("event_type", gevt.Type.String()).Msg("skipping CHALLENGE_BONUS - no previous events")
			return nil
		}

		// Recalculate cumulative score based on current score + bonus
		gdoc.CurrentScores[gevt.PlayerIndex] += gevt.Bonus
		gevt.Cumulative = gdoc.CurrentScores[gevt.PlayerIndex]
		gdoc.Events = append(gdoc.Events, gevt)
		assignTurnToNextNonquitter(gdoc, gdoc.PlayerOnTurn)

	case ipc.GameEvent_PHONY_TILES_RETURNED:
		// PHONY_TILES_RETURNED events are generated when a challenge is successful
		// They reference the TILE_PLACEMENT that was taken off the board
		// If the previous event is not a TILE_PLACEMENT, this event is orphaned
		if len(gdoc.Events) > 0 {
			prevEvt := gdoc.Events[len(gdoc.Events)-1]
			if prevEvt.Type != ipc.GameEvent_TILE_PLACEMENT_MOVE {
				log.Debug().
					Str("event_type", gevt.Type.String()).
					Str("prev_event_type", prevEvt.Type.String()).
					Msg("skipping orphaned PHONY_TILES_RETURNED - previous event is not a tile placement")
				return nil
			}
			// Recalculate LostScore based on the actual score of the previous (phony) play
			// This is critical when the phony play was amended and its score changed
			gevt.LostScore = prevEvt.Score
		} else {
			log.Debug().Str("event_type", gevt.Type.String()).Msg("skipping PHONY_TILES_RETURNED - no previous events")
			return nil
		}

		// Recalculate cumulative score based on current score - lost score
		gdoc.CurrentScores[gevt.PlayerIndex] -= gevt.LostScore
		gevt.Cumulative = gdoc.CurrentScores[gevt.PlayerIndex]

		// Actually remove the phony tiles from the board and restore the rack
		// This is critical to prevent tile duplication in the bag accounting
		dist, err := tilemapping.GetDistribution(cfg, gdoc.LetterDistribution)
		if err != nil {
			return fmt.Errorf("get distribution failed: %w", err)
		}
		err = withFilledRacks(cfg, gdoc, func() error {
			gdoc.Events = append(gdoc.Events, gevt)
			return unplayLastMove(ctx, localCfg, gdoc, dist)
		})
		if err != nil {
			return fmt.Errorf("unplayLastMove failed: %w", err)
		}

		assignTurnToNextNonquitter(gdoc, gdoc.PlayerOnTurn)

	case ipc.GameEvent_TIME_PENALTY:
		// An earlier amendment may have un-ended the game; a penalty must not
		// land mid-game, so fail and let the caller truncate from here.
		if gdoc.PlayState != ipc.PlayState_GAME_OVER {
			return errors.New("time penalty requires the game to be over")
		}
		applyTimePenalty(gdoc, gevt)

	case ipc.GameEvent_TIMED_OUT,
		ipc.GameEvent_RESIGNED:
		// These events just update scores, append to history
		gdoc.CurrentScores[gevt.PlayerIndex] = gevt.Cumulative
		gdoc.Events = append(gdoc.Events, gevt)

	case ipc.GameEvent_CHALLENGE:
		err := withFilledRacks(cfg, gdoc, func() error {
			return challengeEvent(ctx, localCfg, gdoc, tr, gevt.ChallengedWordIndices)
		})
		if err != nil {
			return fmt.Errorf("challenge failed: %w", err)
		}

	default:
		return fmt.Errorf("unhandled event type in editor mode: %v", gevt.Type)
	}

	return nil
}

// maxTimePenalty bounds a manually entered time penalty; anything larger is
// almost certainly a typo.
const maxTimePenalty = 1000

// processTimePenalty sets a player's time penalty in a finished annotated
// game: it replaces any penalty that player already has, and zero removes it.
// As in native games, penalties come after end-of-game rack points, so the
// game must already be over.
func processTimePenalty(gdoc *ipc.GameDocument, evt *ipc.ClientGameplayEvent) error {
	if gdoc.Type != ipc.GameType_ANNOTATED {
		return errors.New("time penalties can only be entered in annotated games")
	}
	if gdoc.PlayState != ipc.PlayState_GAME_OVER {
		return errors.New("time penalties can only be entered after the game is over")
	}
	if evt.PenaltyPoints < 0 || evt.PenaltyPoints > maxTimePenalty {
		return fmt.Errorf("time penalty must be between 0 and %d points", maxTimePenalty)
	}
	pidx := evt.PenaltyPlayerIndex
	if int(pidx) >= len(gdoc.Players) {
		return errPlayerNotInGame
	}
	removeTimePenalties(gdoc, pidx)
	if evt.PenaltyPoints == 0 {
		addWinnerToHistory(gdoc)
		return nil
	}
	applyTimePenalty(gdoc, &ipc.GameEvent{
		Type:        ipc.GameEvent_TIME_PENALTY,
		PlayerIndex: pidx,
		Rack:        append([]byte{}, gdoc.Racks[pidx]...),
		LostScore:   evt.PenaltyPoints,
	})
	return nil
}

// removeTimePenalties drops a player's time penalty events and gives the
// points back. Penalties only follow the end of the game, so no later event
// depends on them.
func removeTimePenalties(gdoc *ipc.GameDocument, pidx uint32) {
	kept := gdoc.Events[:0]
	prevCumulative := int32(0)
	for _, e := range gdoc.Events {
		if e.PlayerIndex == pidx && e.Type == ipc.GameEvent_TIME_PENALTY {
			lost := e.LostScore
			if lost <= 0 {
				lost = prevCumulative - e.Cumulative
			}
			gdoc.CurrentScores[pidx] += lost
			continue
		}
		if e.PlayerIndex == pidx {
			prevCumulative = e.Cumulative
		}
		kept = append(kept, e)
	}
	gdoc.Events = kept
}

// applyTimePenalty deducts the penalty and appends the event. The cumulative
// score is recomputed from LostScore so the event stays correct when earlier
// events are amended; events without a LostScore keep their cumulative.
func applyTimePenalty(gdoc *ipc.GameDocument, evt *ipc.GameEvent) {
	if evt.LostScore > 0 {
		gdoc.CurrentScores[evt.PlayerIndex] -= evt.LostScore
		evt.Cumulative = gdoc.CurrentScores[evt.PlayerIndex]
	} else {
		gdoc.CurrentScores[evt.PlayerIndex] = evt.Cumulative
	}
	gdoc.Events = append(gdoc.Events, evt)
	if gdoc.PlayState == ipc.PlayState_GAME_OVER {
		addWinnerToHistory(gdoc)
	}
}

// ToCGP converts the game to a CGP string.
func ToCGP(cfg *wglconfig.Config, gdoc *ipc.GameDocument) (string, error) {
	dist, err := tilemapping.GetDistribution(cfg, gdoc.LetterDistribution)
	if err != nil {
		return "", err
	}
	rm := dist.TileMapping()
	fen := board.ToFEN(gdoc.Board, dist)
	var ss strings.Builder
	ss.WriteString(fen)
	ss.WriteString(" ")
	for i := gdoc.PlayerOnTurn; i < gdoc.PlayerOnTurn+uint32(len(gdoc.Players)); i++ {
		rack := gdoc.Racks[int(i)%len(gdoc.Players)]
		mls := tilemapping.FromByteArr(rack)
		for _, ml := range mls {
			uv := ml.UserVisible(rm, false)
			rc := utf8.RuneCountInString(uv)
			if rc > 1 {
				ss.WriteString("[")
			}
			ss.WriteString(uv)
			if rc > 1 {
				ss.WriteString("]")
			}
		}
		if i != gdoc.PlayerOnTurn+uint32(len(gdoc.Players))-1 {
			ss.WriteString("/")
		}
	}
	ss.WriteString(" ")
	for i := gdoc.PlayerOnTurn; i < gdoc.PlayerOnTurn+uint32(len(gdoc.Players)); i++ {
		score := gdoc.CurrentScores[int(i)%len(gdoc.Players)]
		ss.WriteString(strconv.Itoa(int(score)))
		if i != gdoc.PlayerOnTurn+uint32(len(gdoc.Players))-1 {
			ss.WriteString("/")
		}
	}
	ss.WriteString(" ")
	ss.WriteString(strconv.Itoa(int(gdoc.ScorelessTurns)))
	ss.WriteString(" ")
	ss.WriteString("lex ")
	ss.WriteString(gdoc.Lexicon)
	ss.WriteString("; ld ")
	ss.WriteString(gdoc.LetterDistribution)
	ss.WriteString(";")
	return ss.String(), nil
}

// clientEventRackTiles returns the rack tiles a move would use, played from
// the board as it stands.
func clientEventRackTiles(cfg *wglconfig.Config, gdoc *ipc.GameDocument, evt *ipc.ClientGameplayEvent) (tilemapping.MachineWord, error) {
	if evt.Type != ipc.ClientGameplayEvent_TILE_PLACEMENT && evt.Type != ipc.ClientGameplayEvent_EXCHANGE {
		return nil, nil
	}
	mw := tilemapping.FromByteArr(evt.MachineLetters)
	if len(evt.Tiles) > 0 {
		dist, err := tilemapping.GetDistribution(cfg, gdoc.LetterDistribution)
		if err != nil {
			return nil, err
		}
		if mw, err = tilemapping.ToMachineLetters(evt.Tiles, dist.TileMapping()); err != nil {
			return nil, err
		}
	}
	if evt.Type == ipc.ClientGameplayEvent_EXCHANGE {
		return mw, nil
	}
	row, col, dir := fromBoardGameCoords(evt.PositionCoords)
	rack, err := InferRackForPlay(gdoc, row, col, dir, mw)
	if err != nil {
		return nil, err
	}
	return tilemapping.FromByteArr(rack), nil
}

func clientEventToGameEvent(cfg *wglconfig.Config, evt *ipc.ClientGameplayEvent, gdoc *ipc.GameDocument) (*ipc.GameEvent, error) {
	playerid := gdoc.PlayerOnTurn
	rackmw := tilemapping.FromByteArr(gdoc.Racks[playerid])

	dist, err := tilemapping.GetDistribution(cfg, gdoc.LetterDistribution)
	if err != nil {
		return nil, err
	}
	if len(evt.Tiles) > 0 && len(evt.MachineLetters) > 0 {
		return nil, errors.New("cannot specify both tiles and machineletters")
	}
	switch evt.Type {
	case ipc.ClientGameplayEvent_TILE_PLACEMENT:
		row, col, dir := fromBoardGameCoords(evt.PositionCoords)
		var mw []tilemapping.MachineLetter
		var err error
		if len(evt.Tiles) > 0 {
			mw, err = tilemapping.ToMachineLetters(evt.Tiles, dist.TileMapping())
			if err != nil {
				return nil, err
			}
		} else {
			mw = tilemapping.FromByteArr(evt.MachineLetters)
		}

		// Infer what rack is needed for this play
		inferredRack, err := InferRackForPlay(gdoc, row, col, dir, mw)
		if err != nil {
			return nil, fmt.Errorf("could not infer rack: %w", err)
		}
		inferredMW := tilemapping.FromByteArr(inferredRack)

		// Determine if we need to use rack inference
		var rackToUse, knownRack []byte
		needsInference := len(gdoc.Racks[playerid]) == 0

		if gdoc.Type == ipc.GameType_ANNOTATED {
			knownRack = bytes.Clone(gdoc.Racks[playerid])
			rackToUse, err = revealTiles(cfg, gdoc, int(playerid), inferredMW)
			if err != nil {
				return nil, enhanceBagError(cfg, gdoc, err)
			}
			needsInference = false
		} else if !needsInference {
			// Check if the inferred rack is a subset of the current rack
			_, err = tilemapping.Leave(rackmw, inferredMW, false)
			if err != nil {
				return nil, enhanceRackError(cfg, gdoc, err)
			}
			rackToUse = gdoc.Racks[playerid]
		}

		if needsInference {
			// Use TileInventory to set the inferred rack, borrowing from opponent if needed
			inv := NewTileInventory(gdoc, cfg)
			err = inv.SetRack(int(playerid), inferredRack)
			if err != nil {
				return nil, enhanceBagError(cfg, gdoc, err)
			}
			rackToUse = inferredRack
		}

		return &ipc.GameEvent{
			Row:                 int32(row),
			Column:              int32(col),
			Direction:           dir,
			Type:                ipc.GameEvent_TILE_PLACEMENT_MOVE,
			Rack:                rackToUse,
			RackKnownBeforeMove: knownRack,
			PlayedTiles:         tilemapping.MachineWord(mw).ToByteArr(),
			Position:            evt.PositionCoords,
			PlayerIndex:         gdoc.PlayerOnTurn,
		}, nil

	case ipc.ClientGameplayEvent_PASS:
		var knownRack []byte
		if gdoc.Type == ipc.GameType_ANNOTATED {
			knownRack = bytes.Clone(gdoc.Racks[playerid]) // a pass shows nothing
		}
		return &ipc.GameEvent{
			Type:                ipc.GameEvent_PASS,
			Rack:                gdoc.Racks[playerid],
			RackKnownBeforeMove: knownRack,
			PlayerIndex:         gdoc.PlayerOnTurn,
		}, nil
	case ipc.ClientGameplayEvent_EXCHANGE:
		var mw []tilemapping.MachineLetter
		var err error
		if len(evt.Tiles) > 0 {
			mw, err = tilemapping.ToMachineLetters(evt.Tiles, dist.TileMapping())
			if err != nil {
				return nil, err
			}
		} else {
			mw = tilemapping.FromByteArr(evt.MachineLetters)
		}
		var knownRack []byte
		if gdoc.Type == ipc.GameType_ANNOTATED {
			knownRack = bytes.Clone(gdoc.Racks[playerid])
			if _, err = revealTiles(cfg, gdoc, int(playerid), mw); err != nil {
				return nil, enhanceBagError(cfg, gdoc, err)
			}
		} else if _, err = tilemapping.Leave(rackmw, mw, false); err != nil {
			// zeroIsPlaythrough=false: tiles (including blanks) must be in rack
			return nil, enhanceRackError(cfg, gdoc, err)
		}
		return &ipc.GameEvent{
			Type:                ipc.GameEvent_EXCHANGE,
			Rack:                gdoc.Racks[playerid],
			RackKnownBeforeMove: knownRack,
			Exchanged:           tilemapping.MachineWord(mw).ToByteArr(),
			PlayerIndex:         gdoc.PlayerOnTurn,
		}, nil
	case ipc.ClientGameplayEvent_CHALLENGE_PLAY:
		return &ipc.GameEvent{
			Type:                  ipc.GameEvent_CHALLENGE,
			PlayerIndex:           gdoc.PlayerOnTurn,
			Rack:                  gdoc.Racks[playerid],
			ChallengedWordIndices: evt.ChallengedWordIndices,
		}, nil

	}
	return nil, errors.New("unhandled evt type: " + evt.Type.String())
}

func fromBoardGameCoords(c string) (int, int, ipc.GameEvent_Direction) {
	vMatches := reVertical.FindStringSubmatch(c)
	var row, col int
	if len(vMatches) == 3 {
		// It's vertical
		row, _ = strconv.Atoi(vMatches[2])
		col = int(vMatches[1][0] - 'A')
		return row - 1, col, ipc.GameEvent_VERTICAL
	}
	hMatches := reHorizontal.FindStringSubmatch(c)
	if len(hMatches) == 3 {
		row, _ = strconv.Atoi(hMatches[1])
		col = int(hMatches[2][0] - 'A')
		return row - 1, col, ipc.GameEvent_HORIZONTAL
	}
	// It's inconvenient that this is actually a valid set of coordinates.
	// Maybe this function should return an error.
	return 0, 0, ipc.GameEvent_HORIZONTAL
}

func setTimedOut(ctx context.Context, gdoc *ipc.GameDocument, onturn uint32) error {
	log := zerolog.Ctx(ctx)
	log.Debug().Interface("playstate", gdoc.PlayState).Msg("timed out!")
	// The losing player always overtimes by the maximum amount.
	// Not less, even if no moves in the final minute.
	// Not more, even if game is abandoned and resumed/adjudicated much later.
	gdoc.Timers.TimeRemaining[onturn] = int64(gdoc.Timers.MaxOvertime * -60000)
	gdoc.Events = append(gdoc.Events, &ipc.GameEvent{
		Type:            ipc.GameEvent_TIMED_OUT,
		PlayerIndex:     onturn,
		MillisRemaining: int32(gdoc.Timers.TimeRemaining[onturn]),
	})
	gdoc.Players[onturn].Quit = true
	winner, found := findOnlyNonquitter(gdoc)
	if found {
		gdoc.Winner = int32(winner)
		gdoc.EndReason = ipc.GameEndReason_TIME
		gdoc.PlayState = ipc.PlayState_GAME_OVER
	} else {
		err := assignTurnToNextNonquitter(gdoc, onturn)
		if err != nil {
			return err
		}
	}
	// perform endgame duties outside of the scope of this
	return nil
}

func findOnlyNonquitter(gdoc *ipc.GameDocument) (int, bool) {
	numQuit := 0
	nPlayers := len(gdoc.Players)
	winner := 0
	for i := range gdoc.Players {
		if gdoc.Players[i].Quit {
			numQuit++
		} else {
			winner = i
		}
	}
	if nPlayers == numQuit+1 {
		return winner, true
	}
	return -1, false
}

func assignTurnToNextNonquitter(gdoc *ipc.GameDocument, start uint32) error {
	if gdoc.PlayState == ipc.PlayState_GAME_OVER {
		// Game is already over, don't bother changing on-turn
		return nil
	}
	i := (start + uint32(1)) % uint32(len(gdoc.Players))
	for i != start {
		if !gdoc.Players[i].Quit {
			gdoc.PlayerOnTurn = i
			log.Debug().Uint32("on-turn", i).Msg("assign-turn")
			return nil
		}
		i = (i + uint32(1)) % uint32(len(gdoc.Players))
	}
	return errors.New("everyone quit")

}

// XXX need a TimedOut function here as well.
// XXX: no, put it in the top level.

// LogTileState logs the current tile distribution for debugging
func LogTileState(gdoc *ipc.GameDocument, label string) {
	bagCount := len(gdoc.Bag.Tiles)
	rack0Count := len(gdoc.Racks[0])
	rack1Count := len(gdoc.Racks[1])

	// Count tiles on board
	boardCount := 0
	if gdoc.Board != nil {
		for _, tile := range gdoc.Board.Tiles {
			if tile != 0 {
				boardCount++
			}
		}
	}

	total := bagCount + rack0Count + rack1Count + boardCount

	log.Debug().
		Str("label", label).
		Int("bag", bagCount).
		Int("rack0", rack0Count).
		Int("rack1", rack1Count).
		Int("board", boardCount).
		Int("total", total).
		Msg("tile-state")
}
