package schedule_test

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/publishtest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

const platform = "fake"

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func (c *fakeClock) Set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

type env struct {
	t       *testing.T
	st      *store.Store
	rdb     *redis.Client
	prefix  string
	clock   *fakeClock
	conn    *publishtest.Fake
	reg     *publish.Registry
	account *domain.PlatformAccount
}

func newRedis(t *testing.T) (*redis.Client, string) {
	t.Helper()
	u := os.Getenv("ZENITCAST_TEST_REDIS_URL")
	if u == "" {
		t.Skip("ZENITCAST_TEST_REDIS_URL not set; skipping Redis integration test")
	}
	opt, err := redis.ParseURL(u)
	if err != nil {
		t.Fatal(err)
	}
	rdb := redis.NewClient(opt)
	prefix := "zctest:" + uuid.NewString() + ":"
	t.Cleanup(func() {
		ctx := context.Background()
		iter := rdb.Scan(ctx, 0, prefix+"*", 1000).Iterator()
		for key := range iter.Vals(ctx) {
			rdb.Del(ctx, key)
		}
		_ = rdb.Close()
	})
	return rdb, prefix
}

func newEnv(t *testing.T) *env {
	t.Helper()
	rdb, prefix := newRedis(t)
	st := storetest.New(t)
	acc := &domain.PlatformAccount{Platform: platform, DisplayName: "Test"}
	if err := st.CreatePlatformAccount(context.Background(), acc); err != nil {
		t.Fatal(err)
	}
	conn := publishtest.New(platform)
	return &env{
		t: t, st: st, rdb: rdb, prefix: prefix, conn: conn, reg: publish.NewRegistry(conn), account: acc,
		clock: &fakeClock{t: time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)},
	}
}

func (e *env) service(mod ...func(*schedule.Config)) *schedule.Service {
	e.t.Helper()
	cfg := schedule.Config{
		Store: e.st, Redis: e.rdb, Prefix: e.prefix, Registry: e.reg, Clock: e.clock,
		Accounts: schedule.AccountResolverFunc(func(_ context.Context, p string, _ *uuid.UUID) (publish.Account, error) {
			return publish.Account{ID: e.account.ID, Platform: p, DisplayName: "Test", Credentials: []byte(`{}`)}, nil
		}),
		Location: func() *time.Location { return berlin(e.t) },
	}
	for _, m := range mod {
		m(&cfg)
	}
	s, err := schedule.New(cfg)
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

func berlin(t *testing.T) *time.Location {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// approvedDraft creates an APPROVED draft with approved_version = version,
// for the given account if one is passed.
func (e *env) approvedDraft(account ...uuid.UUID) *domain.PlatformDraft {
	e.t.Helper()
	ctx := context.Background()
	idea := &domain.Idea{Title: "Idee", Status: domain.IdeaAccepted, Origin: domain.OriginManual, CreatedBy: "alice"}
	if err := e.st.CreateIdea(ctx, idea); err != nil {
		e.t.Fatal(err)
	}
	post := &domain.Post{IdeaID: idea.ID}
	if err := e.st.CreatePost(ctx, post); err != nil {
		e.t.Fatal(err)
	}
	v := 1
	d := &domain.PlatformDraft{PostID: post.ID, Platform: platform, Text: "Hallo Welt", LinkURL: "https://example.org",
		Status: domain.DraftApproved, Version: 1, ApprovedVersion: &v}
	if len(account) > 0 {
		d.AccountID = &account[0]
	}
	if err := e.st.CreateDraft(ctx, d); err != nil {
		e.t.Fatal(err)
	}
	return d
}

func (e *env) draft(id uuid.UUID) *domain.PlatformDraft {
	e.t.Helper()
	d, err := e.st.GetDraft(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return d
}

func (e *env) entry(id uuid.UUID) *domain.ScheduleEntry {
	e.t.Helper()
	x, err := e.st.GetScheduleEntry(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return x
}

func ptr[T any](v T) *T { return &v }
