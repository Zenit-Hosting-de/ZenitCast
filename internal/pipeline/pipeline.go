// Package pipeline turns source items into ideas and ideas into platform
// drafts with the help of LLM jobs. It builds the prompts (brand voice,
// task template, platform rules, input data, output contract), enqueues the
// jobs and handles their results: ideas become idea rows, drafts become
// platform_draft rows that are submitted for review.
package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// ActorPipeline is the actor of drafts and review events the pipeline
// creates on its own.
const ActorPipeline = "system:pipeline"

// DefaultIdeasPerItem is the number of ideas requested per source item.
const DefaultIdeasPerItem = 3

// Input limits for prompts (runes).
const (
	maxPromptContent = 8000
	maxPromptSummary = 2000
)

// Errors. ErrInvalidInput (422) is wrapped by *InputError; ErrIdeaState
// and ErrNotRegenerable match store.ErrConflict and review.ErrInvalidTransition
// respectively (409).
var (
	ErrInvalidInput   = errors.New("pipeline: invalid input")
	ErrIdeaState      = fmt.Errorf("%w: idea is not NEW", store.ErrConflict)
	ErrNotRegenerable = fmt.Errorf("%w: draft cannot be regenerated while publishing or published", review.ErrInvalidTransition)
	ErrNoPlatforms    = fmt.Errorf("%w: no target platform", ErrInvalidInput)
)

// InputError is a validation error with a German message for a field.
type InputError struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

func (e *InputError) Error() string { return e.Path + ": " + e.Message }

// Unwrap makes errors.Is(err, ErrInvalidInput) true.
func (e *InputError) Unwrap() error { return ErrInvalidInput }

// Enqueuer enqueues LLM jobs; *jobs.Client implements it.
type Enqueuer interface {
	EnqueueSpec(ctx context.Context, s jobs.Spec) (*domain.LLMJob, error)
}

// Registrar registers result handlers; *jobs.ResultConsumer implements it.
type Registrar interface {
	Register(task string, h jobs.Handler)
}

// PerformanceFeedback supplies condensed performance learnings from published
// posts to enrich future LLM prompts; *analytics.FeedbackAnalyzer implements it.
type PerformanceFeedback interface {
	PromptLearnings(ctx context.Context, platform string) (string, error)
}

// Options configure a Service.
type Options struct {
	// Store (required).
	Store *store.Store
	// Jobs (required) enqueues LLM jobs, e.g. *jobs.Client.
	Jobs Enqueuer
	// Config (required) supplies brand, platforms and prompts, e.g.
	// *settings.Service.
	Config Config
	// Review (default review.New(Store, review.Options{})).
	Review *review.Service
	// Registry (optional) supplies connector validation, limits and
	// display names.
	Registry *publish.Registry
	// Media (optional) generates image, video and audio assets for drafts via
	// configured MCP media providers.
	Media MediaGenerator
	// Prompts (default &PromptBuilder{Registry: Registry}).
	Prompts *PromptBuilder
	// Feedback (optional) injects performance learnings into prompts for
	// ideas, drafts, draft-variants and rewrites. Failures are logged and
	// ignored (graceful fallback).
	Feedback PerformanceFeedback
	// UTM builds the links of drafts.
	UTM UTMBuilder
	// IdeasPerItem (default 3).
	IdeasPerItem int
	// BackgroundLimit caps the background knowledge from context feeds
	// in one prompt (characters; default DefaultBackgroundLimit).
	BackgroundLimit int
	// AutoScheduler plans auto-approved crosspost drafts automatically
	// (optional; *schedule.Service implements it).
	AutoScheduler AutoScheduler
	// Now returns the current time (default time.Now).
	Now    func() time.Time
	Logger *slog.Logger
}

// Service runs the idea and draft flows.
type Service struct {
	opts Options
	st   *store.Store
	log  *slog.Logger

	schedMu   sync.RWMutex
	autoSched AutoScheduler
}

// New validates the options.
func New(opts Options) (*Service, error) {
	if opts.Store == nil || opts.Jobs == nil || opts.Config == nil {
		return nil, errors.New("pipeline: Store, Jobs and Config are required")
	}
	if opts.Review == nil {
		opts.Review = review.New(opts.Store, review.Options{})
	}
	if opts.Prompts == nil {
		opts.Prompts = &PromptBuilder{Registry: opts.Registry}
	}
	if opts.BackgroundLimit <= 0 {
		opts.BackgroundLimit = DefaultBackgroundLimit
	}
	if opts.IdeasPerItem <= 0 {
		opts.IdeasPerItem = DefaultIdeasPerItem
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Service{
		opts:      opts,
		st:        opts.Store,
		log:       opts.Logger.With("component", "pipeline"),
		autoSched: opts.AutoScheduler,
	}, nil
}

// SetAutoScheduler configures the AutoScheduler used for auto-scheduling
// approved crosspost drafts. Safe for concurrent use.
func (s *Service) SetAutoScheduler(a AutoScheduler) {
	s.schedMu.Lock()
	s.autoSched = a
	s.schedMu.Unlock()
}

func (s *Service) autoScheduler() AutoScheduler {
	s.schedMu.RLock()
	defer s.schedMu.RUnlock()
	return s.autoSched
}

// Prompts returns the prompt builder.
func (s *Service) Prompts() *PromptBuilder { return s.opts.Prompts }

// Media returns the configured media generator (may be nil).
func (s *Service) Media() MediaGenerator { return s.opts.Media }

// Register registers the result handlers of the tasks ideas, drafts,
// draft-variants and rewrite.
func (s *Service) Register(r Registrar) {
	r.Register(domain.TaskIdeas, s.HandleIdeas)
	r.Register(domain.TaskDrafts, s.HandleDrafts)
	r.Register(domain.TaskDraftVariants, s.HandleDrafts)
	r.Register(domain.TaskRewrite, s.HandleRewrite)
}

// Correlations stored with the jobs (llm_job.correlation).
type (
	// IdeasCorrelation belongs to an ideas job.
	IdeasCorrelation struct {
		SourceItemID uuid.UUID  `json:"sourceItemId"`
		SourceID     uuid.UUID  `json:"sourceId"`
		CampaignID   *uuid.UUID `json:"campaignId,omitempty"`
	}
	// DraftsCorrelation belongs to a drafts or draft-variants job.
	DraftsCorrelation struct {
		PostID          uuid.UUID `json:"postId"`
		IdeaID          uuid.UUID `json:"ideaId"`
		Platform        string    `json:"platform"`
		Variants        bool      `json:"variants,omitempty"`
		Actor           string    `json:"actor,omitempty"`
		MediaFormat     string    `json:"mediaFormat,omitempty"`
		AspectRatio     string    `json:"aspectRatio,omitempty"`
		AutoApprove     bool      `json:"autoApprove,omitempty"`
		AutoSchedule    bool      `json:"autoSchedule,omitempty"`
		QualityMinScore int       `json:"qualityMinScore,omitempty"`
	}
	// RewriteCorrelation belongs to a rewrite job.
	RewriteCorrelation struct {
		DraftID  uuid.UUID `json:"draftId"`
		PostID   uuid.UUID `json:"postId"`
		Platform string    `json:"platform"`
		Hint     string    `json:"hint,omitempty"`
		Actor    string    `json:"actor,omitempty"`
		// OriginJobID is the drafts or draft-variants job that created the
		// draft. A regenerate replaces the draft's llm_job_id, so this keeps
		// HandleDrafts idempotent when it runs again after a regenerate.
		OriginJobID *uuid.UUID `json:"originJobId,omitempty"`
	}
)

// Prompt data shapes (marshalled into the data block).
type (
	promptSource struct {
		Name        string `json:"name,omitempty"`
		Title       string `json:"title,omitempty"`
		URL         string `json:"url,omitempty"`
		PublishedAt string `json:"publishedAt,omitempty"`
		Summary     string `json:"summary,omitempty"`
		Content     string `json:"content,omitempty"`
	}
	promptCampaign struct {
		Name        string `json:"name"`
		Description string `json:"description,omitempty"`
	}
	promptIdea struct {
		Title string `json:"title"`
		Angle string `json:"angle,omitempty"`
		Notes string `json:"notes,omitempty"`
	}
)

func sourceData(src *domain.Source, item *domain.SourceItem) *promptSource {
	if item == nil {
		return nil
	}
	ps := &promptSource{Title: item.Title, URL: item.URL,
		Summary: truncate(item.Summary, maxPromptSummary), Content: truncate(item.Content, maxPromptContent)}
	if ps.Content == ps.Summary {
		ps.Content = ""
	}
	if item.PublishedAt != nil {
		ps.PublishedAt = item.PublishedAt.UTC().Format("2006-01-02")
	}
	if src != nil {
		ps.Name = src.Name
	}
	return ps
}

func campaignData(c *domain.Campaign) *promptCampaign {
	if c == nil {
		return nil
	}
	return &promptCampaign{Name: c.Name, Description: c.Description}
}

func truncate(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if n <= 0 || len(r) <= n {
		return string(r)
	}
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

// background returns the active background knowledge of the enabled
// context feed sources for a prompt, newest snapshot first and capped at
// BackgroundLimit. Errors are logged: a prompt without background
// knowledge is better than no idea at all.
func (s *Service) background(ctx context.Context) []BackgroundEntry {
	list, err := s.st.ListSourceContexts(ctx, true)
	if err != nil {
		s.log.Warn("load background knowledge", "err", err)
		return nil
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].UpdatedAt.After(list[j].UpdatedAt) })
	now := time.Now()
	var entries []BackgroundEntry
	for _, c := range list {
		for _, e := range c.Entries {
			if e.Active(now) {
				entries = append(entries, BackgroundEntry{Source: c.SourceName, Title: e.Title, Text: e.Text, URL: e.URL})
			}
		}
	}
	out, dropped, shortened := CapBackground(entries, s.opts.BackgroundLimit)
	if dropped > 0 || shortened {
		s.log.Info("background knowledge truncated", "entries", len(entries), "kept", len(out), "dropped", dropped,
			"shortened", shortened, "limit", s.opts.BackgroundLimit)
	}
	return out
}

const feedbackTimeout = 5 * time.Second

// performanceLearnings fetches condensed learnings for platform ("" = all
// platforms). Errors or missing feedback gracefully fall back to "".
func (s *Service) performanceLearnings(ctx context.Context, platform string) string {
	if s.opts.Feedback == nil {
		return ""
	}
	fctx, cancel := context.WithTimeout(ctx, feedbackTimeout)
	defer cancel()
	text, err := s.opts.Feedback.PromptLearnings(fctx, platform)
	if err != nil {
		if s.log != nil {
			s.log.Warn("load performance learnings", "platform", platform, "err", err)
		}
		return ""
	}
	return strings.TrimSpace(text)
}

// ---- ideas ----------------------------------------------------------------

// GenerateIdeas enqueues an ideas job for a source item. The source's
// default campaign and target platforms are passed to the model. It
// implements source.IdeaGenerator.
func (s *Service) GenerateIdeas(ctx context.Context, item domain.SourceItem) (*domain.LLMJob, error) {
	src, err := s.st.GetSource(ctx, item.SourceID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	var campaign *domain.Campaign
	if src != nil && src.DefaultCampaignID != nil {
		if campaign, err = s.st.GetCampaign(ctx, *src.DefaultCampaignID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
	}
	platforms, _ := s.defaultPlatforms(src)
	names := make([]string, len(platforms))
	for i, p := range platforms {
		names[i] = s.opts.Prompts.PlatformName(p)
	}
	vars := map[string]string{
		"count":     fmt.Sprint(s.opts.IdeasPerItem),
		"platforms": strings.Join(names, ", "),
		"campaign":  "keine",
	}
	if len(names) == 0 {
		vars["platforms"] = "noch offen"
	}
	if campaign != nil {
		vars["campaign"] = campaign.Name
	}
	data := struct {
		Source          *promptSource   `json:"source"`
		Campaign        *promptCampaign `json:"campaign,omitempty"`
		TargetPlatforms []string        `json:"targetPlatforms,omitempty"`
	}{sourceData(src, &item), campaignData(campaign), platforms}
	prompt, err := s.opts.Prompts.Build(s.opts.Config, PromptRequest{Task: domain.TaskIdeas, Vars: vars, Data: data,
		Background: s.background(ctx), PerformanceLearnings: s.performanceLearnings(ctx, "")})
	if err != nil {
		return nil, err
	}
	schema, err := s.opts.Prompts.SchemaFor(domain.TaskIdeas)
	if err != nil {
		return nil, err
	}
	corr := IdeasCorrelation{SourceItemID: item.ID, SourceID: item.SourceID}
	if campaign != nil {
		corr.CampaignID = &campaign.ID
	}
	return s.opts.Jobs.EnqueueSpec(ctx, jobs.Spec{Task: domain.TaskIdeas, Prompt: prompt, Schema: schema,
		ExpectJSON: true, Correlation: corr})
}

type ideasAnswer struct {
	Ideas []struct {
		Title string `json:"title"`
		Angle string `json:"angle"`
		Notes string `json:"notes"`
	} `json:"ideas"`
}

// HandleIdeas is the result handler of the ideas task: it creates one idea
// (status NEW, origin LLM) per proposed idea. Fan-out answers are merged
// and de-duplicated by title. It is idempotent per job.
func (s *Service) HandleIdeas(ctx context.Context, job domain.LLMJob, res jobs.Result) error {
	if res.Status != domain.JobDone {
		s.log.Warn("ideas job failed", "job", job.ID, "err", res.Error)
		return nil
	}
	var corr IdeasCorrelation
	if err := json.Unmarshal(job.Correlation, &corr); err != nil || corr.SourceItemID == uuid.Nil {
		s.log.Error("ideas job without valid correlation", "job", job.ID, "err", err)
		return nil
	}
	seen := map[string]bool{}
	var ideas []domain.Idea
	for _, a := range answers(res) {
		var ans ideasAnswer
		if err := json.Unmarshal(a.JSON, &ans); err != nil {
			s.log.Warn("ideas answer does not match the schema", "job", job.ID, "adapter", a.Adapter, "err", err)
			continue
		}
		for _, i := range ans.Ideas {
			title := truncate(i.Title, 200)
			key := strings.ToLower(title)
			if title == "" || seen[key] {
				continue
			}
			seen[key] = true
			itemID := corr.SourceItemID
			jobID := job.ID
			ideas = append(ideas, domain.Idea{SourceItemID: &itemID, CampaignID: corr.CampaignID, Title: title,
				Angle: truncate(i.Angle, 2000), Notes: truncate(i.Notes, 4000), Status: domain.IdeaNew,
				Origin: domain.OriginLLM, LLMJobID: &jobID, CreatedBy: ActorPipeline})
		}
	}
	if len(ideas) == 0 {
		s.log.Warn("ideas job returned no usable idea", "job", job.ID)
		return nil
	}
	if _, err := s.st.GetSourceItem(ctx, corr.SourceItemID); errors.Is(err, store.ErrNotFound) {
		s.log.Info("source item of ideas job is gone", "job", job.ID, "item", corr.SourceItemID)
		return nil
	} else if err != nil {
		return err
	}
	if corr.CampaignID != nil {
		if _, err := s.st.GetCampaign(ctx, *corr.CampaignID); errors.Is(err, store.ErrNotFound) {
			for i := range ideas {
				ideas[i].CampaignID = nil
			}
		} else if err != nil {
			return err
		}
	}
	return s.st.WithTx(ctx, func(q *store.Store) error {
		existing, err := q.ListIdeas(ctx, store.IdeaFilter{SourceItemID: &corr.SourceItemID, Limit: 1000})
		if err != nil {
			return err
		}
		for _, e := range existing {
			if e.LLMJobID != nil && *e.LLMJobID == job.ID {
				return nil // already handled
			}
		}
		for i := range ideas {
			if err := q.CreateIdea(ctx, &ideas[i]); err != nil {
				return err
			}
		}
		return nil
	})
}

// ---- manual ideas and acceptance -----------------------------------------

// ManualIdeaInput is the body of POST /api/ideas.
type ManualIdeaInput struct {
	Title      string     `json:"title"`
	Angle      string     `json:"angle"`
	Notes      string     `json:"notes"`
	CampaignID *uuid.UUID `json:"campaignId,omitempty"`
	TargetURL  string     `json:"targetUrl,omitempty"`
	// Platforms to draft for; empty = all enabled platforms.
	Platforms []string `json:"platforms"`
	// Variants requests one draft per adapter (task draft-variants).
	Variants bool `json:"variants,omitempty"`
}

// AcceptResult is the answer of accepting an idea.
type AcceptResult struct {
	PostID uuid.UUID   `json:"postId"`
	JobIDs []uuid.UUID `json:"jobIds"`
	// SkippedPlatforms are target platforms of the source that are
	// disabled and got no draft.
	SkippedPlatforms []string `json:"skippedPlatforms,omitempty"`
}

// CreateManualIdea creates an idea (origin MANUAL, status ACCEPTED), a post
// with the given target URL and campaign, and one drafts job per platform.
// The returned AcceptResult is non-nil whenever the idea was created; on
// an enqueue error it holds the jobs enqueued so far.
func (s *Service) CreateManualIdea(ctx context.Context, in ManualIdeaInput, actor string) (*domain.Idea, *AcceptResult, error) {
	in.Title = strings.TrimSpace(in.Title)
	in.TargetURL = strings.TrimSpace(in.TargetURL)
	if in.Title == "" {
		return nil, nil, &InputError{Path: "title", Message: "Gib einen Titel ein."}
	}
	if len([]rune(in.Title)) > 200 {
		return nil, nil, &InputError{Path: "title", Message: "Der Titel darf höchstens 200 Zeichen lang sein."}
	}
	if in.TargetURL != "" {
		if !validURL(in.TargetURL) {
			return nil, nil, &InputError{Path: "targetUrl", Message: "Gib eine vollständige http- oder https-Adresse ein."}
		}
	}
	var campaign *domain.Campaign
	if in.CampaignID != nil {
		c, err := s.st.GetCampaign(ctx, *in.CampaignID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil, &InputError{Path: "campaignId", Message: "Die Kampagne gibt es nicht."}
		}
		if err != nil {
			return nil, nil, err
		}
		campaign = c
	}
	platforms, _, err := s.resolvePlatforms(in.Platforms, nil)
	if err != nil {
		return nil, nil, err
	}
	if actor == "" {
		actor = ActorPipeline
	}
	idea := &domain.Idea{CampaignID: in.CampaignID, Title: in.Title, Angle: truncate(in.Angle, 2000),
		Notes: truncate(in.Notes, 4000), Status: domain.IdeaAccepted, Origin: domain.OriginManual, CreatedBy: actor}
	post := &domain.Post{CampaignID: in.CampaignID, TargetURL: in.TargetURL}
	err = s.st.WithTx(ctx, func(q *store.Store) error {
		if err := q.CreateIdea(ctx, idea); err != nil {
			return err
		}
		post.IdeaID = idea.ID
		return q.CreatePost(ctx, post)
	})
	if err != nil {
		return nil, nil, err
	}
	res, queued, err := s.enqueueDrafts(ctx, *post, *idea, nil, nil, campaign, platforms, in.Variants, actor)
	if err != nil && !queued {
		// Without any job the idea would never get drafts: do not keep it.
		if derr := s.st.DeleteIdea(context.WithoutCancel(ctx), idea.ID); derr != nil {
			return idea, res, errors.Join(err, derr)
		}
		return nil, nil, err
	}
	return idea, res, err
}

// AcceptIdea accepts a NEW idea: it moves it to ACCEPTED, creates a post
// (target URL = the source item's URL, campaign = the idea's campaign) and
// enqueues one job per platform: task draft-variants when variants is set
// (the router fans out to several adapters), else drafts. Empty platforms
// mean the source's target platforms (disabled ones are skipped and listed
// in AcceptResult.SkippedPlatforms), else all enabled platforms.
// It returns ErrIdeaState (matches store.ErrConflict) unless the idea is
// NEW, *InputError for unknown platforms and store.ErrNotFound.
func (s *Service) AcceptIdea(ctx context.Context, ideaID uuid.UUID, platforms []string, variants bool, actor string) (*AcceptResult, error) {
	idea, err := s.st.GetIdea(ctx, ideaID)
	if err != nil {
		return nil, err
	}
	if idea.Status != domain.IdeaNew {
		return nil, ErrIdeaState
	}
	item, src, err := s.itemAndSource(ctx, idea.SourceItemID)
	if err != nil {
		return nil, err
	}
	platforms, skipped, err := s.resolvePlatforms(platforms, src)
	if err != nil {
		return nil, err
	}
	var campaign *domain.Campaign
	if idea.CampaignID != nil {
		if campaign, err = s.st.GetCampaign(ctx, *idea.CampaignID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
	}
	post := &domain.Post{IdeaID: idea.ID, CampaignID: idea.CampaignID}
	if campaign == nil {
		post.CampaignID = nil
	}
	if item != nil {
		post.TargetURL = item.URL
	}
	err = s.st.WithTx(ctx, func(q *store.Store) error {
		// Lock the campaign before the idea: deleting a campaign locks it
		// and then (ON DELETE SET NULL) the idea, so the other order could
		// deadlock with the post's foreign key check.
		if post.CampaignID != nil {
			err := q.LockCampaignKey(ctx, *post.CampaignID)
			if errors.Is(err, store.ErrNotFound) {
				post.CampaignID, campaign = nil, nil
			} else if err != nil {
				return err
			}
		}
		upd, err := q.UpdateIdeaStatus(ctx, idea.ID, domain.IdeaNew, domain.IdeaAccepted)
		if errors.Is(err, store.ErrConflict) {
			return ErrIdeaState
		}
		if err != nil {
			return err
		}
		idea = upd
		return q.CreatePost(ctx, post)
	})
	if err != nil {
		return nil, err
	}
	if actor == "" {
		actor = ActorPipeline
	}
	res, queued, err := s.enqueueDrafts(ctx, *post, *idea, item, src, campaign, platforms, variants, actor)
	if res != nil {
		res.SkippedPlatforms = skipped
	}
	if err != nil && !queued {
		// Without any job the idea would stay ACCEPTED without drafts and
		// could not be accepted again: undo the acceptance.
		if uerr := s.undoAccept(context.WithoutCancel(ctx), post.ID, idea.ID); uerr != nil {
			return res, errors.Join(err, uerr)
		}
		return nil, err
	}
	return res, err
}

// undoAccept removes the post of an accepted idea and moves it back to NEW.
func (s *Service) undoAccept(ctx context.Context, postID, ideaID uuid.UUID) error {
	return s.st.WithTx(ctx, func(q *store.Store) error {
		if err := q.DeletePost(ctx, postID); err != nil {
			return err
		}
		_, err := q.UpdateIdeaStatus(ctx, ideaID, domain.IdeaAccepted, domain.IdeaNew)
		return err
	})
}

// DiscardIdea moves a NEW idea to DISCARDED.
func (s *Service) DiscardIdea(ctx context.Context, ideaID uuid.UUID) (*domain.Idea, error) {
	idea, err := s.st.UpdateIdeaStatus(ctx, ideaID, domain.IdeaNew, domain.IdeaDiscarded)
	if errors.Is(err, store.ErrConflict) {
		return nil, ErrIdeaState
	}
	return idea, err
}

func (s *Service) itemAndSource(ctx context.Context, itemID *uuid.UUID) (*domain.SourceItem, *domain.Source, error) {
	if itemID == nil {
		return nil, nil, nil
	}
	item, err := s.st.GetSourceItem(ctx, *itemID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	src, err := s.st.GetSource(ctx, item.SourceID)
	if errors.Is(err, store.ErrNotFound) {
		return item, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return item, src, nil
}

// defaultPlatforms returns the source's target platforms without the
// disabled ones (second result) or, without any targets, the enabled
// platforms (sorted).
func (s *Service) defaultPlatforms(src *domain.Source) (platforms, skipped []string) {
	if src != nil && len(src.TargetPlatforms) > 0 {
		for _, p := range src.TargetPlatforms {
			if s.platformDisabled(p) {
				skipped = append(skipped, p)
			} else {
				platforms = append(platforms, p)
			}
		}
		return platforms, skipped
	}
	out := s.opts.Config.Platforms().Enabled()
	sortStrings(out)
	return out, nil
}

// platformDisabled reports whether the platforms document turns a
// platform off. A disabled platform never gets drafts, even when a source
// names it as target.
func (s *Service) platformDisabled(p string) bool {
	rules, ok := s.opts.Config.Platforms().Rules(strings.TrimSpace(p))
	return ok && !rules.Enabled
}

// resolvePlatforms validates the requested platforms (known in the
// platforms document or the connector registry, not disabled), removes
// duplicates and falls back to the defaults. A requested disabled platform
// is an error; disabled target platforms of the source are skipped and
// returned as second result, so the caller can show them.
func (s *Service) resolvePlatforms(req []string, src *domain.Source) ([]string, []string, error) {
	var skipped []string
	explicit := len(req) > 0
	if !explicit {
		req, skipped = s.defaultPlatforms(src)
	}
	cfg := s.opts.Config.Platforms()
	seen := map[string]bool{}
	out := make([]string, 0, len(req))
	for i, p := range req {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		_, known := cfg.Rules(p)
		if !known && s.opts.Registry != nil {
			_, known = s.opts.Registry.Get(p)
		}
		if !known {
			return nil, nil, &InputError{Path: fmt.Sprintf("platforms.%d", i), Message: fmt.Sprintf("Unbekannte Plattform „%s“.", p)}
		}
		if s.platformDisabled(p) {
			return nil, nil, &InputError{Path: fmt.Sprintf("platforms.%d", i),
				Message: fmt.Sprintf("Die Plattform „%s“ ist deaktiviert. Wähle eine aktive Plattform.", s.opts.Prompts.PlatformName(p))}
		}
		seen[p] = true
		out = append(out, p)
	}
	if len(out) == 0 {
		if len(skipped) > 0 {
			return nil, nil, &InputError{Path: "platforms",
				Message: "Alle Zielplattformen der Quelle sind deaktiviert. Wähle eine aktive Plattform."}
		}
		return nil, nil, &InputError{Path: "platforms", Message: "Wähle mindestens eine Plattform."}
	}
	return out, skipped, nil
}

// draftLink returns the link (with UTM) of a post on a platform, or "" when
// the platform rules exclude links or the post has no target URL.
func (s *Service) draftLink(post domain.Post, platform string, campaign *domain.Campaign) (string, error) {
	if rules, ok := s.opts.Config.Platforms().Rules(platform); ok && !rules.IncludeLink {
		return "", nil
	}
	slug := ""
	if campaign != nil {
		slug = campaign.Slug
	}
	return s.opts.UTM.Build(post.TargetURL, platform, slug)
}

// enqueueDrafts enqueues one drafts job per platform. queued reports
// whether a job row was created, even when an error follows.
func (s *Service) enqueueDrafts(ctx context.Context, post domain.Post, idea domain.Idea, item *domain.SourceItem,
	src *domain.Source, campaign *domain.Campaign, platforms []string, variants bool, actor string) (res *AcceptResult, queued bool, err error) {
	res = &AcceptResult{PostID: post.ID, JobIDs: []uuid.UUID{}}
	task := domain.TaskDrafts
	if variants {
		task = domain.TaskDraftVariants
	}
	schema, err := s.opts.Prompts.SchemaFor(task)
	if err != nil {
		return res, false, err
	}
	data := struct {
		Idea      promptIdea      `json:"idea"`
		Source    *promptSource   `json:"source,omitempty"`
		Campaign  *promptCampaign `json:"campaign,omitempty"`
		TargetURL string          `json:"targetUrl,omitempty"`
	}{promptIdea{idea.Title, idea.Angle, idea.Notes}, sourceData(src, item), campaignData(campaign), post.TargetURL}
	background := s.background(ctx)
	for _, p := range platforms {
		link, _ := s.draftLink(post, p, campaign)
		prompt, err := s.opts.Prompts.Build(s.opts.Config, PromptRequest{Task: task, Platform: p, Data: data, Link: link,
			Background: background, PerformanceLearnings: s.performanceLearnings(ctx, p)})
		if err != nil {
			return res, queued, err
		}
		job, err := s.opts.Jobs.EnqueueSpec(ctx, jobs.Spec{Task: task, Prompt: prompt, Schema: schema, ExpectJSON: true,
			Correlation: DraftsCorrelation{PostID: post.ID, IdeaID: idea.ID, Platform: p, Variants: variants, Actor: actor}})
		queued = queued || job != nil
		if job != nil && err == nil {
			res.JobIDs = append(res.JobIDs, job.ID)
		}
		if err != nil {
			return res, queued, fmt.Errorf("pipeline: enqueue %s job for %s: %w", task, p, err)
		}
	}
	return res, queued, nil
}

// ---- drafts ----------------------------------------------------------------

type draftAnswer struct {
	Text     string                `json:"text"`
	Hashtags []string              `json:"hashtags"`
	Media    *publish.MediaPrompts `json:"media,omitempty"`
}

type answer struct {
	Adapter string
	JSON    json.RawMessage
}

// answers returns every answer of a result: the fan-out variants, or the
// single answer. Answers without JSON are extracted from the text.
func answers(res jobs.Result) []answer {
	var out []answer
	add := func(adapter string, js json.RawMessage, text string) {
		if len(js) == 0 && strings.TrimSpace(text) != "" {
			if extracted, err := extractJSON(text); err == nil {
				js = extracted
			}
		}
		if len(js) > 0 {
			out = append(out, answer{Adapter: adapter, JSON: js})
		}
	}
	for _, v := range res.Variants {
		add(v.Adapter, v.JSON, v.Text)
	}
	if len(out) == 0 {
		add(res.Adapter, res.JSON, res.Text)
	}
	return out
}

// HandleDrafts is the result handler of the drafts and draft-variants
// tasks. It creates one platform draft per answer (variant numbers continue
// after existing drafts of the post and platform, adapter name, link with
// UTM parameters, warnings from Validate), the first one selected when the
// platform has no selected draft yet, and submits each draft for review
// (DRAFT -> IN_REVIEW). When the idea's source has autoApprove set, the
// selected draft is approved automatically (actor system:auto-approve)
// unless it has warnings. It is idempotent per job.
func (s *Service) HandleDrafts(ctx context.Context, job domain.LLMJob, res jobs.Result) error {
	if res.Status != domain.JobDone {
		s.log.Warn("drafts job failed", "job", job.ID, "task", job.Task, "err", res.Error)
		return nil
	}
	var corr DraftsCorrelation
	if err := json.Unmarshal(job.Correlation, &corr); err != nil || corr.PostID == uuid.Nil || corr.Platform == "" {
		s.log.Error("drafts job without valid correlation", "job", job.ID, "err", err)
		return nil
	}
	post, err := s.st.GetPost(ctx, corr.PostID)
	if errors.Is(err, store.ErrNotFound) {
		s.log.Info("post of drafts job is gone", "job", job.ID, "post", corr.PostID)
		return nil
	}
	if err != nil {
		return err
	}
	autoApprove := false
	if idea, err := s.st.GetIdea(ctx, post.IdeaID); err == nil {
		if _, src, err := s.itemAndSource(ctx, idea.SourceItemID); err == nil && src != nil {
			autoApprove = src.AutoApprove
		} else if err != nil {
			return err
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	var campaign *domain.Campaign
	if post.CampaignID != nil {
		if campaign, err = s.st.GetCampaign(ctx, *post.CampaignID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	link, err := s.draftLink(*post, corr.Platform, campaign)
	if err != nil {
		link = "" // Validate warns that the link is missing
	}

	// Skip duplicate deliveries before invoking external media providers.
	if existing, err := s.st.ListDraftsByPost(ctx, post.ID); err == nil {
		for _, e := range existing {
			if e.LLMJobID != nil && *e.LLMJobID == job.ID {
				return nil // already handled
			}
			if e.Platform == corr.Platform {
				if origin, oerr := draftOrigin(ctx, s.st, e.LLMJobID); oerr == nil && origin != nil && *origin == job.ID {
					return nil // already handled, draft regenerated since
				}
			}
		}
	}

	var drafts []domain.PlatformDraft
	for _, a := range answers(res) {
		var ans draftAnswer
		if err := json.Unmarshal(a.JSON, &ans); err != nil || strings.TrimSpace(ans.Text) == "" {
			s.log.Warn("draft answer does not match the schema", "job", job.ID, "adapter", a.Adapter, "err", err)
			continue
		}
		adapter := a.Adapter
		if adapter == "" {
			adapter = res.Adapter
		}
		jobID := job.ID
		d := domain.PlatformDraft{PostID: post.ID, Platform: corr.Platform, Adapter: adapter, LLMJobID: &jobID,
			Text: s.cleanText(ans.Text, post.TargetURL, link), Hashtags: s.cleanHashtags(corr.Platform, ans.Hashtags),
			LinkURL: link, UpdatedBy: ActorPipeline}
		dm := s.prepareDraftMedia(ctx, corr.Platform, ans.Media)
		if strings.TrimSpace(corr.MediaFormat) != "" {
			dm.MediaFormat = strings.TrimSpace(corr.MediaFormat)
		}
		if strings.TrimSpace(corr.AspectRatio) != "" {
			dm.AspectRatio = strings.TrimSpace(corr.AspectRatio)
		}
		if encoded, merr := publish.EncodeDraftMedia(dm); merr != nil {
			s.log.Warn("encode draft media failed", "job", job.ID, "platform", corr.Platform, "err", merr)
		} else {
			d.Media = encoded
		}
		d.Warnings = s.Validate(ctx, &d)
		drafts = append(drafts, d)
	}
	if len(drafts) == 0 {
		s.log.Warn("drafts job returned no usable draft", "job", job.ID)
		return nil
	}

	var approvedForSchedule []domain.PlatformDraft
	err = s.st.WithTx(ctx, func(q *store.Store) error {
		// Hold the campaign key while the drafts are stored and use the slug
		// as it is now: a slug change waits for this transaction and then
		// sees the drafts with links, or it ran first and the links get the
		// new slug.
		if post.CampaignID != nil && link != "" {
			if err := q.LockCampaignKey(ctx, *post.CampaignID); err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
			if now, err := q.GetCampaign(ctx, *post.CampaignID); err == nil && (campaign == nil || now.Slug != campaign.Slug) {
				if fresh, err := s.draftLink(*post, corr.Platform, now); err == nil {
					for i := range drafts {
						drafts[i].LinkURL = fresh
					}
				}
			} else if err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
		}
		existing, err := q.ListDraftsByPost(ctx, post.ID)
		if err != nil {
			return err
		}
		maxVariant, selected := 0, false
		for _, e := range existing {
			if e.LLMJobID != nil && *e.LLMJobID == job.ID {
				return nil // already handled
			}
			if e.Platform == corr.Platform {
				origin, err := draftOrigin(ctx, q, e.LLMJobID)
				if err != nil {
					return err
				}
				if origin != nil && *origin == job.ID {
					return nil // already handled, draft regenerated since
				}
				maxVariant = max(maxVariant, e.VariantNo)
				selected = selected || e.Selected
			}
		}
		rv := s.opts.Review.WithStore(q)
		for i := range drafts {
			d := &drafts[i]
			d.VariantNo = maxVariant + i + 1
			d.Selected = !selected && i == 0
			if err := q.CreateDraft(ctx, d); err != nil {
				return err
			}
			if _, err := rv.Submit(ctx, d.ID, ActorPipeline); err != nil {
				return fmt.Errorf("submit draft: %w", err)
			}
			if d.Selected {
				if corr.AutoApprove {
					report := s.QualityCheck(ctx, d, corr.QualityMinScore)
					if report.Passed {
						comment := fmt.Sprintf("Automatisch freigegeben (Autopilot-Qualitäts-Check: %d/100)", report.Score)
						upd, err := rv.AutoApprove(ctx, d.ID, comment)
						if err != nil {
							return fmt.Errorf("auto-approve draft: %w", err)
						}
						approvedForSchedule = append(approvedForSchedule, *upd)
					} else {
						s.log.Info("crosspost draft held for manual review after quality check",
							"draft", d.ID, "platform", d.Platform, "score", report.Score, "reasons", report.Reasons)
					}
				} else if autoApprove && len(d.Warnings) == 0 {
					if _, err := rv.AutoApprove(ctx, d.ID, "Automatisch freigegeben (Quelle mit Auto-Freigabe)"); err != nil {
						return fmt.Errorf("auto-approve draft: %w", err)
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if corr.AutoSchedule && len(approvedForSchedule) > 0 {
		for i := range approvedForSchedule {
			s.autoScheduleDraft(ctx, &approvedForSchedule[i])
		}
	}
	return nil
}

// cleanText trims the text and replaces a link the model wrote anyway
// (the target URL or the final link) with the {{link}} placeholder. A URL
// that merely starts with one of them (trailing slash, sub-page, anchor,
// extra query) is replaced as a whole, so no leftover is glued onto the
// UTM parameters.
func (s *Service) cleanText(text, targetURL, link string) string {
	text = strings.TrimSpace(text)
	for _, u := range []string{link, targetURL} {
		if u == "" || !strings.Contains(text, u) {
			continue
		}
		placed := strings.Contains(text, publish.LinkPlaceholder)
		re := regexp.MustCompile(regexp.QuoteMeta(u) + `[^\s<>"]*`)
		text = re.ReplaceAllStringFunc(text, func(m string) string {
			tail := m[len(u):]
			rest := tail[len(strings.TrimRight(tail, urlTrailingPunct)):]
			if placed {
				return rest
			}
			placed = true
			return publish.LinkPlaceholder + rest
		})
	}
	return strings.TrimSpace(text)
}

// urlTrailingPunct is punctuation that ends a sentence rather than a URL.
const urlTrailingPunct = ".,;:!?)]}'\"’”…"

// cleanHashtags normalises hashtags ("#tag"), removes duplicates and caps
// them at the platform's maximum (none when the platform allows none).
func (s *Service) cleanHashtags(platform string, tags []string) []string {
	limit := 30
	if rules, ok := s.opts.Config.Platforms().Rules(platform); ok {
		if !rules.Hashtags.Allowed() {
			return []string{}
		}
		limit = rules.Hashtags.Max
	}
	out := []string{}
	seen := map[string]bool{}
	for _, t := range tags {
		t = publish.NormalizeHashtag(t)
		k := strings.ToLower(t)
		if t == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, t)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// ---- rewrite ---------------------------------------------------------------

// Regenerate enqueues a rewrite of a draft with an optional hint (e.g. the
// reason of a rejection). The draft's llm_job_id is set to the new job; a
// result for an older job is ignored. It returns ErrNotRegenerable (matches
// review.ErrInvalidTransition) for PUBLISHING and PUBLISHED drafts.
func (s *Service) Regenerate(ctx context.Context, draftID uuid.UUID, hint, actor string) (*domain.LLMJob, error) {
	d, err := s.st.GetDraft(ctx, draftID)
	if err != nil {
		return nil, err
	}
	if d.Status == domain.DraftPublishing || d.Status == domain.DraftPublished {
		return nil, ErrNotRegenerable
	}
	hint = truncate(hint, 2000)
	post, err := s.st.GetPost(ctx, d.PostID)
	if err != nil {
		return nil, err
	}
	idea, err := s.st.GetIdea(ctx, post.IdeaID)
	if err != nil {
		return nil, err
	}
	item, src, err := s.itemAndSource(ctx, idea.SourceItemID)
	if err != nil {
		return nil, err
	}
	var campaign *domain.Campaign
	if post.CampaignID != nil {
		if campaign, err = s.st.GetCampaign(ctx, *post.CampaignID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
	}
	events, err := s.st.ListReviewEvents(ctx, d.ID)
	if err != nil {
		return nil, err
	}
	reviewComment := ""
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Action == review.ActionReject && events[i].Comment != "" {
			reviewComment = events[i].Comment
			break
		}
	}
	type current struct {
		Text     string   `json:"text"`
		Hashtags []string `json:"hashtags,omitempty"`
	}
	data := struct {
		Idea          promptIdea      `json:"idea"`
		Source        *promptSource   `json:"source,omitempty"`
		Campaign      *promptCampaign `json:"campaign,omitempty"`
		CurrentDraft  current         `json:"currentDraft"`
		ReviewComment string          `json:"reviewComment,omitempty"`
		Hint          string          `json:"hint,omitempty"`
	}{promptIdea{idea.Title, idea.Angle, idea.Notes}, sourceData(src, item), campaignData(campaign),
		current{d.Text, d.Hashtags}, reviewComment, hint}
	vars := map[string]string{"hint": hint}
	if hint == "" {
		vars["hint"] = "Kein besonderer Hinweis. Mach den Beitrag klarer und verständlicher."
		if reviewComment != "" {
			vars["hint"] = "Berücksichtige den Kommentar aus der Prüfung (reviewComment)."
		}
	}
	link := d.LinkURL
	if link == "" {
		link, _ = s.draftLink(*post, d.Platform, campaign)
	}
	// A rewrite sees the same background knowledge as ideas and drafts
	// (same cap), so facts like prices stay current.
	prompt, err := s.opts.Prompts.Build(s.opts.Config, PromptRequest{Task: domain.TaskRewrite, Platform: d.Platform,
		Vars: vars, Data: data, Link: link, Background: s.background(ctx),
		PerformanceLearnings: s.performanceLearnings(ctx, d.Platform)})
	if err != nil {
		return nil, err
	}
	schema, err := s.opts.Prompts.SchemaFor(domain.TaskRewrite)
	if err != nil {
		return nil, err
	}
	if actor == "" {
		actor = ActorPipeline
	}
	origin, err := draftOrigin(ctx, s.st, d.LLMJobID)
	if err != nil {
		return nil, err
	}
	job, err := s.opts.Jobs.EnqueueSpec(ctx, jobs.Spec{Task: domain.TaskRewrite, Prompt: prompt, Schema: schema,
		ExpectJSON: true, Correlation: RewriteCorrelation{DraftID: d.ID, PostID: d.PostID, Platform: d.Platform,
			Hint: hint, Actor: actor, OriginJobID: origin}})
	if err != nil {
		return job, err
	}
	if err := s.st.SetDraftJob(ctx, d.ID, &job.ID, d.Adapter); err != nil {
		return job, err
	}
	return job, nil
}

// HandleRewrite is the result handler of the rewrite task. It replaces the
// draft's text and hashtags through review.Edit (version+1; APPROVED,
// SCHEDULED and FAILED drafts go back to IN_REVIEW, REJECTED drafts to
// DRAFT) and submits DRAFT drafts for review. Results of superseded jobs
// are ignored.
func (s *Service) HandleRewrite(ctx context.Context, job domain.LLMJob, res jobs.Result) error {
	if res.Status != domain.JobDone {
		s.log.Warn("rewrite job failed", "job", job.ID, "err", res.Error)
		return nil
	}
	var corr RewriteCorrelation
	if err := json.Unmarshal(job.Correlation, &corr); err != nil || corr.DraftID == uuid.Nil {
		s.log.Error("rewrite job without valid correlation", "job", job.ID, "err", err)
		return nil
	}
	d, err := s.st.GetDraft(ctx, corr.DraftID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if d.LLMJobID == nil || *d.LLMJobID != job.ID {
		s.log.Info("ignoring superseded rewrite result", "job", job.ID, "draft", d.ID)
		return nil
	}
	var ans *draftAnswer
	adapter := res.Adapter
	for _, a := range answers(res) {
		var x draftAnswer
		if err := json.Unmarshal(a.JSON, &x); err == nil && strings.TrimSpace(x.Text) != "" {
			ans, adapter = &x, a.Adapter
			break
		}
	}
	if ans == nil {
		s.log.Warn("rewrite job returned no usable draft", "job", job.ID)
		return nil
	}
	if adapter == "" {
		adapter = res.Adapter
	}
	targetURL := ""
	if post, err := s.st.GetPost(ctx, d.PostID); err == nil {
		targetURL = post.TargetURL
	}
	next := *d
	next.Text = s.cleanText(ans.Text, targetURL, d.LinkURL)
	next.Hashtags = s.cleanHashtags(d.Platform, ans.Hashtags)
	var updatedMedia *json.RawMessage
	if ans.Media != nil {
		existingDM, _ := publish.ParseDraftMedia(d.Media)
		merged, changed := mergeRewriteMedia(existingDM, d.Platform, ans.Media)
		if s.opts.Media != nil && len(changed) > 0 {
			merged = s.generateRewriteMedia(ctx, d.Platform, merged, changed)
		}
		if encoded, merr := publish.EncodeDraftMedia(merged); merr != nil {
			s.log.Warn("encode rewritten draft media failed", "job", job.ID, "draft", d.ID, "err", merr)
		} else {
			next.Media = encoded
			updatedMedia = &next.Media
		}
	}
	if next.Text == d.Text && equalStrings(next.Hashtags, d.Hashtags) && bytes.Equal(next.Media, d.Media) {
		return nil // already applied
	}
	warnings := s.Validate(ctx, &next)
	actor := corr.Actor
	if actor == "" {
		actor = ActorPipeline
	}
	comment := "Neu erzeugt"
	if corr.Hint != "" {
		comment += ": " + truncate(corr.Hint, 500)
	}
	err = s.st.WithTx(ctx, func(q *store.Store) error {
		rv := s.opts.Review.WithStore(q)
		upd, err := rv.Edit(ctx, d.ID, review.EditInput{Text: &next.Text, Hashtags: &next.Hashtags,
			Media: updatedMedia, Warnings: &warnings, Comment: comment}, actor)
		if err != nil {
			return err
		}
		if err := q.SetDraftJob(ctx, d.ID, &job.ID, adapter); err != nil {
			return err
		}
		if upd.Status == domain.DraftDraft {
			if _, err := rv.Submit(ctx, d.ID, actor); err != nil {
				return err
			}
		}
		return nil
	})
	if errors.Is(err, review.ErrInvalidTransition) {
		s.log.Info("draft can no longer be rewritten", "job", job.ID, "draft", d.ID, "err", err)
		return nil
	}
	return err
}

// draftOrigin returns the drafts or draft-variants job that created a draft
// whose llm_job_id is jobID: jobID itself, or for a rewrite job the origin
// it recorded. It is nil when unknown (no job, job gone, rewrite job from
// before origins were recorded).
func draftOrigin(ctx context.Context, q *store.Store, jobID *uuid.UUID) (*uuid.UUID, error) {
	if jobID == nil {
		return nil, nil
	}
	j, err := q.GetLLMJob(ctx, *jobID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if j.Task != domain.TaskRewrite {
		id := j.ID
		return &id, nil
	}
	var corr RewriteCorrelation
	if err := json.Unmarshal(j.Correlation, &corr); err != nil {
		return nil, nil
	}
	return corr.OriginJobID, nil
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// validURL reports whether s is an absolute http(s) URL.
func validURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// Compile-time checks of the collaborators used in production.
var (
	_ Enqueuer  = (*jobs.Client)(nil)
	_ Registrar = (*jobs.ResultConsumer)(nil)
	_ Config    = (*settings.Service)(nil)
)
