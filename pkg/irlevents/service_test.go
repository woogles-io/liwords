package irlevents

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/irlevents/sources"
	"github.com/woogles-io/liwords/pkg/stores/common"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/pkg/stores/user"
	pb "github.com/woogles-io/liwords/rpc/api/proto/irl_event_service"
)

const testDB = "irlevents"

// fakeSites is other sites with these tournaments.
type fakeSites struct {
	finished, coming, wespa []sources.Listing
	down                    bool
	players                 map[string][]string // by key
	games                   map[string]int
}

func (f *fakeSites) in(ls []sources.Listing, from, until time.Time) ([]sources.Listing, error) {
	if f.down {
		return nil, errors.New("down")
	}
	out := []sources.Listing{}
	for _, l := range ls {
		if l.Start <= until.Format(sources.DateLayout) && l.End >= from.Format(sources.DateLayout) {
			out = append(out, l)
		}
	}
	return out, nil
}
func (f *fakeSites) XTFinished(_ context.Context, a, b time.Time) ([]sources.Listing, error) {
	return f.in(f.finished, a, b)
}
func (f *fakeSites) XTComing(_ context.Context, a, b time.Time) ([]sources.Listing, error) {
	return f.in(f.coming, a, b)
}
func (f *fakeSites) WESPAFinished(_ context.Context, a, b time.Time) ([]sources.Listing, error) {
	return f.in(f.wespa, a, b)
}
func (f *fakeSites) Results(_ context.Context, source, id string) (*sources.Results, error) {
	if f.down {
		return nil, errors.New("down")
	}
	key := source + ":" + id
	return &sources.Results{Players: f.players[key], Games: f.games[key]}, nil
}
func (f *fakeSites) ByLink(context.Context, string) (*sources.Listing, error) {
	return nil, sources.ErrUnrecognized
}
func (f *fakeSites) Fetch(_ context.Context, source, id string) (*sources.Listing, error) {
	if f.down {
		return nil, errors.New("down")
	}
	for _, ls := range [][]sources.Listing{f.finished, f.coming, f.wespa} {
		for _, l := range ls {
			if l.Source == source && l.ID == id {
				return &l, nil
			}
		}
	}
	return nil, sources.ErrNotFound
}

func xt(id, name, day, lexicon string) sources.Listing {
	return sources.Listing{Source: sources.XTTourney, ID: id, Name: name, Start: day, End: day, Lexicon: lexicon}
}

type testEnv struct {
	*testing.T
	is    *is.I
	svc   *Service
	pool  *pgxpool.Pool
	sites *fakeSites
}

func setup(t *testing.T) *testEnv {
	if os.Getenv("TEST_DB_HOST") == "" {
		t.Skip("no test database (TEST_DB_HOST)")
	}
	if err := common.RecreateTestDB(testDB); err != nil {
		t.Fatal(err)
	}
	pool, err := common.OpenTestingDB(testDB)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	us, err := user.NewDBStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	sites := &fakeSites{
		finished: []sources.Listing{xt("1", "Lake George NY", "2026-10-16", "NWL"), xt("2", "Lake George NY (CSW)", "2026-10-16", "CSW")},
	}
	e := &testEnv{T: t, is: is.New(t), pool: pool, sites: sites, svc: NewService(us, models.New(pool), pool, sites)}
	e.svc.syncPause = 0
	for _, name := range []string{"ann", "bo", "mod"} {
		if err := us.New(context.Background(), &entity.User{Username: name, Email: name + "@example.com", UUID: name}); err != nil {
			t.Fatal(err)
		}
	}
	e.exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = 'mod' AND r.name = 'Manager'`)
	return e
}

func (e *testEnv) exec(q string, args ...any) {
	e.Helper()
	if _, err := e.pool.Exec(context.Background(), q, args...); err != nil {
		e.Fatal(err)
	}
}

func (e *testEnv) count(q string, args ...any) (n int) {
	e.Helper()
	if err := e.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		e.Fatal(err)
	}
	return n
}

func (e *testEnv) game(gid, owner string) {
	e.Helper()
	e.exec(`INSERT INTO annotated_game_metadata (game_uuid, creator_uuid, done) VALUES ($1, $2, true)`, gid, owner)
	e.exec(`INSERT INTO game_documents (game_id, document) VALUES ($1,
		'{"players": [{"realName": "Ann Ash"}, {"nickname": "bo"}], "currentScores": [401, 390], "lexicon": "NWL23"}')`, gid)
}

func as(name string) context.Context {
	return apiserver.PlaceInContext(context.Background(), &entity.Session{ID: "s", Username: name, UserUUID: name, Expiry: time.Now().Add(time.Hour)})
}

func (e *testEnv) pick(who, key string) *pb.IRLEvent {
	e.Helper()
	r, err := e.svc.PickEvent(as(who), connect.NewRequest(&pb.PickEventRequest{Key: key}))
	if err != nil {
		e.Fatal(err)
	}
	return r.Msg.Event
}

const about = "Two divisions, played in the library."

func (e *testEnv) create(who, name, day string, dismissed ...string) (*pb.CreateEventResponse, error) {
	r, err := e.svc.CreateEvent(as(who), connect.NewRequest(&pb.CreateEventRequest{Name: name, Kind: "tournament", StartDate: day,
		Location: "Albany NY", Description: about, DismissedKeys: dismissed}))
	if err != nil {
		return nil, err
	}
	return r.Msg, nil
}

func (e *testEnv) handmade(who, name, day string, dismissed ...string) *pb.IRLEvent {
	e.Helper()
	r, err := e.create(who, name, day, dismissed...)
	if err != nil {
		e.Fatal(err)
	}
	if r.Event == nil {
		e.Fatalf("undismissed: %v", r.Undismissed)
	}
	return r.Event
}

func (e *testEnv) get(slug string) *pb.GetEventResponse {
	e.Helper()
	r, err := e.svc.GetEvent(context.Background(), connect.NewRequest(&pb.GetEventRequest{Slug: slug}))
	if err != nil {
		e.Fatal(err)
	}
	return r.Msg
}

func (e *testEnv) attach(who string, ev *pb.IRLEvent, gid string, round int32) error {
	_, err := e.svc.AttachGames(as(who), connect.NewRequest(&pb.AttachGamesRequest{EventUuid: ev.Uuid,
		Games: []*pb.GameToAttach{{GameUuid: gid, Division: "1", Round: round}}}))
	return err
}

func (e *testEnv) update(who string, ev *pb.IRLEvent, name string) error {
	_, err := e.svc.UpdateEvent(as(who), connect.NewRequest(&pb.UpdateEventRequest{EventUuid: ev.Uuid, Name: name, Kind: "club", StartDate: ev.StartDate,
		Location: "Troy NY", Description: about}))
	return err
}

func (e *testEnv) match(who string, ev *pb.IRLEvent, key string) (*pb.IRLEvent, error) {
	r, err := e.svc.MatchEvent(as(who), connect.NewRequest(&pb.MatchEventRequest{EventUuid: ev.Uuid, Key: key}))
	if err != nil {
		return nil, err
	}
	return r.Msg.Event, nil
}

func TestSyncedEventCannotBeEdited(t *testing.T) {
	e := setup(t)
	ev := e.pick("ann", "xt_tourney:1")
	e.is.Equal(ev.Slug, "lake-george-ny-2026-10")
	e.is.Equal(ev.PrimarySource, "xt_tourney")
	e.is.Equal(ev.CreatorUsername, "") // it's cross-tables', not ann's
	for _, who := range []string{"ann", "mod"} {
		e.is.Equal(connect.CodeOf(e.update(who, ev, "Mine")), connect.CodePermissionDenied)
	}
	e.is.Equal(e.get(ev.Slug).Event.Name, "Lake George NY")
	r, err := e.svc.GetEvent(as("ann"), connect.NewRequest(&pb.GetEventRequest{Slug: ev.Slug}))
	e.is.NoErr(err)
	e.is.True(!r.Msg.CanEdit && !r.Msg.CanMatch && !r.Msg.CanMerge)
}

func TestPickingTogetherMakesOneEvent(t *testing.T) {
	e := setup(t)
	var wg sync.WaitGroup
	ids := make([]string, 8)
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := e.svc.PickEvent(as([]string{"ann", "bo"}[i%2]), connect.NewRequest(&pb.PickEventRequest{Key: "xt_tourney:1"}))
			if err != nil {
				t.Error(err)
				return
			}
			ids[i] = r.Msg.Event.Uuid
		}()
	}
	wg.Wait()
	for _, id := range ids {
		e.is.Equal(id, ids[0])
	}
	e.is.Equal(e.count(`SELECT COUNT(*) FROM irl_events`), 1)
}

func TestCreateOnlyWhatIsNotFound(t *testing.T) {
	e := setup(t)
	r, err := e.create("ann", "Our Club Night", "2026-10-17")
	e.is.NoErr(err)
	e.is.True(r.Event == nil)
	e.is.Equal(len(r.Undismissed), 2)

	r, err = e.create("ann", "Our Club Night", "2026-10-17", "xt_tourney:1")
	e.is.NoErr(err)
	e.is.True(r.Event == nil) // one is still not dismissed
	ev := e.handmade("ann", "Our Club Night", "2026-10-17", "xt_tourney:1", "xt_tourney:2")
	e.is.Equal(ev.CreatorUsername, "ann")

	// The same again is refused, whatever was dismissed.
	_, err = e.create("bo", "our club night!", "2026-10-17", "xt_tourney:1", "xt_tourney:2", "event:"+ev.Uuid)
	e.is.Equal(connect.CodeOf(err), connect.CodeAlreadyExists)

	// Only ann and moderators can edit it.
	e.is.Equal(connect.CodeOf(e.update("bo", ev, "Bo's")), connect.CodePermissionDenied)
	e.is.NoErr(e.update("ann", ev, "Ann's"))
	e.is.NoErr(e.update("mod", ev, "The Club's"))
	e.is.Equal(e.get(ev.Slug).Event.Name, "The Club's")
}

func TestCreateWhenSitesAreDown(t *testing.T) {
	e := setup(t)
	e.sites.down = true
	f, err := e.svc.FindEvents(as("ann"), connect.NewRequest(&pb.FindEventsRequest{Date: "2026-10-16"}))
	e.is.NoErr(err)
	e.is.Equal(f.Msg.Unavailable, []string{"cross-tables", "WESPA"})
	e.handmade("ann", "Our Club Night", "2026-10-17")
}

func TestFindShowsAnEventOnce(t *testing.T) {
	e := setup(t)
	ev := e.pick("ann", "xt_tourney:1")
	e.exec(`INSERT INTO tournaments (uuid, name, slug, created_at, extra_meta) VALUES
		('irl', 'Lake George on Woogles', '/tournament/lg', '2026-10-15', '{"irlMode": true}'),
		('online', 'Online', '/tournament/online', '2026-10-15', '{"irlMode": false}')`)
	f, err := e.svc.FindEvents(as("bo"), connect.NewRequest(&pb.FindEventsRequest{Date: "2026-10-17", Name: "lake GEORGE"}))
	e.is.NoErr(err)
	keys := []string{}
	for _, c := range f.Msg.Candidates {
		keys = append(keys, c.Key)
	}
	e.is.Equal(keys, []string{"event:" + ev.Uuid, "xt_tourney:2", "woogles_tournament:irl"} /* nearest first */)
	e.is.Equal(f.Msg.Candidates[0].EventSlug, ev.Slug)
	e.is.Equal(e.pick("bo", "woogles_tournament:irl").Name, "Lake George on Woogles")
}

func TestOnlyOwnGamesAreAttached(t *testing.T) {
	e := setup(t)
	ev := e.pick("ann", "xt_tourney:1")
	e.game("g1", "ann")
	e.is.Equal(connect.CodeOf(e.attach("bo", ev, "g1", 3)), connect.CodePermissionDenied)
	e.is.NoErr(e.attach("ann", ev, "g1", 3))
	gs := e.get(ev.Slug).Games
	e.is.Equal(len(gs), 1)
	e.is.Equal(gs[0].Player1Name, "Ann Ash")
	e.is.Equal(gs[0].Player2Name, "bo")
	e.is.Equal(gs[0].Player1Score, int32(401))
	e.is.Equal(gs[0].Round, int32(3))

	detach := func(who string) error {
		_, err := e.svc.DetachGame(as(who), connect.NewRequest(&pb.DetachGameRequest{GameUuid: "g1"}))
		return err
	}
	e.is.Equal(connect.CodeOf(detach("bo")), connect.CodePermissionDenied)
	e.is.NoErr(detach("ann"))
	e.is.Equal(len(e.get(ev.Slug).Games), 0)
}

func TestMatchingLocksAHandmadeEvent(t *testing.T) {
	e := setup(t)
	ev := e.handmade("ann", "Lake George main", "2026-10-16", "xt_tourney:1", "xt_tourney:2")
	e.game("g1", "bo")
	e.is.NoErr(e.attach("bo", ev, "g1", 1))
	_, err := e.match("bo", ev, "xt_tourney:1")
	e.is.Equal(connect.CodeOf(err), connect.CodePermissionDenied)

	got, err := e.match("ann", ev, "xt_tourney:1")
	e.is.NoErr(err)
	e.is.Equal(got.Uuid, ev.Uuid)
	e.is.Equal(got.Slug, ev.Slug)
	e.is.Equal(got.Name, "Lake George NY")
	e.is.Equal(got.PrimarySource, "xt_tourney")
	e.is.Equal(len(e.get(ev.Slug).Games), 1)
	e.is.Equal(connect.CodeOf(e.update("ann", ev, "Mine")), connect.CodePermissionDenied)
}

func TestMatchingToAnEventHereMerges(t *testing.T) {
	e := setup(t)
	hand := e.handmade("ann", "Lake George main", "2026-10-16", "xt_tourney:1", "xt_tourney:2")
	synced := e.pick("bo", "xt_tourney:1")
	e.game("g1", "ann")
	e.is.NoErr(e.attach("ann", hand, "g1", 1))
	creator := e.count(`SELECT id FROM users WHERE username = 'ann'`)
	e.exec(`INSERT INTO collections (title, creator_id, public, event_id) SELECT 'C', $1, true, id FROM irl_events WHERE uuid = $2`,
		creator, uuid.MustParse(hand.Uuid))
	got, err := e.match("ann", hand, "xt_tourney:1")
	e.is.NoErr(err)
	e.is.Equal(got.Uuid, synced.Uuid)
	merged := e.get(hand.Slug) // the old address leads there
	e.is.Equal(merged.Event.Uuid, synced.Uuid)
	e.is.Equal(len(merged.Games), 1)
	e.is.Equal(len(merged.Collections), 1)
}

// An event has one broadcast, so two of merged events become one: the feeds they
// share too, and each table shows one game. Nothing that led to the one that
// goes stops working.
func TestMergingEventsCombinesTheirBroadcasts(t *testing.T) {
	e := setup(t)
	a, b := e.handmade("ann", "Here", "2026-03-01"), e.handmade("ann", "There", "2026-06-01")
	bo := e.count(`SELECT id FROM users WHERE username = 'bo'`)
	ann := e.count(`SELECT id FROM users WHERE username = 'ann'`)
	add := func(slug string, ev *pb.IRLEvent, director int) (id int) {
		e.Helper()
		// As servers of the release before this one do, which gives it its feed.
		id = e.count(`INSERT INTO broadcasts (slug, name, broadcast_url, creator_id, event_id)
			SELECT $1, $1, 'http://shared', $2, id FROM irl_events WHERE uuid = $3 RETURNING id`, slug, bo, ev.Uuid)
		e.exec(`INSERT INTO broadcast_directors VALUES ($1, $2)`, id, director)
		return id
	}
	here, there := add("Here", a, bo), add("There", b, ann)
	e.exec(`INSERT INTO broadcast_feeds (broadcast_id, label, url) VALUES ($1, 'Div B', 'http://b')`, there)
	feed := func(broadcast int, url string) int {
		e.Helper()
		return e.count(`SELECT id FROM broadcast_feeds WHERE broadcast_id = $1 AND url = $2`, broadcast, url)
	}
	b2 := feed(there, "http://b")
	show := func(gid string, broadcast, feedID, round int, done bool) {
		e.Helper()
		e.game(gid, "bo")
		e.exec(`INSERT INTO broadcast_games (broadcast_id, feed_id, game_uuid, division, round, table_number, completed_at)
			VALUES ($1, $2, $3, 'A', $4, 1, CASE WHEN $5 THEN NOW() END)`, broadcast, feedID, gid, round, done)
	}
	shared, theirs := feed(here, "http://shared"), feed(there, "http://shared")
	show("blank", here, shared, 1, false)
	show("finished", there, theirs, 1, true) // is shown instead of it
	show("ours", here, shared, 2, true)      // stays, as both are finished
	show("other", there, theirs, 2, true)
	show("only", there, theirs, 3, false)
	show("divB", there, b2, 2, true) // the same division, round and table, of another feed
	for _, id := range []int{here, there} {
		e.exec(`INSERT INTO broadcast_slots (broadcast_id, slot_name, division, round) VALUES ($1, 'main', 'A', $2)`, id, id)
	}
	e.exec(`INSERT INTO user_obs_slots (user_id, slot_name, target_kind, target_broadcast_id, target_slot_name)
		VALUES ($1, 'mine', 'broadcast_slot', $2, 'main')`, ann, there)
	e.exec(`INSERT INTO broadcast_division_settings VALUES ($1, 'A', 'NWL23', 'english', 2)`, theirs)

	_, err := e.svc.MergeEvents(as("mod"), connect.NewRequest(&pb.MergeEventsRequest{FromUuid: b.Uuid, IntoUuid: a.Uuid}))
	e.is.NoErr(err)

	e.is.Equal(e.count(`SELECT COUNT(*) FROM broadcasts`), 1)
	e.is.Equal(e.count(`SELECT broadcast_id_of_slug('tHERE')`), here)
	shown := map[string]int{"finished": shared, "ours": shared, "only": shared, "divB": b2}
	e.is.Equal(e.count(`SELECT COUNT(*) FROM broadcast_games WHERE broadcast_id = $1`, here), len(shown))
	for gid, feedID := range shown {
		e.is.Equal(e.count(`SELECT feed_id FROM broadcast_games WHERE game_uuid = $1`, gid), feedID)
	}
	e.is.Equal(e.count(`SELECT COUNT(*) FROM broadcast_feeds WHERE label IN ('Here', 'Div B')`), 2)
	e.is.Equal(e.count(`SELECT COUNT(*) FROM broadcast_directors WHERE broadcast_id = $1`, here), 2)
	e.is.Equal(e.count(`SELECT feed_id FROM broadcast_division_settings`), shared)
	// Ann's stream goes on following the slot it did.
	e.is.Equal(e.count(`SELECT s.round FROM user_obs_slots us JOIN broadcast_slots s
		ON s.broadcast_id = us.target_broadcast_id AND s.slot_name = us.target_slot_name`), there)
	// Merging one that has no broadcast changes nothing, and one into an event
	// that has none moves it there.
	c := e.handmade("ann", "Third", "2026-09-01")
	_, err = e.svc.MergeEvents(as("mod"), connect.NewRequest(&pb.MergeEventsRequest{FromUuid: a.Uuid, IntoUuid: c.Uuid}))
	e.is.NoErr(err)
	e.is.Equal(len(e.get(c.Slug).Broadcasts), 1)
}

func TestMergeKeepsTheBetterSource(t *testing.T) {
	e := setup(t)
	a := e.handmade("ann", "One", "2026-01-05")
	b := e.handmade("bo", "Two", "2026-01-05", "event:"+a.Uuid)
	synced := e.pick("bo", "xt_tourney:1")
	mergeAs := func(who, from, into string) error {
		_, err := e.svc.MergeEvents(as(who), connect.NewRequest(&pb.MergeEventsRequest{FromUuid: from, IntoUuid: into}))
		return err
	}
	e.is.Equal(connect.CodeOf(mergeAs("ann", b.Uuid, a.Uuid)), connect.CodePermissionDenied)
	e.is.NoErr(mergeAs("mod", b.Uuid, a.Uuid))
	e.is.NoErr(mergeAs("mod", synced.Uuid, a.Uuid))
	for _, slug := range []string{a.Slug, b.Slug, synced.Slug} {
		got := e.get(slug)
		e.is.Equal(got.Event.Uuid, a.Uuid)
		e.is.Equal(got.Event.Name, "Lake George NY")
		e.is.Equal(got.Event.PrimarySource, "xt_tourney")
	}
	c := e.handmade("ann", "Three", "2026-02-05")
	e.is.NoErr(mergeAs("mod", a.Uuid, c.Uuid)) // slugs still lead there in one step
	e.is.Equal(e.get(b.Slug).Event.Uuid, c.Uuid)
}

func TestSyncFollowsTheSourceAndFindsResults(t *testing.T) {
	e := setup(t)
	today := time.Now().UTC().Format(sources.DateLayout)
	coming := sources.Listing{Source: sources.XTUpcoming, ID: "9/90", Name: "Reno, NV Early Bird", Start: today, End: today, Lexicon: "NWL"}
	e.sites.coming = []sources.Listing{coming}
	ev := e.pick("ann", "xt_upcoming:9/90")
	sync := func() {
		e.exec(`UPDATE irl_event_sources SET synced_at = NOW() - INTERVAL '2 days'`)
		e.is.NoErr(e.svc.SyncRecent(context.Background()))
	}
	e.sites.coming[0].Location = "Nugget"
	sync()
	e.is.Equal(e.get(ev.Slug).Event.Location, "Nugget")

	// It is dropped from the calendar: the event stays, until its results,
	// among other parts', are found.
	e.sites.coming = nil
	sync()
	e.is.Equal(e.get(ev.Slug).Event.Name, "Reno, NV Early Bird")
	e.sites.finished = []sources.Listing{xt("50", "Reno NV Early Bird", today, "NWL"),
		xt("51", "Reno NV", today, "NWL"), xt("52", "Reno NV Early Bird (CSW)", today, "CSW")}
	sync()
	got := e.get(ev.Slug)
	e.is.Equal(got.Event.PrimarySource, "xt_tourney")
	e.is.Equal(got.Event.Name, "Reno NV Early Bird")
	e.is.Equal(len(got.Sources), 2)
}

func TestLinkBroadcast(t *testing.T) {
	e := setup(t)
	ev := e.pick("ann", "xt_tourney:1")
	bo := e.count(`SELECT id FROM users WHERE username = 'bo'`)
	e.exec(`INSERT INTO irl_events (slug, name, start_date, end_date) VALUES ('was', 'Was', '2026-10-16', '2026-10-16')`)
	e.exec(`INSERT INTO broadcasts (slug, name, broadcast_url, creator_id, event_id) SELECT 'lg', 'LG', 'http://x', $1, id FROM irl_events WHERE slug = 'was'`, bo)
	e.exec(`INSERT INTO broadcast_directors (broadcast_id, user_id) SELECT id, $1 FROM broadcasts`, bo)
	e.game("g1", "bo")
	e.exec(`INSERT INTO broadcast_games (broadcast_id, game_uuid, division, round, table_number) SELECT id, 'g1', 'A', 4, 2 FROM broadcasts`)
	link := func(who string, to *pb.IRLEvent) error {
		_, err := e.svc.LinkBroadcast(as(who), connect.NewRequest(&pb.LinkBroadcastRequest{BroadcastSlug: "lg", EventUuid: to.Uuid}))
		return err
	}
	e.is.Equal(connect.CodeOf(link("ann", ev)), connect.CodePermissionDenied)
	e.is.NoErr(link("bo", ev))
	got := e.get(ev.Slug)
	e.is.Equal(len(got.Broadcasts), 1)
	e.is.Equal(got.Games[0].TableNumber, int32(2))
	e.is.True(got.Games[0].InBroadcast)
	// The broadcast says where its games are: their annotator can't move them.
	other := e.pick("ann", "xt_tourney:2")
	e.is.Equal(connect.CodeOf(e.attach("bo", other, "g1", 1)), connect.CodeInvalidArgument)
	e.is.NoErr(e.attach("bo", ev, "g1", 9))
	e.is.Equal(e.get(ev.Slug).Games[0].Round, int32(4))
}

func TestSamePart(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"Lake George, NY", "Lake George NY", true},
		{"Charlottesville, VA", "Charlottesville, VA Main Event", true},
		{"Reno, NV Early Bird", "Reno NV Early Bird", true},
		{"Reno, NV Early Bird", "Reno NV", false},
		{"Reno, NV", "Las Vegas NV", false},
		{"Reno, NV Late Bird", "Reno NV Early Bird", false},
	} {
		if got := samePart(xt("1", c.a, "", ""), xt("2", c.b, "", "")); got != c.want {
			t.Errorf("%q and %q: got %v", c.a, c.b, got)
		}
	}
	if samePart(xt("1", "Reno", "", "NWL"), xt("2", "Reno", "", "CSW")) {
		t.Error("lexicons differ")
	}
}

func TestLinkCollection(t *testing.T) {
	e := setup(t)
	ev := e.pick("ann", "xt_tourney:1")
	e.game("mine", "ann")
	e.game("theirs", "bo")
	e.is.NoErr(e.attach("ann", ev, "mine", 7))
	cu := uuid.New()
	e.exec(`INSERT INTO collections (uuid, title, creator_id, public) SELECT $1, 'C', id, true FROM users WHERE username = 'ann'`, cu)
	e.exec(`INSERT INTO collection_games (collection_id, game_id, chapter_number, is_annotated)
		SELECT c.id, g.id, g.n, true FROM collections c, (VALUES ('theirs', 1), ('mine', 2)) g(id, n)`)
	r, err := e.svc.GetOwnCollectionGames(as("ann"), connect.NewRequest(&pb.GetOwnCollectionGamesRequest{CollectionUuid: cu.String()}))
	e.is.NoErr(err)
	e.is.Equal(len(r.Msg.Games), 1)
	e.is.Equal(r.Msg.Games[0].GameUuid, "mine")
	e.is.Equal(r.Msg.Games[0].EventUuid, ev.Uuid)
	e.is.Equal(r.Msg.Games[0].Round, int32(7))
	link := func(who, to string) error {
		_, err := e.svc.LinkCollection(as(who), connect.NewRequest(&pb.LinkCollectionRequest{CollectionUuid: cu.String(), EventUuid: to}))
		return err
	}
	e.is.Equal(connect.CodeOf(link("bo", ev.Uuid)), connect.CodePermissionDenied)
	e.is.NoErr(link("ann", ev.Uuid))
	e.is.Equal(len(e.get(ev.Slug).Collections), 1)
	e.is.NoErr(link("ann", ""))
	e.is.Equal(len(e.get(ev.Slug).Collections), 0)
}

func TestSlugFor(t *testing.T) {
	for name, want := range map[string]string{
		"Lake George NY (CSW)":   "lake-george-ny-csw-2026-10",
		"Québec Open":            "quebec-open-2026-10",
		"Łódź Straße":            "lodz-strasse-2026-10",
		"Lotus's Countdown 2026": "lotuss-countdown-2026-10",
		"Causeway 2026 Premier":  "causeway-2026-premier-2026-10",
		"การแข่งขัน":             "event-2026-10",
	} {
		if got := slugFor(name, "2026-10-16"); got != want {
			t.Errorf("%q: got %s, want %s", name, got, want)
		}
	}
}

func TestSameNameInOneMonthGetsANumber(t *testing.T) {
	e := setup(t)
	e.sites.finished = append(e.sites.finished, xt("3", "Lake George NY", "2026-10-30", "NWL"), xt("4", "Lake George NY", "2026-11-06", "NWL"))
	e.is.Equal(e.pick("ann", "xt_tourney:1").Slug, "lake-george-ny-2026-10")
	e.is.Equal(e.pick("ann", "xt_tourney:3").Slug, "lake-george-ny-2026-10-2")
	e.is.Equal(e.pick("ann", "xt_tourney:4").Slug, "lake-george-ny-2026-11")
}

func TestListByNameAndDate(t *testing.T) {
	e := setup(t)
	e.pick("ann", "xt_tourney:1")
	e.pick("ann", "xt_tourney:2")
	e.exec(`INSERT INTO irl_events (slug, name, start_date, end_date) VALUES ('league', 'City League', '2026-09-01', '2026-10-20')`)
	for _, c := range []struct {
		name, from, until string
		want              int
	}{
		{"", "", "", 3},
		{"GEORGE lake", "", "", 2},
		{"csw george", "", "", 1},
		{"nowhere", "", "", 0},
		{"", "2026-10-17", "", 1}, // the league goes on
		{"", "", "2026-10-15", 1},
		{"lake", "2026-10-16", "2026-10-16", 2},
		{"lake", "2026-10-17", "2026-10-30", 0},
	} {
		r, err := e.svc.ListEvents(context.Background(), connect.NewRequest(&pb.ListEventsRequest{Name: c.name, FromDate: c.from, UntilDate: c.until}))
		e.is.NoErr(err)
		if len(r.Msg.Events) != c.want {
			t.Errorf("%+v: got %d events", c, len(r.Msg.Events))
		}
	}
	_, err := e.svc.ListEvents(context.Background(), connect.NewRequest(&pb.ListEventsRequest{FromDate: "October"}))
	e.is.Equal(connect.CodeOf(err), connect.CodeInvalidArgument)
}

func TestWooglesSlug(t *testing.T) {
	for link, want := range map[string]string{
		"https://woogles.io/tournament/bethel":      "/tournament/bethel",
		" www.woogles.io/tournament/bethel/?x=1#y ": "/tournament/bethel",
		"https://woogles.io/club/lg":                "/club/lg",
		"https://woogles.io/events/bethel":          "",
		"https://woogles.io/tournament/":            "",
		"https://example.com/tournament/bethel":     "",
	} {
		if got := sources.WooglesSlug(link); got != want {
			t.Errorf("%q: got %q", link, got)
		}
	}
}

func TestFindWooglesTournamentByLink(t *testing.T) {
	e := setup(t)
	e.exec(`INSERT INTO tournaments (uuid, name, slug, created_at, extra_meta) VALUES
		('irl', 'Bethel', '/tournament/Bethel', '2026-10-16', '{"irlMode": true}'),
		('online', 'Online', '/tournament/online', '2026-10-16', '{"irlMode": false}')`)
	find := func(slug string) (*pb.Candidate, error) {
		r, err := e.svc.FindEventByLink(as("ann"), connect.NewRequest(&pb.FindEventByLinkRequest{Link: "https://woogles.io/tournament/" + slug}))
		if err != nil {
			return nil, err
		}
		return r.Msg.Candidate, nil
	}
	c, err := find("bethel")
	e.is.NoErr(err)
	e.is.Equal(c.Key, "woogles_tournament:irl")
	_, err = find("online")
	e.is.Equal(connect.CodeOf(err), connect.CodeNotFound)

	// Matched to an event of cross-tables', it only adds its link.
	ev := e.pick("ann", "xt_tourney:1")
	got, err := e.match("mod", ev, c.Key)
	e.is.NoErr(err)
	e.is.Equal(got.Name, "Lake George NY")
	e.is.Equal(len(e.get(ev.Slug).Sources), 2)
	c, err = find("bethel")
	e.is.NoErr(err)
	e.is.Equal(c.Key, "event:"+ev.Uuid) // it has an event now
	e.is.Equal(c.EventSlug, ev.Slug)
}

// An event added by hand says where it was and what it is.
func TestHandmadeEventDetails(t *testing.T) {
	e := setup(t)
	add := func(location, description string) (*pb.CreateEventResponse, error) {
		r, err := e.svc.CreateEvent(as("ann"), connect.NewRequest(&pb.CreateEventRequest{Name: "Club", Kind: "club",
			StartDate: "2026-03-01", Location: location, Description: description}))
		if err != nil {
			return nil, err
		}
		return r.Msg, nil
	}
	for _, d := range [][2]string{{"", about}, {" ", about}, {"Albany", ""}, {"Albany", "  short                   "}} {
		_, err := add(d[0], d[1])
		e.is.Equal(connect.CodeOf(err), connect.CodeInvalidArgument)
	}
	r, err := add("Albany", about)
	e.is.NoErr(err)
	e.is.Equal(e.get(r.Event.Slug).Event.Description, about)
	_, err = e.svc.UpdateEvent(as("ann"), connect.NewRequest(&pb.UpdateEventRequest{EventUuid: r.Event.Uuid, Name: "Club", Kind: "club",
		StartDate: "2026-03-01", Location: "Albany", Description: "Now in the church hall."}))
	e.is.NoErr(err)
	e.is.Equal(e.get(r.Event.Slug).Event.Description, "Now in the church hall.")
}

// A user adds three events by hand a week. Those found on a site don't count,
// and moderators have no limit.
func TestWeeklyLimitOfHandmadeEvents(t *testing.T) {
	e := setup(t)
	left := func(who string) *int32 {
		e.Helper()
		r, err := e.svc.FindEvents(as(who), connect.NewRequest(&pb.FindEventsRequest{Date: "2026-03-01"}))
		e.is.NoErr(err)
		return r.Msg.ByHandLeft
	}
	e.pick("ann", "xt_tourney:1")
	e.is.Equal(*left("ann"), int32(3))
	for i, name := range []string{"One", "Two", "Three"} {
		e.handmade("ann", name, []string{"2026-01-01", "2026-02-01", "2026-03-01"}[i])
	}
	e.is.Equal(*left("ann"), int32(0))
	_, err := e.create("ann", "Four", "2026-04-01")
	e.is.Equal(connect.CodeOf(err), connect.CodeResourceExhausted)
	e.pick("ann", "xt_tourney:2")
	e.handmade("bo", "Four", "2026-04-01")

	e.exec(`UPDATE irl_events SET created_at = NOW() - INTERVAL '8 days' WHERE name = 'One'`)
	e.is.Equal(*left("ann"), int32(1))
	e.handmade("ann", "Five", "2026-05-01")

	e.is.True(left("mod") == nil)
	for i, day := range []string{"2025-01-01", "2025-02-01", "2025-03-01", "2025-04-01"} {
		e.handmade("mod", "Mod "+string(rune('a'+i)), day)
	}
}

// Only an event made by hand with nothing in it can be deleted, by its maker or
// a moderator. The slugs that led to it go too.
func TestDeleteEvent(t *testing.T) {
	e := setup(t)
	del := func(who string, ev *pb.IRLEvent) connect.Code {
		_, err := e.svc.DeleteEvent(as(who), connect.NewRequest(&pb.DeleteEventRequest{EventUuid: ev.Uuid}))
		if err == nil {
			return 0
		}
		return connect.CodeOf(err)
	}
	e.is.Equal(del("mod", e.pick("ann", "xt_tourney:1")), connect.CodeInvalidArgument)

	ev := e.handmade("ann", "Kitchen table", "2026-03-01")
	e.exec(`INSERT INTO irl_events (slug, name, start_date, end_date, merged_into)
		SELECT 'old', 'Old', start_date, end_date, id FROM irl_events WHERE uuid = $1`, ev.Uuid)
	e.is.Equal(del("bo", ev), connect.CodePermissionDenied)
	e.game("g1", "bo")
	e.is.NoErr(e.attach("bo", ev, "g1", 1))
	e.is.Equal(del("ann", ev), connect.CodeInvalidArgument)
	e.exec(`DELETE FROM irl_event_games`)
	bo := e.count(`SELECT id FROM users WHERE username = 'bo'`)
	e.exec(`INSERT INTO broadcasts (slug, name, broadcast_url, creator_id, event_id)
		SELECT 'lg', 'LG', 'http://x', $1, id FROM irl_events WHERE uuid = $2`, bo, ev.Uuid)
	e.is.Equal(del("ann", ev), connect.CodeInvalidArgument)
	e.exec(`DELETE FROM broadcasts`)
	e.is.Equal(del("ann", ev), connect.Code(0))
	e.is.Equal(e.count(`SELECT COUNT(*) FROM irl_events WHERE slug = 'old' OR uuid = $1`, ev.Uuid), 0)
	e.is.Equal(del("ann", ev), connect.CodeNotFound)
}

// An event linked to a tournament here is broadcast by its full directors, and
// any other by those who can add outside feeds.
func TestWhoCanBroadcast(t *testing.T) {
	e := setup(t)
	ev := e.pick("ann", "xt_tourney:1")
	can := func(who string) bool {
		e.Helper()
		r, err := e.svc.GetEvent(as(who), connect.NewRequest(&pb.GetEventRequest{Slug: ev.Slug}))
		e.is.NoErr(err)
		return r.Msg.CanBroadcast
	}
	e.exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r WHERE u.username = 'bo' AND r.name = 'Broadcast Creator'`)
	e.is.True(can("bo") && !can("ann"))

	e.exec(`INSERT INTO tournaments (uuid, name, slug) VALUES ('tid', 'LG', '/tournament/lg')`)
	e.exec(`INSERT INTO irl_event_sources (event_id, source, external_id) SELECT id, 'woogles_tournament', 'tid' FROM irl_events`)
	e.exec(`INSERT INTO tournament_directors (tournament_id, user_id) SELECT t.id, u.id FROM tournaments t, users u WHERE u.username = 'ann'`)
	e.is.Equal(e.get(ev.Slug).TournamentId, "tid")
	e.is.True(can("ann") && !can("bo"))
	e.exec(`UPDATE tournament_directors SET role = 'readonly_director'`)
	e.is.True(!can("ann"))
}
