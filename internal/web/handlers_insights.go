package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/analytics"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
)

const (
	defaultInsightsDays  = 60
	maxInsightsDays      = 365
	defaultInsightsLimit = 15
	maxInsightsLimit     = 100
	maxPlatformParamLen  = 64

	auditActionInsightsSync = "insights.sync"
	auditTargetInsights     = "insights"

	insightsSyncRatePerMin   = 6
	insightsSyncBurst        = 2
	insightsExportRatePerMin = 30
	insightsExportBurst      = 10
)

var insightsPlatformRe = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)

func setInsightsSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func writeInsightsJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	setInsightsSecurityHeaders(w)
	w.WriteHeader(status)
	if v == nil {
		return
	}
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) requireInsights(w http.ResponseWriter, r *http.Request) InsightsService {
	if s.opts.Insights == nil {
		s.fail(w, r, errUnavailable)
		return nil
	}
	return s.opts.Insights
}

func (s *Server) requireInsightsSyncer(w http.ResponseWriter, r *http.Request) InsightsSyncer {
	if s.opts.InsightsSyncer == nil {
		s.fail(w, r, errUnavailable)
		return nil
	}
	return s.opts.InsightsSyncer
}

func (s *Server) allowInsightsSync(w http.ResponseWriter, r *http.Request) bool {
	s.insightsSyncLimitOnce.Do(func() {
		s.insightsSyncLimiter = newMediaLimiter(insightsSyncRatePerMin, insightsSyncBurst, mediaLimiterTTL, mediaLimiterMaxItems)
	})
	return s.allowMediaRequest(w, r, s.insightsSyncLimiter)
}

func (s *Server) allowInsightsExport(w http.ResponseWriter, r *http.Request) bool {
	s.insightsExportLimitOnce.Do(func() {
		s.insightsExportLimiter = newMediaLimiter(insightsExportRatePerMin, insightsExportBurst, mediaLimiterTTL, mediaLimiterMaxItems)
	})
	return s.allowMediaRequest(w, r, s.insightsExportLimiter)
}

func parseInsightsDaysPlatform(r *http.Request) (int, string, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return 0, "", invalid("platform", "Ungültiger Plattform-Filter.")
	}
	days, err := queryInt(r, "days", defaultInsightsDays, maxInsightsDays)
	if err != nil {
		return 0, "", err
	}
	if q.Get("days") != "" && days < 1 {
		return 0, "", invalid("days", "Gib eine ganze Zahl zwischen 1 und 365 an.")
	}
	rawPlatform := q.Get("platform")
	if hasControlChar(rawPlatform) {
		return 0, "", invalid("platform", "Ungültiger Plattform-Filter.")
	}
	platform := strings.ToLower(strings.TrimSpace(rawPlatform))
	if platform != "" && !insightsPlatformRe.MatchString(platform) {
		return 0, "", invalid("platform", "Ungültiger Plattform-Filter.")
	}
	return days, platform, nil
}

func (s *Server) postInsights(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	svc := s.requireInsights(w, r)
	if svc == nil {
		return
	}
	days, platform, err := parseInsightsDaysPlatform(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	limit, err := queryInt(r, "limit", defaultInsightsLimit, maxInsightsLimit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if r.URL.Query().Get("limit") != "" && limit < 1 {
		s.fail(w, r, invalid("limit", "Gib eine ganze Zahl zwischen 1 und 100 an."))
		return
	}
	report, err := svc.Report(r.Context(), days, platform, limit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeInsightsJSON(w, http.StatusOK, report)
}

func (s *Server) insightsOverview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	svc := s.requireInsights(w, r)
	if svc == nil {
		return
	}
	days, platform, err := parseInsightsDaysPlatform(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	overview, err := svc.Overview(r.Context(), days, platform)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeInsightsJSON(w, http.StatusOK, overview)
}

func (s *Server) insightsBreakdown(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	svc := s.requireInsights(w, r)
	if svc == nil {
		return
	}
	days, platform, err := parseInsightsDaysPlatform(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	breakdown, err := svc.Breakdown(r.Context(), days, platform)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeInsightsJSON(w, http.StatusOK, breakdown)
}

func (s *Server) insightsRecommendations(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	svc := s.requireInsights(w, r)
	if svc == nil {
		return
	}
	days, platform, err := parseInsightsDaysPlatform(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	recs, err := svc.Recommendations(r.Context(), days, platform)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeInsightsJSON(w, http.StatusOK, recs)
}

func (s *Server) insightsExport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	svc := s.requireInsights(w, r)
	if svc == nil {
		return
	}
	if !s.allowInsightsExport(w, r) {
		return
	}
	days, platform, err := parseInsightsDaysPlatform(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "json" {
		s.fail(w, r, invalid("format", "Erlaubte Exportformate sind csv oder json."))
		return
	}

	data, _, _, err := svc.Export(r.Context(), format, days, platform)
	if err != nil {
		if errors.Is(err, analytics.ErrInvalidExportFormat) {
			s.fail(w, r, invalid("format", "Erlaubte Exportformate sind csv oder json."))
			return
		}
		s.fail(w, r, err)
		return
	}
	contentType := "text/csv; charset=utf-8"
	if format == "json" {
		contentType = "application/json; charset=utf-8"
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"insights-%dd.%s\"", days, format))
	setInsightsSecurityHeaders(w)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) syncInsights(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	syncer := s.requireInsightsSyncer(w, r)
	if syncer == nil {
		return
	}
	if !s.allowInsightsSync(w, r) {
		return
	}
	res, err := syncer.SyncNow(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionInsightsSync, auditTargetInsights, "metrics",
		map[string]any{
			"checked":         res.Checked,
			"stored":          res.Stored,
			"skipped":         res.Skipped,
			"errors":          res.Errors,
			"cooldownSeconds": res.CooldownSeconds,
			"durationMs":      res.DurationMS,
		})
	if res.CooldownSeconds > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(res.CooldownSeconds))
	}
	writeInsightsJSON(w, http.StatusOK, res)
}
