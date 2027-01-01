package clickhouse

import (
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/lithammer/shortuuid/v4"
)

// testDB connects to a database of its own on the test server
// (TEST_CLICKHOUSE_ADDR, e.g. localhost:19000 with docker compose), dropped
// when the test ends.
func testDB(t *testing.T) *DB {
	t.Helper()
	addr := os.Getenv("TEST_CLICKHOUSE_ADDR")
	if addr == "" {
		t.Fatal("TEST_CLICKHOUSE_ADDR is not set (docker compose up -d clickhouse; localhost:19000)")
	}
	user := os.Getenv("TEST_CLICKHOUSE_USER")
	if user == "" {
		user = "default"
	}
	password := os.Getenv("TEST_CLICKHOUSE_PASSWORD")
	ctx := context.Background()

	admin, err := Open(ctx, Config{Addr: addr, Database: "default", User: user, Password: password})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	name := "liwords_test_" + shortuuid.New()[:10]
	if err := admin.Exec(ctx, fmt.Sprintf("CREATE DATABASE `%s`", name)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Exec(context.Background(), fmt.Sprintf("DROP DATABASE `%s` SYNC", name)) })

	db, err := Open(ctx, Config{Addr: addr, Database: name, User: user, Password: password})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}
