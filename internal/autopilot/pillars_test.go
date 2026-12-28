package autopilot

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

func boolPtr(v bool) *bool { return &v }

type fakeLiveContext struct {
	tags map[string]bool
	err  error
}

func (f fakeLiveContext) HasLiveContext(_ context.Context, tag string) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	return f.tags[strings.ToLower(strings.TrimSpace(tag))], nil
}

type recordingPillarMedia struct {
	legacyCalled int
	requests     []MediaAttachRequest
	assetIDs     []uuid.UUID
	err          error
}

func (m *recordingPillarMedia) AttachDailyMedia(_ context.Context, _ uuid.UUID, _ domain.MediaKind, _ bool, _ string) ([]uuid.UUID, error) {
	m.legacyCalled++
	return m.assetIDs, m.err
}

func (m *recordingPillarMedia) AttachDailyMediaWithOptions(_ context.Context, req MediaAttachRequest) ([]uuid.UUID, error) {
	m.requests = append(m.requests, req)
	return m.assetIDs, m.err
}

type recordingPlanner struct {
	reqs   []PlanRequest
	result PlanResult
	err    error
}

func (p *recordingPlanner) PlanDailyPost(_ context.Context, req PlanRequest) (PlanResult, error) {
	p.reqs = append(p.reqs, req)
	return p.result, p.err
}

func zenitTestPillars() []brand.ContentPillar {
	return []brand.ContentPillar{
		{
			ID:                     "changelog",
			Name:                   "Plattform- und Changelog-Updates",
			CadenceWeight:          3,
			PreferredMediaProvider: brand.PillarMediaSocialCard,
			PreferredCardTemplate:  "changelog",
			Enabled:                boolPtr(true),
		},
		{
			ID:                     "hardware",
			Name:                   "Hardware und Technik-Fakten",
			CadenceWeight:          2,
			PreferredMediaProvider: brand.PillarMediaSocialCard,
			PreferredCardTemplate:  "hardware",
			Enabled:                boolPtr(true),
		},
		{
			ID:                     "guides",
			Name:                   "Spiele-Guides und Server-Tipps",
			CadenceWeight:          3,
			PreferredMediaProvider: brand.PillarMediaAI,
			PreferredCardTemplate:  "tip",
			Enabled:                boolPtr(true),
		},
		{
			ID:                     "promo",
			Name:                   "Aktionen und Rabatte",
			CadenceWeight:          1,
			PreferredMediaProvider: brand.PillarMediaSocialCard,
			PreferredCardTemplate:  "discount",
			RequireLiveContextTag:  "promo",
			Enabled:                boolPtr(true),
		},
		{
			ID:                     "disabled",
			Name:                   "Deaktiviert",
			CadenceWeight:          10,
			PreferredMediaProvider: brand.PillarMediaSocialCard,
			Enabled:                boolPtr(false),
		},
	}
}

func TestSelectNextPillarWeightedAndSkipsPromoWithoutLiveContext(t *testing.T) {
	pillars := zenitTestPillars()
	var runs []domain.AutopilotRun
	pickedIDs := make([]string, 0, 8)
	for i := 0; i < 8; i++ {
		p := SelectNextPillar(pillars, runs, func(tag string) bool {
			return false // no live promo
		})
		if p == nil {
			t.Fatalf("step %d: expected pillar, got nil", i)
		}
		if p.ID == "promo" {
			t.Fatalf("step %d: promo pillar must be skipped when no live promo exists", i)
		}
		if p.ID == "disabled" {
			t.Fatalf("step %d: disabled pillar must never be selected", i)
		}
		pickedIDs = append(pickedIDs, p.ID)
		// Prepend newest run (matches ListAutopilotRuns newest-first ordering).
		runs = append([]domain.AutopilotRun{{
			Status:  domain.AutopilotRunCompleted,
			Summary: formatPillarSummary(p, "Beitrag erstellt"),
		}}, runs...)
	}

	counts := map[string]int{}
	for _, id := range pickedIDs {
		counts[id]++
	}
	if counts["changelog"] != 3 || counts["guides"] != 3 || counts["hardware"] != 2 {
		t.Fatalf("expected weighted distribution 3/3/2, got %v (sequence %v)", counts, pickedIDs)
	}
}

func TestSelectNextPillarIncludesPromoWhenLiveContextExists(t *testing.T) {
	pillars := zenitTestPillars()
	runs := []domain.AutopilotRun{
		{Status: domain.AutopilotRunCompleted, Summary: formatPillarSummary(&pillars[0], "A")},
		{Status: domain.AutopilotRunCompleted, Summary: formatPillarSummary(&pillars[1], "B")},
		{Status: domain.AutopilotRunCompleted, Summary: formatPillarSummary(&pillars[2], "C")},
	}
	p := SelectNextPillar(pillars, runs, func(tag string) bool {
		return tag == "promo"
	})
	if p == nil || p.ID != "promo" {
		t.Fatalf("expected promo pillar when live context exists, got %+v", p)
	}
}

func TestServicePillarMediaOptionsAndLivePromoGuard(t *testing.T) {
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	st := &memRunStore{}
	draftID := uuid.New()
	assetID := uuid.New()
	planner := &recordingPlanner{
		result: PlanResult{
			IdeaID:   uuid.New(),
			PostID:   uuid.New(),
			DraftIDs: []uuid.UUID{draftID},
			Summary:  "Update 1.4.0",
		},
	}
	media := &recordingPillarMedia{assetIDs: []uuid.UUID{assetID}}
	pillars := []brand.ContentPillar{
		{
			ID:                     "promo",
			Name:                   "Aktionen und Rabatte",
			CadenceWeight:          10,
			PreferredMediaProvider: brand.PillarMediaSocialCard,
			PreferredCardTemplate:  "discount",
			RequireLiveContextTag:  "promo",
			Enabled:                boolPtr(true),
		},
		{
			ID:                     "changelog",
			Name:                   "Plattform- und Changelog-Updates",
			CadenceWeight:          1,
			PreferredMediaProvider: brand.PillarMediaSocialCard,
			PreferredCardTemplate:  "changelog",
			TargetPlatforms:        []string{"discord", "instagram"},
			Enabled:                boolPtr(true),
		},
	}

	svc := New(Options{
		Config: func() Config {
			return Config{
				Enabled:            true,
				DailyTime:          "09:00",
				Timezone:           "Europe/Berlin",
				MaxPostsPerDay:     5,
				TargetPlatforms:    []string{"mastodon"},
				PreferredMediaKind: "image",
				Pillars:            pillars,
			}
		},
		Store:       st,
		Planner:     planner,
		Media:       media,
		LiveContext: fakeLiveContext{tags: map[string]bool{"promo": false}},
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:         func() time.Time { return now },
	})

	run, err := svc.RunNow(context.Background(), RunRequest{Force: true}, "tester")
	if err != nil {
		t.Fatalf("RunNow: %v", err)
	}
	if len(planner.reqs) != 1 || planner.reqs[0].Pillar == nil || planner.reqs[0].Pillar.ID != "changelog" {
		t.Fatalf("expected changelog pillar (promo skipped), got %+v", planner.reqs)
	}
	if len(planner.reqs[0].Platforms) != 2 || planner.reqs[0].Platforms[0] != "discord" {
		t.Fatalf("expected pillar target platforms, got %v", planner.reqs[0].Platforms)
	}
	if media.legacyCalled != 0 || len(media.requests) != 1 {
		t.Fatalf("expected PillarMediaCreator called once, got legacy=%d opts=%d", media.legacyCalled, len(media.requests))
	}
	gotMedia := media.requests[0]
	if gotMedia.PreferredProvider != brand.PillarMediaSocialCard || gotMedia.PreferredCardTemplate != "changelog" || gotMedia.PillarID != "changelog" {
		t.Fatalf("unexpected media attach request: %+v", gotMedia)
	}
	if !strings.Contains(run.Summary, "Säule: Plattform- und Changelog-Updates") {
		t.Fatalf("expected pillar name in run summary, got %q", run.Summary)
	}

	// Explicit promo request without live promo must fail closed rather than hallucinate.
	if _, err := svc.RunNow(context.Background(), RunRequest{Force: true, PillarID: "promo"}, "tester"); err == nil {
		t.Fatal("expected error when explicitly requesting promo pillar without live context")
	}
}
