// Applying moves to a state.
//
// This is the state machine: the part that decides what a position becomes
// after a player acts. It is deliberately separate from scoring and legality
// (score.go, board.go), which only ask questions and never mutate.
//
// Every Apply function reports what it did through an ApplyResult rather than
// writing events itself. macondo mutates a GameHistory in place, which is why
// liwords has to patch the result afterwards -- reassigning whose clock ran
// during an unsuccessful-challenge turn loss (pkg/gameplay/game.go:437), and
// setting the triple-challenge end reason macondo cannot know about
// (pkg/gameplay/game.go:469). Returning a description instead lets the caller
// build its events correctly the first time.
//
// The order of operations follows macondo's playMove (game/game.go) closely,
// because the two have to agree tile for tile during the shadow-compare phase.
// Where this deviates, the reason is in a comment.

package xwordgame

import (
	"errors"
	"fmt"
	"strings"

	"github.com/domino14/word-golib/tilemapping"
)

// MaxScorelessTurns is the number of consecutive scoreless turns that ends a
// game. Six is standard across every variant we support, though in OMGNums they
// count only once a play is on the board; see endIfScorelessStalemate.
const MaxScorelessTurns = 6

// Refusals of a player's move are shown to the player as they are, so they
// carry no package prefix, and where macondo refused the same move they use
// its wording: players, and searches of the logs for refused plays, know
// those messages.
var (
	errGameIsOver          = errors.New("cannot play a move on a game that is over")
	errOnlyPassOrChallenge = errors.New("you can only pass or challenge")
)

// InvalidWordsError reports a tile play rejected under the void challenge rule,
// carrying the words that failed.
//
// pkg/gameplay currently recovers this information by calling FormedWords again
// after ValidateMove has failed and inferring the case from the pair of results
// (game.go:511). A typed error makes that unnecessary.
type InvalidWordsError struct {
	Words []tilemapping.MachineWord
	// Visible is Words as the player sees them, blanks in lower case.
	Visible []string
}

// Error is macondo's message for the same refusal, word for word: the
// invalid-word-play log line and the tooling that searches for it read it.
func (e *InvalidWordsError) Error() string {
	return "the play contained invalid words: " + strings.Join(e.Visible, ", ")
}

// errTileNotOnRack names the first tile the move asks for that the rack does
// not hold, as macondo's message does.
func (s *State) errTileNotOnRack(r *Rules, tiles []tilemapping.MachineLetter) error {
	have := s.rackCounts(int(s.OnTurn))
	for _, ml := range tiles {
		n, err := normalizeRackTile(ml)
		if err != nil {
			return err
		}
		if have[n] == 0 {
			return fmt.Errorf("your play contained a tile not in your rack: %s",
				n.UserVisible(r.LetterDistribution.TileMapping(), false))
		}
		have[n]--
	}
	return errors.New("your play contained a tile not in your rack")
}

// ApplyResult describes the side effects of applying a move: everything the
// caller needs to write the corresponding events and notify players. The state
// itself has already been updated.
type ApplyResult struct {
	// Score is what the move earned, and WordsFormed is what it spelled. Both
	// are zero-valued for anything but a tile play.
	Score       int32
	WordsFormed []tilemapping.MachineWord
	// Bingo reports that the play used a full rack.
	Bingo bool
	// Drew is the tiles taken from the bag to replenish the rack.
	Drew []tilemapping.MachineLetter
	// WentOut reports that the player played their last tile. Under a non-void
	// challenge rule that means the game is waiting for a final pass rather
	// than over.
	WentOut bool

	// GameOver reports whether this move ended the game.
	GameOver bool
	// Winner is set only when the ending itself decided who won, rather than
	// the score deciding it -- a timeout, currently. It is -1 otherwise.
	Winner int8

	// TimeAttributedTo is the player whose clock this move should be charged
	// to, or -1 if none.
	//
	// It is nearly always the player who was on turn, and saying so explicitly
	// is what makes the referee-generated moves safe. macondo synthesises an
	// unsuccessful-challenge turn loss with no notion of a clock, which is why
	// pkg/gameplay/game.go:437 has to flip the player on turn, record the time
	// and flip back. A caller reading this field does not have to.
	TimeAttributedTo int8

	// EndRackBonus is the bonus awarded to the player who went out, normally
	// two times the opponent's rack, and EndRackBonusPlayer is who received it.
	// EndRackBonusPlayer is -1 when no bonus was awarded. EndRackTransferred
	// says the opponent also lost those points (Rules.TransferEndRack).
	EndRackBonus       int32
	EndRackBonusPlayer int8
	EndRackTransferred bool

	// ScorelessPenalties is set when the six-scoreless-turns rule ended the
	// game, holding the points deducted from each player for their own
	// remaining rack. It is nil otherwise.
	ScorelessPenalties *[MaxPlayers]int32
}

func newApplyResult() *ApplyResult {
	return &ApplyResult{EndRackBonusPlayer: -1, Winner: -1, TimeAttributedTo: -1}
}

// ValidateMove reports whether the player on turn may make this move, and for a
// tile play returns the words it would form. It does not mutate the state.
//
// A challenge is not validated here: settling one needs the position from
// before the challenged play, so it goes through AdjudicateChallenge.
func (s *State) ValidateMove(r *Rules, m *Move) ([]tilemapping.MachineWord, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	if s.PlayState == GameOver {
		return nil, errGameIsOver
	}
	switch m.Type {
	case MoveTypePass:
		// Always legal, and the only way out of WaitingForFinalPass besides a
		// challenge.
		return nil, nil

	case MoveTypeExchange:
		if s.PlayState == WaitingForFinalPass {
			return nil, errOnlyPassOrChallenge
		}
		if err := checkTileCodes(r.LetterDistribution, m); err != nil {
			return nil, err
		}
		if len(m.Tiles) == 0 {
			return nil, errors.New("an exchange must name at least one tile")
		}
		if len(m.Tiles) > s.RackSize() {
			return nil, fmt.Errorf("cannot exchange %d tiles, a rack holds %d",
				len(m.Tiles), s.RackSize())
		}
		if remaining := s.TilesRemaining(); remaining < r.exchangeLimit() {
			return nil, fmt.Errorf("not allowed to exchange with fewer than %d tiles in the bag",
				r.exchangeLimit())
		}
		// With a limit below seven (FISE, FILE) a player can name more tiles
		// than the bag holds. Refuse it here, before anything moves: the draw
		// would fail after the tiles had already left the rack. macondo refuses
		// it too, from inside its bag's Exchange.
		if remaining := s.TilesRemaining(); len(m.Tiles) > remaining {
			return nil, fmt.Errorf("cannot exchange %d tiles, the bag holds %d",
				len(m.Tiles), remaining)
		}
		if !s.RackHas(int(s.OnTurn), m.Tiles) {
			return nil, s.errTileNotOnRack(r, m.Tiles)
		}
		return nil, nil

	case MoveTypePlay:
		if s.PlayState == WaitingForFinalPass {
			return nil, errOnlyPassOrChallenge
		}
		if err := checkTileCodes(r.LetterDistribution, m); err != nil {
			return nil, err
		}
		if m.TilesPlayed() > s.RackSize() {
			return nil, errors.New("your play contained too many tiles")
		}
		var buf [MaxRackTiles]tilemapping.MachineLetter
		played := m.RackTiles(r.LetterDistribution.TileMapping(), buf[:0])
		if !s.RackHas(int(s.OnTurn), played) {
			return nil, s.errTileNotOnRack(r, played)
		}
		if err := s.errorIfIllegalPlay(r.Layout, m, r.TrustRecordedPlays); err != nil {
			return nil, err
		}
		words, err := s.FormedWords(m)
		if err != nil {
			return nil, err
		}
		if r.ChallengeRule == ChallengeRuleVoid && !r.TrustRecordedPlays {
			// Under void there is no challenge to catch a phony, so the
			// referee refuses it up front.
			if r.Lexicon == nil {
				return nil, errors.New("xwordgame: the void challenge rule needs a lexicon to validate plays")
			}
			if bad := invalidWords(r.Lexicon, words, r.Variant); len(bad) > 0 {
				alph := r.LetterDistribution.TileMapping()
				vis := make([]string, len(bad))
				for i, w := range bad {
					vis[i] = w.UserVisible(alph)
				}
				return nil, &InvalidWordsError{Words: bad, Visible: vis}
			}
		}
		return words, nil
	}
	return nil, fmt.Errorf("xwordgame: %s is not a move a player can submit", m.Type)
}

// checkTileCodes refuses a play or exchange naming a tile that is not in the
// game's alphabet: a code past its last letter, or a blank designated as
// nothing (or as another blank). Racks would accept such a tile -- they only
// bound it by the largest alphabet -- and the board would then hold a letter
// no word can contain. The client's letters reach here through ToMachineWord,
// which cannot produce one, but nothing here may rely on that.
//
// A choice tile (OMGNums' ±) must be played as one of its choices, and a blank
// stands for an ordinary tile, not a choice tile or a choice made on one.
//
// In a play, the zero tile marks a played-through square. In an exchange it
// is the blank, and a designated blank is taken as the blank, as racks store
// it.
func checkTileCodes(ld *tilemapping.LetterDistribution, m *Move) error {
	tm := ld.TileMapping()
	n := int(tm.NumLetters())
	for _, ml := range m.Tiles {
		letter := int(ml.Unblank())
		switch {
		case ml == 0:
			continue
		case ml.IsBlanked() && letter == 0:
			if m.Type == MoveTypeExchange {
				continue
			}
			return errors.New("a blank must be played as a letter")
		case letter >= n:
			return fmt.Errorf("tile %d is not in the alphabet", ml)
		case m.Type == MoveTypeExchange:
			continue
		case isChoiceTile(tm, ml.Unblank()):
			return fmt.Errorf("the %s tile must be played as one of its choices",
				tm.Letter(ml.Unblank()))
		case ml.IsBlanked() && tm.RackLetter(ml.Unblank()) != ml.Unblank():
			return fmt.Errorf("a blank can't be played as %s", tm.Letter(ml.Unblank()))
		}
	}
	return nil
}

// isChoiceTile reports whether other letters are played from this tile, so that
// the tile itself never appears on the board.
func isChoiceTile(tm *tilemapping.TileMapping, ml tilemapping.MachineLetter) bool {
	for l := range tilemapping.MachineLetter(tm.NumLetters()) {
		if l != ml && tm.RackLetter(l) == ml {
			return true
		}
	}
	return false
}

// ApplyMove validates and applies a move by the player on turn.
//
// Passing a nil Rand uses DefaultRand. Challenges are refused here; see
// AdjudicateChallenge.
func (s *State) ApplyMove(r *Rules, rng Rand, m *Move) (*ApplyResult, error) {
	switch m.Type {
	case MoveTypePlay:
		return s.ApplyPlacement(r, rng, m)
	case MoveTypeExchange:
		return s.ApplyExchange(r, rng, m)
	case MoveTypePass:
		return s.ApplyPass(r)
	case MoveTypeChallenge:
		return nil, errors.New("xwordgame: settle a challenge with AdjudicateChallenge, which needs the previous position")
	}
	return nil, fmt.Errorf("xwordgame: %s is not a move a player can submit", m.Type)
}

// ApplyPlacement plays tiles on the board for the player on turn.
func (s *State) ApplyPlacement(r *Rules, rng Rand, m *Move) (*ApplyResult, error) {
	if m.Type != MoveTypePlay {
		return nil, fmt.Errorf("xwordgame: expected a tile placement, got %s", m.Type)
	}
	words, err := s.ValidateMove(r, m)
	if err != nil {
		return nil, err
	}
	score, err := s.scoreMove(r.Layout, r.LetterDistribution, r.bingoBonus(), m)
	if err != nil {
		return nil, err
	}

	p := int(s.OnTurn)
	res := newApplyResult()
	res.Score = int32(score)
	res.WordsFormed = words
	res.TimeAttributedTo = int8(p)

	s.PlaceMoveTiles(m)
	// Only the fresh tiles come off the rack. m.Tiles is the play's whole span,
	// including zero markers for squares that were already covered; handing
	// those to TakeFromRack would ask the player to give up a blank per
	// played-through square.
	//
	// Validated above, so this cannot fail; checking keeps a future change from
	// silently desynchronising the rack from the board.
	var played [MaxRackTiles]tilemapping.MachineLetter
	if err := s.TakeFromRack(p, m.RackTiles(r.LetterDistribution.TileMapping(), played[:0])); err != nil {
		return nil, err
	}

	// Replenish. macondo draws at most TilesPlayed rather than filling the rack
	// (game.go, playMove). The two agree whenever the rack was full, which it
	// always is while the bag still has tiles: once a draw comes up short the
	// bag is empty and neither draws anything. Matching macondo keeps the
	// shadow comparison quiet.
	var buf [MaxRackTiles]tilemapping.MachineLetter
	drawn, n := s.DrawAtMost(rng, m.TilesPlayed(), buf[:0])
	if n > 0 {
		if err := s.AddToRack(p, drawn); err != nil {
			return nil, err
		}
		res.Drew = append([]tilemapping.MachineLetter(nil), drawn...)
	}

	s.Scores[p] += res.Score
	s.PlayerTurns[p]++
	if m.TilesPlayed() == s.RackSize() {
		s.Bingos[p]++
		res.Bingo = true
	}
	// A tile play always resets the counter, even when it scores nothing: no
	// international rule treats tiles going onto the board as a scoreless turn.
	// Because of that the six-scoreless-turns rule cannot fire here, which is
	// why this path does not check it.
	s.ScorelessTurns = 0

	// Set before the endgame check below, not after: going out under the void
	// rule ends the game there and clearing the challengeable play is part of
	// ending it. Assigning afterwards would put it straight back.
	s.LastWordsFormed = words

	if s.rackLens[p] == 0 {
		res.WentOut = true
		if r.ChallengeRule != ChallengeRuleVoid {
			// The opponent still gets to pass or challenge, so the game is not
			// over yet. This is the state with no corresponding event, and
			// losing it is what corrupted 944 games.
			s.PlayState = WaitingForFinalPass
		} else {
			if err := s.goOut(r, p, res); err != nil {
				return nil, err
			}
		}
	}

	// The turn passes even when the game just ended, matching macondo. For
	// WaitingForFinalPass it has to: the opponent is the one who must act.
	s.OnTurn = otherPlayer(s.OnTurn)
	s.TurnNum++
	return res, nil
}

// ApplyExchange swaps tiles from the rack of the player on turn for fresh ones.
func (s *State) ApplyExchange(r *Rules, rng Rand, m *Move) (*ApplyResult, error) {
	if m.Type != MoveTypeExchange {
		return nil, fmt.Errorf("xwordgame: expected an exchange, got %s", m.Type)
	}
	if _, err := s.ValidateMove(r, m); err != nil {
		return nil, err
	}

	p := int(s.OnTurn)
	res := newApplyResult()
	res.TimeAttributedTo = int8(p)

	// Copy the tiles before touching the rack. A caller can reasonably build an
	// exchange straight from State.Rack, whose slice aliases the rack storage;
	// taking the tiles off rewrites that storage, and the discards handed to
	// the bag afterwards would be whatever landed in those slots. The tiles
	// returned would not be the tiles exchanged, and the count would still
	// balance, so only a conservation check would notice.
	var discards [MaxRackTiles]tilemapping.MachineLetter
	n := copy(discards[:], m.Tiles)
	exchanged := discards[:n]

	// Off the rack first, then draw, then the discards go back -- so a player
	// cannot draw back what they just threw away. See State.Exchange.
	if err := s.TakeFromRack(p, exchanged); err != nil {
		return nil, err
	}
	var buf [MaxRackTiles]tilemapping.MachineLetter
	drawn, err := s.Exchange(rng, exchanged, buf[:0])
	if err != nil {
		return nil, err
	}
	if err := s.AddToRack(p, drawn); err != nil {
		return nil, err
	}
	res.Drew = append([]tilemapping.MachineLetter(nil), drawn...)

	s.ScorelessTurns++
	s.PlayerTurns[p]++
	if !s.endIfScorelessStalemate(r, res) {
		s.OnTurn = otherPlayer(s.OnTurn)
	}
	s.TurnNum++
	s.LastWordsFormed = nil
	return res, nil
}

// ApplyPass applies a pass by the player on turn.
//
// A pass is also how an unsuccessful challenge under the DOUBLE rule takes
// effect: the state transition is identical and only the event the caller
// writes differs. That is how macondo models it too -- MoveTypePass and
// MoveTypeUnsuccessfulChallengePass share a branch in playMove.
func (s *State) ApplyPass(r *Rules) (*ApplyResult, error) {
	if err := r.validate(); err != nil {
		return nil, err
	}
	if s.PlayState == GameOver {
		return nil, errGameIsOver
	}
	res := newApplyResult()
	res.TimeAttributedTo = int8(s.OnTurn)

	if s.PlayState == WaitingForFinalPass {
		// The opponent played out their rack and this pass confirms it. The
		// bonus goes to the player who went out, not to the one passing: this
		// pass is a virtual turn that exists only to close the game.
		if err := s.goOut(r, int(otherPlayer(s.OnTurn)), res); err != nil {
			return nil, err
		}
		// The turn still passes. Whose turn it is means nothing once the game
		// is over, but macondo flips here -- its playMove flips unconditionally
		// unless the scoreless rule ended the game -- and ApplyScorelessPenalties
		// already matches that. Agreeing keeps the shadow comparison quiet.
		s.OnTurn = otherPlayer(s.OnTurn)
		s.TurnNum++
		s.LastWordsFormed = nil
		return res, nil
	}

	s.ScorelessTurns++
	s.PlayerTurns[s.OnTurn]++
	if !s.endIfScorelessStalemate(r, res) {
		s.OnTurn = otherPlayer(s.OnTurn)
	}
	s.TurnNum++
	s.LastWordsFormed = nil
	return res, nil
}

// endIfScorelessStalemate ends the game if the scoreless-turn counter has just
// reached the limit, and reports whether it did.
//
// The comparison is exact rather than >=, matching macondo. Every path that
// touches the counter moves it by one, so it cannot step over the limit; an
// inexact comparison would only paper over a bug elsewhere.
//
// An OMGNums game doesn't end this way until a play is on the board (one
// challenged off isn't), however many turns go by, as in macondo. The counter
// passes the limit then, and may even wrap, but it only matters once a play
// has put it back to zero.
func (s *State) endIfScorelessStalemate(r *Rules, res *ApplyResult) bool {
	if s.ScorelessTurns != MaxScorelessTurns {
		return false
	}
	if r.Variant == VarOMGNums && s.IsBoardEmpty() {
		return false
	}
	penalties := s.ApplyScorelessPenalties(r.LetterDistribution)
	res.GameOver = true
	res.ScorelessPenalties = &penalties
	return true
}
