package source

import (
	"context"
	"errors"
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
