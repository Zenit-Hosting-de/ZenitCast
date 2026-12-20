// Package router selects LLM adapters for a request according to the
// configured strategy (primary-fallback, round-robin, fan-out), skips
// paused and logged-out adapters, pauses adapters that hit a usage limit,
// retries transient failures with exponential backoff before moving to the
// next candidate and collects every call record.
package router

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

// Skip reasons.
const (
	SkipPaused       = "paused"
	SkipNotLoggedIn  = "not-logged-in"
	SkipNotInstalled = "not-installed"
	SkipUnavailable  = "unavailable"
)

// ErrNoCandidate means no adapter could be tried.
var ErrNoCandidate = errors.New("router: no adapter available")

// Candidate is one adapter of a plan. Err marks an adapter that could not
// be built (e.g. its preset does not resolve); it is skipped.
type Candidate struct {
	ID      string
	Adapter llm.Adapter
	Err     error
}

// Plan describes one routed request.
type Plan struct {
	Task       string
	Strategy   llm.Strategy
	Candidates []Candidate // configured order
	Retry      llm.RetryConfig
}

// Skip records a candidate that was not tried.
type Skip struct {
	Adapter string    `json:"adapter"`
	Reason  string    `json:"reason"`
	Until   time.Time `json:"until,omitzero"`
	Detail  string    `json:"detail,omitempty"`
}

// StateChange is an adapter state change caused by a call.
type StateChange struct {
	Adapter     string
	Health      domain.AdapterHealth
	PausedUntil time.Time
	Reason      string
}

// Answer is one successful adapter result.
type Answer struct {
	Adapter string
	Result  llm.Result
}

// Outcome is the result of Execute.
type Outcome struct {
	// Status is StatusSuccess when at least one answer was produced,
	// otherwise the status of the last call (StatusFailed if none ran).
	Status llm.Status
	// Adapter and Result are the first successful answer (or the last
	// failed result).
	Adapter string
	Result  llm.Result
	// Answers holds every successful answer (fan-out: possibly several).
	Answers []Answer
	Calls   []llm.CallRecord
	Skipped []Skip
	Changes []StateChange
	// ResumeAt is set when the request failed only because every
	// candidate is paused (skipped or newly limited): the earliest end of
	// those pauses. Callers may defer the job until then.
	ResumeAt time.Time
	Err      error
}

// Router executes plans. The zero value is not usable; set State.
type Router struct {
	State  State
	Runner llm.Runner
	// Sleep waits between retries (default: timer honouring ctx).
	Sleep  func(ctx context.Context, d time.Duration) error
	Now    func() time.Time
	Logger *slog.Logger
}

// New returns a Router with defaults.
func New(state State) *Router { return &Router{State: state} }

func (r *Router) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Router) log() *slog.Logger {
	if r.Logger != nil {
		return r.Logger
	}
	return slog.Default()
}

func (r *Router) sleep(ctx context.Context, d time.Duration) error {
	if r.Sleep != nil {
		return r.Sleep(ctx, d)
	}
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// candidateRun is the outcome of trying one candidate.
type candidateRun struct {
	id          string
	result      llm.Result
	calls       []llm.CallRecord
	changes     []StateChange
	pausedUntil time.Time // set when the candidate ended limited
}

// Execute runs the plan for req. req.Task defaults to plan.Task.
func (r *Router) Execute(ctx context.Context, p Plan, req llm.Request) Outcome {
	if req.Task == "" {
		req.Task = p.Task
	}
	if p.Retry.MaxAttempts < 1 {
		p.Retry.MaxAttempts = 1
	}
	order, err := r.order(ctx, p)
	var out Outcome
	if err != nil {
		r.log().Warn("round-robin counter unavailable, using configured order", "task", p.Task, "err", err)
	}
	type ready struct {
		c    Candidate
		prev domain.AdapterHealth
	}
	var runnable []ready
	for _, c := range order {
		skip, prev := r.check(ctx, c)
		if skip != nil {
			out.Skipped = append(out.Skipped, *skip)
			continue
		}
		runnable = append(runnable, ready{c: c, prev: prev})
	}

	var runs []candidateRun
	if p.Strategy == llm.StrategyFanOut {
		runs = make([]candidateRun, len(runnable))
		var wg sync.WaitGroup
		launched := 0
		for i, rc := range runnable {
			if ctx.Err() != nil {
				break
			}
			launched++
			wg.Add(1)
			go func() {
				defer wg.Done()
				runs[i] = r.runCandidate(ctx, rc.c, rc.prev, p.Retry, req)
			}()
		}
		wg.Wait()
		runs = runs[:launched]
	} else {
		for _, rc := range runnable {
			run := r.runCandidate(ctx, rc.c, rc.prev, p.Retry, req)
			runs = append(runs, run)
			if run.result.Status == llm.StatusSuccess || ctx.Err() != nil {
				break
			}
		}
	}

	for _, run := range runs {
		out.Calls = append(out.Calls, run.calls...)
		out.Changes = append(out.Changes, run.changes...)
		if run.result.Status == llm.StatusSuccess {
			out.Answers = append(out.Answers, Answer{Adapter: run.id, Result: run.result})
		}
	}
	if len(out.Answers) > 0 {
		out.Status = llm.StatusSuccess
		out.Adapter = out.Answers[0].Adapter
		out.Result = out.Answers[0].Result
		return out
	}

	out.Status = llm.StatusFailed
	if len(runs) > 0 {
		last := runs[len(runs)-1]
		out.Status, out.Adapter, out.Result = last.result.Status, last.id, last.result
	}
	// Only pauses stand in the way? Then the caller may wait for them.
	onlyPaused := len(order) > 0 && ctx.Err() == nil
	var resume time.Time
	consider := func(t time.Time) {
		if resume.IsZero() || t.Before(resume) {
			resume = t
		}
	}
	for _, s := range out.Skipped {
		if s.Reason != SkipPaused {
			onlyPaused = false
			continue
		}
		consider(s.Until)
	}
	for _, run := range runs {
		if run.pausedUntil.IsZero() {
			onlyPaused = false
			continue
		}
		consider(run.pausedUntil)
	}
	if onlyPaused && !resume.IsZero() {
		out.ResumeAt = resume
	}
	out.Err = summarize(out, runs)
	return out
}

// order applies the strategy's start rotation.
func (r *Router) order(ctx context.Context, p Plan) ([]Candidate, error) {
	cs := append([]Candidate(nil), p.Candidates...)
	if p.Strategy != llm.StrategyRoundRobin || len(cs) < 2 || r.State == nil {
		return cs, nil
	}
	n, err := r.State.NextRoundRobin(ctx, p.Task)
	if err != nil {
		return cs, err
	}
	start := int((n - 1) % int64(len(cs)))
	if start < 0 {
		start += len(cs)
	}
	return append(cs[start:], cs[:start]...), nil
}

// check decides whether a candidate is skipped.
func (r *Router) check(ctx context.Context, c Candidate) (*Skip, domain.AdapterHealth) {
	if c.Err != nil || c.Adapter == nil {
		detail := "adapter missing"
		if c.Err != nil {
			detail = c.Err.Error()
		}
		return &Skip{Adapter: c.ID, Reason: SkipUnavailable, Detail: detail}, ""
	}
	if r.State == nil {
		return nil, ""
	}
	until, err := r.State.PausedUntil(ctx, c.ID)
	if err != nil {
		r.log().Warn("pause state unavailable", "adapter", c.ID, "err", err)
	} else if until.After(r.now()) {
		return &Skip{Adapter: c.ID, Reason: SkipPaused, Until: until}, domain.HealthPaused
	}
	h, err := r.State.Health(ctx, c.ID)
	if err != nil {
		r.log().Warn("health state unavailable", "adapter", c.ID, "err", err)
	}
	switch h {
	case domain.HealthNotLoggedIn:
		return &Skip{Adapter: c.ID, Reason: SkipNotLoggedIn}, h
	case domain.HealthNotInstalled:
		return &Skip{Adapter: c.ID, Reason: SkipNotInstalled}, h
	}
	return nil, h
}

// runCandidate calls one adapter with retries on transient failures.
func (r *Router) runCandidate(ctx context.Context, c Candidate, prev domain.AdapterHealth, retry llm.RetryConfig, req llm.Request) candidateRun {
	run := candidateRun{id: c.ID}
	for attempt := 1; ; attempt++ {
		req.Attempt = attempt
		res, recs := r.Runner.Run(ctx, c.Adapter, req)
		run.result = res
		run.calls = append(run.calls, recs...)
		switch {
		case res.Status == llm.StatusSuccess:
			if prev != "" && prev != domain.HealthUp {
				r.setHealth(ctx, c.ID, domain.HealthUp)
				run.changes = append(run.changes, StateChange{Adapter: c.ID, Health: domain.HealthUp})
			}
			return run
		case res.Status == llm.StatusLimitReached:
			until := res.PausedUntil
			if !until.After(r.now()) {
				until = r.now().Add(llm.DefaultPause)
			}
			reason := "usage limit"
			if res.Err != nil {
				reason = truncate(res.Err.Error(), 200)
			}
			if r.State != nil {
				if err := r.State.Pause(ctx, c.ID, until, reason); err != nil {
					r.log().Warn("pause adapter", "adapter", c.ID, "err", err)
				}
			}
			run.pausedUntil = until
			run.changes = append(run.changes, StateChange{Adapter: c.ID, Health: domain.HealthPaused, PausedUntil: until, Reason: reason})
			return run
		case res.Status == llm.StatusAuthError:
			r.setHealth(ctx, c.ID, domain.HealthNotLoggedIn)
			run.changes = append(run.changes, StateChange{Adapter: c.ID, Health: domain.HealthNotLoggedIn, Reason: errText(res)})
			return run
		case errors.Is(res.Err, llm.ErrNotInstalled):
			r.setHealth(ctx, c.ID, domain.HealthNotInstalled)
			run.changes = append(run.changes, StateChange{Adapter: c.ID, Health: domain.HealthNotInstalled, Reason: errText(res)})
			return run
		case res.Status.Transient() && attempt < retry.MaxAttempts && ctx.Err() == nil:
			d := retry.Backoff(attempt)
			r.log().Info("transient llm failure, retrying", "adapter", c.ID, "task", req.Task,
				"attempt", attempt, "status", res.Status, "backoff", d)
			if err := r.sleep(ctx, d); err != nil {
				return run
			}
		default:
			return run
		}
	}
}

func (r *Router) setHealth(ctx context.Context, id string, h domain.AdapterHealth) {
	if r.State == nil {
		return
	}
	if err := r.State.SetHealth(ctx, id, h); err != nil {
		r.log().Warn("set adapter health", "adapter", id, "err", err)
	}
}

func errText(res llm.Result) string {
	if res.Err != nil {
		return truncate(res.Err.Error(), 200)
	}
	return string(res.Status)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func summarize(out Outcome, runs []candidateRun) error {
	var parts []string
	for _, s := range out.Skipped {
		p := s.Adapter + ": übersprungen (" + s.Reason
		if !s.Until.IsZero() {
			p += " bis " + s.Until.UTC().Format(time.RFC3339)
		}
		if s.Detail != "" {
			p += ", " + s.Detail
		}
		parts = append(parts, p+")")
	}
	for _, run := range runs {
		p := run.id + ": " + string(run.result.Status)
		if run.result.Err != nil {
			p += " (" + truncate(run.result.Err.Error(), 300) + ")"
		}
		parts = append(parts, p)
	}
	if len(runs) == 0 {
		if len(parts) == 0 {
			return ErrNoCandidate
		}
		return fmt.Errorf("%w: %s", ErrNoCandidate, strings.Join(parts, "; "))
	}
	return fmt.Errorf("kein Adapter hat eine gültige Antwort geliefert: %s", strings.Join(parts, "; "))
}
