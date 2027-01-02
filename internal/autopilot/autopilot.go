// Package autopilot implements the daily post autopilot orchestrator.
//
// It periodically checks the configured wall-clock schedule in the user's
// timezone, consults Post Popularity Insights to pick the best-performing
// media kind, plans a daily post via ContentPlanner, optionally attaches
// generated media, and leaves drafts in review unless auto-approve/schedule
// is explicitly enabled.
package autopilot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // ensure IANA timezones load in minimal containers

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

const (
	// DefaultDailyTime is the default wall-clock time for daily scheduled runs.
	DefaultDailyTime = "09:00"
	// DefaultTimezone is the default IANA timezone for scheduling and run dates.
	DefaultTimezone = "Europe/Berlin"
	// DefaultLookbackDays is the default insights lookback window in days.
	DefaultLookbackDays = 60
	// DefaultMaxPostsPerDay is the default daily cap for completed autopilot runs.
	DefaultMaxPostsPerDay = 1
	// DefaultPreferredMediaKind lets insights pick the best media kind automatically.
	DefaultPreferredMediaKind = "auto"
	// DefaultTick is the default scheduler polling interval.
	DefaultTick = time.Minute
	// DefaultRunListLimit is the default limit for ListRuns.
	DefaultRunListLimit = 20

	maxRunListLimit        = 200
	defaultInsightsTop     = 15
	maxLookbackDays        = 365
	persistTimeout         = 5 * time.Second
	scheduledRetryCooldown = 15 * time.Minute
	maxScheduledFailures   = 3
	stuckRunMaxAge         = 20 * time.Minute
	defaultMaxQueuedBuffer = 28
	defaultSchedActor      = "autopilot"
	defaultManualActor     = "manual"
	minPostsForBestKind    = 2
)

// ErrAlreadyRunning is returned by RunNow when another autopilot run is active.
var ErrAlreadyRunning = errors.New("autopilot: run already in progress")

// Config controls autopilot scheduling, insights lookback, media selection,
// and review/approval safety defaults.
type Config struct {
	Enabled            bool
	DailyTime          string
	Timezone           string
	LookbackDays       int
	MaxPostsPerDay     int
	TargetPlatforms    []string
	PreferredMediaKind string
	IncludeAudio       bool
	AutoApprove        bool
	AutoSchedule       bool
	Pillars            []brand.ContentPillar
}

// RunRequest configures a manual autopilot execution via RunNow.
type RunRequest struct {
	Force           bool     `json:"force,omitempty"`
	Platforms       []string `json:"platforms,omitempty"`
	MediaKind       string   `json:"mediaKind,omitempty"`
	VideoModel      string   `json:"videoModel,omitempty"`
	BrowserAuthMode string   `json:"browserAuthMode,omitempty"`
	BrowserRoutes   []string `json:"browserRoutes,omitempty"`
	IncludeAudio    *bool    `json:"includeAudio,omitempty"`
	TopicHint       string   `json:"topicHint,omitempty"`
	PillarID        string   `json:"pillarId,omitempty"`
	EventID         string   `json:"eventId,omitempty"`
}

// InsightsReader reads a post popularity insights report.
type InsightsReader interface {
	Report(ctx context.Context, windowDays int, platform string, topLimit int) (domain.PostInsightsReport, error)
}

// BreakdownReader is optionally implemented by InsightsReader to provide
// direct per-pillar performance metrics via InsightsBreakdown.ByPillar.
type BreakdownReader interface {
	Breakdown(ctx context.Context, windowDays int, platform string) (domain.InsightsBreakdown, error)
}

// PlanRequest provides context to ContentPlanner when creating a daily post.
type PlanRequest struct {
	TopicHint string
	Platforms []string
	Insights  domain.PostInsightsReport
	Actor     string
	Pillar    *brand.ContentPillar
	EventID   string
}

// PlanResult captures the entities created by ContentPlanner.
type PlanResult struct {
	IdeaID   uuid.UUID
	PostID   uuid.UUID
	DraftIDs []uuid.UUID
	Summary  string
}

// ContentPlanner creates the daily idea, post, and platform drafts.
type ContentPlanner interface {
	PlanDailyPost(ctx context.Context, req PlanRequest) (PlanResult, error)
}

// MediaCreator generates and attaches media assets to a platform draft.
type MediaCreator interface {
	AttachDailyMedia(ctx context.Context, draftID uuid.UUID, kind domain.MediaKind, includeAudio bool, actor string) ([]uuid.UUID, error)
}

// DraftScheduler optionally approves and schedules a generated draft.
type DraftScheduler interface {
	ApproveAndSchedule(ctx context.Context, draftID uuid.UUID, autoApprove, autoSchedule bool, actor string) error
}

// RunStore persists and queries autopilot run history.
type RunStore interface {
	CreateAutopilotRun(ctx context.Context, run *domain.AutopilotRun) error
	UpdateAutopilotRun(ctx context.Context, run *domain.AutopilotRun) error
	ListAutopilotRuns(ctx context.Context, limit int) ([]domain.AutopilotRun, error)
	LatestAutopilotRun(ctx context.Context) (*domain.AutopilotRun, error)
	HasScheduledAutopilotRunOnDate(ctx context.Context, runDate string) (bool, error)
}

// StuckRunRecoverer is optionally implemented by RunStore to recover running
// rows orphaned by an ungraceful process restart.
type StuckRunRecoverer interface {
	RecoverStuckAutopilotRuns(ctx context.Context, staleBefore time.Time, errMsg string) (int, error)
}

// QueueDepthChecker is optionally implemented by RunStore to pause scheduled
// autopilot runs while enough upcoming scheduled posts are already buffered.
type QueueDepthChecker interface {
	CountUpcomingScheduledEntries(ctx context.Context, platforms []string, from time.Time) (int, error)
}

// Options configures a Service instance.
type Options struct {
	Config      func() Config
	Store       RunStore
	Insights    InsightsReader
	Planner     ContentPlanner
	Media       MediaCreator
	Scheduler   DraftScheduler
	LiveContext LiveContextChecker
	Logger      *slog.Logger
	Now         func() time.Time
	Tick        time.Duration
}

// Service orchestrates scheduled and manual daily autopilot runs.
type Service struct {
	cfgFn       func() Config
	store       RunStore
	insights    InsightsReader
	planner     ContentPlanner
	media       MediaCreator
	scheduler   DraftScheduler
	liveContext LiveContextChecker
	logger      *slog.Logger
	now         func() time.Time
	tick        time.Duration

	mu      sync.Mutex
	running bool
}

// New constructs a new autopilot Service with safe defaults for optional fields.
func New(opts Options) *Service {
	cfgFn := opts.Config
	if cfgFn == nil {
		cfgFn = func() Config { return Config{} }
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	tick := opts.Tick
	if tick <= 0 {
		tick = DefaultTick
	}
	return &Service{
		cfgFn:       cfgFn,
		store:       opts.Store,
		insights:    opts.Insights,
		planner:     opts.Planner,
		media:       opts.Media,
		scheduler:   opts.Scheduler,
		liveContext: opts.LiveContext,
		logger:      logger,
		now:         nowFn,
		tick:        tick,
	}
}

// Run starts the scheduling loop and returns nil when ctx is cancelled.
// Each tick checks whether autopilot is enabled, the configured local
// wall-clock time has reached DailyTime, and no scheduled run already exists
// for the local date.
func (s *Service) recoverStuckRuns(ctx context.Context) {
	rec, ok := s.store.(StuckRunRecoverer)
	if !ok {
		return
	}
	staleBefore := s.now().Add(-stuckRunMaxAge)
	n, err := rec.RecoverStuckAutopilotRuns(ctx, staleBefore, "aborted after restart/timeout")
	if err != nil {
		if ctx.Err() == nil {
			s.logger.Warn("autopilot: recover stuck runs failed", "err", err)
		}
		return
	}
	if n > 0 {
		s.logger.Info("autopilot: recovered stuck running runs", "count", n)
	}
}

func (s *Service) Run(ctx context.Context) error {
	if ctx.Err() != nil {
		return nil
	}
	s.recoverStuckRuns(ctx)
	if err := s.tickOnce(ctx); err != nil && ctx.Err() == nil {
		s.logger.Warn("autopilot: scheduled tick failed", "err", err)
	}

	ticker := time.NewTicker(s.tick)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := s.tickOnce(ctx); err != nil && ctx.Err() == nil {
				s.logger.Warn("autopilot: scheduled tick failed", "err", err)
			}
		}
	}
}

// tickOnce evaluates the schedule once and starts a daily run when due.
func (s *Service) tickOnce(ctx context.Context) error {
	if ctx.Err() != nil {
		return nil
	}
	cfg := normalizeConfig(s.cfgFn())
	if !cfg.Enabled {
		return nil
	}

	now := s.now()
	loc := loadLocation(cfg.Timezone)
	localNow := now.In(loc)
	hour, minute, _ := parseDailyTime(cfg.DailyTime)
	scheduledToday := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), hour, minute, 0, 0, loc)
	if localNow.Before(scheduledToday) {
		return nil
	}

	if !s.tryAcquire() {
		return nil
	}
	defer s.release()

	runDate := localNow.Format("2006-01-02")
	s.recoverStuckRuns(ctx)
	if s.store != nil {
		if cfg.MaxPostsPerDay <= 1 {
			hasRun, err := s.store.HasScheduledAutopilotRunOnDate(ctx, runDate)
			if err != nil {
				return fmt.Errorf("autopilot: check scheduled run for %s: %w", runDate, err)
			}
			if hasRun {
				return nil
			}
		} else {
			completed, err := s.countCompletedOnDate(ctx, runDate, cfg.MaxPostsPerDay)
			if err != nil {
				return fmt.Errorf("autopilot: count completed runs for %s: %w", runDate, err)
			}
			if completed >= cfg.MaxPostsPerDay {
				return nil
			}
		}
		throttled, err := s.shouldThrottleScheduledRetry(ctx, runDate, now)
		if err != nil {
			return fmt.Errorf("autopilot: check scheduled retry cooldown for %s: %w", runDate, err)
		}
		if throttled {
			return nil
		}
	}
	if ctx.Err() != nil {
		return nil
	}

	remaining := 1
	if cfg.MaxPostsPerDay > 1 {
		remaining = cfg.MaxPostsPerDay
		if s.store != nil {
			if completed, cerr := s.countCompletedOnDate(ctx, runDate, cfg.MaxPostsPerDay); cerr == nil {
				remaining = max(0, cfg.MaxPostsPerDay-completed)
			}
		}
	}
	for i := 0; i < remaining; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		iterNow := s.now()
		res, err := s.executeLocked(ctx, domain.AutopilotTriggerSchedule, RunRequest{}, defaultSchedActor, cfg, iterNow, runDate)
		if err != nil {
			if errors.Is(err, store.ErrConflict) {
				s.logger.Debug("autopilot: scheduled run slot already active", "run_date", runDate)
				return nil
			}
			return err
		}
		if res.Status == domain.AutopilotRunSkipped {
			return nil
		}
	}
	return nil
}

// RunNow executes an immediate manual autopilot run.
// It returns ErrAlreadyRunning if another run is currently in flight.
// Unless req.Force is true, it records a skipped run if MaxPostsPerDay has
// already been reached for today in the configured timezone.
func (s *Service) RunNow(ctx context.Context, req RunRequest, actor string) (domain.AutopilotRun, error) {
	if err := ctx.Err(); err != nil {
		return domain.AutopilotRun{}, err
	}
	if !s.tryAcquire() {
		return domain.AutopilotRun{}, ErrAlreadyRunning
	}
	defer s.release()

	cfg := normalizeConfig(s.cfgFn())
	now := s.now()
	loc := loadLocation(cfg.Timezone)
	runDate := now.In(loc).Format("2006-01-02")

	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = defaultManualActor
	}

	return s.executeLocked(ctx, domain.AutopilotTriggerManual, req, actor, cfg, now, runDate)
}

func (s *Service) executeLocked(
	ctx context.Context,
	trigger domain.AutopilotTrigger,
	req RunRequest,
	actor string,
	cfg Config,
	now time.Time,
	runDate string,
) (domain.AutopilotRun, error) {
	if !req.Force && trigger == domain.AutopilotTriggerSchedule {
		if qdc, ok := s.store.(QueueDepthChecker); ok {
			platforms := cleanStrings(cfg.TargetPlatforms)
			maxBuffer := defaultMaxQueuedBuffer * max(1, len(platforms))
			upcoming, qerr := qdc.CountUpcomingScheduledEntries(ctx, platforms, now)
			if qerr != nil {
				s.logger.Warn("autopilot: queue depth check failed", "err", qerr)
			} else if upcoming >= maxBuffer {
				summary := fmt.Sprintf("Warteschlange voll (%d/%d geplante Beiträge) – übersprungen", upcoming, maxBuffer)
				s.logger.Info("autopilot: rolling buffer full; skipping scheduled run",
					"run_date", runDate, "upcoming", upcoming, "max_buffer", maxBuffer)
				return domain.AutopilotRun{
					RunDate:       runDate,
					Trigger:       trigger,
					Status:        domain.AutopilotRunSkipped,
					DraftIDs:      []uuid.UUID{},
					MediaAssetIDs: []uuid.UUID{},
					Summary:       summary,
					TriggeredBy:   actor,
					StartedAt:     now.UTC(),
				}, nil
			}
		}
	}

	if !req.Force && s.store != nil {
		completed, err := s.countCompletedOnDate(ctx, runDate, cfg.MaxPostsPerDay)
		if err != nil {
			return domain.AutopilotRun{}, fmt.Errorf("autopilot: count completed runs for %s: %w", runDate, err)
		}
		if completed >= cfg.MaxPostsPerDay {
			summary := fmt.Sprintf("Tageslimit erreicht (%d/%d Beiträge für %s) – übersprungen", completed, cfg.MaxPostsPerDay, runDate)
			if trigger == domain.AutopilotTriggerSchedule {
				s.logger.Info("autopilot: daily post limit already reached; skipping scheduled run",
					"run_date", runDate, "completed", completed, "max_posts_per_day", cfg.MaxPostsPerDay)
				return domain.AutopilotRun{
					RunDate:       runDate,
					Trigger:       trigger,
					Status:        domain.AutopilotRunSkipped,
					DraftIDs:      []uuid.UUID{},
					MediaAssetIDs: []uuid.UUID{},
					Summary:       summary,
					TriggeredBy:   actor,
					StartedAt:     now.UTC(),
				}, nil
			}
			finished := s.now().UTC()
			skipped := domain.AutopilotRun{
				ID:            uuid.New(),
				RunDate:       runDate,
				Trigger:       trigger,
				Status:        domain.AutopilotRunSkipped,
				DraftIDs:      []uuid.UUID{},
				MediaAssetIDs: []uuid.UUID{},
				Summary:       summary,
				TriggeredBy:   actor,
				StartedAt:     now.UTC(),
				FinishedAt:    &finished,
			}
			if err := s.store.CreateAutopilotRun(ctx, &skipped); err != nil {
				return skipped, fmt.Errorf("autopilot: persist skipped run: %w", err)
			}
			return skipped, nil
		}
	}

	if err := ctx.Err(); err != nil {
		return domain.AutopilotRun{}, err
	}
	run := domain.AutopilotRun{
		ID:            uuid.New(),
		RunDate:       runDate,
		Trigger:       trigger,
		Status:        domain.AutopilotRunRunning,
		DraftIDs:      []uuid.UUID{},
		MediaAssetIDs: []uuid.UUID{},
		TriggeredBy:   actor,
		StartedAt:     now.UTC(),
	}
	if s.store != nil {
		if err := s.store.CreateAutopilotRun(ctx, &run); err != nil {
			return run, fmt.Errorf("autopilot: create run record: %w", err)
		}
	}

	finish := func(status domain.AutopilotRunStatus, summary, errMsg string) {
		finished := s.now().UTC()
		run.Status = status
		run.Summary = summary
		run.Error = errMsg
		run.FinishedAt = &finished
		if s.store != nil {
			persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), persistTimeout)
			defer cancel()
			if err := s.store.UpdateAutopilotRun(persistCtx, &run); err != nil {
				s.logger.Warn("autopilot: failed to persist run update",
					"run_id", run.ID, "status", status, "err", err)
			}
		}
	}

	if s.planner == nil {
		err := errors.New("autopilot: content planner not configured")
		finish(domain.AutopilotRunFailed, "Planung fehlgeschlagen", err.Error())
		return run, err
	}

	var report domain.PostInsightsReport
	var byPillar []domain.PillarPerformance
	if s.insights != nil {
		var ierr error
		report, ierr = s.insights.Report(ctx, cfg.LookbackDays, "", defaultInsightsTop)
		if ierr != nil {
			if ctx.Err() != nil {
				finish(domain.AutopilotRunFailed, "Lauf abgebrochen", ctx.Err().Error())
				return run, ctx.Err()
			}
			s.logger.Warn("autopilot: insights report failed, falling back to default media selection",
				"run_id", run.ID, "err", ierr)
		}
		if br, ok := s.insights.(BreakdownReader); ok {
			bd, berr := br.Breakdown(ctx, cfg.LookbackDays, "")
			if berr != nil {
				if ctx.Err() != nil {
					finish(domain.AutopilotRunFailed, "Lauf abgebrochen", ctx.Err().Error())
					return run, ctx.Err()
				}
				s.logger.Warn("autopilot: insights breakdown failed, falling back to dimension ratios",
					"run_id", run.ID, "err", berr)
			} else {
				byPillar = bd.ByPillar
			}
		}
	}
	if err := ctx.Err(); err != nil {
		finish(domain.AutopilotRunFailed, "Lauf abgebrochen", err.Error())
		return run, err
	}

	var recentRuns []domain.AutopilotRun
	recentLoaded := false
	if s.store != nil {
		if runs, lerr := s.store.ListAutopilotRuns(ctx, maxRunListLimit); lerr == nil {
			recentRuns = runs
			recentLoaded = true
		} else {
			s.logger.Warn("autopilot: failed to load recent runs", "run_id", run.ID, "err", lerr)
		}
	}

	liveCache := make(map[string]bool)
	isLive := func(tag string) bool {
		norm := strings.ToLower(strings.TrimSpace(tag))
		if norm == "" {
			return true
		}
		if ok, seen := liveCache[norm]; seen {
			return ok
		}
		ok := s.checkLiveContext(ctx, norm)
		liveCache[norm] = ok
		return ok
	}

	feedback := ComputeFeedbackSignalsWithPillars(report, byPillar, cfg.Pillars, recentRuns, isLive)
	s.logger.Info("autopilot: feedback evaluated",
		"run_id", run.ID,
		"active", feedback.Active,
		"sample_size", feedback.SampleSize,
		"reason", feedback.Reason,
		"format_mix_capped", feedback.FormatMixCapped,
		"preferred_format_override", feedback.PreferredFormatOverride,
		"starved_pillars", feedback.StarvedPillars,
	)

	formatCapActive := strings.TrimSpace(req.MediaKind) == "" &&
		strings.EqualFold(strings.TrimSpace(cfg.PreferredMediaKind), "auto") &&
		feedback.FormatMixCapped && feedback.PreferredFormatOverride != ""

	// Daily Reel + Post pairing when maxPostsPerDay >= 2 and no explicit
	// mediaKind was forced: guarantee one 10-15s video Reel and one 4:5 image
	// Post each day — unless FormatMixCapped requires rotating away from an
	// over-represented format (>70%).
	forcedDailyKind := ""
	if !formatCapActive &&
		cfg.MaxPostsPerDay >= 2 &&
		strings.TrimSpace(req.MediaKind) == "" &&
		strings.EqualFold(strings.TrimSpace(cfg.PreferredMediaKind), "auto") &&
		recentLoaded {
		todayVideo, todayImage := 0, 0
		for _, r := range recentRuns {
			if r.RunDate != runDate || r.Status != domain.AutopilotRunCompleted || len(r.MediaAssetIDs) == 0 {
				continue
			}
			switch normalizeFeedbackMediaKind(r.SelectedMediaKind) {
			case "video":
				todayVideo++
			case "image":
				todayImage++
			}
		}
		if todayVideo == 0 {
			forcedDailyKind = "video"
		} else if todayImage == 0 {
			forcedDailyKind = "image"
		}
	}

	pillarPreferredKind := forcedDailyKind
	if formatCapActive {
		pillarPreferredKind = feedback.PreferredFormatOverride
	}

	pillar, perr := s.choosePillarForKind(ctx, cfg, req.PillarID, pillarPreferredKind, recentRuns, feedback, isLive)
	if perr != nil {
		finish(domain.AutopilotRunFailed, "Säulenauswahl fehlgeschlagen", perr.Error())
		return run, perr
	}

	preferred := cfg.PreferredMediaKind
	if formatCapActive {
		preferred = feedback.PreferredFormatOverride
	} else if forcedDailyKind != "" {
		preferred = forcedDailyKind
	} else if pillar != nil && strings.TrimSpace(req.MediaKind) == "" {
		if pmk := strings.ToLower(strings.TrimSpace(pillar.PreferredMediaKind)); pmk == "image" || pmk == "video" {
			preferred = pmk
		}
	}
	if strings.TrimSpace(req.MediaKind) != "" {
		preferred = req.MediaKind
	}
	selectedMedia := SelectBestMediaKind(report, preferred)
	if pillar != nil && strings.TrimSpace(req.MediaKind) == "" && strings.EqualFold(strings.TrimSpace(cfg.PreferredMediaKind), "auto") {
		if strings.EqualFold(strings.TrimSpace(pillar.PreferredMediaProvider), brand.PillarMediaSocialCard) && selectedMedia == "none" {
			selectedMedia = "image"
		}
	}
	run.SelectedMediaKind = selectedMedia

	includeAudio := cfg.IncludeAudio
	if req.IncludeAudio != nil {
		includeAudio = *req.IncludeAudio
	}

	platforms := cleanStrings(cfg.TargetPlatforms)
	if pillar != nil && len(cleanStrings(pillar.TargetPlatforms)) > 0 {
		platforms = cleanStrings(pillar.TargetPlatforms)
	}
	if reqPlatforms := cleanStrings(req.Platforms); len(reqPlatforms) > 0 {
		platforms = reqPlatforms
	}

	plan, err := s.planner.PlanDailyPost(ctx, PlanRequest{
		TopicHint: strings.TrimSpace(req.TopicHint),
		Platforms: platforms,
		Insights:  report,
		Actor:     actor,
		Pillar:    pillar,
		EventID:   strings.TrimSpace(req.EventID),
	})
	if err != nil {
		summary := "Planung fehlgeschlagen"
		if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			summary = "Planung abgebrochen"
		}
		s.logger.Error("autopilot: content planning failed", "run_id", run.ID, "err", err)
		finish(domain.AutopilotRunFailed, summary, err.Error())
		return run, err
	}

	if plan.IdeaID != uuid.Nil {
		id := plan.IdeaID
		run.IdeaID = &id
	}
	if plan.PostID != uuid.Nil {
		id := plan.PostID
		run.PostID = &id
	}
	if len(plan.DraftIDs) > 0 {
		run.DraftIDs = append([]uuid.UUID{}, plan.DraftIDs...)
	} else {
		run.DraftIDs = []uuid.UUID{}
	}

	var warnings []string
	cancelSummary := func() string {
		base := strings.TrimSpace(plan.Summary)
		if base == "" {
			base = fmt.Sprintf("%d Draft(s) erstellt (Medientyp: %s)", len(run.DraftIDs), selectedMedia)
		}
		if len(run.MediaAssetIDs) > 0 {
			base = fmt.Sprintf("%s; %d Medien-Asset(s) angehängt", base, len(run.MediaAssetIDs))
		}
		if len(warnings) > 0 {
			base = fmt.Sprintf("%s; Hinweise: %s", base, strings.Join(warnings, "; "))
		}
		return base + "; Lauf abgebrochen"
	}

	if err := ctx.Err(); err != nil {
		finish(domain.AutopilotRunFailed, cancelSummary(), err.Error())
		return run, err
	}

	if s.media != nil && selectedMedia != "none" && len(run.DraftIDs) > 0 {
		kind := domain.MediaKind(selectedMedia)
		if kind.Valid() {
			for _, draftID := range run.DraftIDs {
				if draftID == uuid.Nil {
					continue
				}
				if err := ctx.Err(); err != nil {
					finish(domain.AutopilotRunFailed, cancelSummary(), err.Error())
					return run, err
				}
				var (
					assetIDs []uuid.UUID
					merr     error
				)
				if pmc, ok := s.media.(PillarMediaCreator); ok {
					attachReq := MediaAttachRequest{
						DraftID:         draftID,
						Kind:            kind,
						IncludeAudio:    includeAudio,
						Actor:           actor,
						VideoModel:      strings.TrimSpace(req.VideoModel),
						BrowserAuthMode: strings.ToLower(strings.TrimSpace(req.BrowserAuthMode)),
						BrowserRoutes:   append([]string(nil), req.BrowserRoutes...),
						EventID:         strings.TrimSpace(req.EventID),
					}
					if pillar != nil {
						attachReq.PreferredProvider = strings.ToLower(strings.TrimSpace(pillar.PreferredMediaProvider))
						attachReq.PreferredCardTemplate = strings.ToLower(strings.TrimSpace(pillar.PreferredCardTemplate))
						attachReq.PillarID = pillar.ID
						attachReq.PillarName = pillar.Name
						if attachReq.VideoModel == "" {
							attachReq.VideoModel = strings.TrimSpace(pillar.PreferredVideoModel)
						}
						if attachReq.BrowserAuthMode == "" {
							attachReq.BrowserAuthMode = strings.ToLower(strings.TrimSpace(pillar.BrowserAuthMode))
						}
						if len(attachReq.BrowserRoutes) == 0 && len(pillar.BrowserRoutes) > 0 {
							attachReq.BrowserRoutes = append([]string(nil), pillar.BrowserRoutes...)
						}
					}
					assetIDs, merr = pmc.AttachDailyMediaWithOptions(ctx, attachReq)
				} else {
					assetIDs, merr = s.media.AttachDailyMedia(ctx, draftID, kind, includeAudio, actor)
				}
				if merr != nil {
					if err := ctx.Err(); err != nil {
						finish(domain.AutopilotRunFailed, cancelSummary(), err.Error())
						return run, err
					}
					s.logger.Warn("autopilot: media creation failed, keeping text draft",
						"run_id", run.ID, "draft_id", draftID, "kind", kind, "err", merr)
					warnings = append(warnings, fmt.Sprintf("Medienfehler für Draft %s: %v", draftID, merr))
					continue
				}
				run.MediaAssetIDs = append(run.MediaAssetIDs, assetIDs...)
			}
		}
	}

	// Safe review-first default: do not invoke Scheduler unless AutoApprove or AutoSchedule is enabled.
	scheduleAttempted, scheduleSucceeded := 0, 0
	if s.scheduler != nil && (cfg.AutoApprove || cfg.AutoSchedule) {
		for _, draftID := range run.DraftIDs {
			if draftID == uuid.Nil {
				continue
			}
			if err := ctx.Err(); err != nil {
				finish(domain.AutopilotRunFailed, cancelSummary(), err.Error())
				return run, err
			}
			scheduleAttempted++
			if serr := s.scheduler.ApproveAndSchedule(ctx, draftID, cfg.AutoApprove, cfg.AutoSchedule, actor); serr != nil {
				if err := ctx.Err(); err != nil {
					finish(domain.AutopilotRunFailed, cancelSummary(), err.Error())
					return run, err
				}
				s.logger.Warn("autopilot: draft approve/schedule failed",
					"run_id", run.ID, "draft_id", draftID, "err", serr)
				warnings = append(warnings, fmt.Sprintf("Freigabe-/Planungsfehler für Draft %s: %v", draftID, serr))
				continue
			}
			scheduleSucceeded++
		}
	}

	summary := formatPillarSummary(pillar, strings.TrimSpace(plan.Summary))
	if strings.TrimSpace(plan.Summary) == "" {
		attachedKind := run.SelectedMediaKind
		if attachedKind != "" && attachedKind != "none" && len(run.MediaAssetIDs) == 0 {
			attachedKind = "none"
		}
		summary = formatPillarSummary(pillar, fmt.Sprintf("%d Draft(s) erstellt (Medientyp: %s)", len(run.DraftIDs), attachedKind))
	}
	if len(run.MediaAssetIDs) > 0 {
		summary = fmt.Sprintf("%s; %d Medien-Asset(s) angehängt", summary, len(run.MediaAssetIDs))
	}
	if note := formatFeedbackSummaryNote(feedback); note != "" {
		summary = fmt.Sprintf("%s; %s", summary, note)
	}
	if len(warnings) > 0 {
		summary = fmt.Sprintf("%s; Hinweise: %s", summary, strings.Join(warnings, "; "))
	}

	if (cfg.AutoApprove || cfg.AutoSchedule) && scheduleAttempted > 0 && scheduleSucceeded == 0 {
		errMsg := strings.Join(warnings, "; ")
		finish(domain.AutopilotRunFailed, summary, errMsg)
		return run, errors.New(errMsg)
	}

	finish(domain.AutopilotRunCompleted, summary, "")
	return run, nil
}

// ListRuns returns recent autopilot runs up to limit.
func (s *Service) ListRuns(ctx context.Context, limit int) ([]domain.AutopilotRun, error) {
	if limit <= 0 {
		limit = DefaultRunListLimit
	}
	if limit > maxRunListLimit {
		limit = maxRunListLimit
	}
	if s.store == nil {
		return []domain.AutopilotRun{}, nil
	}
	runs, err := s.store.ListAutopilotRuns(ctx, limit)
	if err != nil {
		return nil, err
	}
	if runs == nil {
		runs = []domain.AutopilotRun{}
	}
	return runs, nil
}

// Status returns the current autopilot configuration, next scheduled run time,
// latest run, and recent run history.
func (s *Service) Status(ctx context.Context) (domain.AutopilotStatus, error) {
	cfg := normalizeConfig(s.cfgFn())
	platforms := cleanStrings(cfg.TargetPlatforms)

	status := domain.AutopilotStatus{
		Enabled:            cfg.Enabled,
		DailyTime:          cfg.DailyTime,
		Timezone:           cfg.Timezone,
		LookbackDays:       cfg.LookbackDays,
		MaxPostsPerDay:     cfg.MaxPostsPerDay,
		TargetPlatforms:    platforms,
		PreferredMediaKind: cfg.PreferredMediaKind,
		IncludeAudio:       cfg.IncludeAudio,
		AutoApprove:        cfg.AutoApprove,
		AutoSchedule:       cfg.AutoSchedule,
		NextRunAt:          nextRunAt(s.now(), cfg),
		RecentRuns:         []domain.AutopilotRun{},
	}

	if s.store != nil {
		latest, err := s.store.LatestAutopilotRun(ctx)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return status, fmt.Errorf("autopilot: latest run: %w", err)
		}
		if err == nil {
			status.LastRun = latest
		}

		recent, err := s.store.ListAutopilotRuns(ctx, 10)
		if err != nil {
			return status, fmt.Errorf("autopilot: recent runs: %w", err)
		}
		if recent != nil {
			status.RecentRuns = recent
		}
	}

	return status, nil
}

// SelectBestMediaKind picks the media kind for a daily post.
// Explicit values ("none", "image", "video", "audio") are returned verbatim.
// For "auto" (or empty), it selects the top-performing kind from report.ByMediaKind
// (mapping "mux" to "video"). It skips "text-only" when a rich media kind
// performs at least as well, and falls back to "image" when there is insufficient
// data (< 2 total posts).
func SelectBestMediaKind(report domain.PostInsightsReport, preferred string) string {
	pref := strings.ToLower(strings.TrimSpace(preferred))
	switch pref {
	case "none", "image", "video", "audio":
		return pref
	}

	type agg struct {
		posts       int
		scoreWeight float64
	}
	buckets := make(map[string]*agg)
	totalPosts := 0

	for _, item := range report.ByMediaKind {
		if item.Posts <= 0 || math.IsNaN(item.AvgScore) || math.IsInf(item.AvgScore, 0) {
			continue
		}
		score := item.AvgScore
		if score < 0 {
			score = 0
		}
		weighted := score * float64(item.Posts)
		if math.IsNaN(weighted) || math.IsInf(weighted, 0) {
			continue
		}
		rawKind := strings.TrimSpace(item.MediaKind)
		var kind string
		if rawKind == "" {
			kind = "text-only"
		} else {
			kind = normalizeFeedbackMediaKind(rawKind)
			if kind == "" {
				continue
			}
		}
		a, ok := buckets[kind]
		if !ok {
			a = &agg{}
			buckets[kind] = a
		}
		nextSum := a.scoreWeight + weighted
		if math.IsNaN(nextSum) || math.IsInf(nextSum, 0) {
			continue
		}
		a.posts += item.Posts
		a.scoreWeight = nextSum
		totalPosts += item.Posts
	}

	if totalPosts < minPostsForBestKind {
		return "image"
	}

	collect := func(minPosts int) []mediaCandidate {
		var out []mediaCandidate
		for kind, a := range buckets {
			if a.posts < minPosts {
				continue
			}
			avg := a.scoreWeight / float64(a.posts)
			if math.IsNaN(avg) || math.IsInf(avg, 0) {
				continue
			}
			out = append(out, mediaCandidate{
				kind:     kind,
				posts:    a.posts,
				avgScore: avg,
			})
		}
		return out
	}

	candidates := collect(minPostsForBestKind)
	if len(candidates) == 0 {
		candidates = collect(1)
	}
	if len(candidates) == 0 {
		return "image"
	}

	var bestMedia *mediaCandidate
	var textOnly *mediaCandidate
	for i := range candidates {
		c := &candidates[i]
		if c.kind == "text-only" {
			textOnly = c
			continue
		}
		if bestMedia == nil || isBetterCandidate(*c, *bestMedia) {
			bestMedia = c
		}
	}

	if bestMedia == nil {
		return "none"
	}
	if textOnly != nil && textOnly.avgScore > bestMedia.avgScore {
		return "none"
	}
	return bestMedia.kind
}

type mediaCandidate struct {
	kind     string
	posts    int
	avgScore float64
}

func isBetterCandidate(a, b mediaCandidate) bool {
	if a.avgScore != b.avgScore {
		return a.avgScore > b.avgScore
	}
	if a.posts != b.posts {
		return a.posts > b.posts
	}
	return mediaPriority(a.kind) > mediaPriority(b.kind)
}

func mediaPriority(kind string) int {
	switch kind {
	case "video":
		return 3
	case "image":
		return 2
	case "audio":
		return 1
	default:
		return 0
	}
}

type completedCounter interface {
	CountCompletedAutopilotRunsOnDate(ctx context.Context, runDate string) (int, error)
}

func (s *Service) shouldThrottleScheduledRetry(ctx context.Context, runDate string, now time.Time) (bool, error) {
	runs, err := s.store.ListAutopilotRuns(ctx, maxRunListLimit)
	if err != nil {
		return false, err
	}
	failures := 0
	var lastFailure time.Time
	for _, r := range runs {
		if r.RunDate != runDate || r.Trigger != domain.AutopilotTriggerSchedule || r.Status != domain.AutopilotRunFailed {
			continue
		}
		failures++
		ts := r.StartedAt
		if r.FinishedAt != nil && !r.FinishedAt.IsZero() {
			ts = *r.FinishedAt
		}
		if ts.After(lastFailure) {
			lastFailure = ts
		}
	}
	if failures >= maxScheduledFailures {
		return true, nil
	}
	if failures > 0 && !lastFailure.IsZero() && now.Sub(lastFailure) < scheduledRetryCooldown {
		return true, nil
	}
	return false, nil
}

func (s *Service) countCompletedOnDate(ctx context.Context, runDate string, _ int) (int, error) {
	if cc, ok := s.store.(completedCounter); ok {
		return cc.CountCompletedAutopilotRunsOnDate(ctx, runDate)
	}
	runs, err := s.store.ListAutopilotRuns(ctx, maxRunListLimit)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, r := range runs {
		if r.RunDate == runDate && r.Status == domain.AutopilotRunCompleted {
			count++
		}
	}
	return count, nil
}

func (s *Service) tryAcquire() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return false
	}
	s.running = true
	return true
}

func (s *Service) release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running = false
}

func normalizeConfig(cfg Config) Config {
	hour, min, ok := parseDailyTime(cfg.DailyTime)
	if !ok {
		cfg.DailyTime = DefaultDailyTime
	} else {
		cfg.DailyTime = fmt.Sprintf("%02d:%02d", hour, min)
	}
	cfg.Timezone = strings.TrimSpace(cfg.Timezone)
	if cfg.Timezone == "" {
		cfg.Timezone = DefaultTimezone
	}
	if _, err := time.LoadLocation(cfg.Timezone); err != nil {
		cfg.Timezone = DefaultTimezone
	}
	if cfg.LookbackDays <= 0 {
		cfg.LookbackDays = DefaultLookbackDays
	} else if cfg.LookbackDays > maxLookbackDays {
		cfg.LookbackDays = maxLookbackDays
	}
	if cfg.MaxPostsPerDay <= 0 {
		cfg.MaxPostsPerDay = DefaultMaxPostsPerDay
	}
	pref := strings.ToLower(strings.TrimSpace(cfg.PreferredMediaKind))
	switch pref {
	case "auto", "none", "image", "video", "audio":
		cfg.PreferredMediaKind = pref
	default:
		cfg.PreferredMediaKind = DefaultPreferredMediaKind
	}
	cfg.TargetPlatforms = cleanStrings(cfg.TargetPlatforms)
	return cfg
}

func nextRunAt(now time.Time, cfg Config) *time.Time {
	if !cfg.Enabled {
		return nil
	}
	loc := loadLocation(cfg.Timezone)
	localNow := now.In(loc)
	hour, minute, ok := parseDailyTime(cfg.DailyTime)
	if !ok {
		hour, minute, _ = parseDailyTime(DefaultDailyTime)
	}
	candidate := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), hour, minute, 0, 0, loc)
	if !localNow.Before(candidate) {
		candidate = time.Date(localNow.Year(), localNow.Month(), localNow.Day()+1, hour, minute, 0, 0, loc)
	}
	return &candidate
}

func parseDailyTime(s string) (hour, minute int, ok bool) {
	s = strings.TrimSpace(s)
	parts := strings.Split(s, ":")
	if len(parts) != 2 {
		return 0, 0, false
	}
	h, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || h < 0 || h > 23 {
		return 0, 0, false
	}
	m, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil || m < 0 || m > 59 {
		return 0, 0, false
	}
	return h, m, true
}

func loadLocation(tz string) *time.Location {
	tz = strings.TrimSpace(tz)
	if tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	if loc, err := time.LoadLocation(DefaultTimezone); err == nil {
		return loc
	}
	return time.UTC
}

func cleanStrings(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}
