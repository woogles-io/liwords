package ratelimit

import (
	"strings"
	"time"
)

// A bucket's limits.
//
// Logged-in callers (session cookie or API key) are counted per user, at User.
//
// Anonymous callers are counted per browser (IP and client ID cookie) at
// Anon, so a school full of kids on one IP each get their own. Client IDs
// can be made up, so all anonymous traffic from one IP is also capped at
// IPCeiling. Requests without a client ID (scripts, first visits) share one
// bucket per IP at Anon.
//
// AlwaysAnon buckets count everyone as anonymous: they guard endpoints
// people call before logging in.
type bucket struct {
	Name       string
	Anon       Limit
	IPCeiling  Limit
	User       Limit
	AlwaysAnon bool
}

var (
	// Every request. A page load fires a dozen calls at once, and busy pages
	// reach a few hundred a minute, so this only stops floods.
	generalBucket = bucket{
		Name:      "general",
		Anon:      Limit{Rate: 600, Per: time.Minute, Burst: 600},
		IPCeiling: Limit{Rate: 6000, Per: time.Minute, Burst: 3000},
		User:      Limit{Rate: 1200, Per: time.Minute, Burst: 1200},
	}
	// Endpoints that read a lot of data: S3 downloads, whole game documents,
	// rendered images. A person reading games stays far below this.
	heavyBucket = bucket{
		Name:      "heavy",
		Anon:      Limit{Rate: 30, Per: time.Minute, Burst: 30},
		IPCeiling: Limit{Rate: 150, Per: time.Minute, Burst: 75},
		User:      Limit{Rate: 120, Per: time.Minute, Burst: 60},
	}
	// cross-tables through Woogles (pkg/crosstables): each call that isn't
	// already kept reads cross-tables, a small site that is not ours. A
	// person opening games stays below this. Also other sites' entrants lists
	// (pkg/entrants).
	crossTablesBucket = bucket{
		Name:      "crosstables",
		Anon:      Limit{Rate: 10, Per: time.Minute, Burst: 10},
		IPCeiling: Limit{Rate: 30, Per: time.Minute, Burst: 20},
		User:      Limit{Rate: 20, Per: time.Minute, Burst: 20},
	}
	// Stats, from ClickHouse, which is a small server. A profile asks for one
	// summary, and a few more when a card is opened.
	statsBucket = bucket{
		Name:      "stats",
		Anon:      Limit{Rate: 10, Per: time.Minute, Burst: 10},
		IPCeiling: Limit{Rate: 60, Per: time.Minute, Burst: 40},
		User:      Limit{Rate: 30, Per: time.Minute, Burst: 20},
	}
	// Word searches. They need a login, and people try one word after another.
	// Most take a tenth of a second, the slowest about one.
	wordSearchBucket = bucket{
		Name:      "word-search",
		Anon:      Limit{Rate: 2, Per: time.Minute, Burst: 2},
		IPCeiling: Limit{Rate: 10, Per: time.Minute, Burst: 10},
		User:      Limit{Rate: 20, Per: time.Minute, Burst: 15},
	}
	// Endpoints that send an email. The ceiling leaves room for a class
	// signing up together.
	emailBucket = bucket{
		Name:       "email",
		Anon:       Limit{Rate: 5, Per: time.Hour, Burst: 5},
		IPCeiling:  Limit{Rate: 60, Per: time.Hour, Burst: 40},
		AlwaysAnon: true,
	}
	// Signing up. Looser than the email bucket because people retry: a taken
	// username or a mistyped email is refused without sending anything, and
	// each retry counts.
	signupBucket = bucket{
		Name:       "signup",
		Anon:       Limit{Rate: 20, Per: time.Hour, Burst: 10},
		IPCeiling:  Limit{Rate: 60, Per: time.Hour, Burst: 40},
		AlwaysAnon: true,
	}
	// Endpoints that hash a password (argon2, 64 MB each).
	passwordHashBucket = bucket{
		Name:       "password-hash",
		Anon:       Limit{Rate: 10, Per: time.Minute, Burst: 10},
		IPCeiling:  Limit{Rate: 60, Per: time.Minute, Burst: 40},
		AlwaysAnon: true,
	}
)

// Paths are as the middleware sees them: Connect procedures without the /api
// prefix, other routes as they are.
var procedureBuckets = map[string][]bucket{
	"/analysis_service.AnalysisService/GetAnalysisResult":        {heavyBucket},
	"/game_service.GameMetadataService/GetGCG":                   {heavyBucket},
	"/game_service.GameMetadataService/GetGameHistory":           {heavyBucket},
	"/game_service.GameMetadataService/GetGameDocument":          {heavyBucket},
	"/game_service.GameMetadataService/GetRecentGames":           {heavyBucket},
	"/omgwords_service.GameEventService/GetGameDocument":         {heavyBucket},
	"/omgwords_service.GameEventService/GetCGP":                  {heavyBucket},
	"/word_service.WordService/DefineWords":                      {heavyBucket},
	"/crosstables_service.CrossTablesService/GetAnnotatedGame":   {crossTablesBucket},
	"/crosstables_service.CrossTablesService/ListAnnotatedGames": {crossTablesBucket},
	"/stats_service.StatsService/GetPlayerSummary":               {statsBucket},
	"/stats_service.StatsService/GetPlayerStats":                 {statsBucket},
	"/stats_service.StatsService/GetPlayerStatsList":             {statsBucket},
	"/stats_service.StatsService/GetPlayerTrends":                {statsBucket},
	"/stats_service.StatsService/GetRatingHistory":               {statsBucket},
	"/stats_service.StatsService/GetHeadToHead":                  {statsBucket},
	"/stats_service.StatsService/GetOpponents":                   {statsBucket},
	"/stats_service.StatsService/GetGameRatingChange":            {statsBucket},
	"/stats_service.StatsService/GetLeaderboard":                 {statsBucket},
	"/stats_service.StatsService/SearchWord":                     {wordSearchBucket},
	"/tournament_service.TournamentService/GetTournament":        {heavyBucket},
	"/tournament_service.TournamentService/RecentGames":          {heavyBucket},
	"/tournament_service.TournamentService/SyncEntrants":         {crossTablesBucket},
	"/irl_event_service.IRLEventService/FindEvents":              {crossTablesBucket},
	"/irl_event_service.IRLEventService/FindEventByLink":         {crossTablesBucket},
	"/irl_event_service.IRLEventService/PickEvent":               {crossTablesBucket},
	"/irl_event_service.IRLEventService/CreateEvent":             {crossTablesBucket},
	"/irl_event_service.IRLEventService/MatchEvent":              {crossTablesBucket},
	"/league_service.LeagueService/GetDivisionStandings":         {heavyBucket},
	"/league_service.LeagueService/GetAllDivisionStandings":      {heavyBucket},
	"/league_service.LeagueService/GetLeagueRoster":              {heavyBucket},
	"/league_service.LeagueService/GetPlayerLeagueHistory":       {heavyBucket},
	"/league_service.LeagueService/GetPlayerLeagueH2H":           {heavyBucket},
	"/league_service.LeagueService/GetPlayerSeasonGames":         {heavyBucket},
	"/user_service.RegistrationService/Register":                 {signupBucket, passwordHashBucket},
	"/user_service.RegistrationService/ResendVerificationEmail":  {emailBucket},
	"/user_service.RegistrationService/ConfirmEmailChange":       {emailBucket},
	"/user_service.AuthenticationService/ResetPasswordStep1":     {emailBucket},
	"/user_service.AuthenticationService/ResetPasswordStep2":     {passwordHashBucket},
}

var prefixBuckets = []struct {
	prefix  string
	buckets []bucket
}{
	{"/gameimg/", []bucket{heavyBucket}}, // memento.GameimgPrefix
	{"/embed/", []bucket{heavyBucket}},   // embed.EmbedServicePrefix
}

// bucketsFor lists the buckets a request takes a token from: general, plus
// any its endpoint adds.
func bucketsFor(path string) []bucket {
	if bs, ok := procedureBuckets[path]; ok {
		return append([]bucket{generalBucket}, bs...)
	}
	for _, p := range prefixBuckets {
		if strings.HasPrefix(path, p.prefix) {
			return append([]bucket{generalBucket}, p.buckets...)
		}
	}
	return []bucket{generalBucket}
}
