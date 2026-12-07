// Package storetest provides an isolated, migrated store for integration
// tests. Every call to New creates a fresh PostgreSQL schema with a random
// name on the database given by ZENITCAST_TEST_DATABASE_URL, so tests and
// packages may run in parallel against the same database.
package storetest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// EnvDatabaseURL names the environment variable with the test database URL.
const EnvDatabaseURL = "ZENITCAST_TEST_DATABASE_URL"

// URL returns the test database URL or skips the test when it is unset.
func URL(t testing.TB) string {
	t.Helper()
	u := os.Getenv(EnvDatabaseURL)
	if u == "" {
		t.Skip(EnvDatabaseURL + " not set; skipping PostgreSQL integration test")
	}
	return u
}

// New returns a migrated store bound to a new random schema. The schema is
// dropped and the store closed in t.Cleanup. The test is skipped when
// ZENITCAST_TEST_DATABASE_URL is unset.
func New(t testing.TB) *store.Store {
	t.Helper()
	s, _ := NewUnmigrated(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("storetest: migrate: %v", err)
	}
	return s
}

// NewUnmigrated is like New but does not run the migrations. It also
// returns the database URL bound to the schema (search_path set), e.g. for
// opening further stores on the same schema.
func NewUnmigrated(t testing.TB) (*store.Store, string) {
	t.Helper()
	base := URL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	schema := "test_" + randomHex(8)
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatalf("storetest: connect: %v", err)
	}
	defer admin.Close(ctx)
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("storetest: create schema: %v", err)
	}

	scoped, err := withSearchPath(base, schema)
	if err != nil {
		t.Fatalf("storetest: %v", err)
	}
	s, err := store.Open(ctx, scoped)
	if err != nil {
		dropSchema(t, base, schema)
		t.Fatalf("storetest: open: %v", err)
	}
	t.Cleanup(func() {
		s.Close()
		dropSchema(t, base, schema)
	})
	return s, scoped
}

func dropSchema(t testing.TB, base, schema string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Logf("storetest: drop schema %s: %v", schema, err)
		return
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); err != nil {
		t.Logf("storetest: drop schema %s: %v", schema, err)
	}
}

// withSearchPath adds search_path=<schema> as a runtime parameter.
func withSearchPath(raw, schema string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		// key=value DSN
		return raw + " search_path=" + schema, nil
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
