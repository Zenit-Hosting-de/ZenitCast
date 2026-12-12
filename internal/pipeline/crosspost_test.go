package pipeline

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
)

func TestFormatSpecForPlatform(t *testing.T) {
	cases := []struct {
		platform string
		format   string
		ratio    string
	}{
		{domain.PlatformTikTok, MediaFormatVertical9x16, "9:16"},
		{domain.PlatformMeta, MediaFormatVertical9x16, "9:16"},
		{domain.PlatformLinkedIn, MediaFormatFeedPost, ""},
		{domain.PlatformX, MediaFormatFeedPost, ""},
		{domain.PlatformBluesky, MediaFormatFeedPost, ""},
		{domain.PlatformMastodon, MediaFormatFeedPost, ""},
		{domain.PlatformReddit, MediaFormatFeedPost, ""},
		{domain.PlatformDiscord, MediaFormatFeedPost, ""},
	}
	for _, tc := range cases {
		got := FormatSpecForPlatform(tc.platform)
		if got.MediaFormat != tc.format || got.AspectRatio != tc.ratio {
			t.Errorf("FormatSpecForPlatform(%q) = %+v, want format=%q ratio=%q", tc.platform, got, tc.format, tc.ratio)
		}
	}
}

func TestQualityCheckDeterministic(t *testing.T) {
	cfg := StaticConfig{
		BrandDoc: brand.Config{
			Name:             "ZenitCast",
			ForbiddenPhrases: []string{"100% gratis", "klickbait"},
		},
		PlatformsDoc: settings.Platforms{
			Platforms: map[string]settings.PlatformRules{
				domain.PlatformLinkedIn: {Enabled: true, MaxLength: 3000, Hashtags: settings.HashtagRules{Max: 5, Position: settings.HashtagsEnd}},
				domain.PlatformX:        {Enabled: true, MaxLength: 280, Hashtags: settings.HashtagRules{Max: 2, Position: settings.HashtagsInline}},
				domain.PlatformTikTok:   {Enabled: true, MaxLength: 2200, Hashtags: settings.HashtagRules{Max: 5, Position: settings.HashtagsEnd}},
			},
		},
	}
	svc := &Service{opts: Options{Config: cfg, Registry: testRegistry(), Now: time.Now}}
	ctx := context.Background()

	// Clean, well-formed draft passes with 100.
	good := &domain.PlatformDraft{
		Platform: domain.PlatformLinkedIn,
		Text:     "Automatisierte Backups schützen Projekte zuverlässig vor Datenverlust im Betriebsalltag.",
		Hashtags: []string{"#Backup", "#DevOps"},
		Media:    encodeCrosspostMedia(MediaFormatFeedPost, ""),
	}
	rep := svc.QualityCheck(ctx, good, 0)
	if !rep.Passed || rep.Score != 100 || len(rep.Reasons) != 0 {
		t.Fatalf("good draft quality = %+v, want score=100 passed=true", rep)
	}

	// Forbidden phrase blocks approval.
	forbidden := &domain.PlatformDraft{
		Platform: domain.PlatformLinkedIn,
		Text:     "Jetzt zugreifen: unser neues Cloud-Angebot ist 100% gratis für alle Teams!",
	}
	rep = svc.QualityCheck(ctx, forbidden, 70)
	if rep.Passed || rep.Score > 60 || len(rep.Reasons) == 0 {
		t.Fatalf("forbidden phrase quality = %+v, want failed", rep)
	}

	// Unfilled placeholder fails.
	placeholder := &domain.PlatformDraft{
		Platform: domain.PlatformLinkedIn,
		Text:     "Mehr Details findest du unter {{unknown_var}} in unserer aktuellen Ankündigung.",
	}
	rep = svc.QualityCheck(ctx, placeholder, 70)
	if rep.Passed || rep.Score > 65 {
		t.Fatalf("placeholder quality = %+v, want failed", rep)
	}

	// Too short + shouting ALL-CAPS + excessive exclamation marks fails.
	noisy := &domain.PlatformDraft{
		Platform: domain.PlatformLinkedIn,
		Text:     "JETZT SOFORT KAUFEN!!!!!",
	}
	rep = svc.QualityCheck(ctx, noisy, 80)
	if rep.Passed || rep.Score >= 80 {
		t.Fatalf("noisy draft quality = %+v, want failed below 80", rep)
	}

	// TikTok with valid 9:16 media passes; wrong aspect ratio loses points.
	tiktokOK := &domain.PlatformDraft{
		Platform: domain.PlatformTikTok,
		Text:     "In 30 Sekunden erklärt: So läuft dein automatisches Deployment ohne Ausfallzeit.",
		Media:    encodeCrosspostMedia(MediaFormatVertical9x16, "9:16"),
	}
	rep = svc.QualityCheck(ctx, tiktokOK, 70)
	if !rep.Passed || rep.Score != 100 {
		t.Fatalf("tiktok 9:16 draft quality = %+v, want 100/passed", rep)
	}

	tiktokBadRatio := &domain.PlatformDraft{
		Platform: domain.PlatformTikTok,
		Text:     "In 30 Sekunden erklärt: So läuft dein automatisches Deployment ohne Ausfallzeit.",
		Media:    encodeCrosspostMedia(MediaFormatVertical9x16, "16:9"),
	}
	rep = svc.QualityCheck(ctx, tiktokBadRatio, 90)
	if rep.Passed || rep.Score != 85 {
		t.Fatalf("tiktok wrong ratio quality = %+v, want score=85 failed at minScore=90", rep)
	}
}

func TestResolveCrosspostPlatforms(t *testing.T) {
	cfg := StaticConfig{
		PlatformsDoc: settings.Platforms{
			Platforms: map[string]settings.PlatformRules{
				domain.PlatformMastodon: {Enabled: true},
				domain.PlatformDiscord:  {Enabled: false},
				domain.PlatformMeta:     {Enabled: true},
			},
		},
	}
	svc := &Service{opts: Options{Config: cfg}}

	got, skipped, err := svc.resolveCrosspostPlatforms([]string{"mastodon", "discord", "tiktok", "meta"}, nil)
	if err != nil {
		t.Fatalf("resolveCrosspostPlatforms: %v", err)
	}
	if strings.Join(got, ",") != "mastodon,tiktok,meta" {
		t.Fatalf("got platforms = %v, want [mastodon tiktok meta]", got)
	}
	if strings.Join(skipped, ",") != "discord" {
		t.Fatalf("skipped = %v, want [discord]", skipped)
	}

	if _, _, err := svc.resolveCrosspostPlatforms([]string{"unknown-network"}, nil); err == nil {
		t.Fatal("expected error for unknown platform")
	}
	if _, _, err := svc.resolveCrosspostPlatforms([]string{"discord"}, nil); err == nil {
		t.Fatal("expected error when all requested platforms are disabled")
	}
}

type fakeAutoScheduler struct {
	nextSlot time.Time
	slotErr  error
	calls    []struct {
		draftID uuid.UUID
		req     schedule.Request
		actor   string
	}
}

func (f *fakeAutoScheduler) NextSlot(_ context.Context, _ string, _ *uuid.UUID, _ time.Time) (time.Time, error) {
	if f.slotErr != nil {
		return time.Time{}, f.slotErr
	}
	return f.nextSlot, nil
}

func (f *fakeAutoScheduler) Schedule(_ context.Context, draftID uuid.UUID, req schedule.Request, actor string) ([]domain.ScheduleEntry, error) {
	f.calls = append(f.calls, struct {
		draftID uuid.UUID
		req     schedule.Request
		actor   string
	}{draftID: draftID, req: req, actor: actor})
	return []domain.ScheduleEntry{{ID: uuid.New(), DraftID: draftID, PlannedAt: *req.PlannedAt, Status: domain.SchedulePlanned}}, nil
}

func TestCrosspostWorkflowAutoApproveAndAutoSchedule(t *testing.T) {
	f := newFixture(t)
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	sched := &fakeAutoScheduler{slotErr: schedule.ErrNoSlot}
	f.svc.opts.Now = func() time.Time { return now }
	f.svc.SetAutoScheduler(sched)

	res, err := f.svc.CrosspostTopic(f.ctx, CrosspostRequest{
		Title:           "Autopilot Launch",
		Angle:           "Mehr Reichweite mit weniger Aufwand",
		TargetURL:       "https://example.org/launch",
		Platforms:       []string{domain.PlatformMastodon, domain.PlatformTikTok},
		AutoApprove:     true,
		AutoSchedule:    true,
		QualityMinScore: 70,
	}, "editor1")
	if err != nil {
		t.Fatalf("CrosspostTopic: %v", err)
	}
	if len(res.JobIDs) != 2 || len(res.Platforms) != 2 {
		t.Fatalf("unexpected crosspost result: %+v", res)
	}
	if res.Platforms[0].MediaFormat != MediaFormatFeedPost || res.Platforms[1].MediaFormat != MediaFormatVertical9x16 || res.Platforms[1].AspectRatio != "9:16" {
		t.Fatalf("unexpected platform format specs: %+v", res.Platforms)
	}
	if !strings.Contains(f.jobs.specs[1].Prompt, "9:16") {
		t.Fatalf("expected 9:16 guidance in tiktok prompt")
	}

	// Complete the TikTok draft job -> should persist 9:16 media, auto-approve via review, and auto-schedule (fallback now+5m).
	tiktokRow := f.jobs.rows[1]
	answer := json.RawMessage(`{"text":"In 30 Sekunden erklärt: Der neue Publishing-Autopilot plant deine Videos vollautomatisch.","hashtags":["Autopilot","Video"]}`)
	job := f.finish(t, tiktokRow, jobs.Result{Adapter: "claude", JSON: answer})
	if err := f.svc.HandleDrafts(f.ctx, job, jobs.Result{JobID: job.ID, Task: job.Task, Status: domain.JobDone, Adapter: "claude", JSON: answer}); err != nil {
		t.Fatalf("HandleDrafts: %v", err)
	}

	drafts, err := f.st.ListDraftsByPost(f.ctx, res.PostID)
	if err != nil || len(drafts) != 1 {
		t.Fatalf("drafts = %+v (err=%v)", drafts, err)
	}
	d := drafts[0]
	if d.Status != domain.DraftApproved || !review.IsApproved(&d) {
		t.Fatalf("expected draft APPROVED after quality check, got %s", d.Status)
	}
	var ms CrosspostMediaSpec
	if err := json.Unmarshal(d.Media, &ms); err != nil || ms.MediaFormat != MediaFormatVertical9x16 || ms.AspectRatio != "9:16" {
		t.Fatalf("unexpected draft media = %s (err=%v)", string(d.Media), err)
	}
	if len(sched.calls) != 1 || sched.calls[0].draftID != d.ID || sched.calls[0].actor != review.ActorAutoApprove {
		t.Fatalf("expected auto-schedule call, got %+v", sched.calls)
	}
	wantFallback := now.Add(5 * time.Minute)
	if sched.calls[0].req.PlannedAt == nil || !sched.calls[0].req.PlannedAt.Equal(wantFallback) {
		t.Fatalf("auto-schedule fallback = %v, want %v", sched.calls[0].req.PlannedAt, wantFallback)
	}
}
