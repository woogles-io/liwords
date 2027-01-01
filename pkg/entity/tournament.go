package entity

import (
	"encoding/json"
	"time"

	pb "github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

type DivisionManager interface {
	SubmitResult(int, string, string, int, int, pb.TournamentGameResult,
		pb.TournamentGameResult, pb.GameEndReason, bool, int, string) (*pb.DivisionPairingsResponse, error)
	PairRound(int, bool) (*pb.DivisionPairingsResponse, error)
	PairRoundKeepingPairings(int) (*pb.DivisionPairingsResponse, error)
	DeletePairings(int) error
	GetStandings(int) (*pb.RoundStandings, int, error)
	GetCurrentRound() int
	GetPlayers() *pb.TournamentPersons
	SetPairing(string, string, int, pb.TournamentGameResult) (*pb.DivisionPairingsResponse, error)
	SetSingleRoundControls(int, *pb.RoundControl) (*pb.DivisionPairingsResponse, *pb.RoundControl, error)
	SetRoundControls([]*pb.RoundControl) (*pb.DivisionPairingsResponse, []*pb.RoundControl, error)
	SetDivisionControls(*pb.DivisionControls) (*pb.DivisionControls, map[int32]*pb.RoundStandings, error)
	GetDivisionControls() *pb.DivisionControls
	GetRoundControls() []*pb.RoundControl
	AddPlayers(*pb.TournamentPersons) (*pb.DivisionPairingsResponse, error)
	RemovePlayers(*pb.TournamentPersons) (*pb.DivisionPairingsResponse, error)
	SetPlayerRating(string, int32) error
	SetPlayerRatings(map[string]int32) error
	SetPlayerTeam(playerID, team string) error
	RenamePlayer(oldID, newID string) error
	IsRoundReady(int) error
	IsRoundPaired(int) bool
	PairLaggedRoundAfter(int) (*pb.DivisionPairingsResponse, error)
	TakeAutoPairingFailures() []int
	TakePendingCOPRounds() []int
	IsRoundComplete(int) (bool, error)
	IsStarted() bool
	IsFinished() (bool, error)
	StartRound(bool) error
	IsRoundStartable() error
	GetXHRResponse() (*pb.TournamentDivisionDataResponse, error)
	ReadyPairing(userID string, round int, unready bool) ([2]string, int, error)
	GetPairing(userID string, round int) (*pb.Pairing, error)
	PairingKey(userID string, round int) (string, error)
	ResetToBeginning() error
	ChangeName(string)
	ClearAllCheckedIn() error
}

type CompetitionType string

const (
	// TypeStandard is a standard tournament
	TypeStandard CompetitionType = "tournament"
	// TypeClub is a club/clubhouse
	TypeClub = "club"
	// TypeChild is spawned from a club or tournament
	TypeChild = "child"
	// TypeLegacy is a tournament, but in club/clubhouse mode. The only different
	// from a clubhouse is that it can have a /tournament URL.
	TypeLegacy = "legacy"
)

const (
	ByeScore     int = 50
	ForfeitScore int = -50
)

type TournamentType int

const (
	ClassicTournamentType TournamentType = iota
	// It's gonna be lit:
	ArenaTournamentType
)

type TournamentDivision struct {
	ManagerType        TournamentType  `json:"mgrType"`
	DivisionRawMessage json.RawMessage `json:"json"`
	DivisionManager    DivisionManager `json:"-"`
}

type TournamentMeta struct {
	Disclaimer                string          `json:"disclaimer"`
	TileStyle                 string          `json:"tileStyle"`
	BoardStyle                string          `json:"boardStyle"`
	DefaultClubSettings       *pb.GameRequest `json:"defaultClubSettings"`
	FreeformClubSettingFields []string        `json:"freeformClubSettingFields"`
	Password                  string          `json:"password"`
	Logo                      string          `json:"logo"`
	Color                     string          `json:"color"`
	PrivateAnalysis           bool            `json:"privateAnalysis"`
	IRLMode                   bool            `json:"irlMode"`
	CheckinsOpen              bool            `json:"checkinsOpen"`
	RegistrationOpen          bool            `json:"registrationOpen"`
	Monitored                 bool            `json:"monitored"`
	// EntrantsSync is nil unless its players are synced from another site.
	EntrantsSync *EntrantsSync `json:"entrantsSync,omitempty"`
}

// EntrantsSync is an IRL tournament's link to its entrants lists on another
// site (pkg/entrants), and what the last sync from them left here.
type EntrantsSync struct {
	// Source is entrants.CSVSource if it was a file.
	Source string             `json:"source"`
	Event  string             `json:"event"`
	Lists  []EntrantsSyncList `json:"lists"`
	// Divisions are the divisions here that each of the lists' go into, by
	// the list's URL, a "#", and the division's name there.
	Divisions map[string]string `json:"divisions"`
	// Created are the divisions a sync made.
	Created []string `json:"created"`
	// Players are the entrants' keys there, by the token of their ID here
	// (which stays when they are renamed). Anyone else was added by hand.
	Players    map[string]string `json:"players"`
	LastSynced time.Time         `json:"lastSynced"`
}

// EntrantsSyncList is a list synced from.
type EntrantsSyncList struct {
	URL     string `json:"url"`
	Title   string `json:"title"`
	Lexicon string `json:"lexicon"`
}

type Tournament struct {
	UUID        string `json:"uuid"`
	Name        string `json:"name"`
	Description string `json:"desc"`
	// XXX: We will likely remove the following two fields
	AliasOf string `json:"aliasOf"`
	URL     string `json:"url"`
	// XXX: Investigate above.
	Directors          *pb.TournamentPersons          `json:"directors"`
	IsStarted          bool                           `json:"started"`
	IsFinished         bool                           `json:"finished"`
	Divisions          map[string]*TournamentDivision `json:"divs"`
	Type               CompetitionType                `json:"type"`
	ParentID           string                         `json:"parent"`
	Slug               string                         `json:"slug"`
	ExtraMeta          *TournamentMeta                `json:"extraMeta"`
	ScheduledStartTime *time.Time                     `json:"scheduledStartTime"`
	ScheduledEndTime   *time.Time                     `json:"scheduledEndTime"`
	CreatedBy          uint
}

// TournamentPairingKey names one pairing: a division, a round, and its two
// players (uuid:username) in the pairing's order. It keys the tournament_ready
// table.
type TournamentPairingKey struct {
	TournamentID string
	Division     string
	Round        int
	Players      [2]string
}

// TournamentReady is a pairing's ready state. Bit 0 of Flag is Players[0],
// bit 1 is Players[1].
type TournamentReady struct {
	TournamentPairingKey
	Flag int
}

// TournamentHeader is a tournament without its divisions: what callers need
// that only want the name, directors, type or settings. Loading it reads one
// small row instead of decoding every division.
type TournamentHeader struct {
	UUID               string
	Name               string
	Description        string
	Slug               string
	ParentID           string
	Type               CompetitionType
	Directors          *pb.TournamentPersons
	ExtraMeta          *TournamentMeta
	IsStarted          bool
	IsFinished         bool
	ScheduledStartTime *time.Time
	ScheduledEndTime   *time.Time
}
