package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Media format profiles assigned during multi-platform crossposting.
const (
	MediaFormatVertical9x16 = "vertical-9x16"
	MediaFormatFeedPost     = "feed-post"

	// DefaultQualityMinScore is the default minimum quality score (0..100)
	// required for autopilot auto-approval.
	DefaultQualityMinScore = 70

	// autoScheduleFallbackDelay is used when no free time slot is configured
	// for a platform during auto-scheduling.
	autoScheduleFallbackDelay = 5 * time.Minute
)

// AutoScheduler plans approved drafts automatically. *schedule.Service
// implements this interface directly.
type AutoScheduler interface {
	NextSlot(ctx context.Context, platform string, accountID *uuid.UUID, after time.Time) (time.Time, error)
	Schedule(ctx context.Context, draftID uuid.UUID, req schedule.Request, actor string) ([]domain.ScheduleEntry, error)
}

// PlatformFormatSpec describes the resolved media format profile for one
// crosspost target platform.
type PlatformFormatSpec struct {
	Platform    string `json:"platform"`
	MediaFormat string `json:"mediaFormat"`
	AspectRatio string `json:"aspectRatio,omitempty"`
}

// CrosspostMediaSpec is persisted backwards-compatibly in PlatformDraft.Media.
type CrosspostMediaSpec struct {
	MediaFormat string `json:"mediaFormat"`
	AspectRatio string `json:"aspectRatio,omitempty"`
}

// QualityReport is the deterministic result of Service.QualityCheck.
type QualityReport struct {
	Score   int      `json:"score"`
	Passed  bool     `json:"passed"`
	Reasons []string `json:"reasons"`
}

// CrosspostRequest is the input for multi-platform topic or source-item crossposting.
type CrosspostRequest struct {
	Title           string     `json:"title,omitempty"`
	Angle           string     `json:"angle,omitempty"`
	Notes           string     `json:"notes,omitempty"`
	TargetURL       string     `json:"targetUrl,omitempty"`
	CampaignID      *uuid.UUID `json:"campaignId,omitempty"`
	SourceItemID    *uuid.UUID `json:"sourceItemId,omitempty"`
	Platforms       []string   `json:"platforms"`
	AutoApprove     bool       `json:"autoApprove,omitempty"`
	AutoSchedule    bool       `json:"autoSchedule,omitempty"`
	QualityMinScore int        `json:"qualityMinScore,omitempty"`
}

// CrosspostResult summarizes the created idea, post, jobs and resolved platform profiles.
type CrosspostResult struct {
	IdeaID           uuid.UUID            `json:"ideaId"`
	PostID           uuid.UUID            `json:"postId"`
	JobIDs           []uuid.UUID          `json:"jobIds"`
	Platforms        []PlatformFormatSpec `json:"platforms"`
	SkippedPlatforms []string             `json:"skippedPlatforms,omitempty"`
	AutoApprove      bool                 `json:"autoApprove"`
	AutoSchedule     bool                 `json:"autoSchedule"`
}

// FormatSpecForPlatform returns the media format profile for platform:
// TikTok and Meta/Instagram Reels get the vertical 9:16 video/reel profile;
// LinkedIn, X, Bluesky, Mastodon, Reddit and Discord get the feed-post profile.
func FormatSpecForPlatform(platform string) PlatformFormatSpec {
	p := strings.ToLower(strings.TrimSpace(platform))
	switch p {
	case domain.PlatformTikTok, domain.PlatformMeta, "instagram":
		return PlatformFormatSpec{
			Platform:    p,
			MediaFormat: MediaFormatVertical9x16,
			AspectRatio: "9:16",
		}
	default:
		return PlatformFormatSpec{
			Platform:    p,
			MediaFormat: MediaFormatFeedPost,
		}
	}
}

func formatGuidance(spec PlatformFormatSpec) string {
	if spec.MediaFormat == MediaFormatVertical9x16 {
		return "Erstelle eine plattformgerechte Variante im 9:16-Vertikalformat (Kurzvideo/Reel/Visual): " +
			"starker Einstiegs-Hook in der ersten Zeile, prägnante Caption und klarer Call-to-Action."
	}
	return "Erstelle einen strukturierten Feed-Post passend zur Plattform-Tonalität mit klarer Kernaussage."
}

func encodeCrosspostMedia(mediaFormat, aspectRatio string) json.RawMessage {
	if strings.TrimSpace(mediaFormat) == "" {
		return nil
	}
	b, err := json.Marshal(CrosspostMediaSpec{
		MediaFormat: mediaFormat,
		AspectRatio: aspectRatio,
	})
	if err != nil {
		return nil
	}
	return b
}

// QualityCheck performs a deterministic quality assessment (score 0..100) of d
// based on connector validation, brand checker (forbidden phrases / tone),
// text length and media format profile. minScore defaults to DefaultQualityMinScore (70).
func (s *Service) QualityCheck(ctx context.Context, d *domain.PlatformDraft, minScore int) QualityReport {
	if minScore <= 0 {
		minScore = DefaultQualityMinScore
	}
	if minScore > 100 {
		minScore = 100
	}
	score := 100
	reasons := []string{}
	blocking := false

	warnings := s.Validate(ctx, d)
	for _, w := range warnings {
		switch w.Code {
		case brand.WarningForbiddenPhrase:
			score -= 40
			blocking = true
		case publish.IssueEmpty:
			score -= 60
			blocking = true
		case publish.IssueTooLong:
			score -= 35
			blocking = true
		case WarningPlaceholder:
			score -= 35
			blocking = true
		case WarningPlatformDisabled:
			score -= 40
			blocking = true
		case publish.IssueLink:
			score -= 20
		case WarningTooManyHashtags:
			score -= 15
		default:
			score -= 20
		}
		reasons = append(reasons, w.Message)
	}

	trimmed := strings.TrimSpace(d.Text)
	runes := len([]rune(trimmed))
	if runes > 0 && runes < 20 {
		score -= 25
		reasons = append(reasons, "Der Beitrag ist sehr kurz (unter 20 Zeichen).")
	}

	// Tone heuristics: excessive ALL-CAPS or exclamation marks lower quality.
	var letters, upper int
	for _, r := range trimmed {
		if unicode.IsLetter(r) {
			letters++
			if unicode.IsUpper(r) {
				upper++
			}
		}
	}
	if letters >= 15 && float64(upper)/float64(letters) > 0.6 {
		score -= 15
		reasons = append(reasons, "Der Beitrag enthält übermäßig viele Großbuchstaben.")
	}
	if strings.Count(trimmed, "!") >= 5 {
		score -= 10
		reasons = append(reasons, "Der Beitrag enthält zu viele Ausrufezeichen.")
	}

	// Media format profile check.
	if len(d.Media) > 0 && string(d.Media) != "null" {
		var ms CrosspostMediaSpec
		if err := json.Unmarshal(d.Media, &ms); err == nil {
			if ms.MediaFormat == MediaFormatVertical9x16 && ms.AspectRatio != "" && ms.AspectRatio != "9:16" {
				score -= 15
				reasons = append(reasons, "Abweichendes Seitenverhältnis für das vertikale 9:16-Format.")
			}
		}
	} else if d.Platform == domain.PlatformTikTok {
		score -= 10
		reasons = append(reasons, "Fehlendes 9:16-Medienprofil für TikTok.")
	}

	if score < 0 {
		score = 0
	}
	if score > 100 {
		score = 100
	}
	return QualityReport{
		Score:   score,
		Passed:  !blocking && score >= minScore,
		Reasons: reasons,
	}
}

// CrosspostTopic creates or links an Idea and Post for a manual topic or an
// existing SourceItem, resolves platform-specific format profiles (9:16 for
// TikTok & Meta Reels, feed-post for LinkedIn/X/Bluesky/Mastodon/Reddit/Discord)
// and enqueues one draft generation job per target platform.
func (s *Service) CrosspostTopic(ctx context.Context, req CrosspostRequest, actor string) (*CrosspostResult, error) {
	req.Title = strings.TrimSpace(req.Title)
	req.TargetURL = strings.TrimSpace(req.TargetURL)
	if req.QualityMinScore < 0 || req.QualityMinScore > 100 {
		return nil, &InputError{Path: "qualityMinScore", Message: "Der Mindestwert für den Qualitäts-Check muss zwischen 0 und 100 liegen."}
	}
	minScore := req.QualityMinScore
	if minScore == 0 {
		minScore = DefaultQualityMinScore
	}

	var item *domain.SourceItem
	var src *domain.Source
	if req.SourceItemID != nil {
		var err error
		item, src, err = s.itemAndSource(ctx, req.SourceItemID)
		if err != nil {
			return nil, err
		}
		if item == nil {
			return nil, &InputError{Path: "sourceItemId", Message: "Der Quelleneintrag existiert nicht."}
		}
		if req.Title == "" {
			req.Title = strings.TrimSpace(item.Title)
		}
		if req.TargetURL == "" {
			req.TargetURL = strings.TrimSpace(item.URL)
		}
		if req.CampaignID == nil && src != nil {
			req.CampaignID = src.DefaultCampaignID
		}
	}

	if req.Title == "" {
		return nil, &InputError{Path: "title", Message: "Gib einen Titel oder eine sourceItemId an."}
	}
	if len([]rune(req.Title)) > 200 {
		return nil, &InputError{Path: "title", Message: "Der Titel darf höchstens 200 Zeichen lang sein."}
	}
	if req.TargetURL != "" && !validURL(req.TargetURL) {
		return nil, &InputError{Path: "targetUrl", Message: "Gib eine vollständige http- oder https-Adresse ein."}
	}

	var campaign *domain.Campaign
	if req.CampaignID != nil {
		c, err := s.st.GetCampaign(ctx, *req.CampaignID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, &InputError{Path: "campaignId", Message: "Die Kampagne gibt es nicht."}
		}
		if err != nil {
			return nil, err
		}
		campaign = c
	}

	platforms, skipped, err := s.resolveCrosspostPlatforms(req.Platforms, src)
	if err != nil {
		return nil, err
	}
	if actor == "" {
		actor = ActorPipeline
	}

	idea := &domain.Idea{
		SourceItemID: req.SourceItemID,
		CampaignID:   req.CampaignID,
		Title:        req.Title,
		Angle:        truncate(req.Angle, 2000),
		Notes:        truncate(req.Notes, 4000),
		Status:       domain.IdeaAccepted,
		Origin:       domain.OriginManual,
		CreatedBy:    actor,
	}
	post := &domain.Post{
		CampaignID: req.CampaignID,
		TargetURL:  req.TargetURL,
	}
	err = s.st.WithTx(ctx, func(q *store.Store) error {
		if err := q.CreateIdea(ctx, idea); err != nil {
			return err
		}
		post.IdeaID = idea.ID
		return q.CreatePost(ctx, post)
	})
	if err != nil {
		return nil, err
	}

	schema, err := s.opts.Prompts.SchemaFor(domain.TaskDrafts)
	if err != nil {
		_ = s.st.DeleteIdea(context.WithoutCancel(ctx), idea.ID)
		return nil, err
	}

	background := s.background(ctx)
	res := &CrosspostResult{
		IdeaID:           idea.ID,
		PostID:           post.ID,
		JobIDs:           []uuid.UUID{},
		Platforms:        make([]PlatformFormatSpec, 0, len(platforms)),
		SkippedPlatforms: skipped,
		AutoApprove:      req.AutoApprove,
		AutoSchedule:     req.AutoSchedule,
	}

	queued := false
	for _, p := range platforms {
		spec := FormatSpecForPlatform(p)
		link, _ := s.draftLink(*post, p, campaign)
		data := struct {
			Idea           promptIdea         `json:"idea"`
			Source         *promptSource      `json:"source,omitempty"`
			Campaign       *promptCampaign    `json:"campaign,omitempty"`
			TargetURL      string             `json:"targetUrl,omitempty"`
			Format         PlatformFormatSpec `json:"format"`
			FormatGuidance string             `json:"formatGuidance"`
		}{
			Idea:           promptIdea{idea.Title, idea.Angle, idea.Notes},
			Source:         sourceData(src, item),
			Campaign:       campaignData(campaign),
			TargetURL:      post.TargetURL,
			Format:         spec,
			FormatGuidance: formatGuidance(spec),
		}
		prompt, perr := s.opts.Prompts.Build(s.opts.Config, PromptRequest{
			Task:       domain.TaskDrafts,
			Platform:   p,
			Data:       data,
			Link:       link,
			Background: background,
		})
		if perr != nil {
			if !queued {
				_ = s.st.DeleteIdea(context.WithoutCancel(ctx), idea.ID)
				return nil, perr
			}
			return res, perr
		}
		job, jerr := s.opts.Jobs.EnqueueSpec(ctx, jobs.Spec{
			Task:       domain.TaskDrafts,
			Prompt:     prompt,
			Schema:     schema,
			ExpectJSON: true,
			Correlation: DraftsCorrelation{
				PostID:          post.ID,
				IdeaID:          idea.ID,
				Platform:        p,
				Actor:           actor,
				MediaFormat:     spec.MediaFormat,
				AspectRatio:     spec.AspectRatio,
				AutoApprove:     req.AutoApprove,
				AutoSchedule:    req.AutoSchedule,
				QualityMinScore: minScore,
			},
		})
		queued = queued || job != nil
		if jerr != nil {
			if !queued {
				_ = s.st.DeleteIdea(context.WithoutCancel(ctx), idea.ID)
				return nil, fmt.Errorf("pipeline: enqueue crosspost job for %s: %w", p, jerr)
			}
			return res, fmt.Errorf("pipeline: enqueue crosspost job for %s: %w", p, jerr)
		}
		res.JobIDs = append(res.JobIDs, job.ID)
		res.Platforms = append(res.Platforms, spec)
	}
	return res, nil
}

func (s *Service) resolveCrosspostPlatforms(req []string, src *domain.Source) ([]string, []string, error) {
	var skipped []string
	if len(req) == 0 {
		req, skipped = s.defaultPlatforms(src)
	}
	cfg := s.opts.Config.Platforms()
	seen := map[string]bool{}
	out := make([]string, 0, len(req))
	for i, raw := range req {
		p := strings.ToLower(strings.TrimSpace(raw))
		if p == "" || seen[p] {
			continue
		}
		_, known := cfg.Rules(p)
		if !known && s.opts.Registry != nil {
			_, known = s.opts.Registry.Get(p)
		}
		if !known && p == domain.PlatformTikTok {
			known = true
		}
		if !known {
			return nil, nil, &InputError{Path: fmt.Sprintf("platforms.%d", i), Message: fmt.Sprintf("Unbekannte Plattform „%s“.", p)}
		}
		if s.platformDisabled(p) {
			skipped = append(skipped, p)
			seen[p] = true
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	if len(out) == 0 {
		if len(skipped) > 0 {
			return nil, nil, &InputError{Path: "platforms",
				Message: "Alle gewählten Plattformen sind deaktiviert. Wähle mindestens eine aktive Plattform."}
		}
		return nil, nil, &InputError{Path: "platforms", Message: "Wähle mindestens eine Plattform."}
	}
	return out, skipped, nil
}

func (s *Service) autoScheduleDraft(ctx context.Context, d *domain.PlatformDraft) {
	sched := s.autoScheduler()
	if sched == nil {
		return
	}
	now := s.opts.Now().UTC()
	plannedAt, err := sched.NextSlot(ctx, d.Platform, d.AccountID, now)
	if err != nil {
		plannedAt = now.Add(autoScheduleFallbackDelay).Truncate(time.Second)
	}
	if _, err := sched.Schedule(ctx, d.ID, schedule.Request{PlannedAt: &plannedAt}, review.ActorAutoApprove); err != nil {
		s.log.Warn("auto-schedule crosspost draft failed", "draft", d.ID, "platform", d.Platform, "err", err)
	}
}
