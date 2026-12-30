package analytics

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// ErrInvalidExportFormat is returned when an unsupported export format is requested.
var ErrInvalidExportFormat = errors.New("analytics: export format must be csv or json")

// utf8BOM is prepended to CSV exports so Excel opens UTF-8 German umlauts cleanly.
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// Export builds a CSV or JSON export bundle for the requested time window and
// platform. CSV output starts with a UTF-8 BOM and applies strict formula-injection
// sanitization to all text fields.
func (s *InsightsService) Export(ctx context.Context, format string, windowDays int, platform string) (data []byte, contentType string, filename string, err error) {
	if s == nil || s.store == nil {
		return nil, "", "", errors.New("analytics: post metric store is required")
	}

	format = strings.ToLower(strings.TrimSpace(format))
	if format != "csv" && format != "json" {
		return nil, "", "", ErrInvalidExportFormat
	}

	windowDays = clampInsightsWindow(windowDays)
	platform = normalizePlatform(platform)
	now := s.currentTime()
	pillars := s.pillars()

	currentFrom := now.AddDate(0, 0, -windowDays)
	prevFrom := now.AddDate(0, 0, -2*windowDays)

	currRows, err := s.loadRange(ctx, currentFrom, now.Add(time.Microsecond), platform)
	if err != nil {
		return nil, "", "", err
	}

	if format == "csv" {
		enriched := enrichRows(currRows, pillars)
		posts := sortedTopPosts(enriched)
		out, cerr := marshalInsightsCSV(posts)
		if cerr != nil {
			return nil, "", "", cerr
		}
		return out, "text/csv; charset=utf-8", fmt.Sprintf("insights-%dd.csv", windowDays), nil
	}

	prevRows, err := s.loadRange(ctx, prevFrom, currentFrom, platform)
	if err != nil {
		return nil, "", "", err
	}
	health, err := s.loadPipelineHealth(ctx, currentFrom, platform)
	if err != nil {
		return nil, "", "", err
	}

	enriched := enrichRows(currRows, pillars)
	bundle := domain.InsightsExportBundle{
		Overview:        BuildInsightsOverview(currRows, prevRows, windowDays, platform, now, pillars),
		Breakdown:       BuildInsightsBreakdown(currRows, health, windowDays, platform, now, pillars),
		Recommendations: BuildInsightsRecommendations(currRows, health, windowDays, platform, now, pillars),
		Posts:           sortedTopPosts(enriched),
	}
	raw, merr := json.MarshalIndent(bundle, "", "  ")
	if merr != nil {
		return nil, "", "", merr
	}
	return raw, "application/json; charset=utf-8", fmt.Sprintf("insights-%dd.json", windowDays), nil
}

func sortedTopPosts(enriched []enrichedPost) []domain.TopPost {
	ordered := make([]enrichedPost, len(enriched))
	copy(ordered, enriched)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].score != ordered[j].score {
			return ordered[i].score > ordered[j].score
		}
		if !ordered[i].row.PublishedAt.Equal(ordered[j].row.PublishedAt) {
			return ordered[i].row.PublishedAt.After(ordered[j].row.PublishedAt)
		}
		return ordered[i].row.PublicationID.String() < ordered[j].row.PublicationID.String()
	})
	posts := make([]domain.TopPost, 0, len(ordered))
	for _, ep := range ordered {
		posts = append(posts, ep.toTopPost())
	}
	return posts
}

func marshalInsightsCSV(posts []domain.TopPost) ([]byte, error) {
	var buf bytes.Buffer
	buf.Write(utf8BOM)
	w := csv.NewWriter(&buf)

	header := []string{
		"publication_id",
		"draft_id",
		"platform",
		"published_at",
		"fetched_at",
		"format",
		"format_label",
		"pillar_id",
		"pillar_name",
		"provider",
		"model",
		"impressions",
		"reach",
		"likes",
		"comments",
		"shares",
		"saves",
		"clicks",
		"engagements",
		"engagement_rate",
		"score",
		"hashtags",
		"external_url",
		"text_snippet",
	}
	if err := w.Write(header); err != nil {
		return nil, err
	}

	for _, p := range posts {
		eng := satAdd(satAdd(satAdd(satAdd(p.Likes, p.Comments), p.Shares), p.Saves), p.Clicks)
		pubAt := ""
		if !p.PublishedAt.IsZero() {
			pubAt = p.PublishedAt.UTC().Format(time.RFC3339)
		}
		fetchedAt := ""
		if p.FetchedAt != nil && !p.FetchedAt.IsZero() {
			fetchedAt = p.FetchedAt.UTC().Format(time.RFC3339)
		}
		hashtags := ""
		if len(p.Hashtags) > 0 {
			formatted := make([]string, len(p.Hashtags))
			for i, tag := range p.Hashtags {
				formatted[i] = "#" + tag
			}
			hashtags = strings.Join(formatted, " ")
		}
		row := []string{
			sanitizeCSVCell(p.PublicationID.String()),
			sanitizeCSVCell(p.DraftID.String()),
			sanitizeCSVCell(p.Platform),
			sanitizeCSVCell(pubAt),
			sanitizeCSVCell(fetchedAt),
			sanitizeCSVCell(p.Format),
			sanitizeCSVCell(p.FormatLabel),
			sanitizeCSVCell(p.PillarID),
			sanitizeCSVCell(p.PillarName),
			sanitizeCSVCell(p.Provider),
			sanitizeCSVCell(p.Model),
			strconv.FormatInt(p.Impressions, 10),
			strconv.FormatInt(p.Reach, 10),
			strconv.FormatInt(p.Likes, 10),
			strconv.FormatInt(p.Comments, 10),
			strconv.FormatInt(p.Shares, 10),
			strconv.FormatInt(p.Saves, 10),
			strconv.FormatInt(p.Clicks, 10),
			strconv.FormatInt(eng, 10),
			strconv.FormatFloat(p.EngagementRate, 'f', 4, 64),
			strconv.FormatFloat(p.Score, 'f', 2, 64),
			sanitizeCSVCell(hashtags),
			sanitizeCSVCell(p.ExternalURL),
			sanitizeCSVCell(p.TextSnippet),
		}
		if err := w.Write(row); err != nil {
			return nil, err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// sanitizeCSVCell guards against spreadsheet formula injection (CSV/DDE
// injection) by prefixing cells starting with '=', '+', '-', '@', '\t', or '\r'
// (even after leading spaces/whitespace) with a single quote.
func sanitizeCSVCell(s string) string {
	if s == "" {
		return s
	}
	// Strip leading whitespace EXCEPT \t and \r so leading spaces followed by
	// \t or \r are still detected and neutralized.
	trimmedSpaces := strings.TrimLeftFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) && r != '\t' && r != '\r'
	})
	if trimmedSpaces != "" {
		switch trimmedSpaces[0] {
		case '=', '+', '-', '@', '\t', '\r':
			return "'" + s
		}
	}
	// Also strip ALL leading whitespace (including \t, \r, \n) to catch
	// combinations like " \t =CMD(...)".
	trimmedAll := strings.TrimLeftFunc(s, unicode.IsSpace)
	if trimmedAll != "" {
		switch trimmedAll[0] {
		case '=', '+', '-', '@':
			return "'" + s
		}
	}
	return s
}
