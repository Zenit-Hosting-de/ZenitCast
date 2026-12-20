package source

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs/jobstest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

type fakeIdeas struct {
	mu    sync.Mutex
	items []domain.SourceItem
}

func (f *fakeIdeas) GenerateIdeas(_ context.Context, item domain.SourceItem) (*domain.LLMJob, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items = append(f.items, item)
	return &domain.LLMJob{ID: uuid.New()}, nil
}

func newPoller(t *testing.T) (*Poller, *store.Store, *fakeIdeas) {
	t.Helper()
	st := storetest.New(t)
	rdb, prefix := jobstest.Redis(t)
	ideas := &fakeIdeas{}
	p, err := NewPoller(PollerOptions{Store: st, Redis: rdb, Prefix: prefix, Ideas: ideas})
	if err != nil {
		t.Fatal(err)
	}
	return p, st, ideas
}

func TestPollerDedupAndIdeas(t *testing.T) {
	p, st, ideas := newPoller(t)
	ctx := context.Background()
	fs := newFeedServer(t, 3)

	src := &domain.Source{Type: TypeRSS, Name: "Blog", Config: cfgJSON(fs.srv.URL, `,"initialItems":10`),
		Enabled: true, PollInterval: time.Hour, AutoGenerateIdeas: true}
	if err := st.CreateSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	// A second source with the same feed: items are duplicates by fingerprint.
	dup := &domain.Source{Type: TypeRSS, Name: "Kopie", Config: cfgJSON(fs.srv.URL, `,"initialItems":10`),
		Enabled: true, PollInterval: time.Hour}
	if err := st.CreateSource(ctx, dup); err != nil {
		t.Fatal(err)
	}

	n, err := p.PollNow(ctx, src.ID)
	if err != nil || n != 3 {
		t.Fatalf("PollNow = %d, %v", n, err)
	}
	if len(ideas.items) != 3 {
		t.Fatalf("ideas enqueued for %d items, want 3", len(ideas.items))
	}
	n, err = p.PollNow(ctx, dup.ID)
	if err != nil || n != 0 {
		t.Fatalf("duplicate source PollNow = %d, %v", n, err)
	}

	// Again: 304, nothing new.
	n, err = p.PollNow(ctx, src.ID)
	if err != nil || n != 0 {
		t.Fatalf("second PollNow = %d, %v", n, err)
	}
	// Broken cursor: the feed is fetched in full but the store deduplicates.
	if err := st.UpdateSourcePollResult(ctx, src.ID, []byte(`{"bogus":true}`), time.Now(), ""); err != nil {
		t.Fatal(err)
	}
	n, err = p.PollNow(ctx, src.ID)
	if err != nil || n != 0 {
		t.Fatalf("PollNow after cursor reset = %d, %v", n, err)
	}
	items, err := st.ListSourceItems(ctx, src.ID, 10)
	if err != nil || len(items) != 3 {
		t.Fatalf("items = %d, %v", len(items), err)
	}
	if len(ideas.items) != 3 {
		t.Fatalf("ideas enqueued again: %d", len(ideas.items))
	}

	got, err := st.GetSource(ctx, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastPolledAt == nil || got.LastError != "" || len(got.Cursor) == 0 {
		t.Fatalf("source after poll: %+v", got)
	}
}

func TestPollerErrorAndLock(t *testing.T) {
	p, st, _ := newPoller(t)
	ctx := context.Background()
	src := &domain.Source{Type: TypeRSS, Name: "Kaputt", Config: cfgJSON("http://127.0.0.1:1/feed", ""),
		Enabled: true, PollInterval: time.Hour}
	if err := st.CreateSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	if _, err := p.PollNow(ctx, src.ID); err == nil {
		t.Fatal("expected fetch error")
	}
	got, _ := st.GetSource(ctx, src.ID)
	if !strings.Contains(got.LastError, "nicht erreichbar") || got.LastPolledAt == nil {
		t.Fatalf("last error = %q", got.LastError)
	}

	// While the lock is held, PollNow is refused.
	release, ok, err := p.lock(ctx, src.ID)
	if err != nil || !ok {
		t.Fatalf("lock: %v %v", ok, err)
	}
	if _, err := p.PollNow(ctx, src.ID); !errors.Is(err, ErrPollInProgress) {
		t.Fatalf("err = %v", err)
	}
	release()

	if _, err := p.PollNow(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown source: %v", err)
	}
}

func TestPollDue(t *testing.T) {
	p, st, ideas := newPoller(t)
	ctx := context.Background()
	fs := newFeedServer(t, 2)
	src := &domain.Source{Type: TypeRSS, Name: "Blog", Config: cfgJSON(fs.srv.URL, ""),
		Enabled: true, PollInterval: time.Hour}
	if err := st.CreateSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	manual := &domain.Source{Type: TypeManual, Name: "Ideen", Enabled: true, PollInterval: time.Hour}
	if err := st.CreateSource(ctx, manual); err != nil {
		t.Fatal(err)
	}
	n, err := p.PollDue(ctx)
	if err != nil || n != 2 {
		t.Fatalf("PollDue = %d, %v", n, err)
	}
	if len(ideas.items) != 0 {
		t.Fatal("autoGenerateIdeas is off; no ideas expected")
	}
	// Nothing is due within the interval.
	before := fs.requests.Load()
	if n, err := p.PollDue(ctx); err != nil || n != 0 || fs.requests.Load() != before {
		t.Fatalf("second PollDue = %d, %v, requests %d -> %d", n, err, before, fs.requests.Load())
	}
}

// The content fingerprint deduplicates across sources only: within a source
// the external id decides, and a title without URL is too weak a match.
func TestPollerFingerprintDedupScope(t *testing.T) {
	p, st, _ := newPoller(t)
	ctx := context.Background()
	js := newJSONServer(t, `[{"id":"q1","title":"Gratis-Monat","url":"https://example.com/angebote"},
	  {"id":"n1","title":"Ohne Link"}]`)
	src := &domain.Source{Type: TypeOffers, Name: "Angebote", Enabled: true, PollInterval: time.Hour,
		Config: []byte(`{"url":"` + js.srv.URL + `","initialItems":10}`)}
	if err := st.CreateSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	if n, err := p.PollNow(ctx, src.ID); err != nil || n != 2 {
		t.Fatalf("first PollNow = %d, %v", n, err)
	}
	// Next quarter: the same offer again under a new id.
	js.body.Store(`[{"id":"q2","title":"Gratis-Monat","url":"https://example.com/angebote"}]`)
	if n, err := p.PollNow(ctx, src.ID); err != nil || n != 1 {
		t.Fatalf("re-run offer PollNow = %d, %v", n, err)
	}

	// Another source with an unrelated item of the same title and no URL.
	other := newJSONServer(t, `[{"id":"x","title":"Ohne Link"}]`)
	src2 := &domain.Source{Type: TypeOffers, Name: "Andere", Enabled: true, PollInterval: time.Hour,
		Config: []byte(`{"url":"` + other.srv.URL + `","initialItems":10}`)}
	if err := st.CreateSource(ctx, src2); err != nil {
		t.Fatal(err)
	}
	if n, err := p.PollNow(ctx, src2.ID); err != nil || n != 1 {
		t.Fatalf("title-only item of another source: PollNow = %d, %v", n, err)
	}
}

// Failures that are not fetch errors (database errors, plugin panics) are
// shown with a fixed text; the details go to the log only.
func TestPollerInternalErrorsAreNotShown(t *testing.T) {
	st := storetest.New(t)
	rdb, prefix := jobstest.Redis(t)
	var logs syncBuffer
	reg := NewRegistry(
		fakePlugin{typ: "panics", fetch: func() ([]ItemDraft, Cursor, error) { panic("geheimes Detail") }},
		// PostgreSQL refuses NUL bytes in text: the insert fails.
		fakePlugin{typ: "badrow", fetch: func() ([]ItemDraft, Cursor, error) {
			return []ItemDraft{{ExternalID: "1", Title: "a\x00b", URL: "https://example.com/a"}}, nil, nil
		}},
	)
	p, err := NewPoller(PollerOptions{Store: st, Redis: rdb, Prefix: prefix, Registry: reg,
		Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, tc := range []struct{ typ, logged string }{
		{"panics", "geheimes Detail"},
		{"badrow", "SQLSTATE"},
	} {
		t.Run(tc.typ, func(t *testing.T) {
			src := &domain.Source{Type: tc.typ, Name: tc.typ, Enabled: true, PollInterval: time.Hour}
			if err := st.CreateSource(ctx, src); err != nil {
				t.Fatal(err)
			}
			if _, err := p.PollNow(ctx, src.ID); err == nil {
				t.Fatal("expected an error")
			}
			got, err := st.GetSource(ctx, src.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.LastError != internalErrorText {
				t.Fatalf("last error = %q", got.LastError)
			}
			out := logs.String()
			if !strings.Contains(out, src.ID.String()) || !strings.Contains(out, tc.logged) {
				t.Fatalf("log lacks source id or details: %s", out)
			}
			if tc.typ == "panics" && !strings.Contains(out, "goroutine") {
				t.Fatalf("panic log lacks stack trace: %s", out)
			}
		})
	}
}

// syncBuffer is a bytes.Buffer safe for the concurrent writes of a logger.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestNewPollerReservesLockHeadroom(t *testing.T) {
	st := storetest.New(t)
	rdb, prefix := jobstest.Redis(t)
	p, err := NewPoller(PollerOptions{
		Store:       st,
		Redis:       rdb,
		Prefix:      prefix,
		LockTTL:     2 * time.Minute,
		PollTimeout: 2 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	if p.opts.PollTimeout >= p.opts.LockTTL {
		t.Fatalf("PollTimeout (%v) must be strictly less than LockTTL (%v)", p.opts.PollTimeout, p.opts.LockTTL)
	}
	if want := 90 * time.Second; p.opts.PollTimeout != want {
		t.Fatalf("PollTimeout = %v, want %v", p.opts.PollTimeout, want)
	}

	// Small LockTTL still leaves headroom.
	pSmall, err := NewPoller(PollerOptions{
		Store:       st,
		Redis:       rdb,
		Prefix:      prefix,
		LockTTL:     20 * time.Second,
		PollTimeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if pSmall.opts.PollTimeout >= pSmall.opts.LockTTL {
		t.Fatalf("small LockTTL: PollTimeout (%v) must be < LockTTL (%v)", pSmall.opts.PollTimeout, pSmall.opts.LockTTL)
	}
}

type lockCheckingIdeas struct {
	mu           sync.Mutex
	lockReleased bool
	deadlineOK   bool
	key          string
	check        func(key string) (int64, error)
}

func (l *lockCheckingIdeas) GenerateIdeas(ctx context.Context, _ domain.SourceItem) (*domain.LLMJob, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n, err := l.check(l.key)
	if err == nil && n == 0 {
		l.lockReleased = true
	}
	_, hasDeadline := ctx.Deadline()
	l.deadlineOK = hasDeadline
	return &domain.LLMJob{ID: uuid.New()}, nil
}

func TestPollerEnqueuesIdeasAfterLockReleaseWithTimeout(t *testing.T) {
	st := storetest.New(t)
	rdb, prefix := jobstest.Redis(t)
	ctx := context.Background()
	fs := newFeedServer(t, 1)
	src := &domain.Source{Type: TypeRSS, Name: "Blog", Config: cfgJSON(fs.srv.URL, `,"initialItems":5`),
		Enabled: true, PollInterval: time.Hour, AutoGenerateIdeas: true}
	if err := st.CreateSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	ideas := &lockCheckingIdeas{
		key: prefix + "source:lock:" + src.ID.String(),
		check: func(key string) (int64, error) {
			return rdb.Exists(context.Background(), key).Result()
		},
	}
	p, err := NewPoller(PollerOptions{Store: st, Redis: rdb, Prefix: prefix, Ideas: ideas})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.PollNow(ctx, src.ID); err != nil {
		t.Fatalf("PollNow: %v", err)
	}
	ideas.mu.Lock()
	defer ideas.mu.Unlock()
	if !ideas.lockReleased {
		t.Fatal("expected Redis lock to be released before enqueueIdeas runs")
	}
	if !ideas.deadlineOK {
		t.Fatal("expected enqueueIdeas context to have a bounded timeout")
	}
}
