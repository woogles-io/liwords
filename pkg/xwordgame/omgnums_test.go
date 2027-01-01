package xwordgame

import (
	"testing"

	"github.com/domino14/word-golib/tilemapping"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/xwordgame/omgnums"
)

// omgnumsFixture is an empty board, a full bag and OMGNums' rules, with
// equations checked as they are played.
func omgnumsFixture(t *testing.T) (*State, *Rules) {
	t.Helper()
	layout, err := NamedLayout(OMGNumsLayout)
	if err != nil {
		t.Fatal(err)
	}
	lex, err := omgnums.Load(&testConfig)
	if err != nil {
		t.Fatal(err)
	}
	r := &Rules{
		Layout:             layout,
		LetterDistribution: testLetterDistribution(t, "omgnums"),
		Lexicon:            lex,
		Variant:            VarOMGNums,
		ChallengeRule:      ChallengeRuleVoid,
		ExchangeLimit:      OMGNumsExchangeLimit,
		RackSize:           OMGNumsRackSize,
		BingoBonus:         OMGNumsBingoBonus,
		TransferEndRack:    true,
	}
	s, err := NewStateFor(r)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FillBag(r.LetterDistribution); err != nil {
		t.Fatal(err)
	}
	return s, r
}

func rackTiles(t *testing.T, r *Rules, s string) tilemapping.MachineWord {
	t.Helper()
	mw, err := tilemapping.ToRackLetters(s, r.LetterDistribution.TileMapping())
	if err != nil {
		t.Fatal(err)
	}
	return mw
}

func boardTiles(t *testing.T, r *Rules, s string) tilemapping.MachineWord {
	t.Helper()
	mw, err := tilemapping.ToMachineLetters(s, r.LetterDistribution.TileMapping())
	if err != nil {
		t.Fatal(err)
	}
	return mw
}

func TestOMGNumsTiles(t *testing.T) {
	is := is.New(t)
	s, r := omgnumsFixture(t)
	is.Equal(s.TilesRemaining(), 100)
	n, err := s.DrawToFull(seededRand(), 0)
	is.NoErr(err)
	is.Equal(n, 8)
	is.NoErr(s.ValidateTileConservation(r.LetterDistribution))
}

func TestOMGNumsLayout(t *testing.T) {
	is := is.New(t)
	_, r := omgnumsFixture(t)
	classic, err := NamedLayout(CrosswordGameLayout)
	is.NoErr(err)
	triples := map[[2]int]bool{{4, 4}: true, {4, 10}: true, {10, 4}: true, {10, 10}: true, {7, 7}: true}
	for row := range 15 {
		for col := range 15 {
			want := classic.Bonus(row, col)
			if triples[[2]int{row, col}] {
				want = classic.Bonus(1, 5) // a triple letter
			}
			is.Equal(r.Layout.Bonus(row, col), want)
		}
	}
}

// The case macondo's engine and rules are tested with: eight tiles, the blank
// as 17, 48 points and 40 for the bingo.
func TestOMGNumsBingo(t *testing.T) {
	is := is.New(t)
	s, r := omgnumsFixture(t)
	is.NoErr(s.AssignRack(0, rackTiles(t, r, "123+=?×5")))
	res, err := s.ApplyPlacement(r, seededRand(), NewPlacementMove(7, 0, false, boardTiles(t, r, "1+2×?[17]=35")))
	is.NoErr(err)
	is.Equal(res.Score, int32(88))
	is.True(res.Bingo)
	is.Equal(s.RackLen(0), 8)
	is.NoErr(s.ValidateTileConservation(r.LetterDistribution))
}

func TestOMGNumsSevenTilesIsNoBingo(t *testing.T) {
	is := is.New(t)
	s, r := omgnumsFixture(t)
	is.NoErr(s.AssignRack(0, rackTiles(t, r, "123+=6×5")))
	res, err := s.ApplyPlacement(r, seededRand(), NewPlacementMove(7, 4, false, boardTiles(t, r, "1+5=6")))
	is.NoErr(err)
	is.True(!res.Bingo)
	is.Equal(s.Bingos[0], uint16(0))
}

func TestOMGNumsChoiceTile(t *testing.T) {
	is := is.New(t)
	s, r := omgnumsFixture(t)
	alph := r.LetterDistribution.TileMapping()
	is.NoErr(s.AssignRack(0, rackTiles(t, r, "12±3=456")))
	before := s.Clone()

	// The ± has to be decided, and a blank is never one of its choices.
	for _, tiles := range []string{"1±2=3", "1?⊕2=3", "1?±2=3"} {
		_, err := s.ValidateMove(r, NewPlacementMove(7, 4, false, boardTiles(t, r, tiles)))
		is.True(err != nil)
	}
	// An ordinary + isn't on this rack, and neither is the [×÷].
	for _, tiles := range []string{"1+2=3", "1⊗2=2"} {
		_, err := s.ValidateMove(r, NewPlacementMove(7, 4, false, boardTiles(t, r, tiles)))
		is.True(err != nil)
	}
	is.True(s.Equal(before))

	_, err := s.ApplyPlacement(r, seededRand(), NewPlacementMove(7, 4, false, boardTiles(t, r, "1⊕2=3")))
	is.NoErr(err)
	is.Equal(alph.Letter(s.Board()[7*15+5]), "⊕")
	is.NoErr(s.ValidateTileConservation(r.LetterDistribution))
}

func TestOMGNumsInvalidEquationRefused(t *testing.T) {
	is := is.New(t)
	s, r := omgnumsFixture(t)
	is.NoErr(s.AssignRack(0, rackTiles(t, r, "1234+==×")))
	_, err := s.ValidateMove(r, NewPlacementMove(7, 4, false, boardTiles(t, r, "1+2=4")))
	_, ok := err.(*InvalidWordsError)
	is.True(ok)
}

// A phony with a choice tile and a blank comes back as the tiles it was
// played from.
func TestOMGNumsChallenge(t *testing.T) {
	is := is.New(t)
	s, r := omgnumsFixture(t)
	r.ChallengeRule = ChallengeRuleDouble
	is.NoErr(s.AssignRack(0, rackTiles(t, r, "?2±3=456")))
	_, err := s.DrawToFull(seededRand(), 1)
	is.NoErr(err)
	prev := s.Clone()
	_, err = s.ApplyPlacement(r, seededRand(), NewPlacementMove(7, 4, false, boardTiles(t, r, "?9⊖2=3")))
	is.NoErr(err)
	out, err := s.AdjudicateChallenge(ChallengeParams{Rules: r, Prev: prev})
	is.NoErr(err)
	is.True(out.PhonyReturned)
	is.Equal(s.Rack(0), prev.Rack(0))
	is.Equal(s.Scores[0], int32(0))
	is.NoErr(s.ValidateTileConservation(r.LetterDistribution))
}

func TestOMGNumsExchange(t *testing.T) {
	is := is.New(t)
	s, r := omgnumsFixture(t)
	for p := range MaxPlayers {
		_, err := s.DrawToFull(seededRand(), p)
		is.NoErr(err)
	}
	full := append(tilemapping.MachineWord(nil), s.Rack(0)...)
	_, err := s.ValidateMove(r, NewExchangeMove(full))
	is.NoErr(err) // all eight

	var buf [100]tilemapping.MachineLetter
	leave := func(n int) {
		s.DrawAtMost(seededRand(), s.TilesRemaining()-n, buf[:0])
		is.Equal(s.TilesRemaining(), n)
	}
	leave(5)
	_, err = s.ValidateMove(r, NewExchangeMove(full[:5]))
	is.NoErr(err)
	_, err = s.ValidateMove(r, NewExchangeMove(full[:6]))
	is.True(err != nil) // more than the bag holds
	leave(4)
	_, err = s.ValidateMove(r, NewExchangeMove(full[:1]))
	is.True(err != nil) // under five in the bag
}

// Going out takes the other rack's value off its holder.
func TestOMGNumsGoingOut(t *testing.T) {
	for _, rule := range []ChallengeRule{ChallengeRuleVoid, ChallengeRuleDouble} {
		is := is.New(t)
		s, r := omgnumsFixture(t)
		r.ChallengeRule = rule
		is.NoErr(s.AssignRack(0, rackTiles(t, r, "1+2=3")))
		is.NoErr(s.AssignRack(1, rackTiles(t, r, "[19]5")))
		var buf [100]tilemapping.MachineLetter
		s.DrawAtMost(seededRand(), s.TilesRemaining(), buf[:0])

		res, err := s.ApplyPlacement(r, seededRand(), NewPlacementMove(7, 3, false, boardTiles(t, r, "1+2=3")))
		is.NoErr(err)
		score := res.Score
		if rule == ChallengeRuleDouble {
			is.Equal(s.PlayState, WaitingForFinalPass)
			res, err = s.ApplyPass(r)
			is.NoErr(err)
		}
		is.True(res.GameOver)
		is.True(res.EndRackTransferred)
		is.Equal(res.EndRackBonus, int32(9))
		is.Equal(s.Scores, [MaxPlayers]int32{score + 9, -9})
	}
}
