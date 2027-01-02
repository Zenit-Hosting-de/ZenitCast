package autopilot

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

type memRunStore struct {
	mu   sync.Mutex
	runs []domain.AutopilotRun
}

func (m *memRunStore) CreateAutopilotRun(_ context.Context, run *domain.AutopilotRun) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runs = append(m.runs, cloneRun(*run))
	return nil
}

func (m *memRunStore) UpdateAutopilotRun(_ context.Context, run *domain.AutopilotRun) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.runs {
		if m.runs[i].ID == run.ID {
			m.runs[i] = cloneRun(*run)
			return nil
		}
	}
	return errors.New("run not found")
}

func (m *memRunStore) ListAutopilotRuns(_ context.Context, limit int) ([]domain.AutopilotRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]domain.AutopilotRun, 0, len(m.runs))
	for i := len(m.runs) - 1; i >= 0; i-- {
		out = append(out, cloneRun(m.runs[i]))
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (m *memRunStore) LatestAutopilotRun(_ context.Context) (*domain.AutopilotRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.runs) == 0 {
		return nil, nil
	}
	r := cloneRun(m.runs[len(m.runs)-1])
	return &r, nil
}

func (m *memRunStore) HasScheduledAutopilotRunOnDate(_ context.Context, runDate string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.runs {
		if r.RunDate == runDate && r.Trigger == domain.AutopilotTriggerSchedule &&
			(r.Status == domain.AutopilotRunRunning || r.Status == domain.AutopilotRunCompleted) {
			return true, nil
		}
	}
	return false, nil
}

func (m *memRunStore) CountCompletedAutopilotRunsOnDate(_ context.Context, runDate string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, r := range m.runs {
		if r.RunDate == runDate && r.Status == domain.AutopilotRunCompleted {
			count++
		}
	}
	return count, nil
}

func (m *memRunStore) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.runs)
}

func cloneRun(r domain.AutopilotRun) domain.AutopilotRun {
	if r.DraftIDs != nil {
		r.DraftIDs = slices.Clone(r.DraftIDs)
	}
	if r.MediaAssetIDs != nil {
		r.MediaAssetIDs = slices.Clone(r.MediaAssetIDs)
	}
	if r.IdeaID != nil {
		id := *r.IdeaID
		r.IdeaID = &id
	}
	if r.PostID != nil {
		id := *r.PostID
		r.PostID = &id
	}
	if r.FinishedAt != nil {
		t := *r.FinishedAt
		r.FinishedAt = &t
	}
	return r
}

type fakeInsights struct {
	report     domain.PostInsightsReport
	err        error
	windowSeen int
	hook       func(ctx context.Context)
}

func (f *fakeInsights) Report(ctx context.Context, windowDays int, _ string, _ int) (domain.PostInsightsReport, error) {
	f.windowSeen = windowDays
	if f.hook != nil {
		f.hook(ctx)
	}
	return f.report, f.err
}

type fakePlanner struct {
	mu      sync.Mutex
	calls   int
	lastReq PlanRequest
	result  PlanResult
	err     error
	hook    func(ctx context.Context)
}

func (f *fakePlanner) PlanDailyPost(ctx context.Context, req PlanRequest) (PlanResult, error) {
	f.mu.Lock()
	f.calls++
	f.lastReq = req
	hook := f.hook
	res := f.result
	err := f.err
	f.mu.Unlock()
	if hook != nil {
		hook(ctx)
	}
	return res, err
}

func (f *fakePlanner) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeMedia struct {
	mu            sync.Mutex
	calls         int
	lastKind      domain.MediaKind
	lastWithAudio bool
	assets        []uuid.UUID
	err           error
	hook          func(ctx context.Context, draftID uuid.UUID)
}

func (f *fakeMedia) AttachDailyMedia(ctx context.Context, draftID uuid.UUID, kind domain.MediaKind, includeAudio bool, _ string) ([]uuid.UUID, error) {
	f.mu.Lock()
	f.calls++
	f.lastKind = kind
	f.lastWithAudio = includeAudio
	hook := f.hook
	err := f.err
	assets := slices.Clone(f.assets)
	f.mu.Unlock()
	if hook != nil {
		hook(ctx, draftID)
	}
	if err != nil {
		return nil, err
	}
	return assets, nil
}

type fakeScheduler struct {
	mu           sync.Mutex
	calls        int
	lastApprove  bool
	lastSchedule bool
	err          error
	hook         func(ctx context.Context, draftID uuid.UUID)
}

func (f *fakeScheduler) ApproveAndSchedule(ctx context.Context, draftID uuid.UUID, autoApprove, autoSchedule bool, _ string) error {
	f.mu.Lock()
	f.calls++
	f.lastApprove = autoApprove
	f.lastSchedule = autoSchedule
	hook := f.hook
	err := f.err
	f.mu.Unlock()
	if hook != nil {
		hook(ctx, draftID)
	}
	return err
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func mustBerlin(t *testing.T, year int, month time.Month, day, hour, min int) time.Time {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatalf("load Europe/Berlin: %v", err)
	}
	return time.Date(year, month, day, hour, min, 0, 0, loc)
}

func TestDailyScheduleIdempotent(t *testing.T) {
	now := mustBerlin(t, 2026, time.December, 18, 9, 5)
	store := &memRunStore{}
	draftID := uuid.New()
	planner := &fakePlanner{
		result: PlanResult{
			IdeaID:   uuid.New(),
			PostID:   uuid.New(),
			DraftIDs: []uuid.UUID{draftID},
			Summary:  "Tagesbeitrag geplant",
		},
	}

	svc := New(Options{
		Config: func() Config {
			return Config{
				Enabled:        true,
				DailyTime:      "09:00",
				Timezone:       "Europe/Berlin",
				LookbackDays:   60,
				MaxPostsPerDay: 1,
			}
		},
		Store:   store,
		Planner: planner,
		Logger:  discardLogger(),
		Now:     func() time.Time { return now },
		Tick:    10 * time.Millisecond,
	})

	if err := svc.tickOnce(context.Background()); err != nil {
		t.Fatalf("first tick failed: %v", err)
	}
	if err := svc.tickOnce(context.Background()); err != nil {
		t.Fatalf("second tick failed: %v", err)
	}

	if got := planner.callCount(); got != 1 {
		t.Fatalf("expected 1 planner call, got %d", got)
	}
	if got := store.count(); got != 1 {
		t.Fatalf("expected 1 stored run, got %d", got)
	}

	latest, _ := store.LatestAutopilotRun(context.Background())
	if latest == nil {
		t.Fatal("expected latest run to be persisted")
	}
	if latest.RunDate != "2026-12-18" {
		t.Fatalf("expected runDate 2026-12-18, got %q", latest.RunDate)
	}
	if latest.Trigger != domain.AutopilotTriggerSchedule {
		t.Fatalf("expected trigger schedule, got %q", latest.Trigger)
	}
	if latest.Status != domain.AutopilotRunCompleted {
		t.Fatalf("expected status completed, got %q", latest.Status)
	}
	if latest.FinishedAt == nil {
		t.Fatal("expected FinishedAt to be set")
	}

	// Next day should trigger a second scheduled run.
	now = mustBerlin(t, 2026, time.December, 19, 9, 0)
	if err := svc.tickOnce(context.Background()); err != nil {
		t.Fatalf("next-day tick failed: %v", err)
	}
	if got := planner.callCount(); got != 2 {
		t.Fatalf("expected 2 planner calls after next day, got %d", got)
	}
}

type conflictRunStore struct {
	memRunStore
}

func (c *conflictRunStore) CreateAutopilotRun(context.Context, *domain.AutopilotRun) error {
	return store.ErrConflict
}

func TestScheduledTickHandlesConflictGracefully(t *testing.T) {
	now := mustBerlin(t, 2026, time.December, 31, 10, 0)
	rs := &conflictRunStore{}
	planner := &fakePlanner{}

	svc := New(Options{
		Config: func() Config {
			return Config{
				Enabled:        true,
				DailyTime:      "09:00",
				Timezone:       "Europe/Berlin",
				LookbackDays:   60,
				MaxPostsPerDay: 2,
			}
		},
		Store:   rs,
		Planner: planner,
		Logger:  discardLogger(),
		Now:     func() time.Time { return now },
	})

	if err := svc.tickOnce(context.Background()); err != nil {
		t.Fatalf("tickOnce on ErrConflict = %v, want nil (no spam warning)", err)
	}
	if got := planner.callCount(); got != 0 {
		t.Fatalf("planner called %d times on ErrConflict, want 0", got)
	}
}

func TestDisabledSkipsSchedule(t *testing.T) {
	now := mustBerlin(t, 2026, time.December, 18, 12, 0)
	store := &memRunStore{}
	planner := &fakePlanner{}

	svc := New(Options{
		Config: func() Config {
			return Config{
				Enabled:   false,
				DailyTime: "09:00",
				Timezone:  "Europe/Berlin",
			}
		},
		Store:   store,
		Planner: planner,
		Logger:  discardLogger(),
		Now:     func() time.Time { return now },
	})

	if err := svc.tickOnce(context.Background()); err != nil {
		t.Fatalf("tickOnce failed: %v", err)
	}
	if got := planner.callCount(); got != 0 {
		t.Fatalf("expected 0 planner calls when disabled, got %d", got)
	}
	if got := store.count(); got != 0 {
		t.Fatalf("expected 0 stored runs when disabled, got %d", got)
	}
}

func TestManualRunSelectsBestMediaFromInsights(t *testing.T) {
	now := mustBerlin(t, 2026, time.December, 18, 11, 0)
	store := &memRunStore{}
	draftID := uuid.New()
	assetID := uuid.New()
	insights := &fakeInsights{
		report: domain.PostInsightsReport{
			WindowDays: 60,
			TotalPosts: 10,
			ByMediaKind: []domain.MediaKindPerformance{
				{MediaKind: "image", Posts: 4, AvgScore: 42.5},
				{MediaKind: "video", Posts: 4, AvgScore: 95.0},
				{MediaKind: "text-only", Posts: 2, AvgScore: 15.0},
			},
		},
	}
	planner := &fakePlanner{
		result: PlanResult{
			IdeaID:   uuid.New(),
			PostID:   uuid.New(),
			DraftIDs: []uuid.UUID{draftID},
		},
	}
	media := &fakeMedia{assets: []uuid.UUID{assetID}}

	svc := New(Options{
		Config: func() Config {
			return Config{
				Enabled:            true,
				LookbackDays:       60,
				PreferredMediaKind: "auto",
				IncludeAudio:       false,
				TargetPlatforms:    []string{"mastodon", "bluesky"},
			}
		},
		Store:    store,
		Insights: insights,
		Planner:  planner,
		Media:    media,
		Logger:   discardLogger(),
		Now:      func() time.Time { return now },
	})

	run, err := svc.RunNow(context.Background(), RunRequest{TopicHint: "Release Notes"}, "admin")
	if err != nil {
		t.Fatalf("RunNow failed: %v", err)
	}
	if run.Status != domain.AutopilotRunCompleted {
		t.Fatalf("expected completed, got %q", run.Status)
	}
	if run.Trigger != domain.AutopilotTriggerManual {
		t.Fatalf("expected manual trigger, got %q", run.Trigger)
	}
	if run.SelectedMediaKind != "video" {
		t.Fatalf("expected SelectedMediaKind video, got %q", run.SelectedMediaKind)
	}
	if insights.windowSeen != 60 {
		t.Fatalf("expected lookback 60, got %d", insights.windowSeen)
	}
	if media.lastKind != domain.MediaKindVideo {
		t.Fatalf("expected media kind video, got %q", media.lastKind)
	}
	if media.lastWithAudio {
		t.Fatal("expected includeAudio to default to false")
	}
	if len(run.MediaAssetIDs) != 1 || run.MediaAssetIDs[0] != assetID {
		t.Fatalf("expected media asset %s, got %v", assetID, run.MediaAssetIDs)
	}
	if planner.lastReq.TopicHint != "Release Notes" {
		t.Fatalf("expected topic hint Release Notes, got %q", planner.lastReq.TopicHint)
	}
	if !slices.Equal(planner.lastReq.Platforms, []string{"mastodon", "bluesky"}) {
		t.Fatalf("unexpected platforms: %v", planner.lastReq.Platforms)
	}
}

func TestAutoApproveFalseStaysInReview(t *testing.T) {
	store := &memRunStore{}
	scheduler := &fakeScheduler{}
	planner := &fakePlanner{
		result: PlanResult{
			IdeaID:   uuid.New(),
			PostID:   uuid.New(),
			DraftIDs: []uuid.UUID{uuid.New()},
		},
	}

	svc := New(Options{
		Config: func() Config {
			return Config{
				AutoApprove:  false,
				AutoSchedule: false,
			}
		},
		Store:     store,
		Planner:   planner,
		Scheduler: scheduler,
		Logger:    discardLogger(),
	})

	run, err := svc.RunNow(context.Background(), RunRequest{}, "reviewer")
	if err != nil {
		t.Fatalf("RunNow failed: %v", err)
	}
	if run.Status != domain.AutopilotRunCompleted {
		t.Fatalf("expected completed, got %q", run.Status)
	}
	if scheduler.calls != 0 {
		t.Fatalf("expected scheduler not to be called when AutoApprove and AutoSchedule are false, got %d calls", scheduler.calls)
	}
}

func TestFailureRecordedCleanly(t *testing.T) {
	store := &memRunStore{}
	wantErr := errors.New("llm quota exceeded")
	planner := &fakePlanner{err: wantErr}

	svc := New(Options{
		Config: func() Config {
			return Config{LookbackDays: 30}
		},
		Store:   store,
		Planner: planner,
		Logger:  discardLogger(),
	})

	run, err := svc.RunNow(context.Background(), RunRequest{}, "admin")
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected error %v, got %v", wantErr, err)
	}
	if run.Status != domain.AutopilotRunFailed {
		t.Fatalf("expected failed status, got %q", run.Status)
	}
	if !strings.Contains(run.Error, "llm quota exceeded") {
		t.Fatalf("expected error text to contain llm quota exceeded, got %q", run.Error)
	}

	persisted, _ := store.LatestAutopilotRun(context.Background())
	if persisted == nil {
		t.Fatal("expected failed run to be persisted")
	}
	if persisted.Status != domain.AutopilotRunFailed {
		t.Fatalf("expected persisted status failed, got %q", persisted.Status)
	}
	if persisted.FinishedAt == nil {
		t.Fatal("expected persisted FinishedAt to be set")
	}
}

func TestMediaFailureDoesNotFailTextDraft(t *testing.T) {
	store := &memRunStore{}
	draftID := uuid.New()
	planner := &fakePlanner{
		result: PlanResult{
			IdeaID:   uuid.New(),
			PostID:   uuid.New(),
			DraftIDs: []uuid.UUID{draftID},
			Summary:  "Textentwurf bereit",
		},
	}
	media := &fakeMedia{err: errors.New("provider timeout")}

	svc := New(Options{
		Config: func() Config {
			return Config{PreferredMediaKind: "image"}
		},
		Store:   store,
		Planner: planner,
		Media:   media,
		Logger:  discardLogger(),
	})

	run, err := svc.RunNow(context.Background(), RunRequest{}, "editor")
	if err != nil {
		t.Fatalf("expected nil error when only media fails, got %v", err)
	}
	if run.Status != domain.AutopilotRunCompleted {
		t.Fatalf("expected completed status, got %q", run.Status)
	}
	if len(run.DraftIDs) != 1 || run.DraftIDs[0] != draftID {
		t.Fatalf("expected draft %s to be preserved, got %v", draftID, run.DraftIDs)
	}
	if len(run.MediaAssetIDs) != 0 {
		t.Fatalf("expected no media assets on failure, got %v", run.MediaAssetIDs)
	}
	if !strings.Contains(run.Summary, "provider timeout") {
		t.Fatalf("expected media failure note in summary, got %q", run.Summary)
	}
}

func TestStatusNextRunCalculation(t *testing.T) {
	store := &memRunStore{}
	enabled := true
	now := mustBerlin(t, 2026, time.December, 18, 8, 30)

	svc := New(Options{
		Config: func() Config {
			return Config{
				Enabled:        enabled,
				DailyTime:      "09:00",
				Timezone:       "Europe/Berlin",
				LookbackDays:   60,
				MaxPostsPerDay: 1,
			}
		},
		Store:  store,
		Logger: discardLogger(),
		Now:    func() time.Time { return now },
	})

	// Before DailyTime -> today at 09:00 Europe/Berlin.
	st, err := svc.Status(context.Background())
	if err != nil {
		t.Fatalf("Status before DailyTime failed: %v", err)
	}
	wantBefore := mustBerlin(t, 2026, time.December, 18, 9, 0)
	if st.NextRunAt == nil || !st.NextRunAt.Equal(wantBefore) {
		t.Fatalf("expected NextRunAt %v, got %v", wantBefore, st.NextRunAt)
	}

	// At/after DailyTime -> tomorrow at 09:00 Europe/Berlin.
	now = mustBerlin(t, 2026, time.December, 18, 9, 0)
	st, err = svc.Status(context.Background())
	if err != nil {
		t.Fatalf("Status after DailyTime failed: %v", err)
	}
	wantAfter := mustBerlin(t, 2026, time.December, 19, 9, 0)
	if st.NextRunAt == nil || !st.NextRunAt.Equal(wantAfter) {
		t.Fatalf("expected NextRunAt %v, got %v", wantAfter, st.NextRunAt)
	}

	// Disabled -> NextRunAt is nil.
	enabled = false
	st, err = svc.Status(context.Background())
	if err != nil {
		t.Fatalf("Status when disabled failed: %v", err)
	}
	if st.NextRunAt != nil {
		t.Fatalf("expected nil NextRunAt when disabled, got %v", st.NextRunAt)
	}
}

func TestManualRunAlreadyRunning(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	planner := &fakePlanner{
		hook: func(context.Context) {
			close(started)
			<-release
		},
		result: PlanResult{DraftIDs: []uuid.UUID{uuid.New()}},
	}

	svc := New(Options{
		Config:  func() Config { return Config{} },
		Planner: planner,
		Logger:  discardLogger(),
	})

	done := make(chan error, 1)
	go func() {
		_, err := svc.RunNow(context.Background(), RunRequest{}, "first")
		done <- err
	}()

	<-started
	_, err := svc.RunNow(context.Background(), RunRequest{}, "second")
	if !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("expected ErrAlreadyRunning, got %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("first RunNow failed: %v", err)
	}
}

func TestManualRunDailyCapAndForce(t *testing.T) {
	now := mustBerlin(t, 2026, time.December, 18, 10, 0)
	store := &memRunStore{}
	planner := &fakePlanner{result: PlanResult{DraftIDs: []uuid.UUID{uuid.New()}}}

	svc := New(Options{
		Config: func() Config {
			return Config{MaxPostsPerDay: 1, Timezone: "Europe/Berlin"}
		},
		Store:   store,
		Planner: planner,
		Logger:  discardLogger(),
		Now:     func() time.Time { return now },
	})

	first, err := svc.RunNow(context.Background(), RunRequest{}, "admin")
	if err != nil || first.Status != domain.AutopilotRunCompleted {
		t.Fatalf("expected first run completed, got %q err=%v", first.Status, err)
	}

	skipped, err := svc.RunNow(context.Background(), RunRequest{}, "admin")
	if err != nil {
		t.Fatalf("second RunNow failed: %v", err)
	}
	if skipped.Status != domain.AutopilotRunSkipped {
		t.Fatalf("expected second run skipped, got %q", skipped.Status)
	}

	forced, err := svc.RunNow(context.Background(), RunRequest{Force: true}, "admin")
	if err != nil {
		t.Fatalf("forced RunNow failed: %v", err)
	}
	if forced.Status != domain.AutopilotRunCompleted {
		t.Fatalf("expected forced run completed, got %q", forced.Status)
	}
	if got := planner.callCount(); got != 2 {
		t.Fatalf("expected 2 planner calls, got %d", got)
	}
}

func TestSelectBestMediaKind(t *testing.T) {
	cases := []struct {
		name      string
		report    domain.PostInsightsReport
		preferred string
		want      string
	}{
		{
			name:      "explicit none",
			preferred: "none",
			want:      "none",
		},
		{
			name:      "explicit audio",
			preferred: "AUDIO",
			want:      "audio",
		},
		{
			name:      "no data defaults to image",
			preferred: "auto",
			want:      "image",
		},
		{
			name: "fewer than 2 total posts defaults to image",
			report: domain.PostInsightsReport{
				ByMediaKind: []domain.MediaKindPerformance{
					{MediaKind: "video", Posts: 1, AvgScore: 99},
				},
			},
			preferred: "auto",
			want:      "image",
		},
		{
			name: "mux maps to video",
			report: domain.PostInsightsReport{
				ByMediaKind: []domain.MediaKindPerformance{
					{MediaKind: "mux", Posts: 3, AvgScore: 88},
					{MediaKind: "image", Posts: 3, AvgScore: 50},
				},
			},
			preferred: "auto",
			want:      "video",
		},
		{
			name: "skips text-only when image beats it",
			report: domain.PostInsightsReport{
				ByMediaKind: []domain.MediaKindPerformance{
					{MediaKind: "text-only", Posts: 5, AvgScore: 20},
					{MediaKind: "image", Posts: 4, AvgScore: 60},
				},
			},
			preferred: "auto",
			want:      "image",
		},
		{
			name: "text-only wins when strictly higher",
			report: domain.PostInsightsReport{
				ByMediaKind: []domain.MediaKindPerformance{
					{MediaKind: "text-only", Posts: 5, AvgScore: 80},
					{MediaKind: "image", Posts: 4, AvgScore: 30},
				},
			},
			preferred: "auto",
			want:      "none",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SelectBestMediaKind(tc.report, tc.preferred); got != tc.want {
				t.Fatalf("SelectBestMediaKind(%q) = %q, want %q", tc.preferred, got, tc.want)
			}
		})
	}
}

type errNotFoundLatestStore struct {
	memRunStore
}

func (e *errNotFoundLatestStore) LatestAutopilotRun(context.Context) (*domain.AutopilotRun, error) {
	return nil, store.ErrNotFound
}

func TestStatusHandlesNoRunsErrNotFound(t *testing.T) {
	svc := New(Options{
		Store: &errNotFoundLatestStore{},
	})
	st, err := svc.Status(context.Background())
	if err != nil {
		t.Fatalf("Status() returned unexpected error on ErrNotFound: %v", err)
	}
	if st.LastRun != nil {
		t.Fatalf("expected LastRun == nil, got %+v", st.LastRun)
	}
	if st.RecentRuns == nil {
		t.Fatal("expected non-nil RecentRuns slice")
	}
}

func TestRunNowPreCancelledContext(t *testing.T) {
	st := &memRunStore{}
	planner := &fakePlanner{}
	svc := New(Options{
		Store:   st,
		Planner: planner,
		Logger:  discardLogger(),
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := svc.RunNow(ctx, RunRequest{}, "admin")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if planner.callCount() != 0 {
		t.Fatalf("expected 0 planner calls, got %d", planner.callCount())
	}
	if st.count() != 0 {
		t.Fatalf("expected 0 stored runs, got %d", st.count())
	}
}

func TestRunNowCancelledDuringInsightsStopsBeforePlanner(t *testing.T) {
	st := &memRunStore{}
	planner := &fakePlanner{}
	ctx, cancel := context.WithCancel(context.Background())
	insights := &fakeInsights{
		err: context.Canceled,
		hook: func(context.Context) {
			cancel()
		},
	}
	svc := New(Options{
		Store:    st,
		Insights: insights,
		Planner:  planner,
		Logger:   discardLogger(),
	})

	run, err := svc.RunNow(ctx, RunRequest{}, "admin")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if run.Status != domain.AutopilotRunFailed {
		t.Fatalf("expected failed run status, got %q", run.Status)
	}
	if planner.callCount() != 0 {
		t.Fatalf("planner must not run after cancellation, got %d calls", planner.callCount())
	}
	latest, _ := st.LatestAutopilotRun(context.Background())
	if latest == nil || latest.Status != domain.AutopilotRunFailed || latest.FinishedAt == nil {
		t.Fatalf("expected failed run persisted via WithoutCancel, got %+v", latest)
	}
}

func TestRunNowCancelledDuringPlannerPreservesDraftIDsAndSkipsMedia(t *testing.T) {
	st := &memRunStore{}
	ideaID := uuid.New()
	postID := uuid.New()
	draftID := uuid.New()
	ctx, cancel := context.WithCancel(context.Background())
	planner := &fakePlanner{
		result: PlanResult{
			IdeaID:   ideaID,
			PostID:   postID,
			DraftIDs: []uuid.UUID{draftID},
			Summary:  "Plan erstellt",
		},
		hook: func(context.Context) {
			cancel()
		},
	}
	media := &fakeMedia{}
	scheduler := &fakeScheduler{}
	svc := New(Options{
		Config: func() Config {
			return Config{PreferredMediaKind: "image", AutoApprove: true}
		},
		Store:     st,
		Planner:   planner,
		Media:     media,
		Scheduler: scheduler,
		Logger:    discardLogger(),
	})

	run, err := svc.RunNow(ctx, RunRequest{}, "admin")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if run.Status != domain.AutopilotRunFailed {
		t.Fatalf("expected failed status, got %q", run.Status)
	}
	if run.IdeaID == nil || *run.IdeaID != ideaID || run.PostID == nil || *run.PostID != postID {
		t.Fatalf("expected IdeaID/PostID preserved, got idea=%v post=%v", run.IdeaID, run.PostID)
	}
	if !slices.Equal(run.DraftIDs, []uuid.UUID{draftID}) {
		t.Fatalf("expected DraftIDs preserved, got %v", run.DraftIDs)
	}
	if media.calls != 0 || scheduler.calls != 0 {
		t.Fatalf("expected media/scheduler skipped after cancel, got media=%d scheduler=%d", media.calls, scheduler.calls)
	}
}

func TestRunNowCancelledDuringMediaAndSchedulerStopsImmediately(t *testing.T) {
	t.Run("media loop", func(t *testing.T) {
		st := &memRunStore{}
		d1, d2, d3 := uuid.New(), uuid.New(), uuid.New()
		ctx, cancel := context.WithCancel(context.Background())
		media := &fakeMedia{
			err: context.Canceled,
			hook: func(context.Context, uuid.UUID) {
				cancel()
			},
		}
		scheduler := &fakeScheduler{}
		svc := New(Options{
			Config: func() Config {
				return Config{PreferredMediaKind: "image", AutoApprove: true}
			},
			Store:     st,
			Planner:   &fakePlanner{result: PlanResult{DraftIDs: []uuid.UUID{d1, d2, d3}}},
			Media:     media,
			Scheduler: scheduler,
			Logger:    discardLogger(),
		})

		run, err := svc.RunNow(ctx, RunRequest{}, "admin")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if run.Status != domain.AutopilotRunFailed {
			t.Fatalf("expected failed status, got %q", run.Status)
		}
		if media.calls != 1 {
			t.Fatalf("expected media loop to stop after 1 call, got %d", media.calls)
		}
		if scheduler.calls != 0 {
			t.Fatalf("expected scheduler not called, got %d", scheduler.calls)
		}
	})

	t.Run("scheduler loop", func(t *testing.T) {
		st := &memRunStore{}
		d1, d2 := uuid.New(), uuid.New()
		ctx, cancel := context.WithCancel(context.Background())
		scheduler := &fakeScheduler{
			err: context.Canceled,
			hook: func(context.Context, uuid.UUID) {
				cancel()
			},
		}
		svc := New(Options{
			Config: func() Config {
				return Config{PreferredMediaKind: "none", AutoApprove: true}
			},
			Store:     st,
			Planner:   &fakePlanner{result: PlanResult{DraftIDs: []uuid.UUID{d1, d2}}},
			Scheduler: scheduler,
			Logger:    discardLogger(),
		})

		run, err := svc.RunNow(ctx, RunRequest{}, "admin")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if run.Status != domain.AutopilotRunFailed {
			t.Fatalf("expected failed status, got %q", run.Status)
		}
		if scheduler.calls != 1 {
			t.Fatalf("expected scheduler loop to stop after 1 call, got %d", scheduler.calls)
		}
	})
}

func TestRunNowSkipsNilDraftUUIDAndWhitespacePlatforms(t *testing.T) {
	validDraft := uuid.New()
	planner := &fakePlanner{
		result: PlanResult{DraftIDs: []uuid.UUID{uuid.Nil, validDraft}},
	}
	media := &fakeMedia{assets: []uuid.UUID{uuid.New()}}
	scheduler := &fakeScheduler{}

	svc := New(Options{
		Config: func() Config {
			return Config{
				PreferredMediaKind: "image",
				TargetPlatforms:    []string{"discord", "mastodon"},
				AutoApprove:        true,
			}
		},
		Planner:   planner,
		Media:     media,
		Scheduler: scheduler,
		Logger:    discardLogger(),
	})

	_, err := svc.RunNow(context.Background(), RunRequest{Platforms: []string{"  ", ""}}, "admin")
	if err != nil {
		t.Fatalf("RunNow failed: %v", err)
	}
	if !slices.Equal(planner.lastReq.Platforms, []string{"discord", "mastodon"}) {
		t.Fatalf("expected fallback to TargetPlatforms, got %v", planner.lastReq.Platforms)
	}
	if media.calls != 1 || scheduler.calls != 1 {
		t.Fatalf("expected uuid.Nil skipped: media=%d scheduler=%d", media.calls, scheduler.calls)
	}
}

func TestSelectBestMediaKind_IgnoresNaNAndInf(t *testing.T) {
	report := domain.PostInsightsReport{
		ByMediaKind: []domain.MediaKindPerformance{
			{MediaKind: "video", Posts: 5, AvgScore: math.NaN()},
			{MediaKind: "audio", Posts: 5, AvgScore: math.Inf(1)},
			{MediaKind: "image", Posts: 3, AvgScore: 40},
		},
	}
	if got := SelectBestMediaKind(report, "auto"); got != "image" {
		t.Fatalf("SelectBestMediaKind = %q, want %q", got, "image")
	}
}

func TestRunNowConcurrentRejectionAndRecovery(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	planner := &fakePlanner{
		hook: func(context.Context) {
			close(started)
			<-release
		},
		result: PlanResult{DraftIDs: []uuid.UUID{uuid.New()}},
		err:    errors.New("boom"),
	}

	svc := New(Options{
		Config:  func() Config { return Config{MaxPostsPerDay: 5} },
		Store:   &memRunStore{},
		Planner: planner,
		Logger:  discardLogger(),
	})

	firstErr := make(chan error, 1)
	go func() {
		_, err := svc.RunNow(context.Background(), RunRequest{}, "first")
		firstErr <- err
	}()

	<-started
	// tickOnce while RunNow holds the lock must silently skip.
	if err := svc.tickOnce(context.Background()); err != nil {
		t.Fatalf("tickOnce during active RunNow returned error: %v", err)
	}

	// All concurrent callers launched while first holds the lock must get ErrAlreadyRunning.
	const contenders = 11
	errs := make(chan error, contenders)
	for i := 0; i < contenders; i++ {
		go func() {
			_, err := svc.RunNow(context.Background(), RunRequest{}, "contender")
			errs <- err
		}()
	}
	for i := 0; i < contenders; i++ {
		if err := <-errs; !errors.Is(err, ErrAlreadyRunning) {
			t.Fatalf("contender %d: got %v, want ErrAlreadyRunning", i, err)
		}
	}

	close(release)
	if err := <-firstErr; err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("first RunNow got %v, want boom", err)
	}

	// After failed run completes, lock is released and next RunNow succeeds.
	planner.mu.Lock()
	planner.hook = nil
	planner.err = nil
	planner.mu.Unlock()
	run, err := svc.RunNow(context.Background(), RunRequest{}, "recovery")
	if err != nil {
		t.Fatalf("recovery RunNow failed: %v", err)
	}
	if run.Status != domain.AutopilotRunCompleted {
		t.Fatalf("recovery run status = %q, want completed", run.Status)
	}
}

func TestRunNowRecoveryAfterPlannerPanic(t *testing.T) {
	panicOnce := true
	planner := &fakePlanner{
		hook: func(context.Context) {
			if panicOnce {
				panicOnce = false
				panic("simulated planner panic")
			}
		},
		result: PlanResult{DraftIDs: []uuid.UUID{uuid.New()}},
	}
	svc := New(Options{
		Config:  func() Config { return Config{} },
		Planner: planner,
		Logger:  discardLogger(),
	})

	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic from planner")
			}
		}()
		_, _ = svc.RunNow(context.Background(), RunRequest{}, "admin")
	}()

	run, err := svc.RunNow(context.Background(), RunRequest{}, "admin")
	if err != nil {
		t.Fatalf("RunNow after panic failed: %v", err)
	}
	if run.Status != domain.AutopilotRunCompleted {
		t.Fatalf("expected completed after panic recovery, got %q", run.Status)
	}
}

type nilSliceStore struct {
	memRunStore
}

func (n *nilSliceStore) LatestAutopilotRun(context.Context) (*domain.AutopilotRun, error) {
	return nil, nil
}

func (n *nilSliceStore) ListAutopilotRuns(context.Context, int) ([]domain.AutopilotRun, error) {
	return nil, nil
}

func TestNilOptionalDependenciesAndPointers(t *testing.T) {
	// New(Options{}) with all nil dependencies.
	empty := New(Options{})
	st, err := empty.Status(context.Background())
	if err != nil {
		t.Fatalf("Status with nil deps failed: %v", err)
	}
	if st.NextRunAt != nil || st.LastRun != nil || st.RecentRuns == nil || st.TargetPlatforms == nil {
		t.Fatalf("unexpected empty Status: %+v", st)
	}
	runs, err := empty.ListRuns(context.Background(), 0)
	if err != nil || runs == nil {
		t.Fatalf("ListRuns with nil store = (%v, %v), want non-nil empty slice", runs, err)
	}
	if err := empty.tickOnce(context.Background()); err != nil {
		t.Fatalf("tickOnce with nil deps failed: %v", err)
	}
	// Missing planner fails cleanly and releases lock for subsequent call.
	if run, err := empty.RunNow(context.Background(), RunRequest{}, ""); err == nil || run.Status != domain.AutopilotRunFailed {
		t.Fatalf("RunNow without planner = (%+v, %v), want failed run + error", run, err)
	}
	if _, err := empty.RunNow(context.Background(), RunRequest{}, ""); err == nil || errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("expected planner-not-configured error (not ErrAlreadyRunning) on retry, got %v", err)
	}

	// Store returning (nil, nil) for Latest and List yields safe non-nil slices and nil LastRun.
	withNilStore := New(Options{Store: &nilSliceStore{}, Logger: discardLogger()})
	st2, err := withNilStore.Status(context.Background())
	if err != nil || st2.LastRun != nil || st2.RecentRuns == nil {
		t.Fatalf("Status with nilStore = (%+v, %v)", st2, err)
	}
	runs2, err := withNilStore.ListRuns(context.Background(), 500)
	if err != nil || runs2 == nil {
		t.Fatalf("ListRuns with nilStore = (%v, %v)", runs2, err)
	}

	// PlanResult with nil UUIDs and nil DraftIDs leaves IdeaID/PostID nil and DraftIDs non-nil empty.
	// RunRequest.IncludeAudio pointer overrides Config.IncludeAudio (nil vs false vs true).
	media := &fakeMedia{}
	planner := &fakePlanner{result: PlanResult{IdeaID: uuid.Nil, PostID: uuid.Nil, DraftIDs: nil}}
	svc := New(Options{
		Config: func() Config {
			return Config{
				DailyTime:          "25:99",
				Timezone:           "Invalid/Zone",
				LookbackDays:       -5,
				MaxPostsPerDay:     -2,
				PreferredMediaKind: "bogus",
				IncludeAudio:       true,
			}
		},
		Planner: planner,
		Media:   media,
		Logger:  discardLogger(),
	})
	run, err := svc.RunNow(context.Background(), RunRequest{IncludeAudio: nil}, "")
	if err != nil {
		t.Fatalf("RunNow with invalid config failed: %v", err)
	}
	if run.IdeaID != nil || run.PostID != nil || run.DraftIDs == nil || run.MediaAssetIDs == nil {
		t.Fatalf("expected nil IdeaID/PostID and non-nil slices, got %+v", run)
	}
	if run.TriggeredBy != defaultManualActor {
		t.Fatalf("expected default actor %q, got %q", defaultManualActor, run.TriggeredBy)
	}

	// Explicit IncludeAudio=false overrides Config.IncludeAudio=true.
	planner.result = PlanResult{DraftIDs: []uuid.UUID{uuid.New()}}
	falseVal := false
	_, err = svc.RunNow(context.Background(), RunRequest{IncludeAudio: &falseVal, MediaKind: "video"}, "ed")
	if err != nil {
		t.Fatalf("RunNow with IncludeAudio=false failed: %v", err)
	}
	if media.lastWithAudio {
		t.Fatal("expected IncludeAudio=false pointer to override Config.IncludeAudio=true")
	}
}

func TestSelectBestMediaKind_EdgeCases(t *testing.T) {
	cases := []struct {
		name   string
		report domain.PostInsightsReport
		want   string
	}{
		{
			name: "tie between text-only and image picks image",
			report: domain.PostInsightsReport{
				ByMediaKind: []domain.MediaKindPerformance{
					{MediaKind: "text-only", Posts: 3, AvgScore: 50},
					{MediaKind: "image", Posts: 3, AvgScore: 50},
				},
			},
			want: "image",
		},
		{
			name: "tie between image and video picks video by priority",
			report: domain.PostInsightsReport{
				ByMediaKind: []domain.MediaKindPerformance{
					{MediaKind: "image", Posts: 3, AvgScore: 50},
					{MediaKind: "video", Posts: 3, AvgScore: 50},
				},
			},
			want: "video",
		},
		{
			name: "two single-post kinds fall back to collect(1)",
			report: domain.PostInsightsReport{
				ByMediaKind: []domain.MediaKindPerformance{
					{MediaKind: "image", Posts: 1, AvgScore: 10},
					{MediaKind: "video", Posts: 1, AvgScore: 25},
				},
			},
			want: "video",
		},
		{
			name: "mux and video merge with weighted average",
			report: domain.PostInsightsReport{
				ByMediaKind: []domain.MediaKindPerformance{
					{MediaKind: "mux", Posts: 1, AvgScore: 10},
					{MediaKind: "video", Posts: 3, AvgScore: 50}, // weighted avg = 40
					{MediaKind: "image", Posts: 4, AvgScore: 45},
				},
			},
			want: "image",
		},
		{
			name: "only text-only with enough posts returns none",
			report: domain.PostInsightsReport{
				ByMediaKind: []domain.MediaKindPerformance{
					{MediaKind: "text-only", Posts: 2, AvgScore: 20},
				},
			},
			want: "none",
		},
		{
			name: "only unknown kinds defaults to image",
			report: domain.PostInsightsReport{
				ByMediaKind: []domain.MediaKindPerformance{
					{MediaKind: "carousel", Posts: 5, AvgScore: 100},
				},
			},
			want: "image",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SelectBestMediaKind(tc.report, "auto"); got != tc.want {
				t.Fatalf("SelectBestMediaKind = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSelectBestMediaKind_OverflowAndNegativeClamp(t *testing.T) {
	// Weighted multiplication overflow (MaxFloat64 * 2 -> +Inf) must be ignored.
	overflow := domain.PostInsightsReport{
		ByMediaKind: []domain.MediaKindPerformance{
			{MediaKind: "video", Posts: 2, AvgScore: math.MaxFloat64},
			{MediaKind: "image", Posts: 3, AvgScore: 10},
		},
	}
	if got := SelectBestMediaKind(overflow, "auto"); got != "image" {
		t.Fatalf("overflow SelectBestMediaKind = %q, want image", got)
	}

	// Merged video+mux sum overflow must be ignored cleanly.
	sumOverflow := domain.PostInsightsReport{
		ByMediaKind: []domain.MediaKindPerformance{
			{MediaKind: "video", Posts: 1, AvgScore: math.MaxFloat64},
			{MediaKind: "mux", Posts: 1, AvgScore: math.MaxFloat64},
			{MediaKind: "image", Posts: 2, AvgScore: 25},
		},
	}
	if got := SelectBestMediaKind(sumOverflow, "auto"); got != "image" {
		t.Fatalf("sumOverflow SelectBestMediaKind = %q, want image", got)
	}

	// Negative AvgScore is clamped to 0 rather than distorting tie/comparison.
	neg := domain.PostInsightsReport{
		ByMediaKind: []domain.MediaKindPerformance{
			{MediaKind: "text-only", Posts: 2, AvgScore: -50},
			{MediaKind: "image", Posts: 2, AvgScore: 0},
		},
	}
	if got := SelectBestMediaKind(neg, "auto"); got != "image" {
		t.Fatalf("negative clamp SelectBestMediaKind = %q, want image", got)
	}
}

func TestCountCompletedOnDate_MaxIntNoOverflow(t *testing.T) {
	st := &memRunStore{}
	svc := New(Options{Store: st, Logger: discardLogger()})
	n, err := svc.countCompletedOnDate(context.Background(), "2026-12-18", math.MaxInt)
	if err != nil || n != 0 {
		t.Fatalf("countCompletedOnDate(MaxInt) = (%d, %v), want (0, nil)", n, err)
	}
}

func TestCountCompletedOnDate_ManySkippedRunsDoNotBypassLimit(t *testing.T) {
	st := &memRunStore{}
	const runDate = "2026-12-18"
	_ = st.CreateAutopilotRun(context.Background(), &domain.AutopilotRun{
		ID: uuid.New(), RunDate: runDate, Trigger: domain.AutopilotTriggerManual,
		Status: domain.AutopilotRunCompleted, StartedAt: time.Now().UTC(),
	})
	for i := 0; i < 30; i++ {
		_ = st.CreateAutopilotRun(context.Background(), &domain.AutopilotRun{
			ID: uuid.New(), RunDate: runDate, Trigger: domain.AutopilotTriggerManual,
			Status: domain.AutopilotRunSkipped, StartedAt: time.Now().UTC(),
		})
	}
	svc := New(Options{Store: st, Logger: discardLogger()})
	n, err := svc.countCompletedOnDate(context.Background(), runDate, 1)
	if err != nil {
		t.Fatalf("countCompletedOnDate: %v", err)
	}
	if n != 1 {
		t.Fatalf("countCompletedOnDate = %d, want 1 even with 30 newer skipped runs", n)
	}
}

func TestTickOnce_RetryCooldownAndFailureCap(t *testing.T) {
	st := &memRunStore{}
	planner := &fakePlanner{err: errors.New("boom")}
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	svc := New(Options{
		Store:   st,
		Planner: planner,
		Logger:  discardLogger(),
		Now:     func() time.Time { return now },
		Config: func() Config {
			return Config{Enabled: true, DailyTime: "09:00", Timezone: "UTC", MaxPostsPerDay: 1}
		},
	})

	// Failure 1 runs.
	if err := svc.tickOnce(context.Background()); err == nil {
		t.Fatal("expected planner error")
	}
	if planner.callCount() != 1 {
		t.Fatalf("calls = %d, want 1", planner.callCount())
	}
	// Within cooldown: skipped.
	now = now.Add(5 * time.Minute)
	if err := svc.tickOnce(context.Background()); err != nil {
		t.Fatalf("tickOnce during cooldown returned error: %v", err)
	}
	if planner.callCount() != 1 {
		t.Fatalf("calls during cooldown = %d, want 1", planner.callCount())
	}
	// After cooldown: failures 2 and 3 run.
	now = now.Add(15 * time.Minute)
	_ = svc.tickOnce(context.Background())
	now = now.Add(20 * time.Minute)
	_ = svc.tickOnce(context.Background())
	if planner.callCount() != 3 {
		t.Fatalf("calls after 3 retries = %d, want 3", planner.callCount())
	}
	// After 3 failures on same day: capped even after cooldown.
	now = now.Add(2 * time.Hour)
	if err := svc.tickOnce(context.Background()); err != nil {
		t.Fatalf("tickOnce after cap returned error: %v", err)
	}
	if planner.callCount() != 3 {
		t.Fatalf("calls after failure cap = %d, want 3", planner.callCount())
	}
}

// runStoreWithoutCounter deliberately omits CountCompletedAutopilotRunsOnDate
// to exercise the ListAutopilotRuns fallback path in countCompletedOnDate.
type runStoreWithoutCounter struct {
	mu        sync.Mutex
	runs      []domain.AutopilotRun
	lastLimit int
}

func (m *runStoreWithoutCounter) CreateAutopilotRun(_ context.Context, run *domain.AutopilotRun) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runs = append(m.runs, cloneRun(*run))
	return nil
}

func (m *runStoreWithoutCounter) UpdateAutopilotRun(_ context.Context, run *domain.AutopilotRun) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.runs {
		if m.runs[i].ID == run.ID {
			m.runs[i] = cloneRun(*run)
			return nil
		}
	}
	return errors.New("run not found")
}

func (m *runStoreWithoutCounter) ListAutopilotRuns(_ context.Context, limit int) ([]domain.AutopilotRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastLimit = limit
	out := make([]domain.AutopilotRun, 0, len(m.runs))
	for i := len(m.runs) - 1; i >= 0; i-- {
		out = append(out, cloneRun(m.runs[i]))
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (m *runStoreWithoutCounter) LatestAutopilotRun(_ context.Context) (*domain.AutopilotRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.runs) == 0 {
		return nil, nil
	}
	r := cloneRun(m.runs[len(m.runs)-1])
	return &r, nil
}

func (m *runStoreWithoutCounter) HasScheduledAutopilotRunOnDate(_ context.Context, runDate string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.runs {
		if r.RunDate == runDate && r.Trigger == domain.AutopilotTriggerSchedule &&
			(r.Status == domain.AutopilotRunRunning || r.Status == domain.AutopilotRunCompleted) {
			return true, nil
		}
	}
	return false, nil
}

func TestCountCompletedOnDateFallbackUsesMaxRunListLimit(t *testing.T) {
	st := &runStoreWithoutCounter{}
	const runDate = "2026-12-18"
	base := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	st.runs = append(st.runs, domain.AutopilotRun{
		ID:        uuid.New(),
		Trigger:   domain.AutopilotTriggerSchedule,
		Status:    domain.AutopilotRunCompleted,
		RunDate:   runDate,
		StartedAt: base,
	})
	for i := range 30 {
		st.runs = append(st.runs, domain.AutopilotRun{
			ID:        uuid.New(),
			Trigger:   domain.AutopilotTriggerManual,
			Status:    domain.AutopilotRunSkipped,
			RunDate:   runDate,
			StartedAt: base.Add(time.Duration(i+1) * time.Minute),
		})
	}
	svc := New(Options{Store: st, Logger: discardLogger()})
	n, err := svc.countCompletedOnDate(context.Background(), runDate, 1)
	if err != nil {
		t.Fatalf("countCompletedOnDate: %v", err)
	}
	if st.lastLimit != maxRunListLimit {
		t.Fatalf("ListAutopilotRuns limit = %d, want %d", st.lastLimit, maxRunListLimit)
	}
	if n != 1 {
		t.Fatalf("countCompletedOnDate = %d, want 1 even with 30 newer skipped runs", n)
	}
}

func TestAutopilotDailyReelAndPostPair(t *testing.T) {
	now := mustBerlin(t, 2026, time.December, 30, 10, 0)
	st := &memRunStore{}
	planner := &fakePlanner{result: PlanResult{DraftIDs: []uuid.UUID{uuid.New()}}}
	media := &fakeMedia{assets: []uuid.UUID{uuid.New()}}

	svc := New(Options{
		Config: func() Config {
			return Config{
				Enabled:            true,
				DailyTime:          "09:00",
				Timezone:           "Europe/Berlin",
				MaxPostsPerDay:     2,
				PreferredMediaKind: "auto",
				Pillars: []brand.ContentPillar{
					{ID: "tarife", Name: "Tarife", PreferredMediaKind: "video", PreferredMediaProvider: brand.PillarMediaSocialCard, CadenceWeight: 2},
					{ID: "hardware", Name: "Hardware", PreferredMediaKind: "image", PreferredMediaProvider: brand.PillarMediaSocialCard, CadenceWeight: 2},
				},
			}
		},
		Store:   st,
		Planner: planner,
		Media:   media,
		Logger:  discardLogger(),
		Now:     func() time.Time { return now },
	})

	if err := svc.tickOnce(context.Background()); err != nil {
		t.Fatalf("tickOnce failed: %v", err)
	}
	if st.count() != 2 {
		t.Fatalf("expected 2 scheduled runs for daily Reel+Post pair, got %d", st.count())
	}
	runs, _ := st.ListAutopilotRuns(context.Background(), 10)
	gotKinds := map[string]int{}
	for _, r := range runs {
		if r.Status != domain.AutopilotRunCompleted {
			t.Fatalf("expected completed run, got %q", r.Status)
		}
		gotKinds[r.SelectedMediaKind]++
	}
	if gotKinds["video"] != 1 || gotKinds["image"] != 1 {
		t.Fatalf("expected 1 video Reel + 1 image Post, got %v", gotKinds)
	}

	// Second tick on the same day must not create extra runs.
	if err := svc.tickOnce(context.Background()); err != nil {
		t.Fatalf("second tickOnce failed: %v", err)
	}
	if st.count() != 2 {
		t.Fatalf("expected still 2 runs on same day, got %d", st.count())
	}
}

func TestAutopilotFeedbackLoopFormatMixCapAndSummary(t *testing.T) {
	now := mustBerlin(t, 2026, time.December, 30, 12, 0)
	st := &memRunStore{}
	// Seed 8 completed video runs + 2 completed image runs (80% video > 70% cap).
	for i := 0; i < 8; i++ {
		st.runs = append(st.runs, domain.AutopilotRun{
			ID:                uuid.New(),
			RunDate:           "2026-12-20",
			Trigger:           domain.AutopilotTriggerSchedule,
			Status:            domain.AutopilotRunCompleted,
			MediaAssetIDs:     []uuid.UUID{uuid.New()},
			SelectedMediaKind: "video",
			Summary:           "Säule: Video Reels. Reel erstellt",
			StartedAt:         now.Add(-time.Duration(20-i) * time.Hour),
		})
	}
	for i := 0; i < 2; i++ {
		st.runs = append(st.runs, domain.AutopilotRun{
			ID:                uuid.New(),
			RunDate:           "2026-12-21",
			Trigger:           domain.AutopilotTriggerSchedule,
			Status:            domain.AutopilotRunCompleted,
			MediaAssetIDs:     []uuid.UUID{uuid.New()},
			SelectedMediaKind: "image",
			Summary:           "Säule: Bild Updates. Post erstellt",
			StartedAt:         now.Add(-time.Duration(10-i) * time.Hour),
		})
	}

	insights := &fakeInsights{
		report: domain.PostInsightsReport{
			WindowDays: 60,
			TotalPosts: 14,
			AvgScore:   50,
			ByMediaKind: []domain.MediaKindPerformance{
				{MediaKind: "video", Posts: 8, AvgScore: 95}, // top performer, but capped by 70% mix limit!
				{MediaKind: "image", Posts: 6, AvgScore: 40},
			},
		},
	}
	planner := &fakePlanner{
		result: PlanResult{
			IdeaID:   uuid.New(),
			PostID:   uuid.New(),
			DraftIDs: []uuid.UUID{uuid.New()},
			Summary:  "Tagesbeitrag",
		},
	}
	media := &fakeMedia{assets: []uuid.UUID{uuid.New()}}

	var logBuf strings.Builder
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	svc := New(Options{
		Config: func() Config {
			return Config{
				Enabled:            true,
				DailyTime:          "09:00",
				Timezone:           "Europe/Berlin",
				MaxPostsPerDay:     1,
				PreferredMediaKind: "auto",
				Pillars: []brand.ContentPillar{
					{ID: "reels", Name: "Video Reels", PreferredMediaKind: "video", CadenceWeight: 2, Enabled: boolPtr(true)},
					{ID: "bilder", Name: "Bild Updates", PreferredMediaKind: "image", CadenceWeight: 2, Enabled: boolPtr(true)},
				},
			}
		},
		Store:    st,
		Insights: insights,
		Planner:  planner,
		Media:    media,
		Logger:   logger,
		Now:      func() time.Time { return now },
	})

	run, err := svc.RunNow(context.Background(), RunRequest{Force: true}, "tester")
	if err != nil {
		t.Fatalf("RunNow failed: %v", err)
	}
	if run.SelectedMediaKind != "image" {
		t.Fatalf("expected FormatMixCapped to rotate video -> image, got %q", run.SelectedMediaKind)
	}
	if media.lastKind != domain.MediaKindImage {
		t.Fatalf("expected media kind image, got %q", media.lastKind)
	}
	if !strings.Contains(run.Summary, "Feedback aktiv") {
		t.Fatalf("expected active feedback note in summary, got %q", run.Summary)
	}
	if !strings.Contains(run.Summary, "Format-Mix-Cap") {
		t.Fatalf("expected Format-Mix-Cap note in summary, got %q", run.Summary)
	}
	if !strings.Contains(logBuf.String(), "autopilot: feedback evaluated") {
		t.Fatalf("expected feedback evaluated log line, got %q", logBuf.String())
	}
}

func TestSelectBestMediaKind_NormalizedFormats(t *testing.T) {
	report := domain.PostInsightsReport{
		ByMediaKind: []domain.MediaKindPerformance{
			{MediaKind: "browser_reel", Posts: 3, AvgScore: 92},
			{MediaKind: "feed_post", Posts: 3, AvgScore: 45},
			{MediaKind: "text_only", Posts: 3, AvgScore: 10},
		},
	}
	if got := SelectBestMediaKind(report, "auto"); got != "video" {
		t.Fatalf("expected browser_reel to win as video, got %q", got)
	}

	reportImg := domain.PostInsightsReport{
		ByMediaKind: []domain.MediaKindPerformance{
			{MediaKind: "motion_reel", Posts: 3, AvgScore: 30},
			{MediaKind: "feed_post", Posts: 3, AvgScore: 85},
		},
	}
	if got := SelectBestMediaKind(reportImg, "auto"); got != "image" {
		t.Fatalf("expected feed_post to win as image, got %q", got)
	}
}

func TestTickOnce_ReadsNowPerLoopIteration(t *testing.T) {
	base := mustBerlin(t, 2026, time.December, 30, 10, 0)
	var mu sync.Mutex
	calls := 0
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		calls++
		return base.Add(time.Duration(calls) * time.Second)
	}

	st := &memRunStore{}
	planner := &fakePlanner{result: PlanResult{DraftIDs: []uuid.UUID{uuid.New()}}}
	media := &fakeMedia{assets: []uuid.UUID{uuid.New()}}

	svc := New(Options{
		Config: func() Config {
			return Config{
				Enabled:            true,
				DailyTime:          "09:00",
				Timezone:           "Europe/Berlin",
				MaxPostsPerDay:     2,
				PreferredMediaKind: "auto",
			}
		},
		Store:   st,
		Planner: planner,
		Media:   media,
		Logger:  discardLogger(),
		Now:     clock,
	})

	if err := svc.tickOnce(context.Background()); err != nil {
		t.Fatalf("tickOnce failed: %v", err)
	}
	runs, _ := st.ListAutopilotRuns(context.Background(), 10)
	if len(runs) != 2 {
		t.Fatalf("expected 2 runs, got %d", len(runs))
	}
	if runs[0].StartedAt.Equal(runs[1].StartedAt) {
		t.Fatalf("expected distinct StartedAt timestamps across tickOnce loop iterations, both got %v", runs[0].StartedAt)
	}
}

func TestAutopilotFormatMixCappedRespectedWithMaxPostsPerDay2(t *testing.T) {
	now := mustBerlin(t, 2026, time.December, 30, 10, 0)
	st := &memRunStore{}
	// Seed 9 video + 1 image completed runs (90% video > 70% cap).
	for i := 0; i < 9; i++ {
		st.runs = append(st.runs, domain.AutopilotRun{
			ID:                uuid.New(),
			RunDate:           "2026-12-25",
			Trigger:           domain.AutopilotTriggerSchedule,
			Status:            domain.AutopilotRunCompleted,
			MediaAssetIDs:     []uuid.UUID{uuid.New()},
			SelectedMediaKind: "video",
			Summary:           "Säule: Reels. Reel [pillar:reels]",
			StartedAt:         now.Add(-time.Duration(20-i) * time.Hour),
		})
	}
	st.runs = append(st.runs, domain.AutopilotRun{
		ID:                uuid.New(),
		RunDate:           "2026-12-26",
		Trigger:           domain.AutopilotTriggerSchedule,
		Status:            domain.AutopilotRunCompleted,
		MediaAssetIDs:     []uuid.UUID{uuid.New()},
		SelectedMediaKind: "image",
		Summary:           "Säule: Cards. Card [pillar:cards]",
		StartedAt:         now.Add(-5 * time.Hour),
	})

	step := 0
	planner := &fakePlanner{result: PlanResult{DraftIDs: []uuid.UUID{uuid.New()}}}
	media := &fakeMedia{assets: []uuid.UUID{uuid.New()}}

	svc := New(Options{
		Config: func() Config {
			return Config{
				Enabled:            true,
				DailyTime:          "09:00",
				Timezone:           "Europe/Berlin",
				MaxPostsPerDay:     2,
				PreferredMediaKind: "auto",
				Pillars: []brand.ContentPillar{
					{ID: "reels", Name: "Reels", PreferredMediaKind: "video", CadenceWeight: 2, Enabled: boolPtr(true)},
					{ID: "cards", Name: "Cards", PreferredMediaKind: "image", CadenceWeight: 2, Enabled: boolPtr(true)},
				},
			}
		},
		Store:   st,
		Planner: planner,
		Media:   media,
		Logger:  discardLogger(),
		Now: func() time.Time {
			step++
			return now.Add(time.Duration(step) * time.Minute)
		},
	})

	if err := svc.tickOnce(context.Background()); err != nil {
		t.Fatalf("tickOnce failed: %v", err)
	}
	runs, _ := st.ListAutopilotRuns(context.Background(), 20)
	var today []domain.AutopilotRun
	for _, r := range runs {
		if r.RunDate == "2026-12-30" {
			today = append(today, r)
		}
	}
	if len(today) != 2 {
		t.Fatalf("expected 2 runs today, got %d", len(today))
	}
	// Run 1 (9/10 = 90% video -> capped -> image) AND Run 2 (8/10 = 80% video -> still capped -> image)!
	for i, r := range today {
		if r.SelectedMediaKind != "image" {
			t.Fatalf("today run %d: expected FormatMixCapped to override video -> image even with MaxPostsPerDay=2, got %q", i, r.SelectedMediaKind)
		}
	}
}

func TestAutopilotZeroMediaAssetsNotCountedAsVisualRun(t *testing.T) {
	now := mustBerlin(t, 2026, time.December, 30, 11, 0)
	st := &memRunStore{}
	planner := &fakePlanner{result: PlanResult{DraftIDs: []uuid.UUID{uuid.New()}}}
	media := &fakeMedia{err: errors.New("gemini unavailable")}

	svc := New(Options{
		Config: func() Config {
			return Config{
				Enabled:            true,
				PreferredMediaKind: "image",
				MaxPostsPerDay:     2,
			}
		},
		Store:   st,
		Planner: planner,
		Media:   media,
		Logger:  discardLogger(),
		Now:     func() time.Time { return now },
	})

	run, err := svc.RunNow(context.Background(), RunRequest{}, "tester")
	if err != nil {
		t.Fatalf("RunNow failed: %v", err)
	}
	if run.Status != domain.AutopilotRunCompleted {
		t.Fatalf("expected completed run, got %q", run.Status)
	}
	if len(run.MediaAssetIDs) != 0 {
		t.Fatalf("expected 0 media assets, got %v", run.MediaAssetIDs)
	}
	if run.SelectedMediaKind != "image" {
		t.Fatalf("expected SelectedMediaKind to preserve intended kind %q on media failure, got %q", "image", run.SelectedMediaKind)
	}
	if !strings.Contains(run.Summary, "Medientyp: none") {
		t.Fatalf("expected summary to report attached media kind none, got %q", run.Summary)
	}
	if shares, capped, _ := evaluateFormatMix([]domain.AutopilotRun{run}); len(shares) != 0 || capped {
		t.Fatalf("run with 0 media assets must not be counted as visual run, got shares=%v capped=%v", shares, capped)
	}
}

func TestAutopilotExplicitPreferredMediaKindRespectedWithMaxPostsPerDay2(t *testing.T) {
	for _, pref := range []string{"image", "none"} {
		t.Run("preferred_"+pref, func(t *testing.T) {
			now := mustBerlin(t, 2026, time.December, 30, 10, 0)
			st := &memRunStore{}
			planner := &fakePlanner{result: PlanResult{DraftIDs: []uuid.UUID{uuid.New()}}}
			media := &fakeMedia{assets: []uuid.UUID{uuid.New()}}

			svc := New(Options{
				Config: func() Config {
					return Config{
						Enabled:            true,
						DailyTime:          "09:00",
						Timezone:           "Europe/Berlin",
						MaxPostsPerDay:     2,
						PreferredMediaKind: pref,
					}
				},
				Store:   st,
				Planner: planner,
				Media:   media,
				Logger:  discardLogger(),
				Now:     func() time.Time { return now },
			})

			run, err := svc.RunNow(context.Background(), RunRequest{}, "tester")
			if err != nil {
				t.Fatalf("RunNow failed: %v", err)
			}
			if run.SelectedMediaKind != pref {
				t.Fatalf("expected SelectedMediaKind=%q when MaxPostsPerDay=2, got %q", pref, run.SelectedMediaKind)
			}
		})
	}
}

type queueDepthRunStore struct {
	memRunStore
	upcoming int
}

func (q *queueDepthRunStore) CountUpcomingScheduledEntries(context.Context, []string, time.Time) (int, error) {
	return q.upcoming, nil
}

func TestScheduledTickScalesBufferCapByTargetPlatforms(t *testing.T) {
	now := mustBerlin(t, 2026, time.December, 30, 10, 0)
	// 2 platforms -> maxBuffer = 28 * 2 = 56. At 40 upcoming, must NOT skip.
	st := &queueDepthRunStore{upcoming: 40}
	planner := &fakePlanner{result: PlanResult{DraftIDs: []uuid.UUID{uuid.New()}}}
	svc := New(Options{
		Config: func() Config {
			return Config{
				Enabled:         true,
				DailyTime:       "09:00",
				Timezone:        "Europe/Berlin",
				MaxPostsPerDay:  1,
				TargetPlatforms: []string{"mastodon", "bluesky"},
			}
		},
		Store:   st,
		Planner: planner,
		Logger:  discardLogger(),
		Now:     func() time.Time { return now },
	})
	if err := svc.tickOnce(context.Background()); err != nil {
		t.Fatalf("tickOnce at 40/56 failed: %v", err)
	}
	if got := planner.callCount(); got != 1 {
		t.Fatalf("expected run to proceed at 40/56 upcoming, got %d planner calls", got)
	}

	// Next day at 56 upcoming (>= 56) -> MUST skip.
	st.upcoming = 56
	now = now.Add(24 * time.Hour)
	if err := svc.tickOnce(context.Background()); err != nil {
		t.Fatalf("tickOnce at 56/56 failed: %v", err)
	}
	if got := planner.callCount(); got != 1 {
		t.Fatalf("expected run to skip at 56/56 upcoming, got %d planner calls", got)
	}
}
