package analytics

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Default and limit constants for performance analysis.
const (
	DefaultPerformanceWindowDays = 30
	MinPerformanceWindowDays     = 1
	MaxPerformanceWindowDays     = 365
	DefaultTopPostsLimit         = 10
	MaxTopPostsLimit             = 50
	MaxPromptPreviewRunes        = 1200
)

// Hook pattern identifiers.
const (
	HookQuestion   = "question"
	HookNumberList = "number_list"
	HookHowTo      = "howto"
	HookBoldClaim  = "bold_claim"
	HookStory      = "story"
	HookStatement  = "statement"
)

// Media format identifiers.
const (
	MediaVideoShortSubtitled = "video_short_subtitled"
	MediaVideoShort          = "video_short"
	MediaVideo               = "video"
	MediaImage               = "image"
	MediaTextLink            = "text_link"
	MediaTextOnly            = "text_only"
)

// PerformanceSampleSource provides published post samples with latest metrics.
// *store.Store implements it.
type PerformanceSampleSource interface {
	ListPerformanceSamples(ctx context.Context, q store.PerformanceQuery) ([]store.PerformanceSample, error)
}

// PerformanceOptions configure Analyze / AnalyzePerformance.
type PerformanceOptions struct {
	WindowDays int
	Platform   string
	Limit      int
	Now        time.Time
	Location   *time.Location
}

// PerformanceSummary holds top-level KPIs over the selected window.
type PerformanceSummary struct {
	TotalPosts        int     `json:"totalPosts"`
	TotalImpressions  int64   `json:"totalImpressions"`
	TotalLikes        int64   `json:"totalLikes"`
	TotalComments     int64   `json:"totalComments"`
	TotalShares       int64   `json:"totalShares"`
	TotalClicks       int64   `json:"totalClicks"`
	AvgEngagementRate float64 `json:"avgEngagementRate"`
}

// PlatformPerformance aggregates metrics per platform.
type PlatformPerformance struct {
	Platform          string  `json:"platform"`
	Posts             int     `json:"posts"`
	Impressions       int64   `json:"impressions"`
	Likes             int64   `json:"likes"`
	Comments          int64   `json:"comments"`
	Shares            int64   `json:"shares"`
	Clicks            int64   `json:"clicks"`
	AvgEngagementRate float64 `json:"avgEngagementRate"`
	AvgScore          float64 `json:"avgScore"`
}

// HookPatternPerformance aggregates performance per opening hook pattern.
type HookPatternPerformance struct {
	Pattern           string  `json:"pattern"`
	Label             string  `json:"label"`
	Posts             int     `json:"posts"`
	AvgScore          float64 `json:"avgScore"`
	AvgEngagementRate float64 `json:"avgEngagementRate"`
	ExampleHook       string  `json:"exampleHook"`
}

// PostingTimePerformance aggregates performance per weekday (0=Sun..6=Sat) and hour (0..23).
type PostingTimePerformance struct {
	Weekday           int     `json:"weekday"`
	Hour              int     `json:"hour"`
	Posts             int     `json:"posts"`
	AvgScore          float64 `json:"avgScore"`
	AvgEngagementRate float64 `json:"avgEngagementRate"`
}

// MediaFormatPerformance aggregates performance per derived media format.
type MediaFormatPerformance struct {
	Format            string  `json:"format"`
	Label             string  `json:"label"`
	Posts             int     `json:"posts"`
	AvgScore          float64 `json:"avgScore"`
	AvgEngagementRate float64 `json:"avgEngagementRate"`
}

// TopPostPerformance represents a top-performing published post.
type TopPostPerformance struct {
	PublicationID  uuid.UUID `json:"publicationId"`
	DraftID        uuid.UUID `json:"draftId"`
	Platform       string    `json:"platform"`
	IdeaTitle      string    `json:"ideaTitle"`
	HookExcerpt    string    `json:"hookExcerpt"`
	HookPattern    string    `json:"hookPattern"`
	MediaFormat    string    `json:"mediaFormat"`
	PublishedAt    time.Time `json:"publishedAt"`
	ExternalURL    string    `json:"externalUrl"`
	Impressions    int64     `json:"impressions"`
	Likes          int64     `json:"likes"`
	Comments       int64     `json:"comments"`
	Shares         int64     `json:"shares"`
	Clicks         int64     `json:"clicks"`
	Score          float64   `json:"score"`
	EngagementRate float64   `json:"engagementRate"`
}

// PerformanceReport is the JSON response of GET /api/analytics/performance.
type PerformanceReport struct {
	WindowDays    int                      `json:"windowDays"`
	Platform      string                   `json:"platform"`
	GeneratedAt   time.Time                `json:"generatedAt"`
	Summary       PerformanceSummary       `json:"summary"`
	ByPlatform    []PlatformPerformance    `json:"byPlatform"`
	ByHookPattern []HookPatternPerformance `json:"byHookPattern"`
	ByPostingTime []PostingTimePerformance `json:"byPostingTime"`
	ByMediaFormat []MediaFormatPerformance `json:"byMediaFormat"`
	TopPosts      []TopPostPerformance     `json:"topPosts"`
	Learnings     []string                 `json:"learnings"`
	PromptPreview string                   `json:"promptPreview"`
}

// FeedbackConfig configures a FeedbackAnalyzer.
type FeedbackConfig struct {
	Source     PerformanceSampleSource
	Clock      Clock
	Location   func() *time.Location
	WindowDays int
}

// FeedbackAnalyzer queries published post metrics and computes performance
// insights and prompt learnings. Safe for concurrent use.
type FeedbackAnalyzer struct {
	source     PerformanceSampleSource
	clock      Clock
	location   func() *time.Location
	windowDays int
}

// NewFeedbackAnalyzer creates a FeedbackAnalyzer over source.
func NewFeedbackAnalyzer(cfg FeedbackConfig) *FeedbackAnalyzer {
	if cfg.Clock == nil {
		cfg.Clock = systemClock{}
	}
	if cfg.WindowDays <= 0 {
		cfg.WindowDays = DefaultPerformanceWindowDays
	}
	return &FeedbackAnalyzer{
		source:     cfg.Source,
		clock:      cfg.Clock,
		location:   cfg.Location,
		windowDays: cfg.WindowDays,
	}
}

func (a *FeedbackAnalyzer) loc() *time.Location {
	if a != nil && a.location != nil {
		if l := a.location(); l != nil {
			return l
		}
	}
	return time.UTC
}

// Analyze loads samples from the store and builds a PerformanceReport.
func (a *FeedbackAnalyzer) Analyze(ctx context.Context, opts PerformanceOptions) (*PerformanceReport, error) {
	if a == nil || a.source == nil {
		return AnalyzePerformance(nil, normalizePerformanceOptions(opts, time.Now().UTC(), time.UTC)), nil
	}
	clk := a.clock
	if clk == nil {
		clk = systemClock{}
	}
	opts = normalizePerformanceOptions(opts, clk.Now().UTC(), a.loc())
	since := opts.Now.Add(-time.Duration(opts.WindowDays) * 24 * time.Hour)
	samples, err := a.source.ListPerformanceSamples(ctx, store.PerformanceQuery{
		Since:    since,
		Platform: opts.Platform,
		Limit:    1000,
	})
	if err != nil {
		return nil, err
	}
	return AnalyzePerformance(samples, opts), nil
}

// PromptLearnings implements pipeline.PerformanceFeedback. It returns a compact
// German learnings block for the requested platform, falling back to
// cross-platform learnings when the platform has fewer than two samples.
func (a *FeedbackAnalyzer) PromptLearnings(ctx context.Context, platform string) (string, error) {
	if a == nil || a.source == nil {
		return "", nil
	}
	platform = strings.ToLower(strings.TrimSpace(platform))
	rep, err := a.Analyze(ctx, PerformanceOptions{
		WindowDays: a.windowDays,
		Platform:   platform,
		Limit:      5,
	})
	if err != nil {
		return "", err
	}
	if platform != "" && rep.Summary.TotalPosts < 2 {
		allRep, err := a.Analyze(ctx, PerformanceOptions{
			WindowDays: a.windowDays,
			Limit:      5,
		})
		if err != nil {
			return rep.PromptPreview, nil
		}
		if allRep.Summary.TotalPosts > rep.Summary.TotalPosts {
			return allRep.PromptPreview, nil
		}
	}
	return rep.PromptPreview, nil
}

func normalizePerformanceOptions(opts PerformanceOptions, now time.Time, loc *time.Location) PerformanceOptions {
	if opts.WindowDays <= 0 {
		opts.WindowDays = DefaultPerformanceWindowDays
	}
	if opts.WindowDays < MinPerformanceWindowDays {
		opts.WindowDays = MinPerformanceWindowDays
	}
	if opts.WindowDays > MaxPerformanceWindowDays {
		opts.WindowDays = MaxPerformanceWindowDays
	}
	if opts.Limit <= 0 {
		opts.Limit = DefaultTopPostsLimit
	}
	if opts.Limit > MaxTopPostsLimit {
		opts.Limit = MaxTopPostsLimit
	}
	opts.Platform = strings.ToLower(strings.TrimSpace(opts.Platform))
	if opts.Now.IsZero() {
		opts.Now = now.UTC()
	} else {
		opts.Now = opts.Now.UTC()
	}
	if opts.Location == nil {
		if loc != nil {
			opts.Location = loc
		} else {
			opts.Location = time.UTC
		}
	}
	return opts
}

// AnalyzePerformance computes all aggregations, rankings, learnings and the
// prompt preview deterministically from samples without any I/O.
func AnalyzePerformance(samples []store.PerformanceSample, opts PerformanceOptions) *PerformanceReport {
	opts = normalizePerformanceOptions(opts, time.Now().UTC(), time.UTC)

	rep := &PerformanceReport{
		WindowDays:    opts.WindowDays,
		Platform:      opts.Platform,
		GeneratedAt:   opts.Now,
		ByPlatform:    []PlatformPerformance{},
		ByHookPattern: []HookPatternPerformance{},
		ByPostingTime: []PostingTimePerformance{},
		ByMediaFormat: []MediaFormatPerformance{},
		TopPosts:      []TopPostPerformance{},
		Learnings:     []string{},
		PromptPreview: "",
	}
	if len(samples) == 0 {
		return rep
	}

	type platAcc struct {
		posts       int
		impressions int64
		likes       int64
		comments    int64
		shares      int64
		clicks      int64
		scoreSum    float64
		rateSum     float64
		rateCount   int
	}
	type hookAcc struct {
		label       string
		posts       int
		scoreSum    float64
		rateSum     float64
		rateCount   int
		bestScore   float64
		exampleHook string
	}
	type timeKey struct {
		weekday int
		hour    int
	}
	type timeAcc struct {
		posts     int
		scoreSum  float64
		rateSum   float64
		rateCount int
	}
	type mediaAcc struct {
		label     string
		posts     int
		scoreSum  float64
		rateSum   float64
		rateCount int
	}

	plats := map[string]*platAcc{}
	hooks := map[string]*hookAcc{}
	times := map[timeKey]*timeAcc{}
	medias := map[string]*mediaAcc{}

	var (
		totalRateSum   float64
		totalRateCount int
		scoredPosts    = make([]TopPostPerformance, 0, len(samples))
	)

	for _, s := range samples {
		plat := strings.ToLower(strings.TrimSpace(s.Platform))
		if opts.Platform != "" && plat != opts.Platform {
			continue
		}
		var impr, likes, comments, shares, clicks int64
		if s.Metrics != nil {
			impr = derefInt64(s.Metrics.Impressions)
			likes = derefInt64(s.Metrics.Likes)
			comments = derefInt64(s.Metrics.Comments)
			shares = derefInt64(s.Metrics.Shares)
			clicks = derefInt64(s.Metrics.Clicks)
		}
		score := computeScore(impr, likes, comments, shares, clicks)
		rate := computeEngagementRate(impr, likes, comments, shares, clicks)
		hasRate := impr > 0

		hookPat, hookLabel, hookExcerpt := ClassifyHook(s.DraftText)
		if hookExcerpt == "" {
			hookExcerpt = truncateText(singleLine(s.IdeaTitle), 120)
		}
		mediaFmt, mediaLabel := ClassifyMediaFormat(plat, s.DraftMedia, s.DraftText)
		if mediaFmt == MediaTextOnly && strings.TrimSpace(s.DraftLinkURL) != "" {
			mediaFmt = MediaTextLink
			mediaLabel = mediaFormatLabel(MediaTextLink)
		}

		rep.Summary.TotalPosts++
		rep.Summary.TotalImpressions += impr
		rep.Summary.TotalLikes += likes
		rep.Summary.TotalComments += comments
		rep.Summary.TotalShares += shares
		rep.Summary.TotalClicks += clicks
		if hasRate {
			totalRateSum += rate
			totalRateCount++
		}

		pa := plats[plat]
		if pa == nil {
			pa = &platAcc{}
			plats[plat] = pa
		}
		pa.posts++
		pa.impressions += impr
		pa.likes += likes
		pa.comments += comments
		pa.shares += shares
		pa.clicks += clicks
		pa.scoreSum += score
		if hasRate {
			pa.rateSum += rate
			pa.rateCount++
		}

		ha := hooks[hookPat]
		if ha == nil {
			ha = &hookAcc{label: hookLabel, bestScore: -1}
			hooks[hookPat] = ha
		}
		ha.posts++
		ha.scoreSum += score
		if hasRate {
			ha.rateSum += rate
			ha.rateCount++
		}
		if hookExcerpt != "" && (score > ha.bestScore || ha.exampleHook == "") {
			ha.bestScore = score
			ha.exampleHook = hookExcerpt
		}

		localTime := s.PublishedAt.In(opts.Location)
		tk := timeKey{weekday: int(localTime.Weekday()), hour: localTime.Hour()}
		ta := times[tk]
		if ta == nil {
			ta = &timeAcc{}
			times[tk] = ta
		}
		ta.posts++
		ta.scoreSum += score
		if hasRate {
			ta.rateSum += rate
			ta.rateCount++
		}

		ma := medias[mediaFmt]
		if ma == nil {
			ma = &mediaAcc{label: mediaLabel}
			medias[mediaFmt] = ma
		}
		ma.posts++
		ma.scoreSum += score
		if hasRate {
			ma.rateSum += rate
			ma.rateCount++
		}

		scoredPosts = append(scoredPosts, TopPostPerformance{
			PublicationID:  s.PublicationID,
			DraftID:        s.DraftID,
			Platform:       plat,
			IdeaTitle:      s.IdeaTitle,
			HookExcerpt:    hookExcerpt,
			HookPattern:    hookPat,
			MediaFormat:    mediaFmt,
			PublishedAt:    s.PublishedAt.UTC(),
			ExternalURL:    s.ExternalURL,
			Impressions:    impr,
			Likes:          likes,
			Comments:       comments,
			Shares:         shares,
			Clicks:         clicks,
			Score:          round2(score),
			EngagementRate: round4(rate),
		})
	}

	if rep.Summary.TotalPosts == 0 {
		return rep
	}
	if totalRateCount > 0 {
		rep.Summary.AvgEngagementRate = round4(totalRateSum / float64(totalRateCount))
	}

	for plat, acc := range plats {
		var avgRate float64
		if acc.rateCount > 0 {
			avgRate = round4(acc.rateSum / float64(acc.rateCount))
		}
		rep.ByPlatform = append(rep.ByPlatform, PlatformPerformance{
			Platform:          plat,
			Posts:             acc.posts,
			Impressions:       acc.impressions,
			Likes:             acc.likes,
			Comments:          acc.comments,
			Shares:            acc.shares,
			Clicks:            acc.clicks,
			AvgEngagementRate: avgRate,
			AvgScore:          round2(acc.scoreSum / float64(acc.posts)),
		})
	}
	sort.Slice(rep.ByPlatform, func(i, j int) bool {
		if rep.ByPlatform[i].AvgScore != rep.ByPlatform[j].AvgScore {
			return rep.ByPlatform[i].AvgScore > rep.ByPlatform[j].AvgScore
		}
		if rep.ByPlatform[i].Posts != rep.ByPlatform[j].Posts {
			return rep.ByPlatform[i].Posts > rep.ByPlatform[j].Posts
		}
		return rep.ByPlatform[i].Platform < rep.ByPlatform[j].Platform
	})

	for pat, acc := range hooks {
		var avgRate float64
		if acc.rateCount > 0 {
			avgRate = round4(acc.rateSum / float64(acc.rateCount))
		}
		rep.ByHookPattern = append(rep.ByHookPattern, HookPatternPerformance{
			Pattern:           pat,
			Label:             acc.label,
			Posts:             acc.posts,
			AvgScore:          round2(acc.scoreSum / float64(acc.posts)),
			AvgEngagementRate: avgRate,
			ExampleHook:       acc.exampleHook,
		})
	}
	sort.Slice(rep.ByHookPattern, func(i, j int) bool {
		if rep.ByHookPattern[i].AvgScore != rep.ByHookPattern[j].AvgScore {
			return rep.ByHookPattern[i].AvgScore > rep.ByHookPattern[j].AvgScore
		}
		if rep.ByHookPattern[i].Posts != rep.ByHookPattern[j].Posts {
			return rep.ByHookPattern[i].Posts > rep.ByHookPattern[j].Posts
		}
		return rep.ByHookPattern[i].Pattern < rep.ByHookPattern[j].Pattern
	})

	for tk, acc := range times {
		var avgRate float64
		if acc.rateCount > 0 {
			avgRate = round4(acc.rateSum / float64(acc.rateCount))
		}
		rep.ByPostingTime = append(rep.ByPostingTime, PostingTimePerformance{
			Weekday:           tk.weekday,
			Hour:              tk.hour,
			Posts:             acc.posts,
			AvgScore:          round2(acc.scoreSum / float64(acc.posts)),
			AvgEngagementRate: avgRate,
		})
	}
	sort.Slice(rep.ByPostingTime, func(i, j int) bool {
		if rep.ByPostingTime[i].AvgScore != rep.ByPostingTime[j].AvgScore {
			return rep.ByPostingTime[i].AvgScore > rep.ByPostingTime[j].AvgScore
		}
		if rep.ByPostingTime[i].Posts != rep.ByPostingTime[j].Posts {
			return rep.ByPostingTime[i].Posts > rep.ByPostingTime[j].Posts
		}
		if rep.ByPostingTime[i].Weekday != rep.ByPostingTime[j].Weekday {
			return rep.ByPostingTime[i].Weekday < rep.ByPostingTime[j].Weekday
		}
		return rep.ByPostingTime[i].Hour < rep.ByPostingTime[j].Hour
	})

	for fmtID, acc := range medias {
		var avgRate float64
		if acc.rateCount > 0 {
			avgRate = round4(acc.rateSum / float64(acc.rateCount))
		}
		rep.ByMediaFormat = append(rep.ByMediaFormat, MediaFormatPerformance{
			Format:            fmtID,
			Label:             acc.label,
			Posts:             acc.posts,
			AvgScore:          round2(acc.scoreSum / float64(acc.posts)),
			AvgEngagementRate: avgRate,
		})
	}
	sort.Slice(rep.ByMediaFormat, func(i, j int) bool {
		if rep.ByMediaFormat[i].AvgScore != rep.ByMediaFormat[j].AvgScore {
			return rep.ByMediaFormat[i].AvgScore > rep.ByMediaFormat[j].AvgScore
		}
		if rep.ByMediaFormat[i].Posts != rep.ByMediaFormat[j].Posts {
			return rep.ByMediaFormat[i].Posts > rep.ByMediaFormat[j].Posts
		}
		return rep.ByMediaFormat[i].Format < rep.ByMediaFormat[j].Format
	})

	sort.Slice(scoredPosts, func(i, j int) bool {
		if scoredPosts[i].Score != scoredPosts[j].Score {
			return scoredPosts[i].Score > scoredPosts[j].Score
		}
		if !scoredPosts[i].PublishedAt.Equal(scoredPosts[j].PublishedAt) {
			return scoredPosts[i].PublishedAt.After(scoredPosts[j].PublishedAt)
		}
		return scoredPosts[i].PublicationID.String() < scoredPosts[j].PublicationID.String()
	})
	if len(scoredPosts) > opts.Limit {
		scoredPosts = scoredPosts[:opts.Limit]
	}
	rep.TopPosts = scoredPosts

	rep.Learnings = buildLearnings(rep)
	rep.PromptPreview = buildPromptPreview(rep)
	return rep
}

func derefInt64(p *int64) int64 {
	if p == nil || *p < 0 {
		return 0
	}
	return *p
}

func computeScore(impressions, likes, comments, shares, clicks int64) float64 {
	return float64(likes)*1.0 +
		float64(comments)*3.0 +
		float64(shares)*4.0 +
		float64(clicks)*2.0 +
		float64(impressions)*0.02
}

func computeEngagementRate(impressions, likes, comments, shares, clicks int64) float64 {
	if impressions <= 0 {
		return 0
	}
	interactions := likes + comments + shares + clicks
	return float64(interactions) / float64(impressions)
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
func round4(v float64) float64 { return math.Round(v*10000) / 10000 }

var (
	numberListRe = regexp.MustCompile(`(?i)(^\d+[.):\s]|^top\s+\d+|\b\d+\s+(tipps|gründe|wege|fehler|dinge|schritte|hacks|fakten|facts|regeln|tools|ideen)\b)`)
	howToRe      = regexp.MustCompile(`(?i)(^so\s+(geht|klappt|machst|nutzt|spart|baust|findest|erstellst|startest|funktioniert)\b|^how\s+to\b|\b(schritt\s+für\s+schritt|anleitung|tutorial|guide|in\s+\d+\s+(schritten|sekunden|minuten))\b)`)
	questionRe   = regexp.MustCompile(`(?i)^(warum|wieso|weshalb|wie\b|was\b|wer\b|wann\b|wo\b|welche|kennst\s+du|wusstest\s+du|hast\s+du|willst\s+du|kannst\s+du|why\b|how\b|what\b|did\s+you|have\s+you)\b`)
	boldClaimRe  = regexp.MustCompile(`(?i)(\b(achtung|stopp|niemals|nie\s+wieder|unpopulär|vergiss|mythos|geheimnis|überraschend|die\s+wahrheit|fehler|stop|never|secret|myth)\b|!)`)
	storyRe      = regexp.MustCompile(`(?i)\b(ich\s+habe|wir\s+haben|gestern|letzte\s+woche|vor\s+einem\s+jahr|als\s+wir|hinter\s+den\s+kulissen|behind\s+the\s+scenes|fallstudie|case\s+study|erfahrung)\b`)
	urlInTextRe  = regexp.MustCompile(`https?://\S+`)
	shortsTagRe  = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_])#shorts(?:$|[^\p{L}\p{N}_])`)
)

// ClassifyHook deterministically classifies the opening hook (first non-empty
// line) of a post and returns (pattern, German label, excerpt).
func ClassifyHook(text string) (pattern, label, excerpt string) {
	first := ""
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			first = line
			break
		}
	}
	excerpt = truncateText(first, 120)
	if first == "" {
		return HookStatement, hookLabel(HookStatement), ""
	}
	noURL := urlInTextRe.ReplaceAllString(first, "")
	switch {
	case strings.Contains(noURL, "?"):
		return HookQuestion, hookLabel(HookQuestion), excerpt
	case numberListRe.MatchString(first):
		return HookNumberList, hookLabel(HookNumberList), excerpt
	case howToRe.MatchString(first):
		return HookHowTo, hookLabel(HookHowTo), excerpt
	case questionRe.MatchString(first):
		return HookQuestion, hookLabel(HookQuestion), excerpt
	case boldClaimRe.MatchString(first):
		return HookBoldClaim, hookLabel(HookBoldClaim), excerpt
	case storyRe.MatchString(first):
		return HookStory, hookLabel(HookStory), excerpt
	default:
		return HookStatement, hookLabel(HookStatement), excerpt
	}
}

func hookLabel(pattern string) string {
	switch pattern {
	case HookQuestion:
		return "Frage"
	case HookNumberList:
		return "Zahlen & Listen"
	case HookHowTo:
		return "How-To / Anleitung"
	case HookBoldClaim:
		return "Steile These / Warnung"
	case HookStory:
		return "Story / Praxisbericht"
	default:
		return "Direktes Statement"
	}
}

type attachmentProbe struct {
	Kind     string `json:"kind"`
	Type     string `json:"type"`
	MimeType string `json:"mimeType"`
}

type mediaProbe struct {
	Kind            string  `json:"kind"`
	Type            string  `json:"type"`
	VideoPath       string  `json:"videoPath"`
	VideoURL        string  `json:"videoUrl"`
	OutputVideoPath string  `json:"outputVideoPath"`
	ImagePath       string  `json:"imagePath"`
	ImageURL        string  `json:"imageUrl"`
	AspectRatio     string  `json:"aspectRatio"`
	Width           int     `json:"width"`
	Height          int     `json:"height"`
	DurationSeconds float64 `json:"durationSeconds"`
	Subtitles       *struct {
		CueCount        int    `json:"cueCount"`
		BurnedIn        bool   `json:"burnedIn"`
		OutputVideoPath string `json:"outputVideoPath"`
		SRT             string `json:"srt"`
		VTT             string `json:"vtt"`
	} `json:"subtitles"`
	Attachments []attachmentProbe `json:"attachments"`
}

// ClassifyMediaFormat derives the content's media format from draft.Media,
// platform and text.
func ClassifyMediaFormat(platform string, media json.RawMessage, text string) (format, label string) {
	var mp mediaProbe
	if len(media) > 0 && string(media) != "null" {
		if err := json.Unmarshal(media, &mp); err != nil {
			var arr []attachmentProbe
			if json.Unmarshal(media, &arr) == nil {
				mp.Attachments = arr
			}
		}
	}
	plat := strings.ToLower(strings.TrimSpace(platform))
	kind := strings.ToLower(strings.TrimSpace(mp.Kind))
	typ := strings.ToLower(strings.TrimSpace(mp.Type))

	hasSubtitles := mp.Subtitles != nil && (mp.Subtitles.CueCount > 0 || mp.Subtitles.BurnedIn ||
		strings.TrimSpace(mp.Subtitles.SRT) != "" || strings.TrimSpace(mp.Subtitles.VTT) != "")

	hasVideo := strings.TrimSpace(mp.VideoPath) != "" ||
		strings.TrimSpace(mp.VideoURL) != "" ||
		strings.TrimSpace(mp.OutputVideoPath) != "" ||
		(mp.Subtitles != nil && strings.TrimSpace(mp.Subtitles.OutputVideoPath) != "") ||
		kind == "video" || typ == "video" ||
		plat == domain.PlatformYouTube || plat == "tiktok"

	hasImage := strings.TrimSpace(mp.ImagePath) != "" ||
		strings.TrimSpace(mp.ImageURL) != "" ||
		kind == "image" || typ == "image"

	for _, a := range mp.Attachments {
		ak := strings.ToLower(strings.TrimSpace(a.Kind))
		at := strings.ToLower(strings.TrimSpace(a.Type))
		am := strings.ToLower(strings.TrimSpace(a.MimeType))
		if ak == "video" || at == "video" || strings.HasPrefix(am, "video/") {
			hasVideo = true
		}
		if ak == "image" || at == "image" || strings.HasPrefix(am, "image/") {
			hasImage = true
		}
	}

	ar := strings.ToLower(strings.TrimSpace(mp.AspectRatio))
	isShort := plat == domain.PlatformYouTube || plat == "tiktok" ||
		ar == "9:16" || ar == "vertical" || ar == "portrait" || ar == "shorts" ||
		(mp.Height > mp.Width && mp.Width > 0) ||
		(mp.DurationSeconds > 0 && mp.DurationSeconds <= 60) ||
		shortsTagRe.MatchString(text)

	switch {
	case hasVideo && isShort && hasSubtitles:
		return MediaVideoShortSubtitled, mediaFormatLabel(MediaVideoShortSubtitled)
	case hasVideo && isShort:
		return MediaVideoShort, mediaFormatLabel(MediaVideoShort)
	case hasVideo:
		return MediaVideo, mediaFormatLabel(MediaVideo)
	case hasImage:
		return MediaImage, mediaFormatLabel(MediaImage)
	case urlInTextRe.MatchString(text) || strings.Contains(text, "{{link}}"):
		return MediaTextLink, mediaFormatLabel(MediaTextLink)
	default:
		return MediaTextOnly, mediaFormatLabel(MediaTextOnly)
	}
}

func mediaFormatLabel(format string) string {
	switch format {
	case MediaVideoShortSubtitled:
		return "Kurzvideo mit Untertiteln"
	case MediaVideoShort:
		return "Kurzvideo (9:16)"
	case MediaVideo:
		return "Video"
	case MediaImage:
		return "Bild / Grafik"
	case MediaTextLink:
		return "Text + Link"
	default:
		return "Nur Text"
	}
}

var germanWeekdays = [...]string{"Sonntag", "Montag", "Dienstag", "Mittwoch", "Donnerstag", "Freitag", "Samstag"}

func platformDisplayName(p string) string {
	switch p {
	case domain.PlatformYouTube:
		return "YouTube Shorts"
	case domain.PlatformMeta:
		return "Facebook/Instagram"
	case domain.PlatformLinkedIn:
		return "LinkedIn"
	case domain.PlatformMastodon:
		return "Mastodon"
	case domain.PlatformBluesky:
		return "Bluesky"
	case domain.PlatformDiscord:
		return "Discord"
	case domain.PlatformReddit:
		return "Reddit"
	case domain.PlatformX:
		return "X"
	default:
		return p
	}
}

func formatPostCount(n int) string {
	if n == 1 {
		return "1 Beitrag"
	}
	return fmt.Sprintf("%d Beiträge", n)
}

func singleLine(s string) string {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(cleaned), " ")
}

func buildLearnings(rep *PerformanceReport) []string {
	if rep.Summary.TotalPosts == 0 {
		return []string{}
	}
	var out []string
	if len(rep.ByHookPattern) > 0 {
		best := rep.ByHookPattern[0]
		line := fmt.Sprintf("Stärkstes Hook-Muster: „%s“ (Ø Score %.1f", best.Label, best.AvgScore)
		if best.AvgEngagementRate > 0 {
			line += fmt.Sprintf(", Ø Engagement %.1f %%", best.AvgEngagementRate*100)
		}
		line += ", " + formatPostCount(best.Posts) + ")"
		if ex := singleLine(best.ExampleHook); ex != "" {
			line += fmt.Sprintf(" – Beispiel: „%s“", truncateText(ex, 70))
		}
		out = append(out, line+".")
	}
	if len(rep.ByMediaFormat) > 0 {
		best := rep.ByMediaFormat[0]
		line := fmt.Sprintf("Bestes Medienformat: „%s“ (Ø Score %.1f", best.Label, best.AvgScore)
		if best.AvgEngagementRate > 0 {
			line += fmt.Sprintf(", Ø Engagement %.1f %%", best.AvgEngagementRate*100)
		}
		line += ", " + formatPostCount(best.Posts) + ")."
		out = append(out, line)
	}
	if len(rep.ByPostingTime) > 0 {
		best := rep.ByPostingTime[0]
		day := germanWeekdays[best.Weekday%7]
		out = append(out, fmt.Sprintf("Beste Posting-Zeit: %s um %02d:00 Uhr (Ø Score %.1f über %s).",
			day, best.Hour, best.AvgScore, formatPostCount(best.Posts)))
	}
	if rep.Platform == "" && len(rep.ByPlatform) > 1 {
		best := rep.ByPlatform[0]
		out = append(out, fmt.Sprintf("Stärkste Plattform im %d-Tage-Fenster: %s (Ø Score %.1f, %d Impressionen).",
			rep.WindowDays, platformDisplayName(best.Platform), best.AvgScore, best.Impressions))
	}
	if len(rep.TopPosts) > 0 && rep.TopPosts[0].Score > 0 {
		top := rep.TopPosts[0]
		label := singleLine(top.IdeaTitle)
		if label == "" {
			label = singleLine(top.HookExcerpt)
		}
		out = append(out, fmt.Sprintf("Top-Beitrag (%s): „%s“ (Score %.1f, %d Likes, %d Kommentare).",
			platformDisplayName(top.Platform), truncateText(label, 70), top.Score, top.Likes, top.Comments))
	}
	return out
}

func buildPromptPreview(rep *PerformanceReport) string {
	if len(rep.Learnings) == 0 {
		return ""
	}
	var sb strings.Builder
	scope := "alle Plattformen"
	if rep.Platform != "" {
		scope = platformDisplayName(rep.Platform)
	}
	fmt.Fprintf(&sb, "Auswertung der letzten %d Tage (%s, %s):\n", rep.WindowDays, scope, formatPostCount(rep.Summary.TotalPosts))
	for _, l := range rep.Learnings {
		sb.WriteString("- ")
		sb.WriteString(l)
		sb.WriteString("\n")
	}
	return truncateText(strings.TrimSpace(sb.String()), MaxPromptPreviewRunes)
}

func truncateText(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	if maxRunes == 1 {
		return "…"
	}
	return strings.TrimSpace(string(r[:maxRunes-1])) + "…"
}
