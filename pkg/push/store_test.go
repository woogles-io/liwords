package push

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/matryer/is"

	"github.com/woogles-io/liwords/pkg/entity"
	commondb "github.com/woogles-io/liwords/pkg/stores/common"
	"github.com/woogles-io/liwords/pkg/stores/models"
	"github.com/woogles-io/liwords/pkg/stores/user"
)

var pkg = "push"

func recreateDB(t *testing.T) *models.Queries {
	q, _ := recreateDBPool(t)
	return q
}

func recreateDBPool(t *testing.T) (*models.Queries, *pgxpool.Pool) {
	if err := commondb.RecreateTestDB(pkg); err != nil {
		t.Fatal(err)
	}
	pool, err := commondb.OpenTestingDB(pkg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	userStore, err := user.NewDBStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"alice", "bob"} {
		err := userStore.New(context.Background(), &entity.User{Username: u, Email: u + "@woogles.io", UUID: u})
		if err != nil {
			t.Fatal(err)
		}
	}
	return models.New(pool), pool
}

func endpoints(t *testing.T, q *models.Queries, userUUID string) []string {
	rows, err := q.GetPushSubscriptions(context.Background(), models.GetPushSubscriptionsParams{
		UserUuid: userUUID, MaxAgeDays: maxSubscriptionAgeDays, MaxDevices: maxDevices})
	if err != nil {
		t.Fatal(err)
	}
	var es []string
	for _, r := range rows {
		es = append(es, r.Endpoint)
	}
	return es
}

func TestSubscriptionsInTheDB(t *testing.T) {
	is := is.New(t)
	ctx := context.Background()
	q := recreateDB(t)
	s := &Sender{settings: &Settings{}, queries: q}
	p256dh, auth := browserKeys(t)

	// Only the maxDevices most recently subscribed devices are kept, the
	// newest first: a browser that clears its site data subscribes anew on
	// every visit.
	var want []string
	for i := 1; i <= 40; i++ {
		e := fmt.Sprintf("https://push.example.com/%d", i)
		is.NoErr(s.Subscribe(ctx, "alice", e, p256dh, auth))
		want = append([]string{e}, want...)
	}
	is.Equal(endpoints(t, q, "alice"), want[:maxDevices])
	is.Equal(rowCount(t, q, "alice"), maxDevices)

	// Subscribing a device again makes it the newest.
	is.NoErr(s.Subscribe(ctx, "alice", "https://push.example.com/32", p256dh, auth))
	is.Equal(endpoints(t, q, "alice")[0], "https://push.example.com/32")
	for i := 31; i <= 40; i++ {
		if i != 34 && i != 32 {
			is.NoErr(s.Unsubscribe(ctx, "alice", fmt.Sprintf("https://push.example.com/%d", i)))
		}
	}
	is.Equal(endpoints(t, q, "alice"), []string{"https://push.example.com/32", "https://push.example.com/34"})

	// The same browser subscribed by another user moves to them, new keys
	// and all.
	newP256dh, newAuth := browserKeys(t)
	is.NoErr(s.Subscribe(ctx, "bob", "https://push.example.com/32", newP256dh, newAuth))
	is.Equal(endpoints(t, q, "alice"), []string{"https://push.example.com/34"})
	rows, err := q.GetPushSubscriptions(ctx, models.GetPushSubscriptionsParams{
		UserUuid: "bob", MaxAgeDays: maxSubscriptionAgeDays, MaxDevices: maxDevices})
	is.NoErr(err)
	is.Equal(rows, []models.GetPushSubscriptionsRow{
		{Endpoint: "https://push.example.com/32", P256dh: newP256dh, Auth: newAuth}})

	// Unsubscribing someone else's device does nothing.
	is.NoErr(s.Unsubscribe(ctx, "alice", "https://push.example.com/32"))
	is.Equal(endpoints(t, q, "bob"), []string{"https://push.example.com/32"})
	is.NoErr(s.Unsubscribe(ctx, "bob", "https://push.example.com/32"))
	is.Equal(len(endpoints(t, q, "bob")), 0)

	// A gone subscription is deleted whoever has it.
	is.NoErr(q.DeletePushSubscription(ctx, "https://push.example.com/34"))
	is.Equal(len(endpoints(t, q, "alice")), 0)

	is.Equal(s.Subscribe(ctx, "nobody", "https://push.example.com/5", p256dh, auth), errNoUser)
}

// rowCount is how many subscriptions the user has, pushed to or not.
func rowCount(t *testing.T, q *models.Queries, userUUID string) int {
	rows, err := q.GetPushSubscriptions(context.Background(), models.GetPushSubscriptionsParams{
		UserUuid: userUUID, MaxAgeDays: 100000, MaxDevices: 100000})
	if err != nil {
		t.Fatal(err)
	}
	return len(rows)
}

// A subscription the browser hasn't refreshed in maxSubscriptionAgeDays is
// pushed to no more, and the next subscribe deletes it.
func TestStaleSubscriptionsArePruned(t *testing.T) {
	is := is.New(t)
	ctx := context.Background()
	q, pool := recreateDBPool(t)
	s := &Sender{settings: &Settings{}, queries: q}
	p256dh, auth := browserKeys(t)
	is.NoErr(s.Subscribe(ctx, "alice", "https://push.example.com/old", p256dh, auth))
	is.NoErr(s.Subscribe(ctx, "alice", "https://push.example.com/new", p256dh, auth))
	_, err := pool.Exec(ctx, `UPDATE push_subscriptions SET updated_at = now() - make_interval(days => $1)
		WHERE endpoint = 'https://push.example.com/old'`, maxSubscriptionAgeDays+1)
	is.NoErr(err)

	is.Equal(endpoints(t, q, "alice"), []string{"https://push.example.com/new"})
	is.Equal(rowCount(t, q, "alice"), 2)
	is.NoErr(s.Subscribe(ctx, "alice", "https://push.example.com/new", p256dh, auth))
	is.Equal(rowCount(t, q, "alice"), 1)
}

// The migration that cleaned up the subscriptions made before pruning keeps
// what subscribing now keeps: each user's 10 most recent, within 60 days.
func TestPruneMigration(t *testing.T) {
	is := is.New(t)
	ctx := context.Background()
	q, pool := recreateDBPool(t)
	ins := func(user, endpoint string, daysAgo int) {
		_, err := pool.Exec(ctx, `INSERT INTO push_subscriptions (endpoint, user_id, p256dh, auth, created_at, updated_at)
			SELECT $1, id, 'k', 'a', now() - make_interval(days => $2), now() - make_interval(days => $2)
			FROM users WHERE uuid = $3`, endpoint, daysAgo, user)
		is.NoErr(err)
	}
	for i := range 25 { // alice: a browser that subscribes anew every day
		ins("alice", fmt.Sprintf("https://push.example.com/a%02d", i), i)
	}
	ins("bob", "https://push.example.com/b-recent", 1)
	ins("bob", "https://push.example.com/b-stale", maxSubscriptionAgeDays+5)

	up, err := os.ReadFile("../../db/migrations/202612180001_prune_push_subscriptions.up.sql")
	is.NoErr(err)
	_, err = pool.Exec(ctx, string(up))
	is.NoErr(err)

	var want []string
	for i := range maxDevices {
		want = append(want, fmt.Sprintf("https://push.example.com/a%02d", i))
	}
	is.Equal(endpoints(t, q, "alice"), want)
	is.Equal(rowCount(t, q, "alice"), maxDevices)
	is.Equal(endpoints(t, q, "bob"), []string{"https://push.example.com/b-recent"})
	is.Equal(rowCount(t, q, "bob"), 1)
}
