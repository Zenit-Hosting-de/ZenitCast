package web

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/analytics"
)

const (
	defaultInsightsDays  = 60
	maxInsightsDays      = 365
	defaultInsightsLimit = 15
	maxInsightsLimit     = 100
	maxPlatformParamLen  = 64
)

func (s *Server) requireInsights(w http.ResponseWriter, r *http.Request) InsightsService {
	if s.opts.Insights == nil {
		s.fail(w, r, errUnavailable)
		return nil
	}
	return s.opts.Insights
}

func parseInsightsDaysPlatform(r *http.Request) (int, string, error) {
	days, err := queryInt(r, "days", defaultInsightsDays, maxInsightsDays)
	if err != nil {
		return 0, "", err
	}
	if r.URL.Query().Get("days") != "" && days < 1 {
		return 0, "", invalid("days", "Gib eine ganze Zahl zwischen 1 und 365 an.")
	}
	rawPlatform := r.URL.Query().Get("platform")
	if hasControlChar(rawPlatform) {
		return 0, "", invalid("platform", "Ungültiger Plattform-Filter.")
	}
	platform := strings.ToLower(strings.TrimSpace(rawPlatform))
	if len(platform) > maxPlatformParamLen || hasControlChar(platform) {
		return 0, "", invalid("platform", "Ungültiger Plattform-Filter.")
	}
	return days, platform, nil
}

func (s *Server) postInsights(w http.ResponseWriter, r *http.Request) {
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
	writeJSON(w, http.StatusOK, report)
}

func (s *Server) insightsOverview(w http.ResponseWriter, r *http.Request) {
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
	writeJSON(w, http.StatusOK, overview)
}

func (s *Server) insightsBreakdown(w http.ResponseWriter, r *http.Request) {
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
	writeJSON(w, http.StatusOK, breakdown)
}

func (s *Server) insightsRecommendations(w http.ResponseWriter, r *http.Request) {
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
	writeJSON(w, http.StatusOK, recs)
}

func (s *Server) insightsExport(w http.ResponseWriter, r *http.Request) {
	svc := s.requireInsights(w, r)
	if svc == nil {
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

	data, contentType, _, err := svc.Export(r.Context(), format, days, platform)
	if err != nil {
		if errors.Is(err, analytics.ErrInvalidExportFormat) {
			s.fail(w, r, invalid("format", "Erlaubte Exportformate sind csv oder json."))
			return
		}
		s.fail(w, r, err)
		return
	}
	if contentType == "" {
		if format == "json" {
			contentType = "application/json; charset=utf-8"
		} else {
			contentType = "text/csv; charset=utf-8"
		}
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"insights-%dd.%s\"", days, format))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
