package broadcasts

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/apiserver"
	"github.com/woogles-io/liwords/pkg/config"
	"github.com/woogles-io/liwords/pkg/entity"
	omgstores "github.com/woogles-io/liwords/pkg/omgwords/stores"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/pkg/stores/user"
	pb "github.com/woogles-io/liwords/rpc/api/proto/broadcast_service"
	"github.com/woogles-io/liwords/rpc/api/proto/ipc"
)

// Alice Ash beat Bob Bell 400-380 at table 2 of round 1, and lost to Carol Cole
// 350-370 at table 1 of round 2. Bob and Carol are yet to play, at table 3 of
// round 3.
var submissionsFeed = strings.NewReplacer(`"Alice"`, `"Ash, Alice"`, `"Bob"`, `"Bell, Bob"`, `"Carol"`, `"Cole, Carol"`).Replace(minimalTSHFeed)

type submitEnv struct {
	*testing.T
	is   *is.I
	pool *pgxpool.Pool
	svc  *BroadcastService
	b    testBroadcast
}

func setupSubmissions(t *testing.T) *submitEnv { return setupSubmissionsTo(t, submissionsFeed) }

func setupSubmissionsTo(t *testing.T, feed string) *submitEnv {
	pool, q := setupFeedDB(t)
	us, err := user.NewDBStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	docs, err := omgstores.NewGameDocumentStore(nil, pool)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := omgstores.NewDBStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	e := &submitEnv{T: t, is: is.New(t), pool: pool, svc: NewBroadcastService(us, q, nil, docs, meta)}
	e.b = createTestBroadcast(t, pool, q, "main", newFeedServer(t, feed).URL)
	for _, name := range []string{"ann", "bo", "dir"} {
		if err := us.New(context.Background(), &entity.User{Username: name, Email: name + "@example.com", UUID: name}); err != nil {
			t.Fatal(err)
		}
	}
	e.exec(`INSERT INTO broadcast_directors (broadcast_id, user_id) SELECT $1, id FROM users WHERE username = 'dir'`, e.b.id)
	e.exec(`INSERT INTO irl_events (slug, name, start_date, end_date) VALUES ('ev', 'Ev', '2026-10-16', '2026-10-16')`)
	e.exec(`UPDATE broadcasts SET event_id = (SELECT id FROM irl_events WHERE slug = 'ev') WHERE id = $1`, e.b.id)
	if _, err := e.svc.pollTest(t, e.b); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *submitEnv) exec(q string, args ...any) {
	e.Helper()
	if _, err := e.pool.Exec(context.Background(), q, args...); err != nil {
		e.Fatal(err)
	}
}

func (e *submitEnv) count(q string, args ...any) (n int) {
	e.Helper()
	if err := e.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		e.Fatal(err)
	}
	return n
}

// game makes a finished annotated game.
func (e *submitEnv) game(gid, owner, p1, p2 string, s1, s2 int32) {
	e.Helper()
	ctx := context.Background()
	e.exec(`INSERT INTO games (uuid, created_at, updated_at) VALUES ($1, NOW(), NOW())`, gid)
	e.exec(`INSERT INTO annotated_game_metadata (game_uuid, creator_uuid, done) VALUES ($1, $2, true)`, gid, owner)
	if err := e.svc.gameStore.UpdateDocument(ctx, &ipc.GameDocument{Uid: gid, PlayState: ipc.PlayState_GAME_OVER,
		Players:       []*ipc.GameDocument_MinimalPlayerInfo{{RealName: p1}, {RealName: p2}},
		CurrentScores: []int32{s1, s2}}); err != nil {
		e.Fatal(err)
	}
}

func asUser(name string) context.Context {
	return apiserver.PlaceInContext(context.Background(), &entity.Session{ID: "s", Username: name, UserUUID: name, Expiry: time.Now().Add(time.Hour)})
}

func (e *submitEnv) submit(who, gid string, round, table int32) (*pb.SubmitGameResponse, error) {
	r, err := e.svc.SubmitGame(asUser(who), connect.NewRequest(&pb.SubmitGameRequest{Slug: "main", GameUuid: gid, Round: round, TableNumber: table}))
	if err != nil {
		return nil, err
	}
	return r.Msg, nil
}

func (e *submitEnv) waits(who, gid string, round, table int32, reason string) {
	e.Helper()
	r, err := e.submit(who, gid, round, table)
	e.is.NoErr(err)
	e.is.True(!r.Shown)
	if !strings.Contains(r.Reason, reason) {
		e.Fatalf("got reason %q, want %q", r.Reason, reason)
	}
}

func (e *submitEnv) review(who, gid string, approve bool, replaces string) error {
	_, err := e.svc.ReviewSubmission(asUser(who), connect.NewRequest(&pb.ReviewSubmissionRequest{Slug: "main", GameUuid: gid, Approve: approve, ReplacesGameUuid: replaces}))
	return err
}

func (e *submitEnv) unclaim(who string, round, table int32) error {
	_, err := e.svc.UnclaimGame(asUser(who), connect.NewRequest(&pb.UnclaimGameRequest{Slug: "main", Round: round, TableNumber: table}))
	return err
}

func (e *submitEnv) stat(gid string) *pb.BroadcastGameStat {
	e.Helper()
	r, err := e.svc.GetBroadcastGameStats(context.Background(), connect.NewRequest(&pb.GetBroadcastGameStatsRequest{Slug: "main"}))
	e.is.NoErr(err)
	for _, s := range r.Msg.Stats {
		if s.GameUuid == gid {
			return s
		}
	}
	return nil
}

func (e *submitEnv) options(who, gid string) *pb.GetSubmissionOptionsResponse {
	e.Helper()
	r, err := e.svc.GetSubmissionOptions(asUser(who), connect.NewRequest(&pb.GetSubmissionOptionsRequest{GameUuid: gid}))
	e.is.NoErr(err)
	return r.Msg
}

const documentsOf = `SELECT COUNT(*) FROM game_documents d JOIN annotated_game_metadata m ON m.game_uuid = d.game_id WHERE d.game_id = $1`

func TestSubmitMatchingGame(t *testing.T) {
	e := setupSubmissions(t)
	// The feed says Alice went first; the annotation says Bob, in other words.
	e.game("g", "ann", "bob  BELL", "Alice Ash", 380, 400)
	r, err := e.submit("ann", "g", 1, 2)
	e.is.NoErr(err)
	e.is.True(r.Shown)

	s := e.stat("g")
	e.is.True(s != nil)
	e.is.Equal(s.Player1Name, "Bell, Bob") // the feed's name, on the right player
	e.is.Equal(s.Player1Score, int32(380))
	e.is.Equal(s.Player1Rating, int32(1400))
	e.is.True(s.CompletedAt != nil)
	e.is.Equal(e.count(`SELECT COUNT(*) FROM irl_event_games WHERE game_uuid = 'g' AND round = 1 AND table_number = 2`), 1)

	o := e.options("ann", "g")
	e.is.True(o.ShownBySubmission)
	e.is.Equal(o.ShownIn.BroadcastSlug, "main")
	_, err = e.submit("ann", "g", 1, 2)
	e.is.Equal(connect.CodeOf(err), connect.CodeInvalidArgument)

	// Taking it off leaves the game, and its event.
	e.is.Equal(connect.CodeOf(e.unclaim("bo", 1, 2)), connect.CodePermissionDenied)
	e.is.NoErr(e.unclaim("dir", 1, 2))
	e.is.True(e.stat("g") == nil)
	e.is.Equal(e.count(documentsOf, "g"), 1)
	e.is.Equal(e.count(`SELECT COUNT(*) FROM irl_event_games WHERE game_uuid = 'g'`), 1)

	// Its annotator can put it back, and take it off too.
	r, err = e.submit("ann", "g", 1, 2)
	e.is.NoErr(err)
	e.is.True(r.Shown)
	e.is.NoErr(e.unclaim("ann", 1, 2))
	e.is.Equal(e.count(documentsOf, "g"), 1)
}

func TestSubmissionsThatWait(t *testing.T) {
	e := setupSubmissions(t)
	e.game("score", "ann", "Alice Ash", "Bob Bell", 421, 380)
	e.waits("ann", "score", 1, 2, "400–380, but the annotation ends 421–380")
	e.game("names", "ann", "Alice Ash", "Robert Bell", 400, 380)
	e.waits("ann", "names", 1, 2, reasonPlayers)
	e.game("early", "ann", "Bob Bell", "Carol Cole", 1, 2)
	e.waits("ann", "early", 3, 3, reasonNoResult)
	e.is.Equal(e.count(`SELECT COUNT(*) FROM broadcast_games`), 0)

	_, err := e.submit("bo", "score", 1, 2)
	e.is.Equal(connect.CodeOf(err), connect.CodePermissionDenied) // not theirs
	_, err = e.submit("ann", "score", 1, 9)
	e.is.Equal(connect.CodeOf(err), connect.CodeInvalidArgument) // no such table
	e.game("undone", "ann", "Alice Ash", "Bob Bell", 400, 380)
	e.exec(`UPDATE annotated_game_metadata SET done = false WHERE game_uuid = 'undone'`)
	_, err = e.submit("ann", "undone", 1, 2)
	e.is.Equal(connect.CodeOf(err), connect.CodeInvalidArgument)

	list := func(who string) (*connect.Response[pb.ListSubmissionsResponse], error) {
		return e.svc.ListSubmissions(asUser(who), connect.NewRequest(&pb.ListSubmissionsRequest{Slug: "main"}))
	}
	_, err = list("ann")
	e.is.Equal(connect.CodeOf(err), connect.CodePermissionDenied)
	r, err := list("dir")
	e.is.NoErr(err)
	e.is.Equal(len(r.Msg.Submissions), 3)
	e.is.Equal(r.Msg.Submissions[0].Player1Score, int32(421))
	e.is.Equal(r.Msg.Submissions[0].Table.Player1Score, int32(400))

	// Declined, it can be sent again; withdrawn, it is gone.
	e.is.Equal(connect.CodeOf(e.review("ann", "score", true, "")), connect.CodePermissionDenied)
	e.is.NoErr(e.review("dir", "score", false, ""))
	e.is.True(e.review("dir", "score", true, "") != nil)
	e.is.True(e.options("ann", "score").Submission.Declined)
	e.waits("ann", "score", 1, 2, "421–380")
	e.is.True(!e.options("ann", "score").Submission.Declined)
	_, err = e.svc.WithdrawSubmission(asUser("bo"), connect.NewRequest(&pb.WithdrawSubmissionRequest{GameUuid: "score"}))
	e.is.Equal(connect.CodeOf(err), connect.CodeNotFound)
	_, err = e.svc.WithdrawSubmission(asUser("ann"), connect.NewRequest(&pb.WithdrawSubmissionRequest{GameUuid: "score"}))
	e.is.NoErr(err)
	e.is.True(e.options("ann", "score").Submission == nil)

	// Approved, it has the feed's names, on the player whose name was right.
	e.is.NoErr(e.review("dir", "names", true, ""))
	e.is.Equal(e.stat("names").Player2Name, "Bell, Bob")
	e.is.Equal(e.count(`SELECT COUNT(*) FROM broadcast_submissions WHERE game_uuid = 'names'`), 0)
}

func TestCloseResult(t *testing.T) {
	is := is.New(t)
	is.True(closeResult(400, 301, 400, 300))
	is.True(closeResult(420, 280, 400, 300))
	is.True(!closeResult(421, 300, 400, 300))
	is.True(!closeResult(400, 279, 400, 300))
	is.True(!closeResult(400, 401, 401, 400)) // another winner
	is.True(!closeResult(400, 400, 400, 399)) // a tie isn't a win
	is.True(closeResult(400, 400, 390, 390))
}

// A small difference in score doesn't need a director, unless the players had
// about the same result at another table.
func TestSubmitCloseScore(t *testing.T) {
	e := setupSubmissions(t)
	e.game("g", "ann", "Bob Bell", "Alice Ash", 380, 401)
	r, err := e.submit("ann", "g", 1, 2)
	e.is.NoErr(err)
	e.is.True(r.Shown)
	e.is.True(strings.Contains(e.options("ann", "g").ScoreDifference, "380–400, but the annotation ends 380–401"))
}

func TestSubmitCloseScoreOfRematch(t *testing.T) {
	// Alice beats Bob 400-380 at table 2 of round 1, and 390-385 at table 1 of round 2.
	e := setupSubmissionsTo(t, `newt={"config":{"max_rounds":2},"divisions":[{"players":[null,`+
		`{"id":1,"name":"Ash, Alice","rating":1500,"scores":[400,390],"pairings":[2,2],"etc":{"board":[2,1],"p12":[1,1]}},`+
		`{"id":2,"name":"Bell, Bob","rating":1400,"scores":[380,385],"pairings":[1,1],"etc":{"board":[2,1],"p12":[2,2]}}`+
		`]}]};`)
	e.game("near", "ann", "Alice Ash", "Bob Bell", 391, 385)
	e.waits("ann", "near", 2, 1, "similar result at another table")
	e.game("exact", "ann", "Alice Ash", "Bob Bell", 390, 385)
	e.exec(`INSERT INTO irl_event_games (game_uuid, event_id) SELECT 'exact', id FROM irl_events WHERE slug = 'ev'`)
	m := e.options("ann", "exact").Broadcasts[0].Matches
	e.is.Equal(len(m), 2)
	e.is.Equal(m[0].Round, int32(2)) // its own result first
	r, err := e.submit("ann", "exact", 2, 1)
	e.is.NoErr(err)
	e.is.True(r.Shown)
	e.is.Equal(e.options("ann", "exact").ScoreDifference, "")
}

// A director can put a submitted game in place of the one a table shows, which
// stays its annotator's even if it was claimed and isn't finished.
func TestApproveInPlaceOfAnother(t *testing.T) {
	e := setupSubmissions(t)
	e.game("claimed", "bo", "Ash, Alice", "Bell, Bob", 10, 0)
	e.exec(`UPDATE annotated_game_metadata SET done = false WHERE game_uuid = 'claimed'`)
	if _, err := e.svc.queries.CreateBroadcastGame(context.Background(), models.CreateBroadcastGameParams{
		BroadcastID: e.b.id, FeedID: e.b.feed, GameUuid: "claimed", Round: 1, TableNumber: 2}); err != nil {
		t.Fatal(err)
	}
	e.game("mine", "ann", "Alice Ash", "Bob Bell", 400, 380)
	e.waits("ann", "mine", 1, 2, reasonTaken)

	e.is.True(e.review("dir", "mine", true, "") != nil) // the director hasn't seen the other
	e.is.Equal(e.count(`SELECT COUNT(*) FROM broadcast_submissions`), 1)
	e.is.NoErr(e.review("dir", "mine", true, "claimed"))
	e.is.Equal(e.stat("mine").Player1Score, int32(400))
	e.is.True(e.stat("claimed") == nil)
	e.is.Equal(e.count(documentsOf, "claimed"), 1)
}

// However many claim a table at once, one game is made of it, and nobody is
// given another.
func TestClaimingATableAtOnce(t *testing.T) {
	e := setupSubmissions(t)
	e.svc.cfg = config.DefaultConfig()
	e.svc.SetEventChannel(make(chan *entity.EventWrapper, 100))
	e.exec(`INSERT INTO broadcast_directors (broadcast_id, user_id) SELECT $1, id FROM users WHERE username = 'bo'`, e.b.id)
	ids, errs := make([]string, 8), make([]error, 8)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := e.svc.ClaimGame(asUser([]string{"dir", "bo"}[i%2]), connect.NewRequest(&pb.ClaimGameRequest{
				Slug: "main", Round: 1, TableNumber: 2}))
			if errs[i] = err; err == nil {
				ids[i] = r.Msg.GameId
			}
		}()
	}
	wg.Wait()
	e.is.Equal(e.count(`SELECT COUNT(*) FROM broadcast_games`), 1)
	e.is.Equal(e.count(`SELECT COUNT(*) FROM annotated_game_metadata`), 1)
	e.is.Equal(e.count(`SELECT COUNT(*) FROM game_documents`), 1)
	for i, id := range ids {
		if errs[i] != nil {
			e.is.Equal(connect.CodeOf(errs[i]), connect.CodeInvalidArgument)
		} else {
			e.is.Equal(e.count(`SELECT COUNT(*) FROM broadcast_games WHERE game_uuid = $1`, id), 1)
		}
	}
}

// A claim that can't be saved leaves nothing behind.
func TestClaimThatFails(t *testing.T) {
	e := setupSubmissions(t)
	e.svc.cfg = config.DefaultConfig()
	events := make(chan *entity.EventWrapper, 100)
	e.svc.SetEventChannel(events)
	claim := func() error {
		_, err := e.svc.ClaimGame(asUser("dir"), connect.NewRequest(&pb.ClaimGameRequest{
			Slug: "main", Round: 1, TableNumber: 2}))
		return err
	}
	// The last thing saved is the game's place in the event.
	e.exec(`ALTER TABLE irl_event_games ADD CONSTRAINT no_more CHECK (table_number <> 2) NOT VALID`)
	before := e.count(`SELECT COUNT(*) FROM games`)
	e.is.Equal(connect.CodeOf(claim()), connect.CodeInternal)
	for _, table := range []string{"broadcast_games", "annotated_game_metadata", "game_documents"} {
		e.is.Equal(e.count(`SELECT COUNT(*) FROM `+table), 0)
	}
	e.is.Equal(e.count(`SELECT COUNT(*) FROM games`), before)
	e.is.Equal(len(events), 0) // nobody was told of a game

	e.exec(`ALTER TABLE irl_event_games DROP CONSTRAINT no_more`)
	e.is.NoErr(claim())
	e.is.Equal(e.count(`SELECT COUNT(*) FROM irl_event_games WHERE table_number = 2`), 1)
}

// Unclaiming a claimed game still deletes it.
func TestUnclaimClaimedGame(t *testing.T) {
	e := setupSubmissions(t)
	e.game("claimed", "bo", "Ash, Alice", "Bell, Bob", 10, 0)
	e.exec(`UPDATE annotated_game_metadata SET done = false WHERE game_uuid = 'claimed'`)
	e.exec(`INSERT INTO broadcast_games (broadcast_id, feed_id, game_uuid, round, table_number) VALUES ($1, $2, 'claimed', 1, 2)`, e.b.id, e.b.feed)
	e.is.NoErr(e.unclaim("dir", 1, 2))
	e.is.Equal(e.count(documentsOf, "claimed"), 0)
}

func TestSubmitAtOnce(t *testing.T) {
	e := setupSubmissions(t)
	e.game("a", "ann", "Alice Ash", "Bob Bell", 400, 380)
	e.game("b", "bo", "Alice Ash", "Bob Bell", 400, 380)
	var wg sync.WaitGroup
	for _, g := range [][2]string{{"ann", "a"}, {"bo", "b"}, {"ann", "a"}, {"bo", "b"}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.submit(g[0], g[1], 1, 2) // the second of a pair may be refused
		}()
	}
	wg.Wait()
	e.is.Equal(e.count(`SELECT COUNT(*) FROM broadcast_games`), 1)
	e.is.Equal(e.count(`SELECT COUNT(*) FROM broadcast_submissions s WHERE NOT EXISTS (SELECT 1 FROM broadcast_games b WHERE b.game_uuid = s.game_uuid)`), 1)
	e.is.Equal(e.count(`SELECT COUNT(*) FROM broadcast_submissions`), 1)
}

func TestSubmissionOptions(t *testing.T) {
	e := setupSubmissions(t)
	e.game("g", "ann", "Carol Cole", "Alice Ash", 370, 350)
	e.is.Equal(len(e.options("ann", "g").Broadcasts), 0) // in no event
	e.exec(`INSERT INTO irl_event_games (game_uuid, event_id) SELECT 'g', id FROM irl_events WHERE slug = 'ev'`)
	o := e.options("ann", "g")
	e.is.True(o.Finished)
	e.is.Equal(len(o.Broadcasts), 1)
	e.is.Equal(len(o.Broadcasts[0].Matches), 1)
	e.is.Equal(o.Broadcasts[0].Matches[0].Round, int32(2))
	e.is.Equal(o.Broadcasts[0].Matches[0].TableNumber, int32(1))
	_, err := e.svc.GetSubmissionOptions(asUser("bo"), connect.NewRequest(&pb.GetSubmissionOptionsRequest{GameUuid: "g"}))
	e.is.Equal(connect.CodeOf(err), connect.CodePermissionDenied)
}

// Deleting a broadcast takes everything of its own, but no games: those stay in
// its event, whether they were claimed or submitted.
func TestDeleteBroadcast(t *testing.T) {
	e := setupSubmissions(t)
	e.game("mine", "ann", "Alice Ash", "Bob Bell", 400, 380)
	r, err := e.submit("ann", "mine", 1, 2)
	e.is.NoErr(err)
	e.is.True(r.Shown)
	e.game("waiting", "ann", "Carol Cole", "Bob Bell", 1, 2)
	e.waits("ann", "waiting", 3, 3, reasonNoResult)
	e.exec(`INSERT INTO broadcast_slots (broadcast_id, feed_id, slot_name, division) VALUES ($1, $2, 'featured', '')`, e.b.id, e.b.feed)

	del := func(who string) error {
		_, err := e.svc.DeleteBroadcast(asUser(who), connect.NewRequest(&pb.DeleteBroadcastRequest{Slug: "MAIN"}))
		return err
	}
	e.is.Equal(connect.CodeOf(del("ann")), connect.CodePermissionDenied)
	e.is.NoErr(del("dir"))
	e.is.Equal(connect.CodeOf(del("dir")), connect.CodeNotFound)
	for _, table := range []string{"broadcasts", "broadcast_games", "broadcast_slots", "broadcast_feeds", "broadcast_submissions"} {
		e.is.Equal(e.count(`SELECT COUNT(*) FROM `+table), 0)
	}
	e.is.Equal(e.count(documentsOf, "mine"), 1)
	e.is.Equal(e.count(documentsOf, "waiting"), 1)

	// Another can be made at its address, and nothing cached of the old one is
	// shown there.
	old, _, err := e.svc.version(context.Background(), "main")
	e.is.True(err != nil)
	e.exec(`INSERT INTO broadcasts (slug, name, broadcast_url, creator_id, event_id)
		SELECT 'main', 'Main', 'http://x', $1, id FROM irl_events WHERE uuid = $2`, e.b.creatorID, e.b.event)
	again, _, err := e.svc.version(context.Background(), "main")
	e.is.NoErr(err)
	e.is.True(again.id != e.b.id && again != old)
	e.is.Equal(e.count(`SELECT COUNT(*) FROM irl_event_games WHERE game_uuid = 'mine' AND round = 1 AND table_number = 2`), 1)
}

func TestCreateBroadcastNeedsAnEvent(t *testing.T) {
	e := setupSubmissions(t)
	createFrom := func(url, event string) error {
		_, err := e.svc.CreateBroadcast(asUser("dir"), connect.NewRequest(&pb.CreateBroadcastRequest{
			BroadcastUrl: url, EventUuid: event, ChallengeRule: 3}))
		return err
	}
	create := func(event string) error { return createFrom("http://localhost", event) }
	e.is.Equal(connect.CodeOf(create(e.b.event.String())), connect.CodePermissionDenied)
	e.exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r
		WHERE u.username = 'dir' AND r.name = 'Broadcast Creator'`)
	e.is.Equal(connect.CodeOf(create("")), connect.CodeInvalidArgument)
	e.is.Equal(connect.CodeOf(create("00000000-0000-0000-0000-000000000000")), connect.CodeInvalidArgument)
	// An event has one broadcast.
	var has, event string
	e.is.NoErr(e.pool.QueryRow(context.Background(), `SELECT uuid::text FROM irl_events WHERE slug = 'ev'`).Scan(&has))
	e.is.Equal(connect.CodeOf(create(has)), connect.CodeAlreadyExists)
	e.is.Equal(e.count(`SELECT COUNT(*) FROM broadcasts`), 1)
	e.is.NoErr(e.pool.QueryRow(context.Background(), `INSERT INTO irl_events (slug, name, start_date, end_date)
		VALUES ('new', 'New', '2026-03-01', '2026-03-01') RETURNING uuid::text`).Scan(&event))
	for _, url := range []string{"", "asasdasd", "localhost/tourney.js", "ftp://example.com/a.js", "https://"} {
		e.is.Equal(connect.CodeOf(createFrom(url, event)), connect.CodeInvalidArgument)
	}
	for _, rule := range []int32{0, 6} { // Void, and none
		_, err := e.svc.CreateBroadcast(asUser("dir"), connect.NewRequest(&pb.CreateBroadcastRequest{
			BroadcastUrl: "http://localhost", EventUuid: event, ChallengeRule: rule}))
		e.is.Equal(connect.CodeOf(err), connect.CodeInvalidArgument)
	}
	// An event with a tournament here follows that, not an address.
	e.exec(`INSERT INTO irl_event_sources (event_id, source, external_id) SELECT id, 'woogles_tournament', 'tid' FROM irl_events WHERE uuid = $1`, event)
	e.is.Equal(connect.CodeOf(create(event)), connect.CodeInvalidArgument)
	e.exec(`DELETE FROM irl_event_sources`)
	e.is.NoErr(create(event))
	e.is.Equal(e.count(`SELECT COUNT(*) FROM broadcasts b JOIN irl_events v ON v.id = b.event_id
		JOIN broadcast_directors d ON d.broadcast_id = b.id JOIN users u ON u.id = d.user_id
		WHERE b.slug = 'new' AND b.name = 'New' AND v.uuid = $1 AND u.username = 'dir'`, event), 1)
}

// The home page shows only the broadcasts of those who can add outside feeds.
func TestAnnouncedBroadcasts(t *testing.T) {
	e := setupSubmissions(t)
	announced := func() bool {
		r, err := e.svc.GetAllBroadcasts(context.Background(), connect.NewRequest(&pb.GetAllBroadcastsRequest{}))
		e.is.NoErr(err)
		return r.Msg.Broadcasts[0].Announced
	}
	e.is.True(!announced())
	e.exec(`INSERT INTO user_roles (user_id, role_id) SELECT $1, id FROM roles WHERE name = 'Broadcast Creator'`, e.b.creatorID)
	e.is.True(announced())
}

// Our server reads the feed's address, so a director can't change it.
func TestChangingTheFeedNeedsPermission(t *testing.T) {
	e := setupSubmissions(t)
	update := func(url string) error {
		_, err := e.svc.UpdateBroadcast(asUser("dir"), connect.NewRequest(&pb.UpdateBroadcastRequest{Slug: "main", Name: "Renamed",
			BroadcastUrl: url, BroadcastUrlFormat: "tsh_newt_json", PollIntervalSeconds: 60, Active: true, ChallengeRule: 3}))
		return err
	}
	e.is.NoErr(update(e.b.url))
	e.is.Equal(connect.CodeOf(update("http://10.0.0.1")), connect.CodePermissionDenied)
	e.exec(`INSERT INTO user_roles (user_id, role_id) SELECT u.id, r.id FROM users u, roles r
		WHERE u.username = 'dir' AND r.name = 'Broadcast Creator'`)
	e.is.Equal(connect.CodeOf(update("asasdasd")), connect.CodeInvalidArgument)
	e.is.NoErr(update("http://localhost/other"))
}
