package gamestats

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	macondoconfig "github.com/domino14/macondo/config"
	"github.com/domino14/macondo/gcgio"
	macondopb "github.com/domino14/macondo/gen/api/proto/macondo"
	"github.com/domino14/word-golib/tilemapping"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/entity"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

var cfg = config.DefaultConfig()

func TestMain(m *testing.M) {
	cfg.MacondoConfig().Set(macondoconfig.ConfigDefaultLexicon, "CSW19")
	os.Exit(m.Run())
}

// The old stats' fixtures: 43 annotated games, 31 of them one player's
// national championship, CSW19, five-point challenge.
const fixtures = "testdata"

func fixtureRequest() *pb.GameRequest {
	return &pb.GameRequest{
		Lexicon: "CSW19",
		Rules: &pb.GameRules{BoardLayoutName: entity.CrosswordGame,
			LetterDistributionName: "english", VariantName: "classic"},
		InitialTimeSeconds: 25 * 60,
		ChallengeRule:      macondopb.ChallengeRule_FIVE_POINT,
		GameMode:           pb.GameMode_REAL_TIME,
		RatingMode:         pb.RatingMode_RATED,
		MaxOvertimeMinutes: 10,
	}
}

func english(t *testing.T) *tilemapping.LetterDistribution {
	ld, err := tilemapping.GetDistribution(cfg.WGLConfig(), "english")
	if err != nil {
		t.Fatal(err)
	}
	return ld
}

// boardWinner is 0 or 1 by final score, -1 for a draw.
func boardWinner(h *macondopb.GameHistory) int {
	switch {
	case h.FinalScores[0] > h.FinalScores[1]:
		return 0
	case h.FinalScores[1] > h.FinalScores[0]:
		return 1
	}
	return -1
}

func fixtureGame(t *testing.T, file string) Game {
	t.Helper()
	h, err := gcgio.ParseGCG(cfg.MacondoConfig(), file)
	if err != nil {
		t.Fatal(err)
	}
	return Game{
		UUID:      filepath.Base(file),
		History:   h,
		Request:   fixtureRequest(),
		Players:   [2]Player{{ID: 1}, {ID: 2}},
		StartedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		EndedAt:   time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC),
		EndReason: pb.GameEndReason_STANDARD,
		Winner:    boardWinner(h),
		Round:     -1,
	}
}

func fixtureFiles(t *testing.T) []string {
	files, err := filepath.Glob(filepath.Join(fixtures, "*.gcg"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	sort.Strings(files)
	return files
}

// Every fixture: the rows add up to the game, and hold together.
func TestRowsHoldTogether(t *testing.T) {
	ld := english(t)
	lex := LoadLexicon(cfg.WGLConfig(), "CSW19", "classic")
	if lex == nil {
		t.Fatal("no CSW19")
	}
	for _, f := range fixtureFiles(t) {
		t.Run(filepath.Base(f), func(t *testing.T) {
			is := is.New(t)
			g := fixtureGame(t, f)
			pgs, turns, err := Rows(g, ld, lex)
			is.NoErr(err)
			h := g.History
			is.Equal(len(turns), len(h.Events))
			is.True(pgs[0].WentFirst != pgs[1].WentFirst)

			var sum [2]int
			lastStoodBag := uint8(86)
			for i, tr := range turns {
				p := h.Events[i].PlayerIndex
				is.Equal(tr.UserID, g.Players[p].ID)
				is.Equal(tr.TurnIdx, uint16(i))
				is.Equal(int32(tr.Cumulative), h.Events[i].Cumulative)
				sum[p] += int(tr.Score)
				if tr.Kind == "play" {
					is.True(tr.Phony != nil)
					is.Equal(len(tr.PhonyWords) > 0, *tr.Phony)
					is.True(tr.NTiles >= 1 && tr.NTiles <= 7)
					is.Equal(tr.IsBingo, tr.NTiles == 7)
					is.Equal(tr.Combinations > 0, tr.IsBingo)
				}
				if tr.Kind == "play" {
					// A play never refills the bag. One challenged off doesn't
					// count: its tiles go back to the rack, and the bag is as
					// it was before it.
					is.True(tr.TilesInBag <= lastStoodBag)
					if i+1 == len(turns) || turns[i+1].Kind != "phony_returned" {
						lastStoodBag = tr.TilesInBag
					}
				}
			}
			is.Equal(turns[0].TilesInBag, uint8(86)) // 100 tiles, two racks drawn
			for i := range pgs {
				is.Equal(sum[i], int(pgs[i].Score)) // turn scores add up to the final score
				is.Equal(int(pgs[i].Score), int(h.FinalScores[i]))
				is.Equal(pgs[i].GameEvents, pgs[0].GameEvents)
				is.True(pgs[i].MaxLead >= 0 && pgs[i].MaxDeficit >= 0)
				is.Equal(pgs[i].MaxLead, pgs[1-i].MaxDeficit)
				is.Equal(pgs[i].StatsVersion, Version)
			}
			is.Equal(int(pgs[0].Turns+pgs[1].Turns), int(pgs[0].GameEvents))
		})
	}
}

// The 31 games of one player's championship, totaled, against the totals the
// old stats' tests checked by hand.
func TestChampionshipTotals(t *testing.T) {
	is := is.New(t)
	ld := english(t)
	lex := LoadLexicon(cfg.WGLConfig(), "CSW19", "classic")
	var (
		bingos, exchanges, firsts, wins, losses, turnsN, tiles, blanks int
		challengesWon, challengesLost, phoniesOff, phoniesStuck        int
		validChallenged, score, highGame, highTurn                     int
		lowGame                                                        = 10000
	)
	for r := 1; r <= 31; r++ {
		g := fixtureGame(t, fmt.Sprintf("%s/josh_nationals_round_%d.gcg", fixtures, r))
		me := 0
		if n := g.History.Players[1].Nickname; n == "jvc" || n == "Josh" {
			me = 1
		}
		pgs, turns, err := Rows(g, ld, lex)
		is.NoErr(err)
		p := pgs[me]
		bingos += int(p.Bingos)
		exchanges += int(p.Exchanges)
		tiles += int(p.TilesPlayed)
		blanks += int(p.BlanksPlayed)
		challengesWon += int(p.ChallengesWon)
		challengesLost += int(p.ChallengesMade - p.ChallengesWon)
		phoniesOff += int(p.PhoniesChallengedOff)
		phoniesStuck += int(p.PhoniesPlayed - p.PhoniesChallengedOff)
		score += int(p.Score)
		highGame = max(highGame, int(p.Score))
		lowGame = min(lowGame, int(p.Score))
		highTurn = max(highTurn, int(p.HighTurn))
		turnsN += int(p.Turns)
		if p.WentFirst {
			firsts++
		}
		switch p.Result {
		case "win":
			wins++
		case "loss":
			losses++
		}
		for i, tr := range turns {
			next := macondopb.GameEvent_Type(-1)
			if i+1 < len(turns) {
				next = g.History.Events[i+1].Type
			}
			if tr.UserID == p.UserID && tr.Kind == "play" && tr.Challenged && next != macondopb.GameEvent_PHONY_TILES_RETURNED {
				validChallenged++
			}
		}
	}
	is.Equal(bingos, 75)
	is.Equal(exchanges, 3)
	is.Equal(firsts, 16)
	is.Equal(wins, 20)
	is.Equal(losses, 11)
	is.Equal(tiles, 1556)
	is.Equal(blanks, 39)
	is.Equal(challengesWon, 9)
	is.Equal(challengesLost, 11)
	is.Equal(phoniesOff, 4)
	is.Equal(phoniesStuck, 1)
	is.Equal(validChallenged, 14)
	is.Equal(score, 13977)
	is.Equal(highGame, 619)
	is.Equal(lowGame, 359)
	is.Equal(highTurn, 167)
	is.Equal(turnsN, 375)
}

// The same as the stats module this one replaced, game by game and player by
// player, for every stat both computed that it got right.
// testdata/old_stats.json has its results for each fixture, written by its
// last version; there is no code left to write it again. One stat differs on
// purpose: the old High Turn counts a phony that was challenged off the
// board, which scored nothing; here it doesn't.
func TestSameAsTheOldStats(t *testing.T) {
	ld := english(t)
	lex := LoadLexicon(cfg.WGLConfig(), "CSW19", "classic")
	b, err := os.ReadFile(filepath.Join(fixtures, "old_stats.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden map[string][2]map[string]int
	if err := json.Unmarshal(b, &golden); err != nil {
		t.Fatal(err)
	}
	if n := len(fixtureFiles(t)); len(golden) != n {
		t.Fatalf("old stats of %d games, not %d", len(golden), n)
	}
	for _, f := range fixtureFiles(t) {
		t.Run(filepath.Base(f), func(t *testing.T) {
			is := is.New(t)
			g := fixtureGame(t, f)
			pgs, turns, err := Rows(g, ld, lex)
			is.NoErr(err)

			for i, old := range golden[filepath.Base(f)] {
				p := pgs[i]
				validChallenged := 0
				anyPlay, stood := 0, 0 // the best placement, and the best that stood
				for j, tr := range turns {
					if tr.UserID != p.UserID || tr.Kind != "play" {
						continue
					}
					anyPlay = max(anyPlay, int(tr.Score))
					if j+1 == len(turns) || turns[j+1].Kind != "phony_returned" {
						stood = max(stood, int(tr.Score))
						if tr.Challenged {
							validChallenged++
						}
					}
				}
				if old["High Turn"] != anyPlay || int(p.HighTurn) != stood {
					t.Errorf("player %d high turn: old %d (best placement %d), new %d (best that stood %d)",
						i, old["High Turn"], anyPlay, p.HighTurn, stood)
				}
				is.Equal(map[string]int{
					"High Turn":                        old["High Turn"], // compared above
					"Bingos":                           int(p.Bingos),
					"Exchanges":                        int(p.Exchanges),
					"Tiles Played":                     int(p.TilesPlayed),
					"Blanks Played":                    int(p.BlanksPlayed),
					"Score":                            int(p.Score),
					"Turns":                            int(p.Turns),
					"Firsts":                           b2i(p.WentFirst),
					"Wins":                             b2i(p.Result == "win"),
					"Losses":                           b2i(p.Result == "loss"),
					"Challenges Won":                   int(p.ChallengesWon),
					"Challenges Lost":                  int(p.ChallengesMade - p.ChallengesWon),
					"Challenged Phonies":               int(p.PhoniesChallengedOff),
					"Unchallenged Phonies":             int(p.PhoniesPlayed - p.PhoniesChallengedOff),
					"Valid Plays That Were Challenged": validChallenged,
				}, old)
			}
		})
	}
}

// A game in memory gives the same numbers as the exporter's rows, and none of
// what the league standings use needs the word list.
func TestOfGame(t *testing.T) {
	is := is.New(t)
	ld := english(t)
	lex := LoadLexicon(cfg.WGLConfig(), "CSW19", "classic")
	for _, f := range fixtureFiles(t) {
		g := fixtureGame(t, f)
		g.StartedAt, g.EndedAt = time.Time{}, time.Time{}
		eg := &entity.Game{GameReq: &entity.GameRequest{GameRequest: g.Request}, WinnerIdx: g.Winner,
			GameEndReason: g.EndReason, PlayerDBIDs: [2]uint{1, 2}}
		g.History.Uid = g.UUID
		eg.SetHistory(g.History)
		want, _, err := Rows(g, ld, lex)
		is.NoErr(err)
		got, _, err := OfGame(eg, cfg.WGLConfig(), lex)
		is.NoErr(err)
		is.Equal(got, want)
		got, _, err = OfGame(eg, cfg.WGLConfig(), nil)
		is.NoErr(err)
		for i := range got {
			got[i].PhoniesPlayed, got[i].PhonyPoints = want[i].PhoniesPlayed, want[i].PhonyPoints
		}
		is.Equal(got, want)
	}
	_, _, err := OfGame(&entity.Game{}, cfg.WGLConfig(), nil)
	is.True(err != nil)
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Combinations against counting by brute force: every way to pick
// len(word) tiles from a small bag, each tile distinct, that can spell the
// word with blanks standing in.
func TestCombinationsByBruteForce(t *testing.T) {
	is := is.New(t)
	counts := []uint8{2, 3, 2, 1, 0} // 2 blanks; A×3, B×2, C×1, D×0
	var bag []tilemapping.MachineLetter
	for ml, n := range counts {
		for range n {
			bag = append(bag, tilemapping.MachineLetter(ml))
		}
	}
	canSpell := func(pick []tilemapping.MachineLetter, word tilemapping.MachineWord) bool {
		have := map[tilemapping.MachineLetter]int{}
		for _, ml := range pick {
			have[ml]++
		}
		short := 0
		for ml, k := range wordCounts(word) {
			short += max(0, k-have[ml])
		}
		return short <= have[0]
	}
	for _, word := range []tilemapping.MachineWord{
		{1}, {1, 2}, {1, 1, 2}, {1, 2, 3}, {3, 3}, {1, 1, 1, 1}, {4}, {4, 4}, {4, 4, 4},
		{1, 1, 2, 2, 3}, {1, 2, 3, 4, 1, 2},
	} {
		brute := uint64(0)
		var pick func(start int, chosen []tilemapping.MachineLetter)
		pick = func(start int, chosen []tilemapping.MachineLetter) {
			if len(chosen) == len(word) {
				if canSpell(chosen, word) {
					brute++
				}
				return
			}
			for i := start; i < len(bag); i++ {
				pick(i+1, append(chosen, bag[i]))
			}
		}
		pick(0, nil)
		is.Equal(combinations(word, counts), brute)
	}
}

func wordCounts(w tilemapping.MachineWord) map[tilemapping.MachineLetter]int {
	c := map[tilemapping.MachineLetter]int{}
	for _, ml := range w {
		c[ml]++
	}
	return c
}

// Known values for the English bag: a word with no repeated letters, and how
// a blank-only letter and a scarce one weigh.
func TestCombinationsEnglish(t *testing.T) {
	is := is.New(t)
	ld := english(t)
	word := func(s string) tilemapping.MachineWord {
		mw, err := tilemapping.ToMachineWord(s, ld.TileMapping())
		is.NoErr(err)
		return mw
	}
	// SATIRE: S4 A9 T6 I9 R6 E12, 2 blanks. Without blanks it's the product;
	// blanks only add.
	noBlanks := uint64(4 * 9 * 6 * 9 * 6 * 12)
	is.True(Combinations(word("SATIRE"), ld) > noBlanks)
	// Blanked letters on the board count as the letters they stand for.
	is.Equal(Combinations(word("SATiRE"), ld), Combinations(word("SATIRE"), ld))
	// A word with three Zs (one in the bag) needs both blanks: 1 way.
	is.Equal(Combinations(word("ZZZ"), ld), uint64(1))
	is.Equal(Combinations(word("ZZZZ"), ld), uint64(0))
}

// A Spanish play with two-letter tiles: tiles, blanks and word length count
// tiles, not characters.
func TestMultiLetterTiles(t *testing.T) {
	is := is.New(t)
	ld, err := tilemapping.GetDistribution(cfg.WGLConfig(), "spanish")
	is.NoErr(err)
	h := &macondopb.GameHistory{
		Players:     []*macondopb.PlayerInfo{{Nickname: "a"}, {Nickname: "b"}},
		FinalScores: []int32{30, 0},
		Winner:      0,
		Events: []*macondopb.GameEvent{{
			Type: macondopb.GameEvent_TILE_PLACEMENT_MOVE, PlayerIndex: 0,
			Rack: "[CH]AE[LL]O[RR]?", PlayedTiles: "[CH]A[ll]E", WordsFormed: []string{"[CH]A[LL]E"},
			Position: "8G", Row: 7, Column: 6, Score: 30, Cumulative: 30,
		}},
	}
	g := Game{UUID: "es", History: h, Players: [2]Player{{ID: 1}, {ID: 2}}, Winner: 0, Round: -1,
		Request: &pb.GameRequest{Lexicon: "FILE2017", ChallengeRule: macondopb.ChallengeRule_VOID,
			Rules: &pb.GameRules{BoardLayoutName: entity.CrosswordGame, LetterDistributionName: "spanish",
				VariantName: "classic"}, InitialTimeSeconds: 600}}
	_, turns, err := Rows(g, ld, nil)
	is.NoErr(err)
	is.Equal(turns[0].NTiles, uint8(4))
	is.Equal(turns[0].Blanks, uint8(1))
	is.Equal(turns[0].WordLen, uint8(4))
	is.Equal(turns[0].Phony, (*bool)(nil)) // no word list given: unknown
	is.Equal(int(turns[0].TilesInBag), int(ld.NumTotalLetters())-14)
}

// OMGNums racks hold 8 tiles, so its bag starts with 84 of the 100.
func TestOMGNumsBag(t *testing.T) {
	is := is.New(t)
	ld, err := tilemapping.GetDistribution(cfg.WGLConfig(), "omgnums")
	is.NoErr(err)
	h := &macondopb.GameHistory{
		Players:     []*macondopb.PlayerInfo{{Nickname: "a"}, {Nickname: "b"}},
		FinalScores: []int32{19, 0},
		Events: []*macondopb.GameEvent{{
			Type: macondopb.GameEvent_TILE_PLACEMENT_MOVE, PlayerIndex: 0,
			Rack: "5578−×÷=", PlayedTiles: "5÷5=8−7", WordsFormed: []string{"5÷5=8−7"},
			Position: "8H", Row: 7, Column: 7, Score: 19, Cumulative: 19,
		}, {
			Type: macondopb.GameEvent_PASS, PlayerIndex: 1, Rack: "399[10][12][13][14][16]",
		}},
	}
	g := Game{UUID: "omg", History: h, Players: [2]Player{{ID: 1}, {ID: 2}}, Winner: 0, Round: -1,
		Request: &pb.GameRequest{Lexicon: "OMGNums", ChallengeRule: macondopb.ChallengeRule_VOID,
			Rules: &pb.GameRules{BoardLayoutName: "OMGNums", LetterDistributionName: "omgnums",
				VariantName: "omgnums"}, InitialTimeSeconds: 600}}
	_, turns, err := Rows(g, ld, nil)
	is.NoErr(err)
	is.Equal(turns[0].TilesInBag, uint8(84))
	is.Equal(turns[1].TilesInBag, uint8(77))
}

// An OMGNums game's rows: tiles of several characters and designated blanks
// each count once, and the points left on the last rack are counted once for
// each player.
func TestOMGNumsRows(t *testing.T) {
	is := is.New(t)
	ld, err := tilemapping.GetDistribution(cfg.WGLConfig(), "omgnums")
	is.NoErr(err)
	h := &macondopb.GameHistory{
		Players:     []*macondopb.PlayerInfo{{Nickname: "a"}, {Nickname: "b"}},
		FinalScores: []int32{69, 11},
		Events: []*macondopb.GameEvent{{
			Type: macondopb.GameEvent_TILE_PLACEMENT_MOVE, PlayerIndex: 0, IsBingo: true,
			Rack: "?1356×=±", PlayedTiles: "13⊕?[17]=6×5", WordsFormed: []string{"13⊕?[17]=6×5"},
			Position: "8D", Row: 7, Column: 3, Score: 60, Cumulative: 60,
		}, {
			Type: macondopb.GameEvent_EXCHANGE, PlayerIndex: 1, Rack: "?5[10]", Exchanged: "?5[10]", Cumulative: 20,
		}, {
			Type: macondopb.GameEvent_TILE_PLACEMENT_MOVE, PlayerIndex: 0, Rack: "03=",
			PlayedTiles: "........=30", WordsFormed: []string{"13⊕?[17]=6×5=30"},
			Position: "8D", Row: 7, Column: 3, Cumulative: 60,
		}, {
			Type: macondopb.GameEvent_END_RACK_PTS, PlayerIndex: 0, Rack: "[19]5", EndRackPoints: 9, Cumulative: 69,
		}, {
			Type: macondopb.GameEvent_END_RACK_PENALTY, PlayerIndex: 1, Rack: "[19]5", LostScore: 9, Cumulative: 11,
		}},
	}
	g := Game{UUID: "omg", History: h, Players: [2]Player{{ID: 1}, {ID: 2}}, Winner: 0, Round: -1,
		Request: &pb.GameRequest{Lexicon: "OMGNums", ChallengeRule: macondopb.ChallengeRule_VOID,
			Rules: &pb.GameRules{BoardLayoutName: "OMGNums", LetterDistributionName: "omgnums",
				VariantName: "omgnums"}, InitialTimeSeconds: 600}}
	pgs, turns, err := Rows(g, ld, LoadLexicon(cfg.WGLConfig(), "OMGNums", "omgnums"))
	is.NoErr(err)

	is.Equal(turns[0].NTiles, uint8(8))
	is.Equal(turns[0].Blanks, uint8(1))
	is.Equal(turns[0].WordLen, uint8(8))
	is.True(turns[0].Combinations > 0)
	is.True(!*turns[0].Phony)
	is.Equal(turns[1].NTiles, uint8(3)) // a blank, a 5 and a 10
	is.Equal(turns[2].NTiles, uint8(3))
	is.Equal(turns[2].WordLen, uint8(11))

	is.Equal(pgs[0].TilesPlayed, uint16(11))
	is.Equal(pgs[0].BlanksPlayed, uint16(1))
	is.Equal(pgs[0].Bingos, uint16(1))
	is.Equal(pgs[0].PhoniesPlayed, uint16(0))
	is.True(pgs[0].WentOut)
	is.True(!pgs[1].WentOut)
	is.Equal(pgs[0].EndRackPoints, int16(9))
	is.Equal(pgs[1].EndRackPoints, int16(-9))
	is.Equal(pgs[0].MaxLead, int16(60))
	is.Equal(pgs[1].MaxDeficit, int16(60))
}

// A play challenged off the board never led: the leads leave it out.
func TestPhonyChallengedOffDoesNotLead(t *testing.T) {
	is := is.New(t)
	ld := english(t)
	h := &macondopb.GameHistory{
		Players:     []*macondopb.PlayerInfo{{Nickname: "a"}, {Nickname: "b"}},
		FinalScores: []int32{10, 20}, Winner: 1,
		Events: []*macondopb.GameEvent{
			{Type: macondopb.GameEvent_TILE_PLACEMENT_MOVE, PlayerIndex: 0, Rack: "ZOOIDAE",
				PlayedTiles: "ZOOID", WordsFormed: []string{"ZOOID"}, Position: "8D", Row: 7, Column: 3,
				Score: 50, Cumulative: 50},
			{Type: macondopb.GameEvent_PHONY_TILES_RETURNED, PlayerIndex: 0, Rack: "ZOOIDAE",
				PlayedTiles: "ZOOID", LostScore: 50, Cumulative: 0},
			{Type: macondopb.GameEvent_TILE_PLACEMENT_MOVE, PlayerIndex: 1, Rack: "JOTAEIN",
				PlayedTiles: "JOT", WordsFormed: []string{"JOT"}, Position: "8G", Row: 7, Column: 6,
				Score: 20, Cumulative: 20},
			{Type: macondopb.GameEvent_TILE_PLACEMENT_MOVE, PlayerIndex: 0, Rack: "ZOOIDAE",
				PlayedTiles: "ZO", WordsFormed: []string{"ZO"}, Position: "H7", Row: 6, Column: 7,
				Score: 10, Cumulative: 10},
		},
	}
	g := Game{UUID: "p", History: h, Players: [2]Player{{ID: 1}, {ID: 2}}, Winner: 1, Round: -1,
		Request: &pb.GameRequest{Lexicon: "CSW21", ChallengeRule: macondopb.ChallengeRule_FIVE_POINT,
			Rules: &pb.GameRules{BoardLayoutName: entity.CrosswordGame, LetterDistributionName: "english",
				VariantName: "classic"}, InitialTimeSeconds: 600}}
	pgs, _, err := Rows(g, ld, nil)
	is.NoErr(err)
	is.Equal(pgs[0].PhoniesChallengedOff, uint16(1))
	is.Equal(pgs[0].MaxLead, int16(0))    // not 50, the phony's
	is.Equal(pgs[1].MaxDeficit, int16(0)) // likewise
	is.Equal(pgs[1].MaxLead, int16(20))   // 20-0, then 20-10
	is.Equal(pgs[0].MaxDeficit, int16(20))
	is.Equal(pgs[0].StatsVersion, uint16(2))
}

// The clock: each move's time is what it took off the clock plus the
// increment it earned; correspondence games have none.
func TestClock(t *testing.T) {
	is := is.New(t)
	ld := english(t)
	ev := func(p uint32, cum, millis int32) *macondopb.GameEvent {
		return &macondopb.GameEvent{Type: macondopb.GameEvent_PASS, PlayerIndex: p,
			Cumulative: cum, MillisRemaining: millis}
	}
	h := &macondopb.GameHistory{
		Players:     []*macondopb.PlayerInfo{{Nickname: "a"}, {Nickname: "b"}},
		FinalScores: []int32{0, 0}, Winner: -1,
		Events: []*macondopb.GameEvent{ev(0, 0, 55_000), ev(1, 0, 59_000), ev(0, 0, 52_000), ev(1, 0, -3_000)},
	}
	req := &pb.GameRequest{Lexicon: "CSW21", InitialTimeSeconds: 60, IncrementSeconds: 2,
		Rules: &pb.GameRules{BoardLayoutName: entity.CrosswordGame, LetterDistributionName: "english",
			VariantName: "classic"}}
	g := Game{UUID: "c", History: h, Request: req, Players: [2]Player{{ID: 1}, {ID: 2}}, Winner: -1, Round: -1}
	pgs, turns, err := Rows(g, ld, nil)
	is.NoErr(err)
	is.Equal([]int64{turns[0].MsUsed, turns[1].MsUsed, turns[2].MsUsed, turns[3].MsUsed},
		[]int64{7_000, 3_000, 5_000, 64_000})
	is.Equal(pgs[0].TimeUsedMs, int64(12_000))
	is.Equal(pgs[1].ClockLeftMs, int64(-3_000)) // in overtime
	is.Equal(pgs[0].Result, "draw")

	req.GameMode = pb.GameMode_CORRESPONDENCE
	pgs, turns, err = Rows(g, ld, nil)
	is.NoErr(err)
	is.Equal(turns[0].MsUsed, int64(0))
	is.Equal(pgs[0].TimeUsedMs, int64(0))
	is.Equal(pgs[1].ClockLeftMs, int64(0))
	is.Equal(pgs[0].GameMode, "correspondence")
}
