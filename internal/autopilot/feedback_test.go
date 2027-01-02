package autopilot

import (
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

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
		runs70 = append(runs70, domain.AutopilotRun{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "video", MediaAssetIDs: []uuid.UUID{uuid.New()}})
	}
	for i := 0; i < 3; i++ {
		runs70 = append(runs70, domain.AutopilotRun{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "image", MediaAssetIDs: []uuid.UUID{uuid.New()}})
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
	// Include failed/skipped runs and failed-media runs to ensure only completed runs with attached media count.
	runs80Video = append(runs80Video, domain.AutopilotRun{Status: domain.AutopilotRunFailed, SelectedMediaKind: "image", MediaAssetIDs: []uuid.UUID{uuid.New()}})
	runs80Video = append(runs80Video, domain.AutopilotRun{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "image"})
	for i := 0; i < 8; i++ {
		runs80Video = append(runs80Video, domain.AutopilotRun{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "video", MediaAssetIDs: []uuid.UUID{uuid.New()}})
	}
	for i := 0; i < 2; i++ {
		runs80Video = append(runs80Video, domain.AutopilotRun{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "image", MediaAssetIDs: []uuid.UUID{uuid.New()}})
	}
	// Older runs beyond the 10-run window must be ignored.
	for i := 0; i < 10; i++ {
		runs80Video = append(runs80Video, domain.AutopilotRun{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "image", MediaAssetIDs: []uuid.UUID{uuid.New()}})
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
		runs80Image = append(runs80Image, domain.AutopilotRun{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "image", MediaAssetIDs: []uuid.UUID{uuid.New()}})
	}
	for i := 0; i < 2; i++ {
		runs80Image = append(runs80Image, domain.AutopilotRun{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "video", MediaAssetIDs: []uuid.UUID{uuid.New()}})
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

func TestNormalizeFeedbackMediaKind_AndBuckets(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"video", "video"},
		{"mux", "video"},
		{"browser_reel", "video"},
		{"BROWSER_REEL", "video"},
		{"motion_reel", "video"},
		{"image", "image"},
		{"feed_post", "image"},
		{"FEED_POST", "image"},
		{"audio", "audio"},
		{"text-only", "text-only"},
		{"text_only", "text-only"},
		{"none", "text-only"},
		{"carousel", ""},
		{"unknown", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := normalizeFeedbackMediaKind(tc.raw); got != tc.want {
			t.Fatalf("normalizeFeedbackMediaKind(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	buckets := buildMediaKindBuckets([]domain.MediaKindPerformance{
		{MediaKind: "browser_reel", Posts: 3, AvgScore: 90},
		{MediaKind: "motion_reel", Posts: 2, AvgScore: 60},
		{MediaKind: "feed_post", Posts: 4, AvgScore: 50},
		{MediaKind: "text_only", Posts: 3, AvgScore: 20},
		{MediaKind: "carousel", Posts: 10, AvgScore: 999}, // unknown: MUST NOT fall into text-only
	})
	if b := buckets["video"]; b == nil || b.posts != 5 {
		t.Fatalf("expected video bucket with 5 posts (browser_reel+motion_reel), got %+v", b)
	}
	if b := buckets["image"]; b == nil || b.posts != 4 {
		t.Fatalf("expected image bucket with 4 posts (feed_post), got %+v", b)
	}
	if b := buckets["text-only"]; b == nil || b.posts != 3 {
		t.Fatalf("expected text-only bucket with ONLY 3 posts (unknown must not pollute), got %+v", b)
	}

	// End-to-end ComputeFeedbackSignals with browser_reel/motion_reel/feed_post.
	pillars := []brand.ContentPillar{
		{ID: "vid", Name: "Video", CadenceWeight: 2, PreferredMediaKind: "browser_reel", Enabled: boolPtr(true)},
		{ID: "img", Name: "Image", CadenceWeight: 2, PreferredMediaKind: "feed_post", Enabled: boolPtr(true)},
	}
	report := domain.PostInsightsReport{
		TotalPosts: 10,
		AvgScore:   50,
		ByMediaKind: []domain.MediaKindPerformance{
			{MediaKind: "browser_reel", Posts: 3, AvgScore: 80},
			{MediaKind: "motion_reel", Posts: 2, AvgScore: 70},
			{MediaKind: "feed_post", Posts: 5, AvgScore: 30},
		},
	}
	dec := ComputeFeedbackSignals(report, pillars, nil)
	if !dec.Active {
		t.Fatalf("expected Active=true, got false (%q)", dec.Reason)
	}
	if dec.PillarMultipliers["vid"] != 1.35 {
		t.Fatalf("expected vid multiplier 1.35, got %v", dec.PillarMultipliers["vid"])
	}
	if dec.PillarMultipliers["img"] != 0.75 {
		t.Fatalf("expected img multiplier 0.75, got %v", dec.PillarMultipliers["img"])
	}
}

func TestClampFeedbackMultiplier_ZeroInfNaNAndRoundFloat(t *testing.T) {
	if got := clampFeedbackMultiplier(0.0); got != 0.75 {
		t.Fatalf("clampFeedbackMultiplier(0.0) = %v, want 0.75", got)
	}
	if got := clampFeedbackMultiplier(math.Inf(1)); got != 1.35 {
		t.Fatalf("clampFeedbackMultiplier(+Inf) = %v, want 1.35", got)
	}
	if got := clampFeedbackMultiplier(math.Inf(-1)); got != 1.0 {
		t.Fatalf("clampFeedbackMultiplier(-Inf) = %v, want 1.0", got)
	}
	if got := clampFeedbackMultiplier(math.NaN()); got != 1.0 {
		t.Fatalf("clampFeedbackMultiplier(NaN) = %v, want 1.0", got)
	}
	if got := clampFeedbackMultiplier(-0.5); got != 1.0 {
		t.Fatalf("clampFeedbackMultiplier(-0.5) = %v, want 1.0", got)
	}

	if got := roundFeedbackFloat(math.NaN()); got != 0 || math.IsNaN(got) {
		t.Fatalf("roundFeedbackFloat(NaN) = %v, want 0", got)
	}
	if got := roundFeedbackFloat(math.Inf(1)); got != 0 || math.IsInf(got, 0) {
		t.Fatalf("roundFeedbackFloat(+Inf) = %v, want 0", got)
	}
	if got := roundFeedbackFloat(math.Inf(-1)); got != 0 || math.IsInf(got, 0) {
		t.Fatalf("roundFeedbackFloat(-Inf) = %v, want 0", got)
	}
	if got := roundFeedbackFloat(math.MaxFloat64); math.IsInf(got, 0) || math.IsNaN(got) {
		t.Fatalf("roundFeedbackFloat(MaxFloat64) must stay finite, got %v", got)
	}

	// End-to-end: genuine 0.0 AvgScore in a posts>=3 bucket MUST penalize to 0.75,
	// and +Inf ratio overflow MUST clamp to 1.35.
	pillars := []brand.ContentPillar{
		{ID: "zero_p", Name: "Zero Performer", CadenceWeight: 2, PreferredMediaKind: "image", Enabled: boolPtr(true)},
		{ID: "inf_p", Name: "Extreme Performer", CadenceWeight: 2, PreferredMediaKind: "video", Enabled: boolPtr(true)},
	}
	zeroReport := domain.PostInsightsReport{
		TotalPosts: 10,
		AvgScore:   50,
		ByMediaKind: []domain.MediaKindPerformance{
			{MediaKind: "image", Posts: 5, AvgScore: 0.0},
			{MediaKind: "video", Posts: 5, AvgScore: 100.0},
		},
	}
	decZero := ComputeFeedbackSignals(zeroReport, pillars, nil)
	if !decZero.Active {
		t.Fatalf("expected Active=true, got false (%q)", decZero.Reason)
	}
	if decZero.PillarMultipliers["zero_p"] != 0.75 {
		t.Fatalf("expected 0.0 AvgScore bucket (>=3 posts) to penalize to 0.75, got %v", decZero.PillarMultipliers["zero_p"])
	}

	infReport := domain.PostInsightsReport{
		TotalPosts: 10,
		AvgScore:   1e-308,
		ByMediaKind: []domain.MediaKindPerformance{
			{MediaKind: "video", Posts: 5, AvgScore: 1e300}, // avg/baseline -> +Inf -> must clamp to 1.35
			{MediaKind: "image", Posts: 5, AvgScore: 0.0},   // 0.0 -> must clamp to 0.75
		},
	}
	decInf := ComputeFeedbackSignals(infReport, pillars, nil)
	if !decInf.Active {
		t.Fatalf("expected Active=true for infReport, got false (%q)", decInf.Reason)
	}
	if decInf.PillarMultipliers["inf_p"] != 1.35 {
		t.Fatalf("expected +Inf ratio to clamp to 1.35, got %v", decInf.PillarMultipliers["inf_p"])
	}
	if decInf.PillarMultipliers["zero_p"] != 0.75 {
		t.Fatalf("expected 0.0 ratio to clamp to 0.75, got %v", decInf.PillarMultipliers["zero_p"])
	}
}

func TestEvaluateFormatMix_IgnoresNonVisualAndSortsByStartedAtDesc(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

	// 1. Non-visual runs ("", "none", "text-only", "audio") must NOT dilute the 70% cap.
	mixed := []domain.AutopilotRun{
		{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "none", StartedAt: base.Add(15 * time.Hour)},
		{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "", StartedAt: base.Add(14 * time.Hour)},
		{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "audio", StartedAt: base.Add(13 * time.Hour)},
		{Status: domain.AutopilotRunCompleted, SelectedMediaKind: "text_only", StartedAt: base.Add(12 * time.Hour)},
	}
	for i := 0; i < 8; i++ {
		mixed = append(mixed, domain.AutopilotRun{
			Status:            domain.AutopilotRunCompleted,
			SelectedMediaKind: "browser_reel",
			MediaAssetIDs:     []uuid.UUID{uuid.New()},
			StartedAt:         base.Add(time.Duration(11-i) * time.Hour),
		})
	}
	for i := 0; i < 2; i++ {
		mixed = append(mixed, domain.AutopilotRun{
			Status:            domain.AutopilotRunCompleted,
			SelectedMediaKind: "feed_post",
			MediaAssetIDs:     []uuid.UUID{uuid.New()},
			StartedAt:         base.Add(time.Duration(3-i) * time.Hour),
		})
	}
	shares, capped, override := evaluateFormatMix(mixed)
	if !capped || override != "image" {
		t.Fatalf("expected 8 video / 2 image (ignoring non-visual) to cap -> image, got capped=%v override=%q shares=%v", capped, override, shares)
	}
	if shares["video"] != 0.8 || shares["image"] != 0.2 {
		t.Fatalf("unexpected shares ignoring non-visual runs: %v", shares)
	}

	// 2. Ascending (oldest-first) input must be evaluated newest-first without mutating input.
	ascRuns := make([]domain.AutopilotRun, 0, 20)
	// Oldest 10: all image
	for i := 0; i < 10; i++ {
		ascRuns = append(ascRuns, domain.AutopilotRun{
			Status:            domain.AutopilotRunCompleted,
			SelectedMediaKind: "image",
			MediaAssetIDs:     []uuid.UUID{uuid.New()},
			StartedAt:         base.Add(time.Duration(i) * time.Hour),
		})
	}
	// Newest 10: 9 video + 1 image -> must cap video -> image!
	for i := 0; i < 9; i++ {
		ascRuns = append(ascRuns, domain.AutopilotRun{
			Status:            domain.AutopilotRunCompleted,
			SelectedMediaKind: "video",
			MediaAssetIDs:     []uuid.UUID{uuid.New()},
			StartedAt:         base.Add(time.Duration(10+i) * time.Hour),
		})
	}
	ascRuns = append(ascRuns, domain.AutopilotRun{
		Status:            domain.AutopilotRunCompleted,
		SelectedMediaKind: "image",
		MediaAssetIDs:     []uuid.UUID{uuid.New()},
		StartedAt:         base.Add(19 * time.Hour),
	})
	origFirst := ascRuns[0]
	shares2, capped2, override2 := evaluateFormatMix(ascRuns)
	if !capped2 || override2 != "image" {
		t.Fatalf("expected ASC-ordered runs to be sorted DESC and cap video -> image, got capped=%v override=%q shares=%v", capped2, override2, shares2)
	}
	if !reflect.DeepEqual(ascRuns[0], origFirst) {
		t.Fatal("evaluateFormatMix mutated caller's recentRuns slice")
	}
}

func TestComputeFeedbackSignalsWithLive_ExcludesInactiveLiveContextPillars(t *testing.T) {
	pillars := []brand.ContentPillar{
		{ID: "top", Name: "Top Pillar", CadenceWeight: 2, PreferredMediaKind: "video", Enabled: boolPtr(true)},
		{ID: "regular", Name: "Regular Pillar", CadenceWeight: 2, PreferredMediaKind: "image", Enabled: boolPtr(true)},
		{ID: "promo", Name: "Promo Pillar", CadenceWeight: 1, PreferredMediaKind: "image", RequireLiveContextTag: "promo", Enabled: boolPtr(true)},
	}
	report := domain.PostInsightsReport{
		TotalPosts: 12,
		AvgScore:   50,
		ByMediaKind: []domain.MediaKindPerformance{
			{MediaKind: "video", Posts: 6, AvgScore: 80},
			{MediaKind: "image", Posts: 6, AvgScore: 20},
		},
	}

	// 4 completed runs of "top":
	// Without live promo: eligible pillars = 2 (top, regular) -> threshold = 2*2 = 4.
	// "regular" MUST be starved (4 >= 4), and "promo" MUST NOT be in StarvedPillars!
	runs := make([]domain.AutopilotRun, 0, 4)
	for i := 0; i < 4; i++ {
		runs = append(runs, domain.AutopilotRun{
			Status:            domain.AutopilotRunCompleted,
			SelectedMediaKind: "video",
			Summary:           formatPillarSummary(&pillars[0], "Run"),
		})
	}

	decNoLive := ComputeFeedbackSignalsWithLive(report, pillars, runs, func(string) bool { return false })
	if !decNoLive.Active {
		t.Fatalf("expected Active=true, got false")
	}
	if !slices.Equal(decNoLive.StarvedPillars, []string{"regular"}) {
		t.Fatalf("expected StarvedPillars=[regular] (excluding inactive promo & threshold=4), got %v", decNoLive.StarvedPillars)
	}
	if decNoLive.PillarMultipliers["regular"] < 1.25 {
		t.Fatalf("expected starvation boost for regular, got %v", decNoLive.PillarMultipliers["regular"])
	}
	if decNoLive.PillarMultipliers["promo"] >= 1.25 {
		t.Fatalf("inactive promo must NOT receive starvation boost, got %v", decNoLive.PillarMultipliers["promo"])
	}

	// Backward-compatible wrapper ComputeFeedbackSignals (nil isLive) behaves identically for RequireLiveContextTag.
	decCompat := ComputeFeedbackSignals(report, pillars, runs)
	if !slices.Equal(decCompat.StarvedPillars, []string{"regular"}) {
		t.Fatalf("expected ComputeFeedbackSignals StarvedPillars=[regular], got %v", decCompat.StarvedPillars)
	}

	// With live promo active: eligible pillars = 3 -> threshold = 2*3 = 6 -> 4 runs is NOT starved yet.
	decWithLive4 := ComputeFeedbackSignalsWithLive(report, pillars, runs, func(tag string) bool { return tag == "promo" })
	if len(decWithLive4.StarvedPillars) != 0 {
		t.Fatalf("expected no starved pillars at 4 runs when 3 pillars are live-eligible (threshold=6), got %v", decWithLive4.StarvedPillars)
	}
	// At 6 runs with live promo active: both regular and promo are starved.
	runs6 := append(slices.Clone(runs), runs[0], runs[1])
	decWithLive6 := ComputeFeedbackSignalsWithLive(report, pillars, runs6, func(tag string) bool { return tag == "promo" })
	if !slices.Equal(decWithLive6.StarvedPillars, []string{"regular", "promo"}) {
		t.Fatalf("expected StarvedPillars=[regular promo] at 6 runs with live promo, got %v", decWithLive6.StarvedPillars)
	}
}

func TestComputeFeedbackSignalsWithPillars_WeightedFallbackAndDirectByPillar(t *testing.T) {
	pillars := []brand.ContentPillar{
		{
			ID:                     "weighted",
			Name:                   "Weighted Fallback",
			CadenceWeight:          2,
			PreferredMediaKind:     "video",
			PreferredMediaProvider: brand.PillarMediaSocialCard,
			Enabled:                boolPtr(true),
		},
		{
			ID:                     "direct",
			Name:                   "Direct Pillar",
			CadenceWeight:          2,
			PreferredMediaKind:     "image",
			PreferredMediaProvider: brand.PillarMediaSocialCard,
			Enabled:                boolPtr(true),
		},
	}
	report := domain.PostInsightsReport{
		TotalPosts: 33,
		AvgScore:   100,
		ByMediaKind: []domain.MediaKindPerformance{
			{MediaKind: "video", Posts: 3, AvgScore: 100}, // ratio 1.0, weight 3
			{MediaKind: "image", Posts: 3, AvgScore: 50},  // ratio 0.5
		},
		ByProvider: []domain.ProviderPerformance{
			{Provider: "social-card", Posts: 30, AvgScore: 120}, // ratio 1.2, weight 30
		},
	}
	// Weighted ratio for "weighted": (1.0*3 + 1.2*30) / 33 = 39/33 = 1.1818 (vs unweighted 1.1000).
	// Direct ByPillar for "direct": avgScore 80 / baseline 100 = 0.8000 (overrides coarse media/provider).
	byPillar := []domain.PillarPerformance{
		{PillarID: "direct", Posts: 4, AvgScore: 80},
	}
	dec := ComputeFeedbackSignalsWithPillars(report, byPillar, pillars, nil, nil)
	if !dec.Active {
		t.Fatalf("expected Active=true, got false (%q)", dec.Reason)
	}
	if math.Abs(dec.PillarMultipliers["weighted"]-1.1818) > 0.001 {
		t.Fatalf("expected posts-weighted fallback multiplier ~1.1818, got %v", dec.PillarMultipliers["weighted"])
	}
	if dec.PillarMultipliers["direct"] != 0.8 {
		t.Fatalf("expected direct ByPillar multiplier 0.8, got %v", dec.PillarMultipliers["direct"])
	}
}
