package web

import (
	"net/http"
	"strings"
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

func (s *Server) postInsights(w http.ResponseWriter, r *http.Request) {
	svc := s.requireInsights(w, r)
	if svc == nil {
		return
	}
	days, err := queryInt(r, "days", defaultInsightsDays, maxInsightsDays)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if r.URL.Query().Get("days") != "" && days < 1 {
		s.fail(w, r, invalid("days", "Gib eine ganze Zahl zwischen 1 und 365 an."))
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
	platform := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("platform")))
	if len(platform) > maxPlatformParamLen || hasControlChar(platform) {
		s.fail(w, r, invalid("platform", "Ungültiger Plattform-Filter."))
		return
	}
	report, err := svc.Report(r.Context(), days, platform, limit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}
