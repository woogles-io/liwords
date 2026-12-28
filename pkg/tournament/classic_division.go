package tournament

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/pair"
	"github.com/woogles-io/liwords/pkg/pair/cop"
	"github.com/woogles-io/liwords/pkg/utilities"
	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
	"google.golang.org/protobuf/proto"
)

type PlayerSorter []*pb.TournamentPerson

func (a PlayerSorter) Len() int      { return len(a) }
func (a PlayerSorter) Swap(i, j int) { a[i], a[j] = a[j], a[i] }

// Less puts higher ratings first, and breaks ties by name, then ID, so that
// players with the same rating keep the same order every time the division
// reseeds. IDs are uuid:username, or token:name in IRL mode.
func (a PlayerSorter) Less(i, j int) bool {
	if a[i].Rating != a[j].Rating {
		return a[i].Rating > a[j].Rating
	}
	_, ni, _ := strings.Cut(a[i].Id, ":")
	_, nj, _ := strings.Cut(a[j].Id, ":")
	if ni != nj {
		return ni < nj
	}
	return a[i].Id < a[j].Id
}

type ClassicDivision struct {
	TournamentName string                 `json:"tournamentName"`
	DivisionName   string                 `json:"divisionName"`
	Matrix         [][]string             `json:"matrix"`
	PairingMap     map[string]*pb.Pairing `json:"pairingMap"`
	// By convention, players should look like userUUID:username
	Players          *pb.TournamentPersons        `json:"players"`
	PlayerIndexMap   map[string]int32             `json:"pidxMap"`
	Standings        map[int32]*pb.RoundStandings `json:"standings"`
	RoundControls    []*pb.RoundControl           `json:"roundControls"`
	DivisionControls *pb.DivisionControls         `json:"divisionControls"`
	CurrentRound     int32                        `json:"currentRound"`
	PairingKeyInt    int                          `json:"pairingKeyInt"`
	Seed             uint64                       `json:"seed"`
	// COPGibsonization stores gibsonization data from COP pairing algorithm
	// Map key is round number, value is array of gibsonized flags indexed by player index
	COPGibsonization map[int32][]bool `json:"copGibsonization"`
	// pairingRound is set while PairRound runs. Pairing a round fills in
	// byes and forfeits through SubmitResult, and those results must not
	// pair or open other rounds in the middle of that pairing.
	pairingRound bool
	// autoPairingFailures holds the rounds that follow-on pairing, such as
	// pairing a lagged round a result made pairable, failed to pair since
	// the last TakeAutoPairingFailures. Those failures don't fail the
	// action that triggered them, so the caller reports them instead.
	autoPairingFailures []int
	// pendingCOP holds the COP rounds left for a pair_round job since the
	// last TakePendingCOPRounds (see DeferCOPPairing).
	pendingCOP []int
	// copAnswer is COP's answer to a request, for the pair_round job to
	// apply: pairing its round with the same request uses it.
	copAnswer *copAnswer
}

type copAnswer struct {
	round int
	req   *pb.PairRequest
	resp  *pb.PairResponse
}

func NewClassicDivision(tournamentName string, divisionName string) *ClassicDivision {
	return &ClassicDivision{TournamentName: tournamentName,
		DivisionName:   divisionName,
		Matrix:         [][]string{},
		PairingMap:     make(map[string]*pb.Pairing),
		Players:        &pb.TournamentPersons{},
		PlayerIndexMap: make(map[string]int32),
		Standings:      make(map[int32]*pb.RoundStandings),
		RoundControls:  []*pb.RoundControl{},
		DivisionControls: &pb.DivisionControls{
			SuspendedResult: pb.TournamentGameResult_FORFEIT_LOSS,
			SuspendedSpread: int32(entity.ForfeitScore),
		},
		CurrentRound:     -1,
		PairingKeyInt:    0,
		Seed:             uint64(time.Now().UnixNano()),
		COPGibsonization: make(map[int32][]bool)}
}

// suspendedResult is what a player gets for a round they aren't in, having been
// removed or joined late, and its spread. Divisions that no one has set the
// controls of may have been saved without one, and NO_RESULT would leave their
// rounds unfinished.
func (t *ClassicDivision) suspendedResult() (pb.TournamentGameResult, int32) {
	if t.DivisionControls.SuspendedResult == pb.TournamentGameResult_NO_RESULT {
		return pb.TournamentGameResult_FORFEIT_LOSS, int32(entity.ForfeitScore)
	}
	return t.DivisionControls.SuspendedResult, t.DivisionControls.SuspendedSpread
}

func (t *ClassicDivision) GetDivisionControls() *pb.DivisionControls {
	return t.DivisionControls
}

func (t *ClassicDivision) GetRoundControls() []*pb.RoundControl {
	return t.RoundControls
}

func (t *ClassicDivision) ChangeName(newName string) {
	t.DivisionName = newName
}

func (t *ClassicDivision) SetDivisionControls(divisionControls *pb.DivisionControls) (*pb.DivisionControls, map[int32]*pb.RoundStandings, error) {
	if divisionControls.GameRequest != nil {
		err := entity.ValidateGameRequest(context.Background(), divisionControls.GameRequest)
		if err != nil {
			return nil, nil, err
		}
	}
	log.Debug().Interface("game-req", divisionControls.GameRequest).
		Str("tournament", t.TournamentName).
		Str("division", t.DivisionName).
		Msg("divctrls-validated-game-request")

	if divisionControls.MaximumByePlacement < 0 {
		return nil, nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NEGATIVE_MAX_BYE_PLACEMENT, t.TournamentName, t.DivisionName, strconv.Itoa(int(divisionControls.MaximumByePlacement+1)))
	}

	// check that suspended result is only VOID, FORFEIT_LOSS, or BYE:
	if !validFutureResult(divisionControls.SuspendedResult) {
		return nil, nil, entity.NewWooglesError(
			pb.WooglesError_TOURNAMENT_INVALID_FUTURE_RESULT)
	}

	// minimum placement is zero-indexed
	if divisionControls.Gibsonize {
		if divisionControls.MinimumPlacement < 0 {
			return nil, nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NEGATIVE_MIN_PLACEMENT, t.TournamentName, t.DivisionName, strconv.Itoa(int(divisionControls.MinimumPlacement+1)))
		}
		if divisionControls.GibsonSpread < 0 {
			return nil, nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NEGATIVE_GIBSON_SPREAD, t.TournamentName, t.DivisionName, strconv.Itoa(int(divisionControls.GibsonSpread)))
		}
	}

	gibsonChanged := false
	if divisionControls.Gibsonize != t.DivisionControls.Gibsonize ||
		divisionControls.GibsonSpread != t.DivisionControls.GibsonSpread ||
		divisionControls.MinimumPlacement != t.DivisionControls.MinimumPlacement {
		gibsonChanged = true
	}

	t.DivisionControls = divisionControls

	standingsMap := make(map[int32]*pb.RoundStandings)
	// Update the gibsonizations if the controls have changed
	if gibsonChanged {
		prefix, err := t.gibsonCompletePrefix()
		if err != nil {
			return nil, nil, err
		}
		for i := 0; i <= t.GetCurrentRound(); i++ {
			standings, _, err := t.getStandings(i, prefix)
			if err != nil {
				return nil, nil, err
			}
			standingsMap[int32(i)] = standings
		}
	}

	return t.DivisionControls, standingsMap, nil
}

func (t *ClassicDivision) SetRoundControls(roundControls []*pb.RoundControl) (*pb.DivisionPairingsResponse, []*pb.RoundControl, error) {

	numberOfRounds := len(roundControls)
	numberOfPlayers := len(t.Players.Persons)
	if numberOfRounds == 0 {
		return nil, nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_EMPTY_ROUND_CONTROLS, t.TournamentName, t.DivisionName)
	}

	if t.CurrentRound >= 0 {
		return nil, nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_SET_ROUND_CONTROLS_AFTER_START, t.TournamentName, t.DivisionName, "classic_division")
	}

	isElimination := false

	for i := 0; i < numberOfRounds; i++ {
		control := roundControls[i]
		if control.PairingMethod == pb.PairingMethod_ELIMINATION {
			isElimination = true
			break
		}
	}

	var initialFontes int32 = 0
	for i := 0; i < numberOfRounds; i++ {
		control := roundControls[i]
		if isElimination && control.PairingMethod != pb.PairingMethod_ELIMINATION {
			return nil, nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ELIMINATION_PAIRINGS_MIX, t.TournamentName, t.DivisionName)
		} else if i != 0 {
			if control.PairingMethod == pb.PairingMethod_INITIAL_FONTES &&
				roundControls[i-1].PairingMethod != pb.PairingMethod_INITIAL_FONTES {
				return nil, nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_DISCONTINUOUS_INITIAL_FONTES, t.TournamentName, t.DivisionName)
			} else if control.PairingMethod != pb.PairingMethod_INITIAL_FONTES &&
				roundControls[i-1].PairingMethod == pb.PairingMethod_INITIAL_FONTES {
				initialFontes = int32(i)
			} else if control.PairingMethod == pb.PairingMethod_INITIAL_FONTES &&
				i == numberOfRounds-1 {
				initialFontes = int32(numberOfRounds)
			}
		}
	}

	if initialFontes > 0 && initialFontes%2 == 0 {
		return nil, nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_INVALID_INITIAL_FONTES_ROUNDS, t.TournamentName, t.DivisionName, strconv.Itoa(int(initialFontes)))
	}

	// COP validation: once COP begins, all subsequent rounds must be COP
	firstCOPRound := -1
	for i := 0; i < numberOfRounds; i++ {
		if roundControls[i].PairingMethod == pb.PairingMethod_PAIRING_METHOD_COP {
			firstCOPRound = i
			break
		}
	}
	if firstCOPRound >= 0 {
		for i := firstCOPRound + 1; i < numberOfRounds; i++ {
			if roundControls[i].PairingMethod != pb.PairingMethod_PAIRING_METHOD_COP {
				return nil, nil, entity.NewWooglesError(
					pb.WooglesError_TOURNAMENT_NON_COP_AFTER_COP,
					t.TournamentName, t.DivisionName,
					strconv.Itoa(i+1), strconv.Itoa(firstCOPRound+1))
			}
		}
	}

	// For now, assume we require exactly n rounds and 2 ^ n players for an elimination tournament

	if roundControls[0].PairingMethod == pb.PairingMethod_ELIMINATION {
		expectedNumberOfPlayers := 1 << numberOfRounds
		if expectedNumberOfPlayers != numberOfPlayers {

			return nil, nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_INVALID_ELIMINATION_PLAYERS,
				strconv.Itoa(numberOfPlayers), strconv.Itoa(numberOfRounds), strconv.Itoa(expectedNumberOfPlayers))
		}
	}

	for i := 0; i < numberOfRounds; i++ {
		roundControls[i].InitialFontes = initialFontes
		roundControls[i].Round = int32(i)
	}

	err := t.checkTeams(roundControls, false)
	if err != nil {
		return nil, nil, err
	}
	err = validateRoundControls(t, roundControls)
	if err != nil {
		return nil, nil, err
	}

	t.RoundControls = roundControls
	t.Matrix = newPairingMatrix(len(t.RoundControls), len(t.Players.Persons))
	pairingsResp, err := t.prepair()
	return pairingsResp, t.RoundControls, err
}

func (t *ClassicDivision) prepair() (*pb.DivisionPairingsResponse, error) {
	t.PairingMap = make(map[string]*pb.Pairing)
	t.Standings = make(map[int32]*pb.RoundStandings)
	pm := newPairingsMessage()
	if t.IsStartable() {
		numberOfPlayers := len(t.Players.Persons)
		initFontes := t.RoundControls[0].InitialFontes
		if t.RoundControls[0].PairingMethod != pb.PairingMethod_MANUAL &&
			numberOfPlayers >= int(initFontes)+1 && t.canPrepairTeams(0) {
			newpm, err := t.PairRound(0, false)
			if err != nil {
				return nil, err
			}
			pm = combinePairingMessages(pm, newpm)
		}

		// We can make all standings independent pairings right now, as
		// well as a lagged second round, which is paired from the initial
		// standings.
		for i := 1; i < len(t.RoundControls); i++ {
			pairingMethod := t.RoundControls[i].PairingMethod
			initFontes := t.RoundControls[i].InitialFontes
			// Don't pair Initial Fontes round if there are more initial fontes
			// rounds than players
			if (pair.IsStandingsIndependent(pairingMethod) ||
				(t.pairingBasisRound(i) < 0 && t.IsRoundPaired(i-1))) &&
				numberOfPlayers >= int(initFontes)+1 &&
				pairingMethod != pb.PairingMethod_MANUAL && t.canPrepairTeams(i) {
				newpm, err := t.PairRound(i, false)
				if err != nil {
					return nil, err
				}
				pm = combinePairingMessages(pm, newpm)
			}
		}
	}
	return pm, nil
}

// SetSingleRoundControls sets the controls for one round. Changing a round's
// lag never re-pairs it, but if the round has no pairings and the round it
// is now paired from is already complete, it is paired right away, since
// no result will come in to trigger it. With AutoStart on, any round that
// can then be opened is opened. The returned pairings are those made here.
func (t *ClassicDivision) SetSingleRoundControls(round int, controls *pb.RoundControl) (*pb.DivisionPairingsResponse, *pb.RoundControl, error) {
	if round >= len(t.Matrix) || round < 0 {
		return nil, nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ROUND_NUMBER_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), "SetSingleRoundControls")
	}

	totalRounds := len(t.RoundControls)
	withChange := slices.Clone(t.RoundControls)
	withChange[round] = controls
	err := t.checkTeams(withChange, false)
	if err != nil {
		return nil, nil, err
	}
	err = validateRoundControl(t, controls, totalRounds)
	if err != nil {
		return nil, nil, err
	}

	// COP continuity validation: once COP begins, all subsequent rounds must be COP
	if controls.PairingMethod != pb.PairingMethod_PAIRING_METHOD_COP {
		// Check if any previous round uses COP
		for i := 0; i < round; i++ {
			if t.RoundControls[i].PairingMethod == pb.PairingMethod_PAIRING_METHOD_COP {
				return nil, nil, entity.NewWooglesError(
					pb.WooglesError_TOURNAMENT_NON_COP_AFTER_COP,
					t.TournamentName, t.DivisionName,
					strconv.Itoa(round+1), strconv.Itoa(i+1))
			}
		}
	} else {
		// Setting to COP - check if any future round uses non-COP
		for i := round + 1; i < len(t.RoundControls); i++ {
			if t.RoundControls[i].PairingMethod != pb.PairingMethod_PAIRING_METHOD_COP {
				return nil, nil, entity.NewWooglesError(
					pb.WooglesError_TOURNAMENT_NON_COP_AFTER_COP,
					t.TournamentName, t.DivisionName,
					strconv.Itoa(i+1), strconv.Itoa(round+1))
			}
		}
	}

	lagChanged := controls.PairingLag != t.RoundControls[round].PairingLag
	controls.InitialFontes = t.RoundControls[round].InitialFontes
	t.RoundControls[round] = controls

	pmessage := newPairingsMessage()
	if !lagChanged || round <= int(t.CurrentRound) || t.hasAnyPairings(round) ||
		pair.IsStandingsIndependent(controls.PairingMethod) ||
		(round > 0 && !t.IsRoundPaired(round-1)) {
		return pmessage, controls, nil
	}
	prefix, err := t.completePrefix()
	if err != nil {
		return nil, nil, err
	}
	if t.pairingBasisRound(round) > prefix {
		return pmessage, controls, nil
	}
	// Pairing the round is follow-on work for the controls change, so a
	// failure is recorded for the caller to report rather than returned.
	pmessage, err = t.PairRound(round, false)
	if err != nil {
		t.recordAutoPairingFailure(round, err)
		return newPairingsMessage(), controls, nil
	}
	if t.DivisionControls.AutoStart {
		t.autoStartRounds()
	}
	return pmessage, controls, nil
}

func (t *ClassicDivision) SetPairing(playerOne string, playerTwo string, round int,
	selfPlayResult pb.TournamentGameResult) (*pb.DivisionPairingsResponse, error) {

	playerOneIndex, ok := t.PlayerIndexMap[playerOne]
	if !ok {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NONEXISTENT_PLAYER, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), playerOne, "playerOne")
	}
	playerTwoIndex, ok := t.PlayerIndexMap[playerTwo]
	if !ok {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NONEXISTENT_PLAYER, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), playerTwo, "playerTwo")
	}

	playerOneOpponent, err := t.opponentOf(playerOne, round)
	if err != nil {
		return nil, err
	}

	playerTwoOpponent, err := t.opponentOf(playerTwo, round)
	if err != nil {
		return nil, err
	}

	playerOneOpponentIndex, ok := t.PlayerIndexMap[playerOneOpponent]
	if playerOneOpponent != "" && !ok {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NONEXISTENT_PLAYER, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), playerOneOpponent, "playerOneOpponent")
	}
	playerTwoOpponentIndex, ok := t.PlayerIndexMap[playerTwoOpponent]
	if playerTwoOpponent != "" && !ok {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NONEXISTENT_PLAYER, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), playerTwoOpponent, "playerTwoOpponent")
	}

	pairingDestroyed := false
	if playerOneOpponent != "" {
		err = t.clearPairingKey(playerOneOpponentIndex, round)
		if err != nil {
			return nil, err
		}
		pairingDestroyed = true
	}

	if playerTwoOpponent != "" {
		err = t.clearPairingKey(playerTwoOpponentIndex, round)
		if err != nil {
			return nil, err
		}
		pairingDestroyed = true
	}

	newPairing := newClassicPairing(t, playerOneIndex, playerTwoIndex, round)
	pairingKey := t.makePairingKey()
	t.PairingMap[pairingKey] = newPairing

	err = t.setPairingKey(playerOne, round, pairingKey)
	if err != nil {
		return nil, err
	}

	err = t.setPairingKey(playerTwo, round, pairingKey)
	if err != nil {
		return nil, err
	}

	pairingResponse := []*pb.Pairing{newPairing}
	standingsResponse := make(map[int32]*pb.RoundStandings)
	pairingsMessage := &pb.DivisionPairingsResponse{DivisionPairings: pairingResponse, DivisionStandings: standingsResponse}

	// If a pairing was destroyed, the standings may have changed
	if pairingDestroyed {
		standings, _, err := t.GetStandings(round)
		if err != nil {
			return nil, err
		}
		pairingsMessage.DivisionStandings[int32(round)] = standings
	}

	// This pairing is a bye or forfeit, the result
	// can be submitted immediately
	if playerOne == playerTwo ||
		t.Players.Persons[playerOneIndex].Suspended ||
		t.Players.Persons[playerTwoIndex].Suspended {

		// Cases are:
		// p1 bye
		// p1 suspension loss
		// p1 forfeit loss, p2 forfeit win
		// p1 forfeit win, p2 forfeit loss
		// p1 forfeit loss, p2 forfeit loss

		var p1score int
		var p2score int
		var p1tgr pb.TournamentGameResult
		var p2tgr pb.TournamentGameResult
		suspendedResult, suspendedSpread := t.suspendedResult()

		if playerOne == playerTwo {
			if t.Players.Persons[playerOneIndex].Suspended {
				p1score = int(suspendedSpread)
				p2score = 0
				if selfPlayResult == pb.TournamentGameResult_NO_RESULT {
					p1tgr = suspendedResult
					p2tgr = suspendedResult
				} else {
					// user overrode
					p1tgr = selfPlayResult
					p2tgr = selfPlayResult
				}
			} else {
				p1score = entity.ByeScore
				p2score = 0
				if selfPlayResult == pb.TournamentGameResult_NO_RESULT {
					p1tgr = pb.TournamentGameResult_BYE
					p2tgr = pb.TournamentGameResult_BYE
				} else {
					// user overrode
					p1tgr = selfPlayResult
					p2tgr = selfPlayResult
				}
			}
		} else {
			p1score = 0
			p2score = 0
			p1tgr = pb.TournamentGameResult_FORFEIT_WIN
			p2tgr = pb.TournamentGameResult_FORFEIT_WIN
			if t.Players.Persons[playerOneIndex].Suspended {
				p1score = int(suspendedSpread)
				p1tgr = suspendedResult
			}
			if t.Players.Persons[playerTwoIndex].Suspended {
				p2score = int(suspendedSpread)
				p2tgr = suspendedResult
			}
		}

		// Use round < t.CurrentRound to satisfy
		// amendment checking. These results always need
		// to be submitted.
		newPairingsMessage, err := t.SubmitResult(round,
			playerOne,
			playerTwo,
			p1score,
			p2score,
			p1tgr,
			p2tgr,
			pb.GameEndReason_NONE,
			round < int(t.CurrentRound),
			0,
			"")
		if err != nil {
			return nil, err
		}
		pairingsMessage = newPairingsMessage
	}
	return pairingsMessage, nil
}

func (t *ClassicDivision) SubmitResult(round int,
	p1 string,
	p2 string,
	p1Score int,
	p2Score int,
	p1Result pb.TournamentGameResult,
	p2Result pb.TournamentGameResult,
	reason pb.GameEndReason,
	amend bool,
	gameIndex int,
	gid string) (*pb.DivisionPairingsResponse, error) {

	log.Debug().Str("p1", p1).Str("p2", p2).Int("p1Score", p1Score).Int("p2Score", p2Score).
		Interface("p1Result", p1Result).Interface("p2Result", p2Result).Interface("gameendReason", reason).
		Bool("amend", amend).Int("gameIndex", gameIndex).Str("gid", gid).
		Int("round", round).Int("currentRound", t.GetCurrentRound()).
		Msg("submit-result")
	// Fetch the player round records

	pk1, err := t.getPairingKey(p1, round)
	if err != nil {
		found := false
		for k := range t.PlayerIndexMap {
			// XXX This is a hack for IRLMode. Sorry, future us.
			if strings.HasPrefix(k, p1+":") {
				p1 = k
				found = true
				break
			}
		}
		if !found {
			return nil, err
		}
		pk1, err = t.getPairingKey(p1, round)
		if err != nil {
			return nil, err
		}
	}
	pk2, err := t.getPairingKey(p2, round)
	if err != nil {
		found := false
		for k := range t.PlayerIndexMap {
			// XXX This is a hack for IRLMode. Sorry, future us.
			if strings.HasPrefix(k, p2+":") {
				p2 = k
				found = true
				break
			}
		}
		if !found {
			return nil, err
		}
		pk2, err = t.getPairingKey(p2, round)
		if err != nil {
			return nil, err
		}
	}

	// Ensure that this is an open round. If the current round is lagged,
	// the round before it is still open too.
	if round < t.firstOpenRound() && !amend {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NONAMENDMENT_PAST_RESULT, t.TournamentName, t.DivisionName, strconv.Itoa(round+1))
	}

	if round > int(t.CurrentRound) && (!validFutureResult(p1Result) || !validFutureResult(p2Result)) {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_FUTURE_NONBYE_RESULT, t.TournamentName, t.DivisionName, strconv.Itoa(round+1))
	}

	// Ensure that the pairing exists
	if pk1 == "" {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NIL_PLAYER_PAIRING, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), p1, "", "SubmitResultPlayerOne")
	}

	if pk2 == "" {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NIL_PLAYER_PAIRING, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), p2, "", "SubmitResultPlayerTwo")
	}

	// Ensure the submitted results were for players that were paired
	if pk1 != pk2 {
		log.Debug().Interface("pr1", pk1).Interface("pri2", pk2).Msg("not-play")
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NONOPPONENTS, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), p1, p2)
	}

	if (p1Result == pb.TournamentGameResult_VOID && p2Result != pb.TournamentGameResult_VOID) ||
		(p2Result == pb.TournamentGameResult_VOID && p1Result != pb.TournamentGameResult_VOID) {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_MIXED_VOID_AND_NONVOID_RESULTS, t.TournamentName, t.DivisionName, p1Result.String(), p2Result.String())
	}

	pairing, ok := t.PairingMap[pk1]
	if !ok {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NONEXISTENT_PAIRING, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), "", pk1, "SubmitResultPairingMap")
	}

	p1Index := 0
	if pairing.Players[1] == t.PlayerIndexMap[p1] {
		p1Index = 1
	}

	if pairing.Players[p1Index] != t.PlayerIndexMap[p1] ||
		pairing.Players[1-p1Index] != t.PlayerIndexMap[p2] {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NONOPPONENTS, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), p1, p2)
	}

	pairingMethod := t.RoundControls[round].PairingMethod

	if pairing.Games == nil {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_UNINITIALIZED_GAMES, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), p1, p2)
	}

	// For Elimination tournaments only.
	// Could be a tiebreaking result or could be an out of range
	// game index
	if pairingMethod == pb.PairingMethod_ELIMINATION && gameIndex >= int(t.RoundControls[round].GamesPerRound) {
		if gameIndex != len(pairing.Games) {
			return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_TIEBREAK_INVALID_GAME_INDEX, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), p1, p2, strconv.Itoa(gameIndex))
		} else {
			pairing.Games = append(pairing.Games,
				&pb.TournamentGame{Scores: []int32{0, 0},
					Results: []pb.TournamentGameResult{pb.TournamentGameResult_NO_RESULT,
						pb.TournamentGameResult_NO_RESULT}})
		}
	}

	if gameIndex >= len(pairing.Games) {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_GAME_INDEX_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), strconv.Itoa(gameIndex), strconv.Itoa(len(pairing.Games)))
	}

	// If this is not an amendment, but attempts to amend a result, reject
	// this submission.
	if !amend && ((pairing.Outcomes[0] != pb.TournamentGameResult_NO_RESULT &&
		pairing.Outcomes[1] != pb.TournamentGameResult_NO_RESULT) ||

		(pairing.Games[gameIndex].Results[0] != pb.TournamentGameResult_NO_RESULT &&
			pairing.Games[gameIndex].Results[1] != pb.TournamentGameResult_NO_RESULT)) {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_RESULT_ALREADY_SUBMITTED, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), p1, p2)
	}

	// Rounds are paired when their basis round becomes complete, so note
	// which rounds were complete beforehand.
	prefixBefore, err := t.completePrefix()
	if err != nil {
		return nil, err
	}

	if amend && gid == "" {
		// Don't change the ID of the game if it already exists.
		gid = pairing.Games[gameIndex].Id
	}

	// Adjust the spread if the loser lost on time
	if reason == pb.GameEndReason_TIME {
		loserIndex, err := findLoser(t, p1, p2, p1Result, p2Result)
		if err != nil {
			return nil, err
		}
		winnerIndex := 1 - loserIndex
		scores := []int{p1Score, p2Score}
		loserScore := scores[loserIndex]
		winnerScore := scores[winnerIndex]
		if loserScore < winnerScore {
			scores[loserIndex] -= 50
		} else {
			scores[loserIndex] = scores[winnerIndex] - 50
		}
		p1Score = scores[0]
		p2Score = scores[1]
	}

	if pairingMethod == pb.PairingMethod_ELIMINATION {
		pairing.Games[gameIndex].Scores[p1Index] = int32(p1Score)
		pairing.Games[gameIndex].Scores[1-p1Index] = int32(p2Score)
		pairing.Games[gameIndex].Results[p1Index] = p1Result
		pairing.Games[gameIndex].Results[1-p1Index] = p2Result
		pairing.Games[gameIndex].GameEndReason = reason
		pairing.Games[gameIndex].Id = gid

		// Get elimination outcomes will take care of the indexing
		// for us because the newOutcomes are aligned with the data
		// in pairing.Games
		newOutcomes := getEliminationOutcomes(pairing.Games, t.RoundControls[round].GamesPerRound)

		pairing.Outcomes[0] = newOutcomes[0]
		pairing.Outcomes[1] = newOutcomes[1]
	} else {
		// Classic tournaments only ever have
		// one game per round
		pairing.Games[0].Scores[p1Index] = int32(p1Score)
		pairing.Games[0].Scores[1-p1Index] = int32(p2Score)
		pairing.Games[0].Results[p1Index] = p1Result
		pairing.Games[0].Results[1-p1Index] = p2Result
		pairing.Games[0].GameEndReason = reason
		pairing.Games[0].Id = gid
		pairing.Outcomes[p1Index] = p1Result
		pairing.Outcomes[1-p1Index] = p2Result
	}

	finished, err := t.IsFinished()
	if err != nil {
		return nil, err
	}

	pmessage := newPairingsMessage()
	pmessage.DivisionPairings = []*pb.Pairing{pairing}
	pmessage.DivisionStandings = map[int32]*pb.RoundStandings{}

	prefixAfter, err := t.completePrefix()
	if err != nil {
		return nil, err
	}

	// A lagged round two rounds ahead may already be paired, so its
	// standings need refreshing as well.
	lastStandingsRound := int(t.CurrentRound) + 1 + t.pairingLag(int(t.CurrentRound)+2)
	for i := round; i <= lastStandingsRound && i < len(t.Matrix); i++ {
		standings, _, err := t.getStandings(i, prefixAfter)
		if err != nil {
			return nil, err
		}
		pmessage.DivisionStandings[int32(i)] = standings
	}

	// Pair the rounds this result made pairable, unless the tournament is
	// over. Standings independent rounds were paired when the tournament
	// was created, so they are skipped. Byes and forfeits filled in while a
	// round is being paired don't pair or open anything: the pairing that
	// is in progress pairs the rounds they make pairable once it is done.
	if !finished && !amend && !t.pairingRound {
		newpmessage, err := t.pairNewlyPairableRounds(prefixBefore)
		if err != nil {
			return nil, err
		}
		pmessage = combinePairingMessages(pmessage, newpmessage)
		// AutoStart reacts to results for rounds that have started. Byes
		// and forfeits filled in for future rounds, or before the
		// tournament starts, don't open anything.
		if t.DivisionControls.AutoStart && round <= int(t.CurrentRound) {
			t.autoStartRounds()
		}
	}

	return pmessage, nil
}

// checkTeams checks assigned teams against the round controls rcs: once any
// player has a team, teammates must never be paired, so every round must be
// an assigned team round robin or paired by hand. With complete, as when the
// division starts, it also checks that the teams are ready for an assigned
// team round robin: everyone on one of exactly two teams.
func (t *ClassicDivision) checkTeams(rcs []*pb.RoundControl, complete bool) error {
	hasTeams := false
	for _, p := range t.Players.Persons {
		if p.Team != "" {
			hasTeams = true
			break
		}
	}
	usesAssignedTeams := false
	for i, rc := range rcs {
		if rc.PairingMethod == pb.PairingMethod_ASSIGNED_TEAM_ROUND_ROBIN {
			usesAssignedTeams = true
		} else if hasTeams && rc.PairingMethod != pb.PairingMethod_MANUAL {
			return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_TEAMS_NEED_ASSIGNED_TEAM_ROUND_ROBIN,
				t.TournamentName, t.DivisionName, strconv.Itoa(i+1))
		}
	}
	if !complete || !usesAssignedTeams {
		return nil
	}
	return t.checkTeamsComplete()
}

// checkTeamsComplete checks that every player is on one of exactly two teams.
func (t *ClassicDivision) checkTeamsComplete() error {
	teams := map[string]bool{}
	noTeam := 0
	for _, p := range t.Players.Persons {
		if p.Team == "" {
			noTeam++
		} else {
			teams[p.Team] = true
		}
	}
	if noTeam > 0 {
		return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ASSIGNED_TEAMS_INCOMPLETE,
			t.TournamentName, t.DivisionName, strconv.Itoa(noTeam))
	}
	if len(teams) != 2 {
		return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ASSIGNED_TEAMS_NOT_TWO,
			t.TournamentName, t.DivisionName, strconv.Itoa(len(teams)))
	}
	return nil
}

// canPrepairTeams says whether round can be paired ahead of time as far as
// teams go. Directors add players and assign teams one at a time, so an
// assigned team round robin waits until the teams are complete instead of
// failing; starting the division reports what's missing.
func (t *ClassicDivision) canPrepairTeams(round int) bool {
	return t.RoundControls[round].PairingMethod != pb.PairingMethod_ASSIGNED_TEAM_ROUND_ROBIN ||
		t.checkTeamsComplete() == nil
}

// SetPlayerTeam puts a player on a team, or takes them off theirs if team is
// empty. Teams decide the pairings of an assigned team round robin, which
// are made ahead of time, so they can't change once the division starts.
func (t *ClassicDivision) SetPlayerTeam(playerID string, team string) error {
	idx, ok := t.PlayerIndexMap[playerID]
	if !ok {
		return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NONEXISTENT_PLAYER, t.TournamentName, t.DivisionName, strconv.Itoa(int(t.CurrentRound)+1), playerID, "SetPlayerTeam")
	}
	team = strings.TrimSpace(team)
	if t.Players.Persons[idx].Team == team {
		return nil
	}
	if t.CurrentRound >= 0 {
		return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_EDIT_TEAM_AFTER_START, t.TournamentName, t.DivisionName)
	}
	t.Players.Persons[idx].Team = team
	_, err := t.reseed()
	return err
}

// playerTeams lists each player's team, in player order.
func (t *ClassicDivision) playerTeams() []string {
	teams := make([]string, len(t.Players.Persons))
	for i, p := range t.Players.Persons {
		teams[i] = p.Team
	}
	return teams
}

func isRoundDependent(pm pb.PairingMethod) bool {
	return pm == pb.PairingMethod_ROUND_ROBIN ||
		pm == pb.PairingMethod_TEAM_ROUND_ROBIN ||
		pm == pb.PairingMethod_INTERLEAVED_ROUND_ROBIN ||
		pm == pb.PairingMethod_SNAKED_ROUND_ROBIN ||
		pm == pb.PairingMethod_ASSIGNED_TEAM_ROUND_ROBIN ||
		pm == pb.PairingMethod_INITIAL_FONTES
}

// roundRobinRound returns round's place among the rounds before it paired
// the same way as it (by its pairing method, games per round, and seed
// order), from 0: its place in its round robin, whatever rounds come between
// the round robin's own.
func (t *ClassicDivision) roundRobinRound(round int) int {
	rc := t.RoundControls[round]
	index := 0
	for _, prev := range t.RoundControls[:round] {
		if prev.PairingMethod == rc.PairingMethod && prev.GamesPerRound == rc.GamesPerRound &&
			prev.SeedOrder == rc.SeedOrder {
			index++
		}
	}
	return index
}

func (t *ClassicDivision) canCatch(records []*pb.PlayerStanding, round int, i int, j int) (bool, error) {
	numberOfPlayers := len(records)
	if i >= numberOfPlayers || j >= numberOfPlayers {
		return false, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_GIBSON_CAN_CATCH, t.TournamentName, t.DivisionName, strconv.Itoa(numberOfPlayers-1), strconv.Itoa(i), strconv.Itoa(j))
	}
	remainingRounds := (len(t.Matrix) - round)
	canCatch := false
	playerAheadWins := int(records[i].Wins*2 + records[i].Draws)
	playerBehindWins := int(records[j].Wins*2 + records[j].Draws)
	winDifference := playerAheadWins - playerBehindWins
	surmountableWinDifference := winDifference <= remainingRounds*2
	barelyCatchable := winDifference == remainingRounds*2
	if !barelyCatchable || t.DivisionControls.GibsonSpread == 0 {
		canCatch = surmountableWinDifference
	} else {
		playerAheadSpread := records[i].Spread
		playerBehindSpread := records[j].Spread
		canCatch = int(playerAheadSpread-playerBehindSpread) <= int(t.DivisionControls.GibsonSpread)*remainingRounds
	}
	return canCatch, nil
}

// PairRound pairs the round. Pairing clears the round before it pairs it,
// so if pairing fails, the round is put back the way it was.
func (t *ClassicDivision) PairRound(round int, preserveByes bool) (*pb.DivisionPairingsResponse, error) {
	return t.pairRoundKeeping(round, preserveByes, false)
}

// PairRoundKeepingPairings pairs the round but keeps every pairing already
// in it, byes and games alike, and pairs only the players still unpaired.
// A pairing with a suspended player in it is not kept. Round robins and
// elimination are paired from a fixed schedule or bracket, so they refuse.
func (t *ClassicDivision) PairRoundKeepingPairings(round int) (*pb.DivisionPairingsResponse, error) {
	if round >= 0 && round < len(t.RoundControls) {
		pm := t.RoundControls[round].PairingMethod
		if isRoundDependent(pm) || pm == pb.PairingMethod_ELIMINATION {
			return nil, fmt.Errorf("round %d of division %s is paired by %s, which cannot keep pairings", round+1, t.DivisionName, pm.String())
		}
	}
	return t.pairRoundKeeping(round, true, true)
}

func (t *ClassicDivision) pairRoundKeeping(round int, preserveByes bool, keepPairings bool) (*pb.DivisionPairingsResponse, error) {
	if round < 0 || round >= len(t.Matrix) {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ROUND_NUMBER_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), "PairRound")
	}
	if !t.pairingRound {
		t.pairingRound = true
		defer func() { t.pairingRound = false }()
	}
	matrixRow := slices.Clone(t.Matrix[round])
	pairings := map[string]*pb.Pairing{}
	for _, key := range matrixRow {
		if pairing, ok := t.PairingMap[key]; ok {
			pairings[key] = pairing
		}
	}
	copGibsonization, hadCOPGibsonization := t.COPGibsonization[int32(round)]

	pmessage, err := t.pairRound(round, preserveByes, keepPairings)
	if err == nil {
		return pmessage, nil
	}
	for _, key := range t.Matrix[round] {
		if _, existed := pairings[key]; !existed {
			delete(t.PairingMap, key)
		}
	}
	t.Matrix[round] = matrixRow
	maps.Copy(t.PairingMap, pairings)
	if hadCOPGibsonization {
		t.COPGibsonization[int32(round)] = copGibsonization
	} else if t.COPGibsonization != nil {
		delete(t.COPGibsonization, int32(round))
	}
	// Byes filled in while pairing updated the standings from this round
	// on, so bring them back in line with the restored pairings.
	prefix, prefixErr := t.gibsonCompletePrefix()
	if prefixErr == nil {
		for i := round; i < len(t.Matrix); i++ {
			if _, _, standingsErr := t.getStandings(i, prefix); standingsErr != nil {
				break
			}
		}
	}
	return nil, err
}

func (t *ClassicDivision) pairRound(round int, preserveByes bool, keepPairings bool) (*pb.DivisionPairingsResponse, error) {
	roundPairings := t.Matrix[round]
	pairingMethod := t.RoundControls[round].PairingMethod
	// This automatic pairing could be the result of an
	// amendment. Undo all the pairings so byes can be
	// properly assigned (bye assignment checks for nil pairing).
	// If preserveByes is true, then a director has called the
	// PairRound API and byes should be preserved. If keepPairings is
	// true, every pairing is kept, games as well as byes. Players in kept
	// pairings are removed from the field the same way.
	numberOfByes := 0
	playersWithByes := make(map[string]bool)
	for i := 0; i < len(roundPairings); i++ {
		player := t.Players.Persons[i].Id
		if keepPairings {
			isKept, err := t.pairingIsKept(player, round)
			if err != nil {
				return nil, err
			}
			if isKept {
				playersWithByes[player] = true
			}
		} else if preserveByes {
			isBye, err := t.pairingIsBye(t.Players.Persons[i].Id, round)
			if err != nil {
				return nil, err
			}
			if isBye {
				numberOfByes++
				playersWithByes[player] = true
			}
		}
	}

	for i := 0; i < len(roundPairings); i++ {
		player := t.Players.Persons[i].Id
		if !playersWithByes[player] {
			err := t.clearPairingKey(t.PlayerIndexMap[player], round)
			if err != nil {
				return nil, err
			}
		}
	}

	// A round is paired from the standings after its basis round, which is
	// the previous round, or the round before that if this round is lagged.
	basisRound := t.pairingBasisRound(round)
	var standings *pb.RoundStandings
	gibsonRank := -1
	if basisRound < 0 && round > 0 {
		// A lagged second round is paired before any results are in, and
		// must stay that way if it is re-paired after round one results
		// arrive.
		standings = t.initialStandings()
	} else {
		standingsRound := basisRound + 1
		if standingsRound == 0 {
			standingsRound = 1
		}
		var err error
		standings, gibsonRank, err = t.GetStandings(standingsRound - 1)
		if err != nil {
			return nil, err
		}
	}

	repeats, err := getRepeats(t, round-1)
	if err != nil {
		return nil, err
	}

	// Handle COP pairing differently - it needs full tournament history
	if pairingMethod == pb.PairingMethod_PAIRING_METHOD_COP {
		return t.pairRoundWithCOP(round, playersWithByes)
	}

	poolMembers := []*entity.PoolMember{}
	pmessage := newPairingsMessage()

	// Round Robin must have the same ordering for each round
	playerOrder := []*pb.PlayerStanding{}
	if isRoundDependent(pairingMethod) {
		for i := 0; i < len(t.Players.Persons); i++ {
			playerOrder = append(playerOrder, &pb.PlayerStanding{PlayerId: t.Players.Persons[i].Id})
		}
	} else {

		// If there are an odd number of players, give a bye based on the standings.
		totalNumberOfPlayers := len(standings.Standings)
		maxByePlacement := utilities.Min(totalNumberOfPlayers-1, int(t.DivisionControls.MaximumByePlacement))
		if (totalNumberOfPlayers-len(playersWithByes))%2 != 0 {
			var invByePlayerIndex int
			minNumberOfByes := len(t.Matrix) + 1
			for i := totalNumberOfPlayers - 1; i >= maxByePlacement; i-- {
				playerId := standings.Standings[i].PlayerId
				if !playersWithByes[playerId] {
					numberOfByes := repeats[pair.GetRepeatKey(playerId, playerId)]
					if numberOfByes < minNumberOfByes {
						invByePlayerIndex = i
						minNumberOfByes = numberOfByes
					}
				}
			}

			if minNumberOfByes == len(t.Matrix)+1 {
				return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_CANNOT_ASSIGN_BYE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1))
			}

			byePlayer := standings.Standings[invByePlayerIndex].PlayerId

			newpmessage, err := t.SetPairing(byePlayer, byePlayer, round, pb.TournamentGameResult_BYE)
			if err != nil {
				return nil, err
			}
			pmessage = combinePairingMessages(pmessage, newpmessage)
			playersWithByes[byePlayer] = true
		}

		for i := 0; i < totalNumberOfPlayers; i++ {
			if !playersWithByes[standings.Standings[i].PlayerId] {
				playerOrder = append(playerOrder, standings.Standings[i])
			}
		}

		if len(playerOrder)%2 != 0 {
			return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_INTERNAL_BYE_ASSIGNMENT, t.TournamentName, t.DivisionName, strconv.Itoa(round+1))
		}
	}

	for i := 0; i < len(playerOrder); i++ {
		poolMembers = append(poolMembers, &entity.PoolMember{Id: playerOrder[i].PlayerId,
			Wins:   int(playerOrder[i].Wins),
			Draws:  int(playerOrder[i].Draws),
			Spread: int(playerOrder[i].Spread),
			Team:   t.Players.Persons[t.PlayerIndexMap[playerOrder[i].PlayerId]].Team})
	}

	gibsonPairedPlayers := make(map[string]bool)
	// The standings rank everyone, but playerOrder leaves out the players
	// with byes. The gibsonized players are the top of the standings, so
	// the ones left are the top of playerOrder, and whether a player can
	// still cash is a question about the standings.
	catchRecords := playerOrder
	catchIndex := func(j int) int { return j }
	if gibsonRank >= 0 && !isRoundDependent(pairingMethod) {
		catchRecords = standings.Standings
		ranks := make(map[string]int, len(catchRecords))
		for rank, standing := range catchRecords {
			ranks[standing.PlayerId] = rank
		}
		catchIndex = func(j int) int { return ranks[playerOrder[j].PlayerId] }
		gibsonRank = -1
		for i := 0; i < len(playerOrder) && playerOrder[i].Gibsonized; i++ {
			gibsonRank = i
		}
	}
	// Determine Gibsonizations
	if gibsonRank >= 0 {
		minimumPlacement := int(t.DivisionControls.MinimumPlacement)
		if minimumPlacement >= len(catchRecords) {
			minimumPlacement = len(catchRecords) - 1
		}
		isOdd := len(playerOrder) % 2
		for i := 0; i <= gibsonRank; i++ {
			playerOne := -1
			playerTwo := -1
			// For an odd number of players
			// give the player in first the bye
			if i == 0 && isOdd == 1 {
				playerOne = i
				playerTwo = i
			} else if i%2 == 1-isOdd {
				playerOne = i - 1
				playerTwo = i
			} else if i == gibsonRank {
				// Pair with someone who cannot cash
				// If everyone can still cash, pair them with the player in last
				for j := i + 1; j < len(playerOrder); j++ {
					cc, err := t.canCatch(catchRecords, basisRound+1, minimumPlacement, catchIndex(j))
					if err != nil {
						return nil, err
					}
					// If player j cannot cash, then pair them with
					// the gibsonized player. If all players can cash,
					// pair the gibsonized player with the person in last.
					if !cc || j == len(playerOrder)-1 {
						playerOne = i
						playerTwo = j
						break
					}
				}
			}
			if playerOne >= 0 && playerTwo >= 0 {
				gibsonPairedPlayers[playerOrder[playerOne].PlayerId] = true
				gibsonPairedPlayers[playerOrder[playerTwo].PlayerId] = true
				newpmessage, err := t.SetPairing(playerOrder[playerOne].PlayerId, playerOrder[playerTwo].PlayerId, round, pb.TournamentGameResult_NO_RESULT)
				if err != nil {
					return nil, err
				}
				pmessage = combinePairingMessages(pmessage, newpmessage)
			}
		}

		if len(gibsonPairedPlayers) > 0 {
			remainingPlayers := []*entity.PoolMember{}
			for _, pm := range poolMembers {
				if !gibsonPairedPlayers[pm.Id] {
					remainingPlayers = append(remainingPlayers, pm)
				}
			}
			poolMembers = remainingPlayers
		}
	}

	upm := &entity.UnpairedPoolMembers{RoundControls: t.RoundControls[round],
		PoolMembers:     poolMembers,
		Repeats:         repeats,
		Seed:            t.Seed,
		RoundRobinRound: t.roundRobinRound(round)}

	// The Australian Draw and Win Groups need to know which round each prior
	// meeting occurred in (to honor reset_round and to relax the repeat rule
	// one round at a time), which the totals-only Repeats map cannot express.
	// Build the round-resolved history only for those methods; round 0 has no
	// prior rounds, so it is skipped there.
	if (pairingMethod == pb.PairingMethod_AUSTRALIAN_DRAW ||
		pairingMethod == pb.PairingMethod_WIN_GROUPS) && round > 0 {
		repeatRounds, err := getRepeatRounds(t, round-1)
		if err != nil {
			return nil, err
		}
		upm.RepeatRounds = repeatRounds
	}

	log.Info().Str("tournament", t.TournamentName).Str("division", t.DivisionName).Int("round", round+1).Int("numPoolMembers", len(poolMembers)).Msg("pairing-round")
	pairings, err := pair.Pair(upm)
	log.Info().Str("pairings", fmt.Sprintf("%v", pairings)).Msg("pairing-results")

	if err != nil {
		return nil, err
	}

	l := len(pairings)

	if l != len(poolMembers) {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_INCORRECT_PAIRINGS_LENGTH, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), strconv.Itoa(l), strconv.Itoa(len(poolMembers)))
	}

	if !isRoundDependent(pairingMethod) {
		for i := 0; i < len(pairings); i++ {
			if pairings[i] < 0 {
				return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_PAIRINGS_ASSIGNED_BYE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), poolMembers[i].Id, strconv.Itoa(pairings[i]))
			}
		}
	}

	for i := 0; i < l; i++ {
		// Player order might be a different order than the players in roundPairings
		playerIndex := t.PlayerIndexMap[poolMembers[i].Id]
		if pairingMethod != pb.PairingMethod_ROUND_ROBIN &&
			t.Players.Persons[playerIndex].Suspended {
			return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_SUSPENDED_PLAYER_UNREMOVED, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), t.Players.Persons[playerIndex].Id)
		}
		if roundPairings[playerIndex] == "" {

			var opponentIndex int32
			if pairings[i] < 0 && isRoundDependent(pairingMethod) {
				opponentIndex = playerIndex
			} else if pairings[i] >= l {
				return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_PAIRING_INDEX_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), strconv.Itoa(pairings[i]))
			} else if pairings[i] < 0 {
				return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_PAIRINGS_ASSIGNED_BYE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), poolMembers[i].Id, strconv.Itoa(pairings[i]))
			} else {
				opponentIndex = t.PlayerIndexMap[poolMembers[pairings[i]].Id]
			}

			playerId := t.Players.Persons[playerIndex].Id
			opponentId := t.Players.Persons[opponentIndex].Id
			var nextPairingResponse []*pb.Pairing
			nextStandingsResponse := make(map[int32]*pb.RoundStandings)
			if pairingMethod == pb.PairingMethod_ELIMINATION && round > 0 && i >= l>>round {
				pairingKey := t.makePairingKey()
				pairing := newEliminatedPairing(playerId, opponentId, round)
				t.PairingMap[pairingKey] = pairing
				roundPairings[playerIndex] = pairingKey
				nextPairingResponse = []*pb.Pairing{pairing}
			} else {
				newPairingMessage, err := t.SetPairing(playerId, opponentId, round, pb.TournamentGameResult_NO_RESULT)
				if err != nil {
					return nil, err
				}
				nextPairingResponse = newPairingMessage.DivisionPairings
				nextStandingsResponse = newPairingMessage.DivisionStandings
			}
			pmessage = combinePairingMessages(pmessage, &pb.DivisionPairingsResponse{DivisionPairings: nextPairingResponse, DivisionStandings: nextStandingsResponse})
		}
	}

	for i := 0; i < len(t.Players.Persons); i++ {
		player := t.Players.Persons[i]
		if pairingMethod != pb.PairingMethod_ROUND_ROBIN && player.Suspended && roundPairings[i] != "" {
			return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_SUSPENDED_PLAYER_PAIRED, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), player.Id)
		}
		if !player.Suspended && roundPairings[i] == "" {
			return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_PLAYER_NOT_PAIRED, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), player.Id)
		}
		if pairingMethod != pb.PairingMethod_ROUND_ROBIN && player.Suspended {
			newpmessage, err := t.SetPairing(player.Id, player.Id, round, pb.TournamentGameResult_NO_RESULT)
			if err != nil {
				return nil, err
			}
			pmessage = combinePairingMessages(pmessage, newpmessage)
		}
	}

	err = validatePairings(t, round)
	if err != nil {
		return nil, err
	}

	return pmessage, nil
}

// copDeferred is set by DeferCOPPairing.
var copDeferred atomic.Bool

// DeferCOPPairing makes pairing a COP round leave it unpaired, for a
// pair_round job (PairRoundJob) to pair once the change is saved, rather
// than run COP while the tournament is locked. COP takes seconds, and every
// other change to the tournament would wait for it. The API turns it on;
// tests and tools leave it off, and COP runs in place.
func DeferCOPPairing(on bool) {
	copDeferred.Store(on)
}

// TakePendingCOPRounds returns the COP rounds left unpaired for a
// pair_round job since the last call, and forgets them. The store writes a
// job for each when it saves the change.
func (t *ClassicDivision) TakePendingCOPRounds() []int {
	rounds := t.pendingCOP
	t.pendingCOP = nil
	return rounds
}

// copRequest is the COP request that pairs the round from the division as
// it is now, keeping the pairings of keptPlayers. It is nil when every
// player still to pair is in a kept pairing: COP has nothing to pair.
func (t *ClassicDivision) copRequest(round int, keptPlayers map[string]bool) (*pb.PairRequest, error) {
	rc := t.RoundControls[round]
	gibsonSpread := make([]int, len(rc.GibsonSpreads))
	for i, gs := range rc.GibsonSpreads {
		gibsonSpread[i] = int(gs)
	}
	cfg := &COPIntermediateConfig{
		GibsonSpread:               gibsonSpread,
		ControlLossThreshold:       rc.ControlLossThreshold,
		HopefulnessThreshold:       rc.HopefulnessThresholds,
		DivisionSims:               int(rc.DivisionSims),
		ControlLossSims:            int(rc.ControlLossSims),
		ControlLossActivationRound: int(rc.ControlLossActivationRound),
		PlacePrizes:                int(rc.PlacePrizes),
	}
	divisionData, err := t.GetXHRResponse()
	if err != nil {
		return nil, fmt.Errorf("failed to get division data for COP: %w", err)
	}
	pairRequest, err := TournamentDivisionToCOPRequest(divisionData, int64(round), int64(t.pairingBasisRound(round)), cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to convert division to COP request: %w", err)
	}

	// The kept pairings go to COP as this round's prepaired pairings, a bye as
	// the player's own index and every other player -1, so the players in
	// them stay in the standings COP weighs while it pairs only the rest.
	// Players still to pair are what make the round prepaired: with none, COP
	// has nothing to pair.
	if len(keptPlayers) > 0 {
		prepaired := make([]int32, len(t.Players.Persons))
		unpaired := 0
		for i, p := range t.Players.Persons {
			prepaired[i] = -1
			if !keptPlayers[p.Id] || p.Suspended {
				if !p.Suspended {
					unpaired++
				}
				continue
			}
			opp, err := t.opponentOf(p.Id, round)
			if err != nil {
				return nil, err
			}
			prepaired[i] = int32(t.PlayerIndexMap[opp])
		}
		if unpaired == 0 {
			return nil, nil
		}
		pairRequest.DivisionPairings = append(pairRequest.DivisionPairings,
			&pb.RoundPairings{Pairings: prepaired})
	}

	// Set the seed for reproducibility
	pairRequest.Seed = int64(t.Seed) + int64(round)
	return pairRequest, nil
}

// copKeptPlayers is every player whose pairing in the round would be kept:
// what a change that left the round for a job kept, byes or whole pairings,
// and anything paired by hand since. The job and the pairing that applies
// its answer both read it from the round as it is, so they build the same
// request.
func (t *ClassicDivision) copKeptPlayers(round int) (map[string]bool, error) {
	kept := make(map[string]bool)
	for _, p := range t.Players.Persons {
		isKept, err := t.pairingIsKept(p.Id, round)
		if err != nil {
			return nil, err
		}
		if isKept {
			kept[p.Id] = true
		}
	}
	return kept, nil
}

// needsCOPPairing reports whether the round is a COP round still to pair:
// not started, and not fully paired.
func (t *ClassicDivision) needsCOPPairing(round int) bool {
	return round > int(t.CurrentRound) && round < len(t.Matrix) &&
		t.RoundControls[round].PairingMethod == pb.PairingMethod_PAIRING_METHOD_COP &&
		!t.IsRoundPaired(round)
}

func (t *ClassicDivision) pairRoundWithCOP(round int, keptPlayers map[string]bool) (*pb.DivisionPairingsResponse, error) {
	if round < 0 || round >= len(t.Matrix) {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ROUND_NUMBER_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), "pairRoundWithCOP")
	}
	pairRequest, err := t.copRequest(round, keptPlayers)
	if err != nil {
		return nil, err
	}
	if pairRequest == nil {
		return newPairingsMessage(), nil
	}
	if a := t.copAnswer; a != nil && a.round == round && proto.Equal(a.req, pairRequest) {
		return t.applyCOPResponse(round, keptPlayers, a.resp)
	}
	if copDeferred.Load() {
		// The round stays as pairRound left it: cleared, but for the
		// pairings it keeps. The job pairs it once this change is saved.
		if !slices.Contains(t.pendingCOP, round) {
			t.pendingCOP = append(t.pendingCOP, round)
		}
		log.Info().Str("tournament", t.TournamentName).Str("division", t.DivisionName).Int("round", round+1).Msg("cop-pairing-deferred")
		return newPairingsMessage(), nil
	}

	log.Info().Str("tournament", t.TournamentName).Str("division", t.DivisionName).Int("round", round+1).Msg("calling COP pairing algorithm")
	pairResponse := cop.COPPair(pairRequest)
	log.Info().Str("tournament", t.TournamentName).Str("division", t.DivisionName).Int("round", round+1).Msg("returned from COP pairing algorithm")
	return t.applyCOPResponse(round, keptPlayers, pairResponse)
}

// applyCOPResponse pairs the round with COP's answer, keeping the pairings
// of keptPlayers.
func (t *ClassicDivision) applyCOPResponse(round int, keptPlayers map[string]bool, pairResponse *pb.PairResponse) (*pb.DivisionPairingsResponse, error) {
	if pairResponse.ErrorCode != pb.PairError_SUCCESS {
		log.Error().Str("error", pairResponse.ErrorMessage).Msg("COP pairing failed")
		if len(keptPlayers) > 0 {
			// what a director can do about it, before cop's own words
			return nil, fmt.Errorf("COP pairing failed: the kept pairings conflict with a rule COP will not break, such as the leader playing second in the last round; keep fewer pairings or pair the round by hand. COP says: %s", pairResponse.ErrorMessage)
		}
		return nil, fmt.Errorf("COP pairing failed: %s", pairResponse.ErrorMessage)
	}

	// Log the COP output
	if pairResponse.Log != "" {
		log.Info().Str("cop-log", pairResponse.Log).Msg("COP pairing log")
	}

	// Store COP gibsonization data for this round
	// Initialize map if nil (for tournaments loaded from DB before this field was added)
	if t.COPGibsonization == nil {
		t.COPGibsonization = make(map[int32][]bool)
	}
	t.COPGibsonization[int32(round)] = pairResponse.GibsonizedPlayers
	log.Info().Str("tournament", t.TournamentName).
		Str("division", t.DivisionName).Int("round", round+1).
		Interface("gibsonizedPlayers", pairResponse.GibsonizedPlayers).
		Msg("stored COP gibsonization data")

	// Clear existing pairings for this round except the kept ones
	playersWithByes := keptPlayers
	for i := 0; i < len(t.Players.Persons); i++ {
		player := t.Players.Persons[i].Id
		if !playersWithByes[player] {
			err := t.clearPairingKey(t.PlayerIndexMap[player], round)
			if err != nil {
				return nil, err
			}
		}
	}

	// Convert COP pairings to tournament pairings
	pmessage := newPairingsMessage()
	roundPairings := t.Matrix[round]

	for playerIdx, opponentIdx := range pairResponse.Pairings {
		if opponentIdx < 0 {
			// Player is unpaired (removed or suspended)
			continue
		}

		playerId := t.Players.Persons[playerIdx].Id

		// Skip if this player's pairing was kept
		if playersWithByes[playerId] {
			continue
		}
		if playersWithByes[t.Players.Persons[opponentIdx].Id] {
			return nil, fmt.Errorf("COP paired %s with %s, whose pairing was kept", playerId, t.Players.Persons[opponentIdx].Id)
		}

		// Check if already paired (COP returns pairs from both directions)
		if roundPairings[playerIdx] != "" {
			continue
		}

		opponentId := t.Players.Persons[opponentIdx].Id
		result := pb.TournamentGameResult_NO_RESULT

		// Handle self-pairing (bye)
		if playerIdx == int(opponentIdx) {
			result = pb.TournamentGameResult_BYE
		}

		newPairingMessage, err := t.SetPairing(playerId, opponentId, round, result)
		if err != nil {
			return nil, err
		}
		pmessage = combinePairingMessages(pmessage, newPairingMessage)
	}

	// A suspended player gets the division's suspended result, as with
	// every other pairing method.
	for i := 0; i < len(t.Players.Persons); i++ {
		player := t.Players.Persons[i]
		if player.Suspended && roundPairings[i] == "" {
			newPairingMessage, err := t.SetPairing(player.Id, player.Id, round, pb.TournamentGameResult_NO_RESULT)
			if err != nil {
				return nil, err
			}
			pmessage = combinePairingMessages(pmessage, newPairingMessage)
		}
	}

	// Verify all non-suspended players are paired
	for i := 0; i < len(t.Players.Persons); i++ {
		player := t.Players.Persons[i]
		if !player.Suspended && roundPairings[i] == "" && !playersWithByes[player.Id] {
			return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_PLAYER_NOT_PAIRED, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), player.Id)
		}
	}

	// Calculate standings for this round now that we have the COP gibsonization data
	// This ensures the gibson flags make it to the frontend
	standings, _, err := t.GetStandings(round)
	if err != nil {
		return nil, err
	}
	pmessage.DivisionStandings[int32(round)] = standings

	return pmessage, nil
}

func (t *ClassicDivision) DeletePairings(round int) error {
	if round < 0 || round >= len(t.Matrix) {
		return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ROUND_NUMBER_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), "DeletePairings")
	}
	for i := 0; i < len(t.Matrix[round]); i++ {
		err := t.clearPairingKey(t.PlayerIndexMap[t.Players.Persons[i].Id], round)
		if err != nil {
			return err
		}
	}
	return nil
}

func (t *ClassicDivision) RecalculateStandings() (*pb.DivisionPairingsResponse, error) {
	pairingsMessage := newPairingsMessage()

	prefix, err := t.gibsonCompletePrefix()
	if err != nil {
		return nil, err
	}
	for i := 0; i < len(t.Matrix); i++ {
		roundStandings, _, err := t.getStandings(i, prefix)
		if err != nil {
			return nil, err
		}
		pairingsMessage.DivisionStandings = combineStandingsResponses(
			pairingsMessage.DivisionStandings,
			map[int32]*pb.RoundStandings{int32(i): roundStandings})
	}
	return pairingsMessage, nil
}

func (t *ClassicDivision) AddPlayers(players *pb.TournamentPersons) (*pb.DivisionPairingsResponse, error) {

	numNewPlayers := 0
	newPlayers := make(map[string]bool)
	for _, player := range players.Persons {
		idx, ok := t.PlayerIndexMap[player.Id]
		// If the player exists and is not suspended or the tournament hasn't started
		// throw an error
		if ok && (!t.Players.Persons[idx].Suspended || t.CurrentRound < 0) {
			return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_PLAYER_ALREADY_EXISTS, t.TournamentName, t.DivisionName, player.Id)
		}
		if !ok {
			numNewPlayers++
			newPlayers[player.Id] = true
		}
	}

	pmessage := newPairingsMessage()

	if t.CurrentRound < 0 {
		t.Players.Persons = append(t.Players.Persons, players.Persons...)
		newpmessage, err := t.reseed()
		if err != nil {
			return nil, err
		}
		pmessage = combinePairingMessages(pmessage, newpmessage)
	} else {
		if int(t.CurrentRound) == len(t.Matrix)-1 {
			return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ADD_PLAYERS_LAST_ROUND, t.TournamentName, t.DivisionName, strconv.Itoa(int(t.CurrentRound+1)))
		}
		// Teams are fixed once the division starts, and a player joining
		// without one couldn't be paired by the assigned team round robin.
		for _, p := range append(slices.Clone(t.Players.Persons), players.Persons...) {
			if p.Team != "" {
				return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_EDIT_TEAM_AFTER_START, t.TournamentName, t.DivisionName)
			}
		}
		// Check this before the new players are added to the pairing
		// matrix, after which no round is fully paired.
		repairLaggedRoundAhead := t.isPairedLaggedRoundAhead(int(t.CurrentRound) + 2)
		for _, player := range players.Persons {
			_, playerExists := t.PlayerIndexMap[player.Id]
			if !playerExists {
				t.Players.Persons = append(t.Players.Persons, player)
				t.PlayerIndexMap[player.Id] = int32(len(t.Players.Persons) - 1)
			}

			// When first adding players, first temporarily mark
			// them as suspended so that for all past rounds
			// they receive the proper suspended result for joining late
			t.Players.Persons[t.PlayerIndexMap[player.Id]].Suspended = true
		}

		for i := 0; i < len(t.Matrix); i++ {
			for k := 0; k < numNewPlayers; k++ {
				t.Matrix[i] = append(t.Matrix[i], "")
			}
		}

		for i := 0; i < len(t.Matrix); i++ {
			if i <= int(t.CurrentRound) {
				for _, player := range players.Persons {
					// Only add past suspended results for brand new players
					// Existing players that were removed already have
					// suspended result submitted
					if newPlayers[player.Id] {
						// Set the pairing
						// This also automatically submits a forfeit result
						newpmessage, err := t.SetPairing(player.Id, player.Id, i, pb.TournamentGameResult_NO_RESULT)

						if err != nil {
							return nil, err
						}
						pmessage = combinePairingMessages(pmessage, newpmessage)
					}

					if i == int(t.CurrentRound) {
						// At this point all past rounds have been paired.
						// Now mark all new players as not suspended so that
						// for future pairings they don't get suspended results
						t.Players.Persons[t.PlayerIndexMap[player.Id]].Suspended = false
					}
				}
			} else {
				pm := t.RoundControls[i].PairingMethod
				laggedRoundAhead := i == int(t.CurrentRound)+2 && repairLaggedRoundAhead
				if (i == int(t.CurrentRound)+1 || pair.IsStandingsIndependent(pm) || laggedRoundAhead) && pm != pb.PairingMethod_MANUAL {
					newpmessage, err := t.PairRound(i, false)
					if err != nil {
						return nil, err
					}
					pmessage = combinePairingMessages(pmessage, newpmessage)
				}
			}
		}

		pairingsResponse, err := t.RecalculateStandings()
		if err != nil {
			return nil, err
		}
		pmessage = combinePairingMessages(pmessage, pairingsResponse)
	}
	return pmessage, nil
}

// reseed sorts the players by rating and rebuilds everything that depends
// on player order. It must only be called before the tournament starts.
func (t *ClassicDivision) reseed() (*pb.DivisionPairingsResponse, error) {
	sort.Sort(PlayerSorter(t.Players.Persons))
	t.PlayerIndexMap = newPlayerIndexMap(t.Players.Persons)
	t.Matrix = newPairingMatrix(len(t.RoundControls), len(t.Players.Persons))
	return t.prepair()
}

// SetPlayerRating changes a player's rating. Before the tournament starts
// this re-seeds the division; afterwards the seeds stay fixed, since past
// pairings and standings tiebreaks refer to them.
func (t *ClassicDivision) SetPlayerRating(playerID string, rating int32) error {
	return t.SetPlayerRatings(map[string]int32{playerID: rating})
}

// SetPlayerRatings is SetPlayerRating for several players, by ID, re-seeding
// once.
func (t *ClassicDivision) SetPlayerRatings(ratings map[string]int32) error {
	for playerID, rating := range ratings {
		if rating < 0 {
			return fmt.Errorf("rating must not be negative: %d", rating)
		}
		if _, ok := t.PlayerIndexMap[playerID]; !ok {
			return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NONEXISTENT_PLAYER, t.TournamentName, t.DivisionName, strconv.Itoa(int(t.CurrentRound)+1), playerID, "SetPlayerRating")
		}
	}
	changed := false
	for playerID, rating := range ratings {
		p := t.Players.Persons[t.PlayerIndexMap[playerID]]
		changed = changed || p.Rating != rating
		p.Rating = rating
	}
	// Re-seeding isn't a stable sort, so don't shuffle tied players for
	// nothing.
	if changed && t.CurrentRound < 0 {
		_, err := t.reseed()
		return err
	}
	return nil
}

// RenamePlayer changes a player's ID in place. Pairings, the pairing
// matrix and ready states all refer to players by index, so only the
// player list, the index map and the stored standings need updating.
func (t *ClassicDivision) RenamePlayer(oldID, newID string) error {
	idx, ok := t.PlayerIndexMap[oldID]
	if !ok {
		return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NONEXISTENT_PLAYER, t.TournamentName, t.DivisionName, strconv.Itoa(int(t.CurrentRound)+1), oldID, "RenamePlayer")
	}
	if _, exists := t.PlayerIndexMap[newID]; exists {
		return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_PLAYER_ALREADY_EXISTS, t.TournamentName, t.DivisionName, newID)
	}
	t.Players.Persons[idx].Id = newID
	delete(t.PlayerIndexMap, oldID)
	t.PlayerIndexMap[newID] = idx
	for _, rs := range t.Standings {
		for _, ps := range rs.Standings {
			if ps.PlayerId == oldID {
				ps.PlayerId = newID
			}
		}
	}
	return nil
}

func (t *ClassicDivision) RemovePlayers(persons *pb.TournamentPersons) (*pb.DivisionPairingsResponse, error) {
	for _, player := range persons.Persons {
		playerIndex, ok := t.PlayerIndexMap[player.Id]
		if !ok {
			return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NONEXISTENT_PLAYER, t.TournamentName, t.DivisionName, "0", player.Id, "removePlayers")
		}
		if playerIndex < 0 || int(playerIndex) >= len(t.Players.Persons) {
			return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_PLAYER_INDEX_OUT_OF_RANGE, t.TournamentName, t.DivisionName, "0", player.Id, strconv.Itoa(int(playerIndex)), "removePlayers")
		}
		if t.Players.Persons[playerIndex].Suspended {
			return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_PLAYER_ALREADY_REMOVED, t.TournamentName, t.DivisionName, player.Id)
		}
	}

	pairingsMessage := newPairingsMessage()

	if t.CurrentRound < 0 {
		var err error
		t.Players, err = removeTournamentPersons(t.TournamentName, t.DivisionName, t.Players, persons, false)
		if err != nil {
			return nil, err
		}
		sort.Sort(PlayerSorter(t.Players.Persons))
		t.PlayerIndexMap = newPlayerIndexMap(t.Players.Persons)
		t.Matrix = newPairingMatrix(len(t.RoundControls), len(t.Players.Persons))
		newPairingsMessage, err := t.prepair()
		if err != nil {
			return nil, err
		}
		pairingsMessage = combinePairingMessages(pairingsMessage, newPairingsMessage)
	} else {
		playersRemoved := 0
		for i := 0; i < len(t.Players.Persons); i++ {
			if t.Players.Persons[i].Suspended {
				playersRemoved++
			}
		}

		if playersRemoved+len(persons.Persons) >= len(t.Players.Persons) {
			return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_REMOVAL_CREATES_EMPTY_DIVISION, t.TournamentName, t.DivisionName)
		}

		for _, player := range t.Players.Persons {
			for _, removedPlayer := range persons.Persons {
				if player.Id == removedPlayer.Id {
					player.Suspended = true
				}
			}
		}

		for i := int(t.CurrentRound + 1); i < len(t.Matrix); i++ {
			pm := t.RoundControls[i].PairingMethod
			if (i == int(t.CurrentRound)+1 || pair.IsStandingsIndependent(pm) || t.isPairedLaggedRoundAhead(i)) && pm != pb.PairingMethod_MANUAL {
				newPairingsMessage, err := t.PairRound(i, false)
				if err != nil {
					return nil, err
				}
				pairingsMessage.DivisionPairings = combinePairingsResponses(pairingsMessage.DivisionPairings, newPairingsMessage.DivisionPairings)
			}
		}

		pairingsResponse, err := t.RecalculateStandings()
		if err != nil {
			return nil, err
		}
		pairingsMessage = combinePairingMessages(pairingsMessage, pairingsResponse)

	}

	return pairingsMessage, nil
}

func (t *ClassicDivision) GetCurrentRound() int {
	return int(t.CurrentRound)
}

// pairingLag returns how many extra rounds the given round's pairings lag
// behind its results. Out of range rounds have no lag.
func (t *ClassicDivision) pairingLag(round int) int {
	if round < 0 || round >= len(t.RoundControls) {
		return 0
	}
	return int(t.RoundControls[round].PairingLag)
}

// pairingBasisRound returns the last round whose results are used to pair
// the given round. See PairingBasisRound.
func (t *ClassicDivision) pairingBasisRound(round int) int {
	return PairingBasisRound(t.RoundControls, round)
}

// completePrefix returns the largest round k such that rounds 0 through k
// are all complete, or -1 if round 0 is not complete. Results entered by
// hand can complete a later round before an earlier one when rounds are
// lagged, so this is used instead of the completeness of a single round.
func (t *ClassicDivision) completePrefix() (int, error) {
	for i := 0; i < len(t.Matrix); i++ {
		complete, err := t.IsRoundComplete(i)
		if err != nil {
			return -1, err
		}
		if !complete {
			return i - 1, nil
		}
	}
	return len(t.Matrix) - 1, nil
}

// firstOpenRound returns the earliest round that still accepts results
// without an amendment. If the current round is lagged, the round before
// it is still open as well.
func (t *ClassicDivision) firstOpenRound() int {
	return int(t.CurrentRound) - t.pairingLag(int(t.CurrentRound))
}

// IsRoundPaired reports whether every player has a pairing in the round.
func (t *ClassicDivision) IsRoundPaired(round int) bool {
	if round < 0 || round >= len(t.Matrix) {
		return false
	}
	for _, pairingKey := range t.Matrix[round] {
		if pairingKey == "" {
			return false
		}
	}
	return true
}

// hasAnyPairings reports whether any player has a pairing in the round.
func (t *ClassicDivision) hasAnyPairings(round int) bool {
	if round < 0 || round >= len(t.Matrix) {
		return false
	}
	for _, pairingKey := range t.Matrix[round] {
		if pairingKey != "" {
			return true
		}
	}
	return false
}

// isPairedLaggedRoundAhead reports whether the round is a lagged round two
// rounds after the current one that has already been paired. Such a round
// has to be re-paired when players are added or removed, just like the
// next round.
func (t *ClassicDivision) isPairedLaggedRoundAhead(round int) bool {
	return round == int(t.CurrentRound)+2 && t.pairingLag(round) > 0 && t.IsRoundPaired(round)
}

// pairNewlyPairableRounds pairs the unstarted rounds that a result that was
// just submitted made pairable: the rounds whose basis round became
// complete. prefixBefore is the complete prefix from before that result.
// Rounds are paired in ascending order so that a lagged round sees the
// pairings of the round before it, which must be fully paired for its
// repeats and byes to be counted. Pairing a round can complete it, when
// everyone in it has a bye or a forfeit, which makes the rounds after it
// pairable too, so the complete prefix is checked again for every round.
func (t *ClassicDivision) pairNewlyPairableRounds(prefixBefore int) (*pb.DivisionPairingsResponse, error) {
	pmessage := newPairingsMessage()
	for round := int(t.CurrentRound) + 1; round < len(t.Matrix); round++ {
		prefix, err := t.completePrefix()
		if err != nil {
			return nil, err
		}
		basis := t.pairingBasisRound(round)
		if basis > prefix {
			// Later rounds have later basis rounds.
			break
		}
		if basis <= prefixBefore || pair.IsStandingsIndependent(t.RoundControls[round].PairingMethod) {
			continue
		}
		if round > 0 && !t.IsRoundPaired(round-1) {
			log.Info().Str("tournament", t.TournamentName).Str("division", t.DivisionName).
				Int("round", round+1).Msg("skip-auto-pair-previous-round-not-fully-paired")
			continue
		}
		newpmessage, err := t.PairRound(round, false)
		if err != nil {
			if t.pairingLag(round) == 0 {
				return nil, err
			}
			// Pairing a lagged round is follow-on work: the result that
			// made it pairable still stands, and the round keeps the
			// pairings it had. The failure is reported to the directors.
			t.recordAutoPairingFailure(round, err)
			continue
		}
		pmessage = combinePairingMessages(pmessage, newpmessage)
	}
	return pmessage, nil
}

// PairLaggedRoundAfter is called when a director's pairings have just made
// round fully paired. Results pair a round when its basis round becomes
// complete, but only if the round before it is fully paired by then, so a
// lagged round whose basis round completed while the round before it was
// still being paired by hand is paired here instead: if it has not started,
// has no pairings and its basis round is complete. A lagged round whose own
// pairings were deleted while the round before it stayed fully paired is
// left for the director.
func (t *ClassicDivision) PairLaggedRoundAfter(round int) (*pb.DivisionPairingsResponse, error) {
	pmessage := newPairingsMessage()
	next := round + 1
	if next >= len(t.Matrix) || next <= int(t.CurrentRound) || t.pairingLag(next) == 0 ||
		t.hasAnyPairings(next) || pair.IsStandingsIndependent(t.RoundControls[next].PairingMethod) ||
		!t.IsRoundPaired(round) {
		return pmessage, nil
	}
	prefix, err := t.completePrefix()
	if err != nil {
		return nil, err
	}
	if t.pairingBasisRound(next) > prefix {
		return pmessage, nil
	}
	// This is follow-on work for the director's pairings, so a failure is
	// recorded for the caller to report rather than returned.
	newpmessage, err := t.PairRound(next, false)
	if err != nil {
		t.recordAutoPairingFailure(next, err)
		return pmessage, nil
	}
	return newpmessage, nil
}

// recordAutoPairingFailure notes that follow-on pairing failed to pair the
// round, which keeps the pairings it had. See TakeAutoPairingFailures.
func (t *ClassicDivision) recordAutoPairingFailure(round int, err error) {
	log.Err(err).Str("tournament", t.TournamentName).Str("division", t.DivisionName).
		Int("round", round+1).Msg("auto-pair-failed")
	t.autoPairingFailures = append(t.autoPairingFailures, round)
}

// TakeAutoPairingFailures returns the rounds that follow-on pairing failed
// to pair since the last call, and forgets them.
func (t *ClassicDivision) TakeAutoPairingFailures() []int {
	failures := t.autoPairingFailures
	t.autoPairingFailures = nil
	return failures
}

// autoStartRounds opens every round that can be opened, for AutoStart. A
// lagged round can open while the round before it is still being played.
// If the next round was due to open, because the round it requires is
// complete, but can't be, for example because it is a MANUAL round nobody
// has paired yet, the reason is logged. That is not an error: the result
// or change that got here must still be saved and sent out.
func (t *ClassicDivision) autoStartRounds() {
	for t.IsRoundStartable() == nil {
		if err := t.StartRound(false); err != nil {
			log.Err(err).Str("tournament", t.TournamentName).Str("division", t.DivisionName).Msg("autostart-start-round")
			return
		}
	}
	nextRound := int(t.CurrentRound) + 1
	if nextRound >= len(t.Matrix) {
		return
	}
	prefix, err := t.completePrefix()
	if err != nil || int(t.CurrentRound)-t.pairingLag(nextRound) > prefix {
		return
	}
	if finished, err := t.IsFinished(); err != nil || finished {
		return
	}
	log.Warn().Err(t.IsRoundStartable()).Str("tournament", t.TournamentName).Str("division", t.DivisionName).
		Int("round", nextRound+1).Msg("autostart-could-not-open-due-round")
}

func (t *ClassicDivision) GetPlayers() *pb.TournamentPersons {
	return t.Players
}

func (t *ClassicDivision) ResetToBeginning() error {
	t.CurrentRound = -1

	for _, p := range t.Players.Persons {
		p.Suspended = false
		p.CheckedIn = false
	}

	_, err := t.prepair()
	if err != nil {
		return err
	}
	return nil
}

func getRecords(t *ClassicDivision, round int) ([]*pb.PlayerStanding, error) {
	if round < 0 || round >= len(t.Matrix) {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ROUND_NUMBER_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), "GetStandings")
	}

	var wins int32 = 0
	var losses int32 = 0
	var draws int32 = 0
	var spread int32 = 0
	playerId := ""
	records := []*pb.PlayerStanding{}
	for i := 0; i < len(t.Players.Persons); i++ {
		wins = 0
		losses = 0
		draws = 0
		spread = 0
		playerId = t.Players.Persons[i].Id
		if t.Players.Persons[i].Suspended {
			continue
		}
		for j := 0; j <= round; j++ {
			pairingKey := t.Matrix[j][i]
			pairing, ok := t.PairingMap[pairingKey]
			if ok && pairing != nil && pairing.Players != nil {
				playerIndex := 0
				if t.Players.Persons[pairing.Players[1]].Id == playerId {
					playerIndex = 1
				}
				if pairing.Outcomes[playerIndex] != pb.TournamentGameResult_NO_RESULT &&
					pairing.Outcomes[playerIndex] != pb.TournamentGameResult_VOID {
					result := convertResult(pairing.Outcomes[playerIndex])
					if result == 2 {
						wins++
					} else if result == 0 {
						losses++
					} else {
						draws++
					}
					for k := 0; k < len(pairing.Games); k++ {
						incSpread := pairing.Games[k].Scores[playerIndex] -
							pairing.Games[k].Scores[1-playerIndex]
						// If this is a double forfeit, we can't use the spreads to give
						// a subtraction for both players, so we do it here manually
						if pairing.Outcomes[0] == pb.TournamentGameResult_FORFEIT_LOSS &&
							pairing.Outcomes[1] == pb.TournamentGameResult_FORFEIT_LOSS {
							_, incSpread = t.suspendedResult()
						}
						spreadCap := int32(t.DivisionControls.SpreadCap)
						if t.RoundControls[round].SpreadCapOverride != nil {
							spreadCap = int32(*t.RoundControls[round].SpreadCapOverride)
						}
						if spreadCap > 0 {
							if incSpread > spreadCap {
								incSpread = spreadCap
							} else if incSpread < -spreadCap {
								incSpread = -spreadCap
							}
						}
						spread += incSpread
					}
				}
			}
		}
		records = append(records, &pb.PlayerStanding{PlayerId: playerId,
			Wins:       wins,
			Losses:     losses,
			Draws:      draws,
			Spread:     spread,
			Gibsonized: false})
	}

	pairingMethod := t.RoundControls[round].PairingMethod

	// The difference for Elimination is that the original order
	// of the player list must be preserved. This is how we keep
	// track of the "bracket", which is simply modeled by an
	// array in this implementation. To keep this order, the
	// index in the tournament matrix is used as a tie breaker
	// for wins. In this way, The groupings are preserved across
	// rounds.
	if pairingMethod == pb.PairingMethod_ELIMINATION {
		sort.Slice(records,
			func(i, j int) bool {
				if records[i].Wins == records[j].Wins {
					return i < j
				} else {
					return records[i].Wins > records[j].Wins
				}
			})
	} else {
		// Rank by points (a win is 2, a draw is 1), then spread, then seed.
		// This matches the COP pairing standings and canCatch's gibsonization
		// check, which both assume the list is ordered by points.
		sort.Slice(records,
			func(i, j int) bool {
				points1 := records[i].Wins*2 + records[i].Draws
				points2 := records[j].Wins*2 + records[j].Draws
				if points1 != points2 {
					return points1 > points2
				}
				if records[i].Spread != records[j].Spread {
					return records[i].Spread > records[j].Spread
				}
				// Tiebreak by seed to ensure determinism
				return t.PlayerIndexMap[records[j].PlayerId] > t.PlayerIndexMap[records[i].PlayerId]
			})
	}
	return records, nil
}

// initialStandings returns the standings before any results, with every
// active player on an empty record, ordered by seed.
func (t *ClassicDivision) initialStandings() *pb.RoundStandings {
	records := []*pb.PlayerStanding{}
	for _, player := range t.Players.Persons {
		if player.Suspended {
			continue
		}
		records = append(records, &pb.PlayerStanding{PlayerId: player.Id})
	}
	return &pb.RoundStandings{Standings: records}
}

// GetStandings returns the standings after the given round, along with the
// lowest gibsonized rank, or -1 if nobody is gibsonized.
func (t *ClassicDivision) GetStandings(round int) (*pb.RoundStandings, int, error) {
	prefix, err := t.gibsonCompletePrefix()
	if err != nil {
		return nil, -1, err
	}
	return t.getStandings(round, prefix)
}

// gibsonCompletePrefix returns the complete prefix that getStandings needs
// for gibsonizations, or -1 without scanning any rounds if the division
// doesn't gibsonize.
func (t *ClassicDivision) gibsonCompletePrefix() (int, error) {
	if !t.DivisionControls.Gibsonize {
		return -1, nil
	}
	return t.completePrefix()
}

// getStandings is GetStandings for callers that already know the complete
// prefix (see completePrefix). Gibsonizations are only based on rounds that
// are complete along with every round before them. Callers that compute
// standings for several rounds should compute the prefix once.
//
// XXX: this function should probably not modify things. (see gibsonization stuff)
func (t *ClassicDivision) getStandings(round int, completePrefix int) (*pb.RoundStandings, int, error) {
	if round < 0 || round >= len(t.Matrix) {
		return nil, -1, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ROUND_NUMBER_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), "GetStandings")
	}

	records, err := getRecords(t, round)
	if err != nil {
		return nil, -1, err
	}

	gibsonRank := -1

	// Check if this round used COP pairing - if so, use COP gibsonization data
	isCOPRound := t.RoundControls[round].PairingMethod == pb.PairingMethod_PAIRING_METHOD_COP
	copGibsonization, hasCOPGibsonization := t.COPGibsonization[int32(round)]
	log.Info().Str("tournament", t.TournamentName).
		Str("division", t.DivisionName).
		Int("round", round+1).
		Bool("isCOPRound", isCOPRound).
		Bool("hasCOPGibsonization", hasCOPGibsonization).
		Interface("copGibsonization", copGibsonization).
		Msg("determining gibsonizations for standings")
	if isCOPRound && hasCOPGibsonization {
		// Apply COP gibsonization to the standings
		for i, record := range records {
			// COP gibsonization is indexed by player rank, not player ID
			// The records array is already sorted by rank, so i is the rank
			if i < len(copGibsonization) && copGibsonization[i] {
				record.Gibsonized = true
				gibsonRank = i
			}
		}
	} else if !isCOPRound && t.DivisionControls.Gibsonize && len(t.Matrix) != 1 {
		// Use classic gibsonization logic (canCatch)

		// Only base gibsonizations on the last complete round. Results
		// entered by hand can complete a lagged round before the round
		// ahead of it, so only rounds that are complete along with every
		// round before them count.
		lastCompleteRound := min(completePrefix, round)
		isComplete := lastCompleteRound >= 0

		if isComplete {
			gibsonRound := round
			gibsonRecords := records
			if gibsonRound > lastCompleteRound {
				gibsonRound = lastCompleteRound
			}

			// If this is the last round, base the gibsonizations
			// on the penultimate round
			if gibsonRound == len(t.Matrix)-1 {
				gibsonRound--
				if gibsonRound < 0 {
					return nil, -1, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NEGATIVE_GIBSON_ROUND, t.TournamentName, t.DivisionName, strconv.Itoa(gibsonRound))
				}
				gibsonRecords, err = getRecords(t, gibsonRound)
				if err != nil {
					return nil, -1, err
				}
			}

			numberOfPlayers := len(records)
			for i := 0; i < numberOfPlayers-1; i++ {
				cc, err := t.canCatch(gibsonRecords, gibsonRound+1, i, i+1)
				if err != nil {
					return nil, -1, err
				}
				if !cc {
					records[i].Gibsonized = true
					gibsonRank = i
				} else {
					break
				}
			}
		}
	}

	t.Standings[int32(round)] = &pb.RoundStandings{Standings: records}

	return t.Standings[int32(round)], gibsonRank, nil
}

func (t *ClassicDivision) IsRoundReady(round int) error {
	if round >= len(t.Matrix) || round < 0 {
		return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ROUND_NUMBER_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), "IsRoundReady")
	}
	// Check that everyone is paired
	for i, pairingKey := range t.Matrix[round] {
		if pairingKey == "" {
			return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ROUND_NOT_READY, t.TournamentName, t.DivisionName, strconv.Itoa(int(round+1)))
		}
		_, ok := t.PairingMap[pairingKey]
		if !ok {
			return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NONEXISTENT_PAIRING, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), t.Players.Persons[i].Id, pairingKey, "IsRoundReady")
		}
	}
	// Check that all previous rounds are complete. A lagged round can be
	// opened while the round before it is still being played.
	for i := 0; i <= round-1-t.pairingLag(round); i++ {
		complete, err := t.IsRoundComplete(i)
		if err != nil {
			return err
		}
		if !complete {
			pidx := t.GetNextPlayerMissingResult(i)
			return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ROUND_NOT_COMPLETE, t.TournamentName, t.DivisionName, strconv.Itoa(int(i+1)), strconv.Itoa(int(pidx)))
		}
	}
	return nil
}

func (t *ClassicDivision) IsRoundStartable() error {
	if t.CurrentRound >= 0 {
		// The next round can be opened once the round it requires is
		// complete: the current round, or the round before it if the next
		// round is lagged.
		requiredRound := int(t.CurrentRound) - t.pairingLag(int(t.CurrentRound)+1)
		if requiredRound >= 0 {
			roundComplete, err := t.IsRoundComplete(requiredRound)
			if err != nil {
				return err
			}
			if !roundComplete {
				pidx := t.GetNextPlayerMissingResult(requiredRound)
				return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ROUND_NOT_COMPLETE, t.TournamentName, t.DivisionName, strconv.Itoa(requiredRound+1),
					strconv.Itoa(int(pidx)))
			}
		}
		isFinished, err := t.IsFinished()
		if err != nil {
			return err
		}
		if isFinished {
			return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_FINISHED, t.TournamentName, t.DivisionName)
		}
	} else {
		// Check conditions separately for more specific error messages
		if len(t.Players.Persons) < 2 {
			return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NOT_STARTABLE, t.TournamentName, t.DivisionName)
		}
		if len(t.Matrix) < 1 {
			return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_EMPTY_ROUND_CONTROLS, t.TournamentName, t.DivisionName)
		}
		if err := t.checkTeams(t.RoundControls, true); err != nil {
			return err
		}
	}

	err := t.IsRoundReady(int(t.CurrentRound + 1))
	if err != nil {
		return err
	}
	return nil
}

func (t *ClassicDivision) StartRound(checkForStartable bool) error {

	if checkForStartable {
		err := t.IsRoundStartable()
		if err != nil {
			return err
		}
	}

	t.CurrentRound = t.CurrentRound + 1

	return nil
}

// ReadyPairing checks that the player can get ready (or unready) for their
// game in the given 0-based round, and returns that pairing's two players in
// order, and the player's position in it. It changes nothing: the ready state
// itself is stored outside the division (TournamentStore.SetReady).
func (t *ClassicDivision) ReadyPairing(playerID string, round int, unready bool) ([2]string, int, error) {
	var players [2]string
	if round >= len(t.Matrix) || round < 0 {
		return players, -1, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ROUND_NUMBER_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), "SetReadyForGame")
	}
	if round < t.firstOpenRound() || round > int(t.CurrentRound) {
		return players, -1, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_SET_GAME_ROUND_NUMBER, t.TournamentName, t.DivisionName, strconv.Itoa(round+1))
	}
	// Players play their games in order: a player can only get ready for
	// a lagged round once their game in the round before it has a result.
	if !unready && round-1 >= t.firstOpenRound() {
		previousPairing, err := t.getPairing(playerID, round-1)
		if err != nil {
			return players, -1, err
		}
		if previousPairing != nil && previousPairing.Players != nil {
			playerIndex := 0
			if t.Players.Persons[previousPairing.Players[1]].Id == playerID {
				playerIndex = 1
			}
			if previousPairing.Outcomes[playerIndex] == pb.TournamentGameResult_NO_RESULT {
				return players, -1, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_PREVIOUS_GAME_UNFINISHED, t.TournamentName, t.DivisionName, strconv.Itoa(round), playerID)
			}
		}
	}
	pairingKey, err := t.getPairingKey(playerID, round)
	if err != nil {
		return players, -1, err
	}
	pairing, ok := t.PairingMap[pairingKey]
	if pairingKey == "" || !ok {
		return players, -1, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NONEXISTENT_PAIRING, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), playerID, pairingKey, "SetReadyForGame")
	}
	if len(pairing.Players) != 2 {
		return players, -1, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NONEXISTENT_PAIRING, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), playerID, pairingKey, "SetReadyForGame")
	}

	foundIdx := -1
	for idx, pn := range pairing.Players {
		if int(pn) >= len(t.Players.Persons) || pn < 0 {
			return players, -1, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_PLAYER_INDEX_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), playerID, strconv.Itoa(int(pn)), "SetReadyForGame")
		}
		players[idx] = t.Players.Persons[pn].Id
		if players[idx] == playerID {
			if foundIdx != -1 {
				// A player paired with themselves: a bye or a forfeit, which
				// has no game to get ready for.
				return players, -1, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_SET_READY_MULTIPLE_IDS, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), playerID)
			}
			foundIdx = idx
		}
	}
	if foundIdx == -1 {
		return players, -1, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_SET_READY_PLAYER_NOT_FOUND, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), playerID)
	}
	return players, foundIdx, nil
}

// GetPairing returns the player's pairing in the 0-based round. Callers must
// not change it; clone it to send a modified copy.
func (t *ClassicDivision) GetPairing(playerID string, round int) (*pb.Pairing, error) {
	return t.getPairing(playerID, round)
}

// PairingKey returns the key in PairingMap of the player's pairing in the
// 0-based round, or "" if the player isn't paired in it.
func (t *ClassicDivision) PairingKey(playerID string, round int) (string, error) {
	return t.getPairingKey(playerID, round)
}

func (t *ClassicDivision) IsRoundComplete(round int) (bool, error) {
	if round >= len(t.Matrix) || round < 0 {
		return false, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ROUND_NUMBER_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), "IsRoundComplete")
	}
	for _, pairingKey := range t.Matrix[round] {
		pairing, ok := t.PairingMap[pairingKey]
		if !ok {
			return false, nil
		}
		if pairing.Outcomes[0] == pb.TournamentGameResult_NO_RESULT ||
			pairing.Outcomes[1] == pb.TournamentGameResult_NO_RESULT {
			return false, nil
		}
	}
	return true, nil
}

func (t *ClassicDivision) GetNextPlayerMissingResult(round int) int32 {
	for pidx, pairingKey := range t.Matrix[round] {
		pairing, ok := t.PairingMap[pairingKey]
		if !ok {
			if pairingKey == "" { // they're not even paired.
				return int32(pidx)
			}
			return -1
		}
		if pairing.Outcomes[0] == pb.TournamentGameResult_NO_RESULT {
			return pairing.Players[0]
		}
		if pairing.Outcomes[1] == pb.TournamentGameResult_NO_RESULT {
			return pairing.Players[1]
		}
	}
	return -1
}

func (t *ClassicDivision) IsFinished() (bool, error) {
	if len(t.Matrix) < 1 {
		return false, nil
	}
	complete, err := t.IsRoundComplete(len(t.Matrix) - 1)
	if err != nil || !complete {
		return false, err
	}
	// Results entered by hand can complete the last round before an
	// earlier lagged one, so every round has to be complete.
	prefix, err := t.completePrefix()
	if err != nil {
		return false, err
	}
	return prefix == len(t.Matrix)-1, nil
}

func (t *ClassicDivision) IsStarted() bool {
	return t.CurrentRound >= 0
}

func (t *ClassicDivision) IsStartable() bool {
	return len(t.Players.Persons) >= 2 && len(t.Matrix) >= 1
}

func (t *ClassicDivision) GetXHRResponse() (*pb.TournamentDivisionDataResponse, error) {
	return &pb.TournamentDivisionDataResponse{
		Players:       t.Players,
		Controls:      t.DivisionControls,
		RoundControls: t.RoundControls,
		PairingMap:    t.PairingMap,
		Standings:     t.Standings,
		CurrentRound:  t.CurrentRound}, nil
}

func newPairingMatrix(numberOfRounds int, numberOfPlayers int) [][]string {
	pairings := [][]string{}
	for i := 0; i < numberOfRounds; i++ {
		roundPairings := []string{}
		for j := 0; j < numberOfPlayers; j++ {
			roundPairings = append(roundPairings, "")
		}
		pairings = append(pairings, roundPairings)
	}
	return pairings
}

// firstsCoinFlip is the coin toss for whether playerOne and playerTwo switch
// who goes first in round. It's decided by the division's seed rather than at
// random, so that a pairing always comes out the same, and it doesn't depend
// on which of the two is playerOne.
func (t *ClassicDivision) firstsCoinFlip(playerOne, playerTwo int32, round int) bool {
	lo, hi := min(playerOne, playerTwo), max(playerOne, playerTwo)
	pairKey := uint64(round)<<42 | uint64(lo)<<21 | uint64(hi)
	loFirst := rand.New(rand.NewPCG(t.Seed, pairKey)).IntN(2) == 1
	return (playerOne == lo) != loFirst
}

func newClassicPairing(t *ClassicDivision,
	playerOne int32,
	playerTwo int32,
	round int) *pb.Pairing {

	// Only an elimination round plays several games between the same two
	// players. In a round robin games_per_round counts the rounds in a row
	// each pair plays, and a pairing holds just its round's one game.
	numberOfGames := 1
	if t.RoundControls[round].PairingMethod == pb.PairingMethod_ELIMINATION {
		numberOfGames = int(t.RoundControls[round].GamesPerRound)
	}
	games := []*pb.TournamentGame{}
	for i := 0; i < numberOfGames; i++ {
		games = append(games, &pb.TournamentGame{Scores: []int32{0, 0},
			Results: []pb.TournamentGameResult{pb.TournamentGameResult_NO_RESULT,
				pb.TournamentGameResult_NO_RESULT},
			Id: ""})
	}

	playerGoingFirst := playerOne
	playerGoingSecond := playerTwo
	switchFirst := false
	firstMethod := t.RoundControls[round].FirstMethod
	numPlayers := len(t.Players.Persons)

	if rc := t.RoundControls[round]; rc.PairingMethod == pb.PairingMethod_ROUND_ROBIN {
		// The schedule that paired the round also says who goes first.
		// Players are paired in player order, so player indexes are the
		// schedule's indexes. Two players who meet in rounds in a row swap
		// who goes first each time.
		goesFirst, err := pair.PlainRoundRobinGoesFirst(rc, t.roundRobinRound(round), numPlayers, round,
			int(playerOne), t.Seed)
		if err != nil {
			log.Err(err).Str("division", t.DivisionName).Int("round", round).Msg("round-robin-firsts")
		}
		switchFirst = !goesFirst
	} else if t.RoundControls[round].PairingMethod == pb.PairingMethod_INITIAL_FONTES {
		// The schedule that paired the round also says who goes first.
		// Players are paired in player order, so player indexes are the
		// schedule's indexes.
		goesFirst, err := pair.InitialFontesGoesFirst(numPlayers, int(t.RoundControls[round].InitialFontes)+1,
			round, int(playerOne), t.Seed)
		if err != nil {
			log.Err(err).Str("division", t.DivisionName).Int("round", round).Msg("initial-fontes-firsts")
		}
		switchFirst = !goesFirst
	} else if pm := t.RoundControls[round].PairingMethod; pm == pb.PairingMethod_TEAM_ROUND_ROBIN ||
		pm == pb.PairingMethod_INTERLEAVED_ROUND_ROBIN ||
		pm == pb.PairingMethod_SNAKED_ROUND_ROBIN ||
		pm == pb.PairingMethod_ASSIGNED_TEAM_ROUND_ROBIN {
		// The schedule that paired the round also says who goes first.
		// Players are paired in player order for these methods, so player
		// indexes are the schedule's indexes.
		goesFirst, err := pair.TeamRoundRobinGoesFirst(t.RoundControls[round], numPlayers, round,
			int(playerOne), t.Seed, t.playerTeams())
		if err != nil {
			log.Err(err).Str("division", t.DivisionName).Int("round", round).Msg("team-round-robin-firsts")
		}
		switchFirst = !goesFirst
	} else if firstMethod != pb.FirstMethod_MANUAL_FIRST {
		playerOneFS := getPlayerFirstsAndSeconds(t, playerGoingFirst, round-1)
		playerTwoFS := getPlayerFirstsAndSeconds(t, playerGoingSecond, round-1)
		if firstMethod == pb.FirstMethod_RANDOM_FIRST {
			switchFirst = t.firstsCoinFlip(playerOne, playerTwo, round)
		} else { // AutomaticFirst
			if playerOneFS[0] != playerTwoFS[0] {
				switchFirst = playerOneFS[0] > playerTwoFS[0]
			} else if playerOneFS[1] != playerTwoFS[1] {
				switchFirst = playerOneFS[1] < playerTwoFS[1]
			} else {
				// Might want to use head-to-head in the future to break this up
				switchFirst = t.firstsCoinFlip(playerOne, playerTwo, round)
			}
		}
	}

	if switchFirst {
		playerGoingFirst, playerGoingSecond = playerGoingSecond, playerGoingFirst
	}

	return &pb.Pairing{Players: []int32{playerGoingFirst, playerGoingSecond},
		Games: games,
		Outcomes: []pb.TournamentGameResult{pb.TournamentGameResult_NO_RESULT,
			pb.TournamentGameResult_NO_RESULT},
		ReadyStates: []string{"", ""},
		Round:       int32(round)}
}

func getPlayerFirstsAndSeconds(t *ClassicDivision, playerIndex int32, round int) []int {

	fs := []int{0, 0}

	// Maybe add error throwing later
	if round >= len(t.Matrix) || round < 0 {
		return fs
	}

	if int(playerIndex) >= len(t.Players.Persons) || playerIndex < 0 {
		return fs
	}

	for i := 0; i <= round; i++ {
		pairingKey := t.Matrix[i][int(playerIndex)]
		if pairingKey != "" {
			pairing, ok := t.PairingMap[pairingKey]
			if ok {
				playerPairingIndex := 0
				if pairing.Players[1] == playerIndex {
					playerPairingIndex = 1
				} else if pairing.Players[0] != playerIndex {
					return fs
				}
				outcome := pairing.Outcomes[playerPairingIndex]
				if outcome == pb.TournamentGameResult_NO_RESULT ||
					outcome == pb.TournamentGameResult_WIN ||
					outcome == pb.TournamentGameResult_LOSS ||
					outcome == pb.TournamentGameResult_DRAW {
					fs[playerPairingIndex]++
				}
			}
		}
	}
	return fs
}

func newEliminatedPairing(playerOne string, playerTwo string, round int) *pb.Pairing {
	return &pb.Pairing{Outcomes: []pb.TournamentGameResult{pb.TournamentGameResult_ELIMINATED,
		pb.TournamentGameResult_ELIMINATED}, Round: int32(round)}
}

func newPlayerIndexMap(players []*pb.TournamentPerson) map[string]int32 {
	m := make(map[string]int32)
	for i, player := range players {
		m[player.Id] = int32(i)
	}
	return m
}

func getRepeats(t *ClassicDivision, round int) (map[string]int, error) {
	if round >= len(t.Matrix) {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ROUND_NUMBER_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), "getRepeats")
	}
	repeats := make(map[string]int)
	byeKeys := make(map[string]bool)
	for i := 0; i <= round; i++ {
		roundPairings := t.Matrix[i]
		for _, pairingKey := range roundPairings {
			pairing, ok := t.PairingMap[pairingKey]
			if ok && pairing.Players != nil {
				playerOne := t.Players.Persons[pairing.Players[0]]
				playerTwo := t.Players.Persons[pairing.Players[1]]
				key := pair.GetRepeatKey(playerOne.Id, playerTwo.Id)
				if playerOne == playerTwo {
					byeKeys[key] = true
				}
				repeats[key]++
			}
		}
	}

	// If the repeat is not a bye, it has been counted
	// twice, so divide all non-bye repeats by 2.
	for key := range repeats {
		if !byeKeys[key] {
			repeats[key] = repeats[key] / 2
		}
	}
	return repeats, nil
}

// getRepeatRounds returns the per-round opponent history through the given
// round, keyed by pair.GetRepeatKey. For each distinct pair of players it
// lists the 0-indexed rounds in which they met, in ascending order and
// without duplicates. Byes (a player paired with themselves) are excluded
// because the Australian Draw never queries self-pairs. This is the
// round-resolved counterpart to getRepeats, which only keeps totals; it
// lets the Australian Draw avoid only repeats at or after a reset round.
func getRepeatRounds(t *ClassicDivision, round int) (map[string][]int, error) {
	if round >= len(t.Matrix) {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ROUND_NUMBER_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), "getRepeatRounds")
	}
	repeatRounds := make(map[string][]int)
	for i := 0; i <= round; i++ {
		// Within a single round a pairing key appears once per player, so
		// record each meeting only from the player at the lower index to
		// avoid double-counting the round.
		seenThisRound := make(map[string]bool)
		roundPairings := t.Matrix[i]
		for _, pairingKey := range roundPairings {
			pairing, ok := t.PairingMap[pairingKey]
			if !ok || pairing.Players == nil {
				continue
			}
			playerOne := t.Players.Persons[pairing.Players[0]]
			playerTwo := t.Players.Persons[pairing.Players[1]]
			if playerOne == playerTwo {
				continue
			}
			key := pair.GetRepeatKey(playerOne.Id, playerTwo.Id)
			if seenThisRound[key] {
				continue
			}
			seenThisRound[key] = true
			repeatRounds[key] = append(repeatRounds[key], i)
		}
	}
	return repeatRounds, nil
}

func getEliminationOutcomes(games []*pb.TournamentGame, gamesPerRound int32) []pb.TournamentGameResult {
	// Determines if a player is eliminated for a given round in an
	// elimination tournament. The convertResult function gives 2 for a win,
	// 1 for a draw, and 0 otherwise. If a player's score is greater than
	// the games per round, they have won, unless there is a tie.
	var p1Wins int32 = 0
	var p2Wins int32 = 0
	var p1Spread int32 = 0
	var p2Spread int32 = 0
	for _, game := range games {
		p1Wins += convertResult(game.Results[0])
		p2Wins += convertResult(game.Results[1])
		p1Spread += game.Scores[0] - game.Scores[1]
		p2Spread += game.Scores[1] - game.Scores[0]
	}

	p1Outcome := pb.TournamentGameResult_NO_RESULT
	p2Outcome := pb.TournamentGameResult_NO_RESULT

	// In case of a tie by spread, more games need to be
	// submitted to break the tie. In the future we
	// might want to allow for Elimination tournaments
	// to disregard spread as a tiebreak entirely, but
	// this is an extreme edge case.
	if len(games) > int(gamesPerRound) { // Tiebreaking results are present
		if p1Wins > p2Wins ||
			(p1Wins == p2Wins && p1Spread > p2Spread) {
			p1Outcome = pb.TournamentGameResult_WIN
			p2Outcome = pb.TournamentGameResult_ELIMINATED
		} else if p2Wins > p1Wins ||
			(p2Wins == p1Wins && p2Spread > p1Spread) {
			p1Outcome = pb.TournamentGameResult_ELIMINATED
			p2Outcome = pb.TournamentGameResult_WIN
		}
	} else {
		if p1Wins > gamesPerRound ||
			(p1Wins == gamesPerRound && p2Wins == gamesPerRound && p1Spread > p2Spread) {
			p1Outcome = pb.TournamentGameResult_WIN
			p2Outcome = pb.TournamentGameResult_ELIMINATED
		} else if p2Wins > gamesPerRound ||
			(p1Wins == gamesPerRound && p2Wins == gamesPerRound && p1Spread < p2Spread) {
			p1Outcome = pb.TournamentGameResult_ELIMINATED
			p2Outcome = pb.TournamentGameResult_WIN
		}
	}
	return []pb.TournamentGameResult{p1Outcome, p2Outcome}
}

func convertResult(result pb.TournamentGameResult) int32 {
	var convertedResult int32 = 0
	if result == pb.TournamentGameResult_WIN || result == pb.TournamentGameResult_BYE || result == pb.TournamentGameResult_FORFEIT_WIN {
		convertedResult = 2
	} else if result == pb.TournamentGameResult_DRAW {
		convertedResult = 1
	}
	return convertedResult
}

func (t *ClassicDivision) getPairing(player string, round int) (*pb.Pairing, error) {
	pk, err := t.getPairingKey(player, round)
	if err != nil {
		return nil, err
	}
	pairing, ok := t.PairingMap[pk]
	if !ok {
		return nil, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NONEXISTENT_PAIRING, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), player, pk, "getPairing")
	}
	return pairing, nil
}

func (t *ClassicDivision) getPairingKey(player string, round int) (string, error) {
	if round >= len(t.Matrix) || round < 0 {
		return "", entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ROUND_NUMBER_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), "getPairingKey")
	}

	playerIndex, ok := t.PlayerIndexMap[player]
	if !ok {
		return "", entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NONEXISTENT_PAIRING, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), player, "", "getPairingKey")
	}

	if playerIndex < 0 || int(playerIndex) >= len(t.Matrix[round]) {
		return "", entity.NewWooglesError(pb.WooglesError_TOURNAMENT_PLAYER_INDEX_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), player, strconv.Itoa(int(playerIndex)), "getPairingKey")
	}
	return t.Matrix[round][playerIndex], nil
}

func (t *ClassicDivision) setPairingKey(player string, round int, pairingKey string) error {
	if round >= len(t.Matrix) || round < 0 {
		return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ROUND_NUMBER_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), player, "setPairingKey")
	}

	playerIndex, ok := t.PlayerIndexMap[player]
	if !ok {
		return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NONEXISTENT_PLAYER, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), player, "setPairingKey")
	}
	t.Matrix[round][playerIndex] = pairingKey
	return nil
}

func (t *ClassicDivision) makePairingKey() string {
	key := fmt.Sprintf("%d", t.PairingKeyInt)
	t.PairingKeyInt++
	return key
}

func (t *ClassicDivision) clearPairingKey(playerIndex int32, round int) error {
	if round >= len(t.Matrix) || round < 0 {
		return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ROUND_NUMBER_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), "clearPairingKey")
	}

	if int(playerIndex) >= len(t.Matrix[round]) || playerIndex < 0 {
		return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_PLAYER_INDEX_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), "", strconv.Itoa(int(playerIndex)), "clearPairingKey")
	}

	pairingKey := t.Matrix[round][playerIndex]
	delete(t.PairingMap, pairingKey)
	t.Matrix[round][playerIndex] = ""
	return nil
}

// pairingIsKept says whether the player's pairing in the round is kept by
// a director's pairing that keeps pairings: it is there and nobody in it
// is suspended.
func (t *ClassicDivision) pairingIsKept(player string, round int) (bool, error) {
	pairingKey, err := t.getPairingKey(player, round)
	if err != nil {
		return false, err
	}
	if pairingKey == "" {
		return false, nil
	}
	pairing, err := t.getPairing(player, round)
	if err != nil {
		return false, err
	}
	if pairing == nil || len(pairing.Players) != 2 {
		return false, nil
	}
	for _, p := range pairing.Players {
		if t.Players.Persons[p].Suspended {
			return false, nil
		}
	}
	return true, nil
}

func (t *ClassicDivision) pairingIsBye(player string, round int) (bool, error) {
	pairingKey, err := t.getPairingKey(player, round)
	if err != nil {
		return false, err
	}
	if pairingKey == "" {
		return false, nil
	}
	pairing, err := t.getPairing(player, round)
	if err != nil {
		return false, err
	}
	return (pairing != nil &&
		pairing.Players != nil &&
		len(pairing.Players) == 2 &&
		pairing.Players[0] == pairing.Players[1]), nil
}

func (t *ClassicDivision) opponentOf(player string, round int) (string, error) {
	pairingKey, err := t.getPairingKey(player, round)

	if err != nil {
		return "", err
	}

	pairing, ok := t.PairingMap[pairingKey]
	if !ok {
		return "", nil
	}

	if int(pairing.Players[0]) >= len(t.Players.Persons) || pairing.Players[0] < 0 {
		return "", entity.NewWooglesError(pb.WooglesError_TOURNAMENT_PLAYER_INDEX_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), player, strconv.Itoa(int(pairing.Players[0])), "opponentOfPlayerOne")
	}

	if int(pairing.Players[1]) >= len(t.Players.Persons) || pairing.Players[1] < 0 {
		return "", entity.NewWooglesError(pb.WooglesError_TOURNAMENT_PLAYER_INDEX_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), player, strconv.Itoa(int(pairing.Players[1])), "opponentOfPlayerTwo")
	}

	playerOne := t.Players.Persons[pairing.Players[0]].Id
	playerTwo := t.Players.Persons[pairing.Players[1]].Id

	if player != playerOne && player != playerTwo {
		return "", entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NONEXISTENT_PLAYER, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), player, "opponentOf", playerOne, playerTwo)
	} else if player != playerOne {
		return playerOne, nil
	} else {
		return playerTwo, nil
	}
}

func newPairingsMessage() *pb.DivisionPairingsResponse {
	return &pb.DivisionPairingsResponse{DivisionPairings: []*pb.Pairing{},
		DivisionStandings: make(map[int32]*pb.RoundStandings)}
}

func combinePairingMessages(pm1 *pb.DivisionPairingsResponse, pm2 *pb.DivisionPairingsResponse) *pb.DivisionPairingsResponse {
	newPairings := combinePairingsResponses(pm1.DivisionPairings, pm2.DivisionPairings)
	newStandings := combineStandingsResponses(pm1.DivisionStandings, pm2.DivisionStandings)
	return &pb.DivisionPairingsResponse{DivisionPairings: newPairings, DivisionStandings: newStandings}
}

func combinePairingsResponses(pr1 []*pb.Pairing, pr2 []*pb.Pairing) []*pb.Pairing {
	// If a player has a pairing in pr1 for round x
	// and a pairing in pr2 for round x, use the pairing
	// in pr2
	newPairingsMap := make(map[string]bool)
	for _, pairing := range pr2 {
		if pairing.Players != nil && len(pairing.Players) == 2 {
			key1 := fmt.Sprintf("%d:%d", pairing.Round, pairing.Players[0])
			key2 := fmt.Sprintf("%d:%d", pairing.Round, pairing.Players[1])
			newPairingsMap[key1] = true
			newPairingsMap[key2] = true
		}
	}

	newResponse := []*pb.Pairing{}

	for _, pairing := range pr1 {
		if pairing.Players != nil && len(pairing.Players) == 2 {
			key1 := fmt.Sprintf("%d:%d", pairing.Round, pairing.Players[0])
			key2 := fmt.Sprintf("%d:%d", pairing.Round, pairing.Players[1])
			if !newPairingsMap[key1] && !newPairingsMap[key2] {
				newResponse = append(newResponse, pairing)
			}
		}
	}

	newResponse = append(newResponse, pr2...)

	return newResponse
}

func combineStandingsResponses(s1 map[int32]*pb.RoundStandings, s2 map[int32]*pb.RoundStandings) map[int32]*pb.RoundStandings {
	// For now, this is quite simple
	// This function is here in case this structure
	// gets more complicated
	for key, value := range s2 {
		s1[key] = value
	}
	return s1
}

func validFutureResult(r pb.TournamentGameResult) bool {
	return r == pb.TournamentGameResult_FORFEIT_WIN ||
		r == pb.TournamentGameResult_FORFEIT_LOSS ||
		r == pb.TournamentGameResult_BYE ||
		r == pb.TournamentGameResult_VOID
}

func findLoser(t *ClassicDivision, p1 string, p2 string, tgr1 pb.TournamentGameResult, tgr2 pb.TournamentGameResult) (int, error) {
	tgr1IsLoss := tgr1 == pb.TournamentGameResult_ELIMINATED ||
		tgr1 == pb.TournamentGameResult_FORFEIT_LOSS ||
		tgr1 == pb.TournamentGameResult_LOSS
	tgr2IsLoss := tgr2 == pb.TournamentGameResult_ELIMINATED ||
		tgr2 == pb.TournamentGameResult_FORFEIT_LOSS ||
		tgr2 == pb.TournamentGameResult_LOSS
	if tgr1IsLoss && tgr2IsLoss {
		return -1, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NO_WINNER, t.TournamentName, t.DivisionName, strconv.Itoa(int(t.CurrentRound+1)), p1, p2, tgr1.String(), tgr2.String())
	}
	if !tgr1IsLoss && !tgr2IsLoss {
		return -1, entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NO_LOSER, t.TournamentName, t.DivisionName, strconv.Itoa(int(t.CurrentRound+1)), p1, p2, tgr1.String(), tgr2.String())
	}
	if tgr1IsLoss {
		return 0, nil
	} else {
		return 1, nil
	}
}

func validatePairings(t *ClassicDivision, round int) error {
	// For each pairing, check that
	//   - Player's opponent is nonnull
	//   - Player's opponent's opponent is the player

	if round < 0 || round >= len(t.Matrix) {
		return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ROUND_NUMBER_OUT_OF_RANGE, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), "validatePairings")
	}

	for i, pairingKey := range t.Matrix[round] {
		if pairingKey == "" {
			return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NIL_PLAYER_PAIRING, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), t.Players.Persons[i].Id, "validatePairings", strconv.Itoa(i))
		}
		pairing, ok := t.PairingMap[pairingKey]
		if !ok {
			return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_NONEXISTENT_PAIRING, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), t.Players.Persons[i].Id, pairingKey, "validatePairings", strconv.Itoa(i))
		}
		if pairing.Players == nil {
			// Some pairings can be nil for Elimination tournaments
			if t.RoundControls[0].PairingMethod != pb.PairingMethod_ELIMINATION {
				return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_UNPAIRED_PLAYER, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), t.Players.Persons[i].Id, strconv.Itoa(i), pairingKey)
			} else {
				continue
			}
		}
		// Check that the pairing refs are correct
		opponent, err := t.opponentOf(t.Players.Persons[i].Id, round)
		if err != nil {
			return err
		}
		opponentOpponent, err := t.opponentOf(opponent, round)
		if err != nil {
			return err
		}
		if t.Players.Persons[i].Id != opponentOpponent {
			return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_INVALID_PAIRING, t.TournamentName, t.DivisionName, strconv.Itoa(round+1), t.Players.Persons[i].Id, opponent, opponentOpponent, strconv.Itoa(i), pairingKey)
		}
	}
	return nil
}

func validateRoundControls(t *ClassicDivision, rcs []*pb.RoundControl) error {
	totalRounds := len(rcs)
	var err error
	for _, rc := range rcs {
		err = validateRoundControl(t, rc, totalRounds)
		if err != nil {
			return err
		}
	}
	return nil
}

func validateRoundControl(t *ClassicDivision, rc *pb.RoundControl, totalRounds int) error {
	if rc.PairingLag > 0 {
		round := strconv.Itoa(int(rc.Round + 1))
		if rc.PairingLag > 1 {
			return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_INVALID_PAIRING_LAG, t.TournamentName, t.DivisionName, round, strconv.Itoa(int(rc.PairingLag)))
		}
		if rc.Round == 0 {
			return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_LAGGED_FIRST_ROUND, t.TournamentName, t.DivisionName)
		}
		if rc.PairingMethod == pb.PairingMethod_ELIMINATION {
			return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_LAGGED_ELIMINATION, t.TournamentName, t.DivisionName, round)
		}
		// COP should not pair either of the last two rounds before the
		// round ahead of them is complete.
		if rc.PairingMethod == pb.PairingMethod_PAIRING_METHOD_COP && int(rc.Round) >= totalRounds-2 {
			return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_LAGGED_COP_LAST_ROUNDS, t.TournamentName, t.DivisionName, round)
		}
	}
	if (rc.PairingMethod == pb.PairingMethod_SWISS ||
		rc.PairingMethod == pb.PairingMethod_FACTOR) &&
		!rc.AllowOverMaxRepeats && rc.MaxRepeats == 0 {
		return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_INVALID_SWISS, t.TournamentName, t.DivisionName, strconv.Itoa(int(rc.Round+1)))
	}
	if rc.GamesPerRound == 0 {
		return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ZERO_GAMES_PER_ROUND, t.TournamentName, t.DivisionName, strconv.Itoa(int(rc.Round+1)))
	}
	if rc.PairingMethod == pb.PairingMethod_ASSIGNED_TEAM_ROUND_ROBIN && rc.PlayWithinTeam {
		return entity.NewWooglesError(pb.WooglesError_TOURNAMENT_ASSIGNED_TEAMS_WITHIN_TEAM, t.TournamentName, t.DivisionName, strconv.Itoa(int(rc.Round+1)))
	}

	// COP-specific validations
	if rc.PairingMethod == pb.PairingMethod_PAIRING_METHOD_COP {
		// Validate simulations >= 1000
		if rc.DivisionSims < 1000 {
			return entity.NewWooglesError(
				pb.WooglesError_TOURNAMENT_COP_INVALID_SIMULATIONS,
				t.TournamentName,
				t.DivisionName,
				"division_sims",
				strconv.Itoa(int(rc.DivisionSims)),
			)
		}
		if rc.ControlLossSims < 1000 {
			return entity.NewWooglesError(
				pb.WooglesError_TOURNAMENT_COP_INVALID_SIMULATIONS,
				t.TournamentName,
				t.DivisionName,
				"control_loss_sims",
				strconv.Itoa(int(rc.ControlLossSims)),
			)
		}

		// Validate place_prizes >= 1
		if rc.PlacePrizes < 1 {
			return entity.NewWooglesError(
				pb.WooglesError_TOURNAMENT_COP_INVALID_PLACE_PRIZES,
				t.TournamentName,
				t.DivisionName,
				strconv.Itoa(int(rc.PlacePrizes)),
			)
		}

		// Validate gibson_spreads not all zeros
		allZeroGibson := true
		for _, spread := range rc.GibsonSpreads {
			if spread != 0 {
				allZeroGibson = false
				break
			}
		}
		if allZeroGibson && len(rc.GibsonSpreads) > 0 {
			return entity.NewWooglesError(
				pb.WooglesError_TOURNAMENT_COP_INVALID_PARAMETERS,
				t.TournamentName,
				t.DivisionName,
				"gibson_spreads cannot all be zero",
			)
		}

		// Validate hopefulness_thresholds not all zeros
		allZeroHopefulness := true
		for _, threshold := range rc.HopefulnessThresholds {
			if threshold != 0.0 {
				allZeroHopefulness = false
				break
			}
		}
		if allZeroHopefulness && len(rc.HopefulnessThresholds) > 0 {
			return entity.NewWooglesError(
				pb.WooglesError_TOURNAMENT_COP_INVALID_PARAMETERS,
				t.TournamentName,
				t.DivisionName,
				"hopefulness_thresholds cannot all be zero",
			)
		}

		// Validate control_loss_threshold != 0
		if rc.ControlLossThreshold == 0.0 {
			return entity.NewWooglesError(
				pb.WooglesError_TOURNAMENT_COP_INVALID_PARAMETERS,
				t.TournamentName,
				t.DivisionName,
				"control_loss_threshold cannot be zero",
			)
		}
	}

	return nil
}

func (t *ClassicDivision) ClearAllCheckedIn() error {
	for _, v := range t.Players.Persons {
		v.CheckedIn = false
	}
	return nil
}
