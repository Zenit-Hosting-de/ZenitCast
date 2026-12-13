// Package subtitles provides deterministic SRT/WebVTT subtitle generation
// from explicit voiceover timings or script text, plus optional ffmpeg burn-in
// with 9:16 vertical video styling and graceful fallback when ffmpeg is absent.
package subtitles

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode/utf8"
)

// Format identifies the subtitle serialization format.
type Format string

const (
	FormatSRT Format = "srt"
	FormatVTT Format = "vtt"
)

// Preset identifies a vertical short-form video styling preset.
type Preset string

const (
	PresetShorts Preset = "shorts"
	PresetReels  Preset = "reels"
	PresetTikTok Preset = "tiktok"
)

// Formatting & timing defaults.
const (
	MaxCharsPerLine    = 42
	MaxLinesPerCue     = 2
	DefaultWPM         = 150.0
	MinWPM             = 10.0
	MaxWPM             = 1000.0
	MinCueDurationMs   = 700
	MinTotalMs         = 1000
	MaxDurationSeconds = 86400.0
	MaxDurationMs      = int64(MaxDurationSeconds * 1000)
)

// Fallback reasons returned when BurnIn is requested but cannot execute.
const (
	FallbackFFmpegNotFound   = "ffmpeg_not_found"
	FallbackVideoPathMissing = "video_path_missing"
)

// Validation errors.
var (
	ErrEmptyInput         = errors.New("subtitles: script or segments required")
	ErrInvalidFormat      = errors.New("subtitles: format must be srt or vtt")
	ErrInvalidTiming      = errors.New("subtitles: segment timing is invalid")
	ErrInvalidPreset      = errors.New("subtitles: preset must be shorts, reels or tiktok")
	ErrPathNotAllowed     = errors.New("subtitles: video path is outside allowed directory")
	ErrVideoNotAccessible = errors.New("subtitles: input video not accessible")
)

// Segment is one timed cue (in milliseconds).
type Segment struct {
	StartMs int64  `json:"startMs"`
	EndMs   int64  `json:"endMs"`
	Text    string `json:"text"`
}

// Style configures ffmpeg subtitle burn-in typography for 9:16 videos.
type Style struct {
	Preset   Preset `json:"preset,omitempty"`
	FontName string `json:"fontName,omitempty"`
	FontSize int    `json:"fontSize,omitempty"`
	MarginV  int    `json:"marginV,omitempty"`
}

// Request describes a subtitle generation (and optional burn-in) request.
type Request struct {
	Script          string    `json:"script,omitempty"`
	DurationSeconds float64   `json:"durationSeconds,omitempty"`
	WordsPerMinute  float64   `json:"wordsPerMinute,omitempty"`
	Segments        []Segment `json:"segments,omitempty"`
	Format          Format    `json:"format,omitempty"`
	BurnIn          bool      `json:"burnIn,omitempty"`
	VideoPath       string    `json:"videoPath,omitempty"`
	OutputVideoPath string    `json:"outputVideoPath,omitempty"`
	Style           Style     `json:"style,omitempty"`
	FilenameBase    string    `json:"filenameBase,omitempty"`
}

// Attachment is the generated subtitle file payload.
type Attachment struct {
	Format   Format `json:"format"`
	Filename string `json:"filename"`
	Content  string `json:"content"`
}

// Result is the outcome of Generate or Service.Process.
type Result struct {
	SRT                string     `json:"srt"`
	VTT                string     `json:"vtt"`
	CueCount           int        `json:"cueCount"`
	Cues               []Segment  `json:"-"`
	BurnedIn           bool       `json:"burnedIn"`
	FallbackReason     string     `json:"fallbackReason,omitempty"`
	OutputVideoPath    string     `json:"outputVideoPath,omitempty"`
	FFmpegAvailable    bool       `json:"ffmpegAvailable"`
	SubtitleAttachment Attachment `json:"subtitleAttachment"`
}

// Generate deterministically produces both SRT and WebVTT subtitles from
// explicit voiceover segments or from plain script text + duration/WPM.
// Every cue obeys MaxCharsPerLine (42) and MaxLinesPerCue (2).
func Generate(req Request) (Result, error) {
	format, err := normalizeFormat(req.Format)
	if err != nil {
		return Result{}, err
	}
	if _, err := normalizeStyle(req.Style); err != nil {
		return Result{}, err
	}
	if req.DurationSeconds < 0 || math.IsNaN(req.DurationSeconds) || math.IsInf(req.DurationSeconds, 0) || req.DurationSeconds > MaxDurationSeconds {
		return Result{}, fmt.Errorf("%w: durationSeconds=%v", ErrInvalidTiming, req.DurationSeconds)
	}
	if req.WordsPerMinute < 0 || math.IsNaN(req.WordsPerMinute) || math.IsInf(req.WordsPerMinute, 0) ||
		(req.WordsPerMinute > 0 && (req.WordsPerMinute < MinWPM || req.WordsPerMinute > MaxWPM)) {
		return Result{}, fmt.Errorf("%w: wordsPerMinute=%v", ErrInvalidTiming, req.WordsPerMinute)
	}

	var cues []Segment
	if len(req.Segments) > 0 {
		cues, err = cuesFromSegments(req.Segments)
		if err != nil {
			return Result{}, err
		}
	} else {
		script := normalizeScript(req.Script)
		if script == "" {
			return Result{}, ErrEmptyInput
		}
		cues = cuesFromScript(script, req.DurationSeconds, req.WordsPerMinute)
	}
	if len(cues) == 0 {
		return Result{}, ErrEmptyInput
	}

	srt := RenderSRT(cues)
	vtt := RenderVTT(cues)

	base := sanitizeFilenameBase(req.FilenameBase)
	if base == "" {
		base = "subtitles"
	}
	content := srt
	if format == FormatVTT {
		content = vtt
	}

	return Result{
		SRT:      srt,
		VTT:      vtt,
		CueCount: len(cues),
		Cues:     cues,
		SubtitleAttachment: Attachment{
			Format:   format,
			Filename: base + "." + string(format),
			Content:  content,
		},
	}, nil
}

func normalizeFormat(f Format) (Format, error) {
	v := Format(strings.ToLower(strings.TrimSpace(string(f))))
	if v == "" {
		return FormatSRT, nil
	}
	if v != FormatSRT && v != FormatVTT {
		return "", ErrInvalidFormat
	}
	return v, nil
}

func sanitizeFilenameBase(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func cuesFromSegments(in []Segment) ([]Segment, error) {
	valid := make([]Segment, 0, len(in))
	for _, seg := range in {
		if seg.StartMs < 0 || seg.EndMs <= seg.StartMs || seg.EndMs > MaxDurationMs {
			return nil, fmt.Errorf("%w: startMs=%d endMs=%d", ErrInvalidTiming, seg.StartMs, seg.EndMs)
		}
		text := normalizeScript(seg.Text)
		if text == "" {
			continue
		}
		valid = append(valid, Segment{StartMs: seg.StartMs, EndMs: seg.EndMs, Text: text})
	}
	sort.SliceStable(valid, func(i, j int) bool {
		if valid[i].StartMs != valid[j].StartMs {
			return valid[i].StartMs < valid[j].StartMs
		}
		return valid[i].EndMs < valid[j].EndMs
	})
	var out []Segment
	for _, seg := range valid {
		blocks := wrapIntoCueTexts(seg.Text)
		if len(blocks) == 1 {
			out = append(out, Segment{StartMs: seg.StartMs, EndMs: seg.EndMs, Text: blocks[0]})
			continue
		}
		sub := allocateTimings(blocks, seg.StartMs, seg.EndMs)
		out = append(out, sub...)
	}
	return out, nil
}

func cuesFromScript(script string, durationSeconds, wpm float64) []Segment {
	phrases := splitPhrases(script)
	var blocks []string
	for _, p := range phrases {
		blocks = append(blocks, wrapIntoCueTexts(p)...)
	}
	if len(blocks) == 0 {
		return nil
	}

	var totalMs int64
	if durationSeconds > 0 {
		totalMs = int64(math.Round(durationSeconds * 1000))
	} else {
		if wpm <= 0 {
			wpm = DefaultWPM
		}
		words := len(strings.Fields(script))
		est := float64(words) / wpm * 60.0 * 1000.0
		minForCues := float64(len(blocks) * MinCueDurationMs)
		totalMs = int64(math.Round(math.Max(est, minForCues)))
	}
	if totalMs < MinTotalMs && durationSeconds <= 0 {
		totalMs = MinTotalMs
	}
	if totalMs > MaxDurationMs {
		totalMs = MaxDurationMs
	}
	if totalMs < int64(len(blocks)) {
		totalMs = int64(len(blocks))
	}
	return allocateTimings(blocks, 0, totalMs)
}

func normalizeScript(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	// Prevent literal SRT/WebVTT cue arrow tokens inside subtitle text.
	s = strings.ReplaceAll(s, "-->", "→")
	lines := strings.Split(s, "\n")
	var cleaned []string
	for _, l := range lines {
		l = strings.Join(strings.Fields(l), " ")
		if l != "" {
			cleaned = append(cleaned, l)
		}
	}
	return strings.Join(cleaned, "\n")
}

// splitPhrases splits normalized script text at line breaks and natural
// sentence boundaries while merging very short fragments cleanly.
func splitPhrases(script string) []string {
	var phrases []string
	for _, para := range strings.Split(script, "\n") {
		words := strings.Fields(para)
		if len(words) == 0 {
			continue
		}
		var cur []string
		flush := func() {
			if len(cur) > 0 {
				phrases = append(phrases, strings.Join(cur, " "))
				cur = nil
			}
		}
		for _, w := range words {
			cur = append(cur, w)
			last, _ := utf8.DecodeLastRuneInString(w)
			if last == '.' || last == '!' || last == '?' {
				flush()
			}
		}
		flush()
	}
	return phrases
}

// wrapIntoCueTexts breaks text into one or more cue blocks where every block
// has at most MaxLinesPerCue lines and every line has at most MaxCharsPerLine
// runes.
func wrapIntoCueTexts(text string) []string {
	words := strings.Fields(text)
	if len(words) == 0 {
		return nil
	}
	var lines []string
	var cur string
	pushWord := func(w string) {
		for utf8.RuneCountInString(w) > MaxCharsPerLine {
			if cur != "" {
				lines = append(lines, cur)
				cur = ""
			}
			r := []rune(w)
			lines = append(lines, string(r[:MaxCharsPerLine]))
			w = string(r[MaxCharsPerLine:])
		}
		if cur == "" {
			cur = w
			return
		}
		if utf8.RuneCountInString(cur)+1+utf8.RuneCountInString(w) <= MaxCharsPerLine {
			cur += " " + w
			return
		}
		lines = append(lines, cur)
		cur = w
	}
	for _, w := range words {
		pushWord(w)
	}
	if cur != "" {
		lines = append(lines, cur)
	}

	// Rebalance two-line cues so the second line isn't a tiny orphan word when
	// splitting a single 2-line block.
	var blocks []string
	for i := 0; i < len(lines); i += MaxLinesPerCue {
		end := min(i+MaxLinesPerCue, len(lines))
		chunk := lines[i:end]
		if len(chunk) == 2 {
			chunk = balanceTwoLines(chunk[0] + " " + chunk[1])
		}
		blocks = append(blocks, strings.Join(chunk, "\n"))
	}
	return blocks
}

func balanceTwoLines(s string) []string {
	words := strings.Fields(s)
	if len(words) <= 1 || utf8.RuneCountInString(s) <= MaxCharsPerLine {
		return []string{s}
	}
	bestIdx := -1
	bestDiff := math.MaxInt
	for i := 1; i < len(words); i++ {
		l1 := strings.Join(words[:i], " ")
		l2 := strings.Join(words[i:], " ")
		n1 := utf8.RuneCountInString(l1)
		n2 := utf8.RuneCountInString(l2)
		if n1 <= MaxCharsPerLine && n2 <= MaxCharsPerLine {
			diff := n1 - n2
			if diff < 0 {
				diff = -diff
			}
			if diff < bestDiff {
				bestDiff = diff
				bestIdx = i
			}
		}
	}
	if bestIdx > 0 {
		return []string{strings.Join(words[:bestIdx], " "), strings.Join(words[bestIdx:], " ")}
	}
	// Fallback: greedy first line.
	var l1 []string
	curLen := 0
	for i, w := range words {
		wl := utf8.RuneCountInString(w)
		add := wl
		if curLen > 0 {
			add++
		}
		if curLen+add > MaxCharsPerLine && curLen > 0 {
			return []string{strings.Join(l1, " "), strings.Join(words[i:], " ")}
		}
		l1 = append(l1, w)
		curLen += add
	}
	return []string{strings.Join(l1, " ")}
}

// allocateTimings distributes [startMs, endMs] across blocks proportionally
// to readable character weight, producing contiguous monotonic segments.
func allocateTimings(blocks []string, startMs, endMs int64) []Segment {
	n := len(blocks)
	if n == 0 {
		return nil
	}
	span := endMs - startMs
	if span < int64(n) {
		span = int64(n)
		endMs = startMs + span
	}
	weights := make([]float64, n)
	var sum float64
	for i, b := range blocks {
		w := float64(max(utf8.RuneCountInString(strings.ReplaceAll(b, "\n", " ")), 1))
		weights[i] = w
		sum += w
	}

	out := make([]Segment, n)
	cursor := startMs
	for i, b := range blocks {
		var segEnd int64
		if i == n-1 {
			segEnd = endMs
		} else {
			dur := int64(math.Round(float64(span) * (weights[i] / sum)))
			if dur < 1 {
				dur = 1
			}
			maxEnd := endMs - int64(n-1-i)
			segEnd = cursor + dur
			if segEnd > maxEnd {
				segEnd = maxEnd
			}
		}
		out[i] = Segment{StartMs: cursor, EndMs: segEnd, Text: b}
		cursor = segEnd
	}
	return out
}

// RenderSRT renders cues in SubRip (.srt) format with HH:MM:SS,mmm timestamps.
func RenderSRT(cues []Segment) string {
	var b strings.Builder
	for i, c := range cues {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "%d\n%s --> %s\n%s\n", i+1, formatSRTTime(c.StartMs), formatSRTTime(c.EndMs), c.Text)
	}
	return b.String()
}

// RenderVTT renders cues in WebVTT (.vtt) format with HH:MM:SS.mmm timestamps.
func RenderVTT(cues []Segment) string {
	var b strings.Builder
	b.WriteString("WEBVTT\n")
	for _, c := range cues {
		fmt.Fprintf(&b, "\n%s --> %s\n%s\n", formatVTTTime(c.StartMs), formatVTTTime(c.EndMs), c.Text)
	}
	return b.String()
}

func formatSRTTime(ms int64) string {
	h, m, s, rem := splitTime(ms)
	return fmt.Sprintf("%02d:%02d:%02d,%03d", h, m, s, rem)
}

func formatVTTTime(ms int64) string {
	h, m, s, rem := splitTime(ms)
	return fmt.Sprintf("%02d:%02d:%02d.%03d", h, m, s, rem)
}

func splitTime(ms int64) (h, m, s, rem int64) {
	if ms < 0 {
		ms = 0
	}
	rem = ms % 1000
	totalSec := ms / 1000
	s = totalSec % 60
	totalMin := totalSec / 60
	m = totalMin % 60
	h = totalMin / 60
	return h, m, s, rem
}
