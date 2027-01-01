package entity

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/domino14/macondo/board"
	"github.com/domino14/macondo/game"
	"github.com/lithammer/shortuuid/v4"
	"github.com/woogles-io/liwords/pkg/xwordgame"
	"github.com/woogles-io/liwords/pkg/xwordgame/omgnums"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// ErrSeekGone is returned when a seek is accepted after it was taken or
// canceled.
var ErrSeekGone = errors.New("This game is no longer available.")

// ErrMatchRequestOpen is returned for a real-time match request to a player
// who already has one open from the same seeker.
var ErrMatchRequestOpen = errors.New("You already have a match request open to that player.")

type SoughtGameType int

const (
	TypeSeek SoughtGameType = iota
	TypeNone
)

type SoughtGame struct {
	SeekRequest *pb.SeekRequest
}

func NewSoughtGame(seekRequest *pb.SeekRequest) *SoughtGame {
	sg := &SoughtGame{
		SeekRequest: seekRequest,
	}

	sg.SeekRequest.GameRequest.RequestId = shortuuid.New()
	// Note that even though sought games are never rematches,
	// we must set the OriginalRequestId since they can start
	// a streak of rematches, from which an OriginalRequestId
	// is needed.
	if sg.SeekRequest.GameRequest.OriginalRequestId == "" {
		sg.SeekRequest.GameRequest.OriginalRequestId =
			sg.SeekRequest.GameRequest.RequestId
	}
	return sg
}

func (sg *SoughtGame) ID() (string, error) {
	sr, err := getSeekRequest(sg)
	if err != nil {
		return "", err
	}
	if sr.GameRequest == nil {
		return "", errors.New("nil game request on seek request")
	}
	return sr.GameRequest.RequestId, nil
}

func (sg *SoughtGame) SeekerConnID() (string, error) {
	sr, err := getSeekRequest(sg)
	if err != nil {
		return "", err
	}
	return sr.SeekerConnectionId, nil
}

func (sg *SoughtGame) ReceiverConnID() (string, error) {
	sr, err := getSeekRequest(sg)
	if err != nil {
		return "", err
	}
	return sr.ReceiverConnectionId, nil
}

func (sg *SoughtGame) SeekerUserID() (string, error) {
	sr, err := getSeekRequest(sg)
	if err != nil {
		return "", err
	}
	if sr.User == nil {
		return "", errors.New("nil user for seek request")
	}
	return sr.User.UserId, nil
}

func (sg *SoughtGame) ReceiverUserID() (string, error) {
	sr, err := getSeekRequest(sg)
	if err != nil {
		return "", err
	}
	if sr.ReceivingUser == nil {
		return "", errors.New("nil receiving user on seek request")
	}
	return sr.ReceivingUser.UserId, nil
}

func (sg *SoughtGame) ReceiverDisplayName() (string, error) {
	sr, err := getSeekRequest(sg)
	if err != nil {
		return "", err
	}
	if sr.ReceivingUser == nil {
		return "", errors.New("nil receiving user on seek request")
	}
	return sr.ReceivingUser.DisplayName, nil
}

func (sg *SoughtGame) ReceiverIsPermanent() (bool, error) {
	sr, err := getSeekRequest(sg)
	if err != nil {
		return false, err
	}
	return sr.ReceiverIsPermanent, nil
}

func getSeekRequest(sg *SoughtGame) (*pb.SeekRequest, error) {
	if sg.SeekRequest != nil {
		return sg.SeekRequest, nil
	}
	return nil, errors.New("nil seek request on sought game")
}

func isEnglish(lexicon string) bool {
	return strings.HasPrefix(lexicon, "NWL") ||
		strings.HasPrefix(lexicon, "CSW") ||
		strings.HasPrefix(lexicon, "ECWL")
}

// ValidateGameRequest validates a generic game request.
func ValidateGameRequest(ctx context.Context, req *pb.GameRequest) error {
	if req == nil {
		return errors.New("game request is missing")
	}
	if req.Rules == nil {
		return errors.New("game rules are missing")
	}

	// Correspondence games have different time limits
	if req.GameMode == pb.GameMode_CORRESPONDENCE {
		if req.InitialTimeSeconds < 3600 { // 1 hour minimum
			return errors.New("correspondence games must have at least 1 hour initial time")
		}
		if req.InitialTimeSeconds > 432000 { // 5 days maximum
			return errors.New("correspondence games cannot exceed 5 days per turn")
		}
		// For correspondence, max overtime should be 0 (use time bank instead)
		if req.MaxOvertimeMinutes != 0 {
			return errors.New("correspondence games cannot use max overtime")
		}
		// Validate time bank for correspondence games
		if req.TimeBankMinutes < 0 {
			return errors.New("time bank minutes cannot be negative")
		}
		// Optional: set a reasonable max for time bank (e.g., 30 days = 43200 minutes)
		if req.TimeBankMinutes > 43200 {
			return errors.New("time bank cannot exceed 30 days")
		}
	} else {
		// Real-time game validation
		if req.InitialTimeSeconds < 15 {
			return errors.New("the initial time must be at least 15 seconds")
		}
		if req.MaxOvertimeMinutes < 0 || req.MaxOvertimeMinutes > 10 {
			return errors.New("overtime minutes must be between 0 and 10")
		}
		if req.IncrementSeconds < 0 {
			return errors.New("you cannot have a negative time increment")
		}
		if req.IncrementSeconds > 60 {
			return errors.New("time increment must be at most 60 seconds")
		}
		if req.MaxOvertimeMinutes > 0 && req.IncrementSeconds > 0 {
			return errors.New("you can have increments or max overtime, but not both")
		}
		// Real-time games should not use time bank
		if req.TimeBankMinutes != 0 {
			return errors.New("only correspondence games can use time bank")
		}
	}

	if !slices.Contains(AllowedNewGameLexica, req.Lexicon) {
		return fmt.Errorf("%s is not a supported lexicon", req.Lexicon)
	}

	// Always derive this from the lexicon; whatever the client sent is
	// irrelevant at best, and at worst it's a distribution whose alphabet
	// doesn't match the lexicon, which panics the bot's move generator.
	ld, err := LetterDistributionForLexicon(req.Lexicon)
	if err != nil {
		return err
	}
	// OMGNums has equations in place of words, and its own board and tiles.
	isOMGNums := req.Rules.VariantName == string(xwordgame.VarOMGNums)
	if isOMGNums != (req.Lexicon == omgnums.LexiconName) {
		return errors.New("that lexicon is not supported for this variant")
	}
	if isOMGNums {
		req.Rules.BoardLayoutName = xwordgame.OMGNumsLayout
		req.Rules.LetterDistributionName = ld
		return nil
	}
	if req.Rules.BoardLayoutName == xwordgame.OMGNumsLayout {
		return errors.New("that board is not supported for this variant")
	}
	// Modify the game request if the variant calls for it. A super variant
	// plays its lexicon's 200-tile set on the 21x21 board; the sets that
	// exist are the English one, for the lexica isEnglish names, the Catalan
	// one, and the German one.
	if req.Rules.VariantName == string(game.VarClassicSuper) ||
		req.Rules.VariantName == string(game.VarWordSmogSuper) {
		super, ok := SuperLetterDistribution(ld)
		if !ok || (ld == "english" && !isEnglish(req.Lexicon)) {
			return errors.New("that lexicon is not supported for this variant")
		}
		req.Rules.BoardLayoutName = board.SuperCrosswordGameLayout
		req.Rules.LetterDistributionName = super
	} else {
		req.Rules.LetterDistributionName = ld
	}

	return nil
}

func (sg *SoughtGame) Value() (driver.Value, error) {
	return json.Marshal(sg)
}

func (sg *SoughtGame) Scan(value interface{}) error {
	fmt.Println("tryna scan", value)
	b, ok := value.([]byte)
	if !ok {
		return errors.New("type assertion to []byte failed for sought game")
	}

	return json.Unmarshal(b, &sg)
}
