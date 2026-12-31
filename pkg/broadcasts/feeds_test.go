package broadcasts

import (
	"context"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores/models"
	pb "github.com/woogles-io/liwords/rpc/api/proto/broadcast_service"
	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// divisionFeedA is submissionsFeed with its division named.
var divisionFeedA = strings.Replace(submissionsFeed, `[{"players"`, `[{"name":"A","players"`, 1)

func (e *submitEnv) allowFeeds(who string) {
	e.exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r
		WHERE u.username = $1 AND r.name = 'Broadcast Creator'`, who)
}

func (e *submitEnv) addFeed(who, label, first, url string) (int32, error) {
	r, err := e.svc.AddFeed(asUser(who), connect.NewRequest(&pb.AddFeedRequest{Slug: "main", FirstLabel: first,
		Settings: &pb.FeedSettings{Label: label, Url: url, Lexicon: "NWL23", LetterDistribution: "english", ChallengeRule: 2}}))
	if err != nil {
		return 0, err
	}
	return r.Msg.FeedId, nil
}

func (e *submitEnv) get(feed int32) *pb.GetBroadcastResponse {
	e.Helper()
	r, err := e.svc.GetBroadcast(context.Background(), connect.NewRequest(&pb.GetBroadcastRequest{Slug: "main", FeedId: feed}))
	e.is.NoErr(err)
	return r.Msg
}

// Two feeds can have the same division, round and table, and each has its own
// pairings, games and slots there.
func TestSeveralFeeds(t *testing.T) {
	e := setupSubmissionsTo(t, divisionFeedA)
	ctx := context.Background()
	other := newFeedServer(t, strings.NewReplacer("Ash, Alice", "Xu, Xi", "Bell, Bob", "Yi, Yo").Replace(divisionFeedA))

	_, err := e.addFeed("dir", "Two", "One", other.URL)
	e.is.Equal(connect.CodeOf(err), connect.CodePermissionDenied)
	e.allowFeeds("dir")
	e.allowFeeds("ann")
	for _, bad := range [][3]string{{"Two", "", other.URL}, {"", "One", other.URL}, {"one ", "One", other.URL}, {"Two", "One", "gibberish"}} {
		_, err := e.addFeed("dir", bad[0], bad[1], bad[2])
		e.is.Equal(connect.CodeOf(err), connect.CodeInvalidArgument)
	}
	_, err = e.addFeed("ann", "Two", "One", other.URL) // no director of it
	e.is.Equal(connect.CodeOf(err), connect.CodePermissionDenied)
	_, err = e.addFeed("dir", "Two", "One", e.b.url)
	e.is.Equal(connect.CodeOf(err), connect.CodeAlreadyExists)
	e.is.Equal(e.get(0).Feeds[0].Settings.Label, "")
	two, err := e.addFeed("dir", "Two", "One", other.URL)
	e.is.NoErr(err)

	feeds := e.get(0).Feeds
	e.is.Equal(len(feeds), 2)
	e.is.Equal(feeds[0].Settings.Label, "One")
	e.is.Equal(feeds[1].Settings.Label, "Two")
	e.is.Equal(feeds[0].Divisions, feeds[1].Divisions) // fetched when it was added
	has := func(feed int32, name string) bool {
		return slices.ContainsFunc(e.get(feed).Players, func(p *pb.BroadcastPlayer) bool { return playerKey(p.Name) == playerKey(name) })
	}
	e.is.True(has(0, "Alice Ash") && !has(0, "Xi Xu") && has(two, "Xi Xu") && !has(two, "Alice Ash"))
	_, err = e.svc.GetBroadcast(ctx, connect.NewRequest(&pb.GetBroadcastRequest{Slug: "main", FeedId: 999}))
	e.is.Equal(connect.CodeOf(err), connect.CodeInvalidArgument)

	// The same table of each shows its own game.
	e.game("mine", "ann", "Alice Ash", "Bob Bell", 400, 380)
	e.game("theirs", "bo", "Xi Xu", "Yo Yi", 400, 380)
	opts, err := e.svc.GetSubmissionOptions(asUser("bo"), connect.NewRequest(&pb.GetSubmissionOptionsRequest{GameUuid: "theirs"}))
	e.is.NoErr(err)
	e.is.Equal(len(opts.Msg.Broadcasts), 0) // it is in no event yet
	e.exec(`INSERT INTO irl_event_games (game_uuid, event_id) SELECT 'theirs', event_id FROM broadcasts`)
	opts, err = e.svc.GetSubmissionOptions(asUser("bo"), connect.NewRequest(&pb.GetSubmissionOptionsRequest{GameUuid: "theirs"}))
	e.is.NoErr(err)
	e.is.Equal(len(opts.Msg.Broadcasts[0].Feeds), 2)
	e.is.Equal(opts.Msg.Broadcasts[0].Matches[0].FeedId, two)
	for gid, by := range map[string]struct {
		who  string
		feed int32
	}{"mine": {"ann", 0}, "theirs": {"bo", two}} {
		r, err := e.svc.SubmitGame(asUser(by.who), connect.NewRequest(&pb.SubmitGameRequest{Slug: "main", GameUuid: gid, Round: 1, TableNumber: 2, FeedId: by.feed}))
		e.is.NoErr(err)
		e.is.True(r.Msg.Shown)
	}
	shown := func(feed int32) string {
		e.Helper()
		r, err := e.svc.GetBroadcastGames(ctx, connect.NewRequest(&pb.GetBroadcastGamesRequest{Slug: "main", Round: 1, FeedId: feed}))
		e.is.NoErr(err)
		for _, g := range r.Msg.Games {
			if g.TableNumber == 2 {
				return g.GameUuid
			}
		}
		return ""
	}
	e.is.Equal(shown(0), "mine")
	e.is.Equal(shown(e.b.feed), "mine")
	e.is.Equal(shown(two), "theirs")
	all, err := e.svc.GetBroadcastAllGames(ctx, connect.NewRequest(&pb.GetBroadcastAllGamesRequest{Slug: "main"}))
	e.is.NoErr(err)
	found := map[string]int32{}
	for _, g := range all.Msg.Stats {
		if g.GameUuid != "" {
			found[g.GameUuid] = g.FeedId
		}
	}
	e.is.Equal(found, map[string]int32{"mine": e.b.feed, "theirs": two})

	// A slot moves from one feed to the other, and its overlay with it.
	const division = "A"
	_, err = e.svc.CreateSlot(asUser("dir"), connect.NewRequest(&pb.CreateSlotRequest{Slug: "main", SlotName: "top", Division: division, Round: 1, TableNumber: 2}))
	e.is.NoErr(err)
	overlay := func() (string, int32) {
		e.Helper()
		row, err := e.svc.queries.GetBroadcastSlotGame(ctx, models.GetBroadcastSlotGameParams{Slug: "main", SlotName: "top"})
		e.is.NoErr(err)
		return row.GameUuid.String, row.FeedID
	}
	g, f := overlay()
	e.is.Equal(g, "mine")
	e.is.Equal(f, e.b.feed)
	_, err = e.svc.AssignSlot(asUser("dir"), connect.NewRequest(&pb.AssignSlotRequest{Slug: "main", SlotName: "top", FeedId: two, Division: division, Round: 1, TableNumber: 2}))
	e.is.NoErr(err)
	g, f = overlay()
	e.is.Equal(g, "theirs")
	e.is.Equal(f, two)

	// One that can't be fetched keeps its pairings, and the other goes on.
	other.set("", true)
	e.exec(`UPDATE broadcast_feeds SET next_poll_at = NULL`)
	e.is.NoErr(e.svc.PollDue(ctx))
	feeds = e.get(0).Feeds
	e.is.Equal(feeds[0].Error, "")
	e.is.True(feeds[1].Error != "")
	e.is.True(len(feeds[1].Divisions) > 0)

	// It can only be removed when nothing is on it, and isn't the only one.
	remove := func(id int32) error {
		_, err := e.svc.RemoveFeed(asUser("dir"), connect.NewRequest(&pb.RemoveFeedRequest{Slug: "main", FeedId: id}))
		return err
	}
	e.is.Equal(connect.CodeOf(remove(two)), connect.CodeInvalidArgument)
	e.exec(`DELETE FROM broadcast_games WHERE feed_id = $1`, two)
	e.is.Equal(connect.CodeOf(remove(two)), connect.CodeInvalidArgument) // the slot
	e.exec(`DELETE FROM broadcast_slots`)
	e.is.NoErr(remove(two))
	e.is.Equal(connect.CodeOf(remove(e.b.feed)), connect.CodeInvalidArgument)
}

// Claimed games start with their division's settings, or else their feed's.
func TestClaimedGamesSettings(t *testing.T) {
	e := setupSubmissionsTo(t, divisionFeedA)
	ctx := context.Background()
	e.svc.cfg = config.DefaultConfig()
	e.svc.SetEventChannel(make(chan *entity.EventWrapper, 100))
	e.exec(`UPDATE broadcast_feeds SET lexicon = 'CSW24', challenge_rule = 3`)
	const division = "A"

	set := func(who, division, lexicon string, rule int32) error {
		_, err := e.svc.SetDivisionSettings(asUser(who), connect.NewRequest(&pb.SetDivisionSettingsRequest{Slug: "main",
			Division: division, Lexicon: lexicon, LetterDistribution: "english", ChallengeRule: rule}))
		return err
	}
	claim := func(table int32) (string, int32) {
		e.Helper()
		r, err := e.svc.ClaimGame(asUser("dir"), connect.NewRequest(&pb.ClaimGameRequest{Slug: "main", Division: division, Round: 1, TableNumber: table}))
		e.is.NoErr(err)
		doc, err := e.svc.gameStore.GetDocument(ctx, r.Msg.GameId)
		e.is.NoErr(err)
		e.is.NoErr(e.unclaimIn("dir", division, 1, table))
		return doc.Lexicon, int32(doc.ChallengeRule)
	}
	settings := func() []*pb.DivisionSettings {
		e.Helper()
		r, err := e.svc.GetDivisionSettings(asUser("dir"), connect.NewRequest(&pb.GetDivisionSettingsRequest{Slug: "main"}))
		e.is.NoErr(err)
		return r.Msg.Divisions
	}

	lexicon, rule := claim(2)
	e.is.Equal(lexicon, "CSW24")
	e.is.Equal(rule, int32(3))
	e.is.Equal(settings()[0].Source, pb.DivisionSettings_FEED)

	e.is.Equal(connect.CodeOf(set("ann", division, "NWL23", 2)), connect.CodePermissionDenied)
	e.is.Equal(connect.CodeOf(set("dir", division, "NWL23", 0)), connect.CodeInvalidArgument) // Void
	e.is.NoErr(set("dir", division, "NWL23", 2))
	lexicon, rule = claim(2)
	e.is.Equal(lexicon, "NWL23")
	e.is.Equal(rule, int32(2))
	e.is.Equal(settings()[0].Source, pb.DivisionSettings_DIVISION)
	list, err := e.svc.GetAllBroadcasts(ctx, connect.NewRequest(&pb.GetAllBroadcastsRequest{}))
	e.is.NoErr(err)
	e.is.Equal(list.Msg.Broadcasts[0].Lexicons, []string{"CSW24", "NWL23"})

	// One the feed doesn't have is told apart.
	e.is.NoErr(set("dir", "Typo", "NWL23", 2))
	got := settings()
	e.is.True(got[len(got)-1].Missing && got[len(got)-1].Division == "Typo" && !got[0].Missing)
	e.is.NoErr(set("dir", "Typo", "", 0))
	e.is.NoErr(set("dir", division, "", 0))
	e.is.Equal(settings()[0].Source, pb.DivisionSettings_FEED)

	_, err = e.svc.GetDivisionSettings(asUser("ann"), connect.NewRequest(&pb.GetDivisionSettingsRequest{Slug: "main"}))
	e.is.Equal(connect.CodeOf(err), connect.CodePermissionDenied)
}

func (e *submitEnv) unclaimIn(who, division string, round, table int32) error {
	_, err := e.svc.UnclaimGame(asUser(who), connect.NewRequest(&pb.UnclaimGameRequest{Slug: "main", Division: division, Round: round, TableNumber: table}))
	return err
}

// What a tournament here says of a division comes after what the broadcast
// does, and before the feed's.
func TestDivisionSettingsOfATournament(t *testing.T) {
	is := is.New(t)
	f := models.ListBroadcastFeedsRow{ID: 7, Lexicon: "CSW24", LetterDistribution: "english", ChallengeRule: 3}
	tm := &entity.Tournament{Divisions: map[string]*entity.TournamentDivision{}}
	for name, g := range map[string]*ipc.GameRequest{
		"both": {Lexicon: "NWL23", ChallengeRule: 2}, "lexicon": {Lexicon: "NWL23"}, "none": nil} {
		tm.Divisions[name] = &entity.TournamentDivision{DivisionManager: controls{g: g}}
	}
	own := []models.BroadcastDivisionSetting{{FeedID: 7, Division: "own", Lexicon: "FRA24", LetterDistribution: "french", ChallengeRule: 1},
		{FeedID: 8, Division: "both", Lexicon: "FRA24", LetterDistribution: "french", ChallengeRule: 1}}
	for division, want := range map[string]*pb.DivisionSettings{
		"both":    {Lexicon: "NWL23", ChallengeRule: 2, Source: pb.DivisionSettings_TOURNAMENT},
		"lexicon": {Lexicon: "NWL23", ChallengeRule: 3, Source: pb.DivisionSettings_TOURNAMENT}, // VOID is not chosen
		"none":    {Lexicon: "CSW24", ChallengeRule: 3},
		"unknown": {Lexicon: "CSW24", ChallengeRule: 3},
		"own":     {Lexicon: "FRA24", ChallengeRule: 1, Source: pb.DivisionSettings_DIVISION},
	} {
		got := divisionSettings(f, division, own, tm)
		is.Equal(got.Lexicon, want.Lexicon)
		is.Equal(got.ChallengeRule, want.ChallengeRule)
		is.Equal(got.Source, want.Source)
	}
	is.Equal(divisionSettings(f, "both", nil, nil).Lexicon, "CSW24")
}

type controls struct {
	entity.DivisionManager
	g *ipc.GameRequest
}

func (c controls) GetDivisionControls() *ipc.DivisionControls {
	return &ipc.DivisionControls{GameRequest: c.g}
}
