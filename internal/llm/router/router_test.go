package router

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs/jobstest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

// scripted is a fake adapter returning a scripted sequence of statuses
// (the last one repeats).
type scripted struct {
	id    string
	mu    sync.Mutex
	steps []llm.Result
	calls int
}

func (s *scripted) ID() string { return s.id }
func (s *scripted) Health(context.Context) llm.Health {
	return llm.Health{Status: domain.HealthUp}
}
func (s *scripted) Generate(_ context.Context, req llm.Request) llm.Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := min(s.calls, len(s.steps)-1)
	s.calls++
	r := s.steps[i]
	if r.Status == llm.StatusSuccess && r.Text == "" {
		r.Text = s.id
	}
	return r
}
func (s *scripted) n() int { s.mu.Lock(); defer s.mu.Unlock(); return s.calls }

func ok() llm.Result                 { return llm.Result{Status: llm.StatusSuccess} }
func status(s llm.Status) llm.Result { return llm.Result{Status: s, Err: errors.New(string(s))} }

func newRouter(t *testing.T) (*Router, *RedisState, *[]time.Duration) {
	rdb, prefix := jobstest.Redis(t)
	st := NewRedisState(rdb, prefix)
	var mu sync.Mutex
	sleeps := &[]time.Duration{}
	r := New(st)
	r.Sleep = func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		*sleeps = append(*sleeps, d)
		mu.Unlock()
		return ctx.Err()
	}
	return r, st, sleeps
}

func plan(strategy llm.Strategy, as ...llm.Adapter) Plan {
	p := Plan{Task: "drafts", Strategy: strategy, Retry: llm.RetryConfig{MaxAttempts: 3, InitialBackoffSeconds: 10, Multiplier: 3, MaxBackoffSeconds: 300}}
	for _, a := range as {
		p.Candidates = append(p.Candidates, Candidate{ID: a.ID(), Adapter: a})
	}
	return p
}

func TestFallbackOnLimitWithFakeCLI(t *testing.T) {
	r, st, _ := newRouter(t)
	dataDir := t.TempDir()
	jobstest.InstallFakeCLI(t, dataDir, "fakecli")
	reset := time.Now().Add(2 * time.Hour).Unix()
	mk := func(id string, env map[string]string) llm.Adapter {
		p := llm.Preset{
			ID: id, DisplayName: id,
			Invoke: llm.InvokeSpec{Command: "fakecli", PromptVia: llm.PromptViaStdin, Parser: llm.ParserPlainText},
			LimitDetection: llm.LimitDetection{
				Patterns: []string{"usage limit reached"}, ResetTimePattern: `\|(\d{10,13})`, DefaultPauseMinutes: 30,
			},
			AuthErrorPatterns: []string{"invalid api key"},
		}
		a, err := llm.NewCLIAdapter(p, llm.CLIOptions{DataDir: dataDir, SandboxRoot: t.TempDir(), Timeout: 20 * time.Second, Env: env})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	limited := mk("first", map[string]string{"FAKECLI_MODE": "limit", "FAKECLI_RESET": strconv.FormatInt(reset, 10)})
	good := mk("second", map[string]string{"FAKECLI_MODE": "text", "FAKECLI_OUTPUT": `{"text":"hallo"}`})
	ctx := context.Background()
	out := r.Execute(ctx, plan(llm.StrategyPrimaryFallback, limited, good), llm.Request{Prompt: "p", ExpectJSON: true})
	if out.Status != llm.StatusSuccess || out.Adapter != "second" {
		t.Fatalf("outcome = %s/%s err=%v", out.Status, out.Adapter, out.Err)
	}
	if string(out.Result.JSON) != `{"text":"hallo"}` {
		t.Fatalf("json = %s", out.Result.JSON)
	}
	if len(out.Calls) != 2 || out.Calls[0].Status != llm.StatusLimitReached || out.Calls[1].Status != llm.StatusSuccess {
		t.Fatalf("calls = %+v", out.Calls)
	}
	until, err := st.PausedUntil(ctx, "first")
	if err != nil || until.Unix() != reset {
		t.Fatalf("paused until %v (%v), want %d", until, err, reset)
	}
	if len(out.Changes) != 1 || out.Changes[0].Health != domain.HealthPaused {
		t.Fatalf("changes = %+v", out.Changes)
	}
	// Second request skips the paused adapter entirely.
	out = r.Execute(ctx, plan(llm.StrategyPrimaryFallback, limited, good), llm.Request{Prompt: "p"})
	if out.Adapter != "second" || len(out.Calls) != 1 || len(out.Skipped) != 1 || out.Skipped[0].Reason != SkipPaused {
		t.Fatalf("second outcome: %+v", out)
	}
}

func TestPauseExpiry(t *testing.T) {
	r, st, _ := newRouter(t)
	ctx := context.Background()
	a := &scripted{id: "a", steps: []llm.Result{ok()}}
	b := &scripted{id: "b", steps: []llm.Result{ok()}}
	if err := st.Pause(ctx, "a", time.Now().Add(1200*time.Millisecond), "test"); err != nil {
		t.Fatal(err)
	}
	if out := r.Execute(ctx, plan(llm.StrategyPrimaryFallback, a, b), llm.Request{}); out.Adapter != "b" {
		t.Fatalf("while paused: %s", out.Adapter)
	}
	time.Sleep(1500 * time.Millisecond)
	if out := r.Execute(ctx, plan(llm.StrategyPrimaryFallback, a, b), llm.Request{}); out.Adapter != "a" {
		t.Fatalf("after pause: %s", out.Adapter)
	}
}

func TestRoundRobinDistribution(t *testing.T) {
	r, _, _ := newRouter(t)
	as := []*scripted{{id: "a", steps: []llm.Result{ok()}}, {id: "b", steps: []llm.Result{ok()}}, {id: "c", steps: []llm.Result{ok()}}}
	count := map[string]int{}
	for range 9 {
		out := r.Execute(context.Background(), plan(llm.StrategyRoundRobin, as[0], as[1], as[2]), llm.Request{})
		count[out.Adapter]++
	}
	for _, a := range as {
		if count[a.id] != 3 {
			t.Fatalf("distribution = %v", count)
		}
	}
	// A failing start adapter falls back to the rest of the list.
	bad := &scripted{id: "bad", steps: []llm.Result{status(llm.StatusInvalidOutput)}}
	good := &scripted{id: "good", steps: []llm.Result{ok()}}
	for range 4 {
		out := r.Execute(context.Background(), plan(llm.StrategyRoundRobin, bad, good), llm.Request{})
		if out.Adapter != "good" {
			t.Fatalf("fallback failed: %+v", out)
		}
	}
	if bad.n() != 4 { // start adapter every second time, plus one correction each
		t.Fatalf("bad called %d times, want 4", bad.n())
	}
}

func TestFanOut(t *testing.T) {
	r, _, _ := newRouter(t)
	a := &scripted{id: "a", steps: []llm.Result{ok()}}
	b := &scripted{id: "b", steps: []llm.Result{status(llm.StatusAuthError)}}
	c := &scripted{id: "c", steps: []llm.Result{ok()}}
	out := r.Execute(context.Background(), plan(llm.StrategyFanOut, a, b, c), llm.Request{})
	if out.Status != llm.StatusSuccess || len(out.Answers) != 2 || out.Answers[0].Adapter != "a" || out.Answers[1].Adapter != "c" {
		t.Fatalf("answers = %+v", out.Answers)
	}
	if len(out.Calls) != 3 {
		t.Fatalf("calls = %d", len(out.Calls))
	}
	// b is now marked as logged out and skipped next time.
	out = r.Execute(context.Background(), plan(llm.StrategyFanOut, a, b, c), llm.Request{})
	if len(out.Skipped) != 1 || out.Skipped[0].Reason != SkipNotLoggedIn || b.n() != 1 {
		t.Fatalf("skipped = %+v, b calls %d", out.Skipped, b.n())
	}
}

func TestRetryWithBackoff(t *testing.T) {
	r, _, sleeps := newRouter(t)
	a := &scripted{id: "a", steps: []llm.Result{status(llm.StatusTimeout), status(llm.StatusFailed), ok()}}
	out := r.Execute(context.Background(), plan(llm.StrategyPrimaryFallback, a), llm.Request{})
	if out.Status != llm.StatusSuccess || a.n() != 3 {
		t.Fatalf("status %s after %d calls", out.Status, a.n())
	}
	if len(*sleeps) != 2 || (*sleeps)[0] != 10*time.Second || (*sleeps)[1] != 30*time.Second {
		t.Fatalf("backoffs = %v", *sleeps)
	}
	for i, c := range out.Calls {
		if c.Attempt != i+1 {
			t.Fatalf("call %d attempt %d", i, c.Attempt)
		}
	}

	// Exhausted retries move on to the next candidate.
	*sleeps = nil
	failing := &scripted{id: "f", steps: []llm.Result{status(llm.StatusFailed)}}
	next := &scripted{id: "n", steps: []llm.Result{ok()}}
	out = r.Execute(context.Background(), plan(llm.StrategyPrimaryFallback, failing, next), llm.Request{})
	if out.Adapter != "n" || failing.n() != 3 || len(*sleeps) != 2 {
		t.Fatalf("adapter %s, failing calls %d, sleeps %v", out.Adapter, failing.n(), *sleeps)
	}
}

func TestAllPausedReturnsResumeAt(t *testing.T) {
	r, st, _ := newRouter(t)
	ctx := context.Background()
	soon := time.Now().Add(10 * time.Minute).Truncate(time.Second)
	if err := st.Pause(ctx, "a", soon, "limit"); err != nil {
		t.Fatal(err)
	}
	b := &scripted{id: "b", steps: []llm.Result{{Status: llm.StatusLimitReached, PausedUntil: soon.Add(time.Hour)}}}
	a := &scripted{id: "a", steps: []llm.Result{ok()}}
	out := r.Execute(ctx, plan(llm.StrategyPrimaryFallback, a, b), llm.Request{})
	if out.Status == llm.StatusSuccess || !out.ResumeAt.Equal(soon) {
		t.Fatalf("status %s resumeAt %v want %v", out.Status, out.ResumeAt, soon)
	}
	// A hard failure means no resume.
	c := &scripted{id: "c", steps: []llm.Result{status(llm.StatusInvalidOutput)}}
	out = r.Execute(ctx, plan(llm.StrategyPrimaryFallback, a, c), llm.Request{})
	if !out.ResumeAt.IsZero() || out.Err == nil {
		t.Fatalf("unexpected resume %v / err %v", out.ResumeAt, out.Err)
	}
}

func TestUnavailableCandidate(t *testing.T) {
	r, _, _ := newRouter(t)
	out := r.Execute(context.Background(), Plan{Task: "x", Strategy: llm.StrategyPrimaryFallback,
		Candidates: []Candidate{{ID: "broken", Err: errors.New("unknown preset")}}}, llm.Request{})
	if !errors.Is(out.Err, ErrNoCandidate) || len(out.Skipped) != 1 {
		t.Fatalf("err = %v skipped %+v", out.Err, out.Skipped)
	}
}
