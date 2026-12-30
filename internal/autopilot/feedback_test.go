package autopilot

import (
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

func feedbackTestPillars() []brand.ContentPillar {
	return []brand.ContentPillar{
		{
			ID:                     "changelog",
			Name:                   "Changelog Updates",
			CadenceWeight:          2,
			PreferredMediaKind:     "video",
			PreferredMediaProvider: brand.PillarMediaSocialCard,
			TargetPlatforms:        []string{"instagram"},
			Enabled:                boolPtr(true),
		},
		{
			ID:                     "hardware",
			Name:                   "Hardware Fakten",
			CadenceWeight:          2,
			PreferredMediaKind:     "image",
			PreferredMediaProvider: brand.PillarMediaSocialCard,
			TargetPlatforms:        []string{"mastodon"},
			Enabled:                boolPtr(true),
		},
		{
			ID:                     "guides",
			Name:                   "Server Guides",
			CadenceWeight:          2,
			PreferredMediaKind:     "image",
			PreferredMediaProvider: brand.PillarMediaAI,
			TargetPlatforms:        []string{"bluesky"},
			Enabled:                boolPtr(true),
		},
	}
}

func TestComputeFeedbackSignals_InactiveBelowMinTotalPosts(t *testing.T) {
	pillars := feedbackTestPillars()
	report := domain.PostInsightsReport{
		TotalPosts: 7, // strictly below 8
		AvgScore:   50,
		ByMediaKind: []domain.MediaKindPerformance{
			{MediaKind: "video", Posts: 4, AvgScore: 95},
			{MediaKind: "image", Posts: 3, AvgScore: 20},
		},
	}

	dec := ComputeFeedbackSignals(report, pillars, nil)
	if dec.Active {
		t.Fatalf("expected Active=false for TotalPosts=7, got true (reason=%q)", dec.Reason)
	}
	if dec.SampleSize != 7 {
		t.Fatalf("expected SampleSize=7, got %d", dec.SampleSize)
	}
	if strings.TrimSpace(dec.Reason) == "" {
		t.Fatal("expected clear non-empty Reason when inactive")
	}
	for _, p := range pillars {
		if got := dec.PillarMultipliers[p.ID]; got != 1.0 {
			t.Fatalf("expected neutral multiplier 1.0 for %s when inactive, got %v", p.ID, got)
		}
	}
}

func TestComputeFeedbackSignals_GroupBelowMinPostsStaysNeutral(t *testing.T) {
	pillars := []brand.ContentPillar{
		{ID: "video_p", Name: "Video Pillar", CadenceWeight: 2, PreferredMediaKind: "video", Enabled: boolPtr(true)},
		{ID: "image_p", Name: "Image Pillar", CadenceWeight: 2, PreferredMediaKind: "image", Enabled: boolPtr(true)},
	}

	// Case 1: TotalPosts >= 8, but EVERY group has < 3 posts -> completely inactive.
	allSmall := domain.PostInsightsReport{
		TotalPosts: 8,
		AvgScore:   50,
		ByMediaKind: []domain.MediaKindPerformance{
			{MediaKind: "video", Posts: 2, AvgScore: 100},
			{MediaKind: "image", Posts: 2, AvgScore: 10},
			{MediaKind: "audio", Posts: 2, AvgScore: 40},
			{MediaKind: "text-only", Posts: 2, AvgScore: 50},
		},
	}
	dec := ComputeFeedbackSignals(allSmall, pillars, nil)
	if dec.Active {
		t.Fatalf("expected Active=false when no group has >= 3 posts, got true")
	}
	if dec.PillarMultipliers["video_p"] != 1.0 || dec.PillarMultipliers["image_p"] != 1.0 {
		t.Fatalf("expected all neutral multipliers, got %v", dec.PillarMultipliers)
	}

	// Case 2: TotalPosts >= 8, video group >= 3 (active), image group < 3 (stays neutral 1.0).
	mixed := domain.PostInsightsReport{
		TotalPosts: 8,
		AvgScore:   50,
		ByMediaKind: []domain.MediaKindPerformance{
			{MediaKind: "video", Posts: 6, AvgScore: 70}, // ratio 1.4 -> clamped 1.35
			{MediaKind: "image", Posts: 2, AvgScore: 5},  // < 3 posts -> neutral 1.0
		},
	}
	dec2 := ComputeFeedbackSignals(mixed, pillars, nil)
	if !dec2.Active {
		t.Fatalf("expected Active=true when TotalPosts>=8 and a group>=3, got false (reason=%q)", dec2.Reason)
	}
	if dec2.PillarMultipliers["video_p"] != 1.35 {
		t.Fatalf("expected video_p multiplier 1.35, got %v", dec2.PillarMultipliers["video_p"])
	}
	if dec2.PillarMultipliers["image_p"] != 1.0 {
		t.Fatalf("expected image_p multiplier 1.0 (group posts < 3), got %v", dec2.PillarMultipliers["image_p"])
	}
}

func TestComputeFeedbackSignals_ClampsMultipliersStrictly(t *testing.T) {
	pillars := []brand.ContentPillar{
		{ID: "winner", Name: "Winner", CadenceWeight: 2, PreferredMediaKind: "video", Enabled: boolPtr(true)},
		{ID: "loser", Name: "Loser", CadenceWeight: 2, PreferredMediaKind: "image", Enabled: boolPtr(true)},
	}
	report := domain.PostInsightsReport{
		TotalPosts: 20,
		AvgScore:   50,
		ByMediaKind: []domain.MediaKindPerformance{
			{MediaKind: "video", Posts: 10, AvgScore: 999.0}, // extreme high -> clamp 1.35
			{MediaKind: "image", Posts: 10, AvgScore: 0.1},   // extreme low -> clamp 0.75
		},
	}

	dec := ComputeFeedbackSignals(report, pillars, nil)
	if !dec.Active {
		t.Fatalf("expected Active=true, got false (%q)", dec.Reason)
	}
	if dec.PillarMultipliers["winner"] != 1.35 {
		t.Fatalf("expected upper clamp 1.35, got %v", dec.PillarMultipliers["winner"])
	}
	if dec.PillarMultipliers["loser"] != 0.75 {
		t.Fatalf("expected lower clamp 0.75, got %v", dec.PillarMultipliers["loser"])
	}
	for id, m := range dec.PillarMultipliers {
		if m < 0.75 || m > 1.35 || math.IsNaN(m) || math.IsInf(m, 0) {
			t.Fatalf("multiplier for %s out of [0.75, 1.35]: %v", id, m)
		}
	}

	// Verify SelectNextPillarWithFeedback also clamps manually constructed out-of-range multipliers.
	extremeFB := FeedbackDecision{
		Active: true,
		PillarMultipliers: map[string]float64{
			"winner": 100.0, // clamped to 1.35 -> effWeight 2.7
			"loser":  0.01,  // clamped to 0.75 -> effWeight 1.5
		},
	}
	runs := []domain.AutopilotRun{
		{Status: domain.AutopilotRunCompleted, Summary: formatPillarSummary(&pillars[0], "A")},
		{Status: domain.AutopilotRunCompleted, Summary: formatPillarSummary(&pillars[0], "B")},
	}
	// winner score = (2+0.5)/2.7 = 0.9259, loser score = (0+0.5)/1.5 = 0.3333 -> loser MUST be picked!
	picked := SelectNextPillarWithFeedback(pillars, runs, nil, extremeFB)
	if picked == nil || picked.ID != "loser" {
		t.Fatalf("expected clamped multiplier to still allow loser after 2 winner runs, got %+v", picked)
	}
}

func TestComputeFeedbackSignals_StarvationProtection(t *testing.T) {
	pillars := []brand.ContentPillar{
		{ID: "top", Name: "Top Pillar", CadenceWeight: 3, PreferredMediaKind: "video", Enabled: boolPtr(true)},
		{ID: "starved", Name: "Starved Pillar", CadenceWeight: 1, PreferredMediaKind: "image", Enabled: boolPtr(true)},
	}
	report := domain.PostInsightsReport{
		TotalPosts: 16,
		AvgScore:   50,
		ByMediaKind: []domain.MediaKindPerformance{
			{MediaKind: "video", Posts: 8, AvgScore: 100}, // 1.35
			{MediaKind: "image", Posts: 8, AvgScore: 10},  // would be penalized to 0.75 without starvation protection
		},
	}

	// 2 * len(enabledPillars) = 4 completed runs without "starved".
	runs := make([]domain.AutopilotRun, 0, 4)
	for i := 0; i < 4; i++ {
		runs = append(runs, domain.AutopilotRun{
			Status:            domain.AutopilotRunCompleted,
			SelectedMediaKind: "video",
			Summary:           formatPillarSummary(&pillars[0], "Run"),
		})
	}

	dec := ComputeFeedbackSignals(report, pillars, runs)
	if !dec.Active {
		t.Fatalf("expected Active=true, got false")
	}
	if len(dec.StarvedPillars) != 1 || dec.StarvedPillars[0] != "starved" {
		t.Fatalf("expected StarvedPillars=[starved], got %v", dec.StarvedPillars)
	}
	mult := dec.PillarMultipliers["starved"]
	if mult < 1.25 || mult > 1.35 {
		t.Fatalf("expected starvation bonus in [1.25, 1.35], got %v", mult)
	}

	// With only 3 runs (< 2*2=4), starvation should NOT trigger yet and penalty 0.75 remains.
	decBefore := ComputeFeedbackSignals(report, pillars, runs[:3])
	if len(decBefore.StarvedPillars) != 0 {
		t.Fatalf("expected no starvation at 3 runs (< 4), got %v", decBefore.StarvedPillars)
	}
	if decBefore.PillarMultipliers["starved"] != 0.75 {
		t.Fatalf("expected 0.75 penalty before starvation threshold, got %v", decBefore.PillarMultipliers["starved"])
	}

	// Verify SelectNextPillarWithFeedback picks the starved pillar immediately.
	picked := SelectNextPillarWithFeedback(pillars, runs, nil, dec)
	if picked == nil || picked.ID != "starved" {
		t.Fatalf("expected starved pillar to be picked, got %+v", picked)
	}
}

func TestComputeFeedbackSignals_FormatMixCap70Percent(t *testing.T) {
	pillars := feedbackTestPillars()
	report := domain.PostInsightsReport{
		TotalPosts: 12,
		AvgScore:   50,
		ByMediaKind: []domain.MediaKindPerformance{
			{MediaKind: "video", Posts: 6, AvgScore: 80},
			{MediaKind: "image", Posts: 6, AvgScore: 40},
		},
	}

	// 7 video + 3 image = exactly 70% -> allowed (not capped).
	runs70 := make([]domain.AutopilotRun, 0, 10)
	for i := 0; i < 7; i++ {
		runs70 = append(runs70, domain.AutopilotRun{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "video"})
	}
	for i := 0; i < 3; i++ {
		runs70 = append(runs70, domain.AutopilotRun{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "image"})
	}
	dec70 := ComputeFeedbackSignals(report, pillars, runs70)
	if dec70.FormatMixCapped {
		t.Fatalf("expected 70%% (7/10) NOT to trigger cap, got capped with override=%q shares=%v", dec70.PreferredFormatOverride, dec70.FormatShares)
	}
	if dec70.PreferredFormatOverride != "" {
		t.Fatalf("expected empty override at 70%%, got %q", dec70.PreferredFormatOverride)
	}
	if dec70.FormatShares["video"] != 0.7 || dec70.FormatShares["image"] != 0.3 {
		t.Fatalf("unexpected format shares: %v", dec70.FormatShares)
	}

	// 8 video + 2 image = 80% > 70% -> capped, rotates to "image".
	runs80Video := make([]domain.AutopilotRun, 0, 12)
	// Include failed/skipped runs to ensure only completed runs count.
	runs80Video = append(runs80Video, domain.AutopilotRun{Status: domain.AutopilotRunFailed, SelectedMediaKind: "image"})
	for i := 0; i < 8; i++ {
		runs80Video = append(runs80Video, domain.AutopilotRun{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "video"})
	}
	for i := 0; i < 2; i++ {
		runs80Video = append(runs80Video, domain.AutopilotRun{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "image"})
	}
	// Older runs beyond the 10-run window must be ignored.
	for i := 0; i < 10; i++ {
		runs80Video = append(runs80Video, domain.AutopilotRun{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "image"})
	}

	dec80V := ComputeFeedbackSignals(report, pillars, runs80Video)
	if !dec80V.FormatMixCapped {
		t.Fatalf("expected 80%% video to trigger FormatMixCapped, shares=%v", dec80V.FormatShares)
	}
	if dec80V.PreferredFormatOverride != "image" {
		t.Fatalf("expected PreferredFormatOverride=image, got %q", dec80V.PreferredFormatOverride)
	}
	if dec80V.FormatShares["video"] != 0.8 || dec80V.FormatShares["image"] != 0.2 {
		t.Fatalf("unexpected 10-run window shares: %v", dec80V.FormatShares)
	}

	// 8 image + 2 video = 80% image -> capped, rotates to "video".
	runs80Image := make([]domain.AutopilotRun, 0, 10)
	for i := 0; i < 8; i++ {
		runs80Image = append(runs80Image, domain.AutopilotRun{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "image"})
	}
	for i := 0; i < 2; i++ {
		runs80Image = append(runs80Image, domain.AutopilotRun{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "video"})
	}
	dec80I := ComputeFeedbackSignals(report, pillars, runs80Image)
	if !dec80I.FormatMixCapped || dec80I.PreferredFormatOverride != "video" {
		t.Fatalf("expected image cap -> video override, got capped=%v override=%q", dec80I.FormatMixCapped, dec80I.PreferredFormatOverride)
	}
}

func TestComputeFeedbackSignals_DeterministicAndRaceSafe(t *testing.T) {
	pillars := feedbackTestPillars()
	report := domain.PostInsightsReport{
		TotalPosts: 24,
		AvgScore:   50,
		ByMediaKind: []domain.MediaKindPerformance{
			{MediaKind: "video", Posts: 12, AvgScore: 72},
			{MediaKind: "image", Posts: 12, AvgScore: 34},
		},
		ByProvider: []domain.ProviderPerformance{
			{Provider: "social-card", Posts: 12, AvgScore: 68},
			{Provider: "openart", Posts: 12, AvgScore: 36},
		},
		ByPlatform: []domain.PlatformPerformance{
			{Platform: "instagram", Posts: 10, AvgScore: 75},
			{Platform: "mastodon", Posts: 8, AvgScore: 42},
			{Platform: "bluesky", Posts: 6, AvgScore: 35},
		},
	}
	runs := []domain.AutopilotRun{
		{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "video", Summary: formatPillarSummary(&pillars[0], "A")},
		{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "video", Summary: formatPillarSummary(&pillars[0], "B")},
		{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "video", Summary: formatPillarSummary(&pillars[0], "C")},
		{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "video", Summary: formatPillarSummary(&pillars[0], "D")},
		{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "video", Summary: formatPillarSummary(&pillars[0], "E")},
		{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "video", Summary: formatPillarSummary(&pillars[0], "F")},
	}

	baseline := ComputeFeedbackSignals(report, pillars, runs)
	const workers = 16
	const iterations = 25

	var wg sync.WaitGroup
	errs := make(chan string, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				got := ComputeFeedbackSignals(report, pillars, runs)
				if !reflect.DeepEqual(got, baseline) {
					errs <- "non-deterministic FeedbackDecision across concurrent calls"
					return
				}
				p1 := SelectNextPillarWithFeedback(pillars, runs, nil, got)
				p2 := SelectNextPillarWithFeedback(pillars, runs, nil, baseline)
				if (p1 == nil) != (p2 == nil) || (p1 != nil && p1.ID != p2.ID) {
					errs <- "non-deterministic pillar selection across concurrent calls"
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Fatal(msg)
	}
}

func TestSelectNextPillar_BackwardCompatibleDelegation(t *testing.T) {
	pillars := zenitTestPillars()
	runs := []domain.AutopilotRun{
		{Status: domain.AutopilotRunCompleted, Summary: formatPillarSummary(&pillars[0], "A")},
		{Status: domain.AutopilotRunCompleted, Summary: formatPillarSummary(&pillars[1], "B")},
	}
	isLive := func(tag string) bool { return false }

	gotLegacy := SelectNextPillar(pillars, runs, isLive)
	gotNeutral := SelectNextPillarWithFeedback(pillars, runs, isLive, FeedbackDecision{})
	if gotLegacy == nil || gotNeutral == nil || gotLegacy.ID != gotNeutral.ID {
		t.Fatalf("SelectNextPillar=%+v must match neutral SelectNextPillarWithFeedback=%+v", gotLegacy, gotNeutral)
	}
}
