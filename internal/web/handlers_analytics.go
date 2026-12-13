package web

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/analytics"
)

func (s *Server) performanceAnalytics(w http.ResponseWriter, r *http.Request) {
	days, err := queryPositiveInt(r, "days", analytics.DefaultPerformanceWindowDays, analytics.MaxPerformanceWindowDays)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	limit, err := queryPositiveInt(r, "limit", analytics.DefaultTopPostsLimit, analytics.MaxTopPostsLimit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	platform := strings.TrimSpace(r.URL.Query().Get("platform"))
	rep, err := s.feedback.Analyze(r.Context(), analytics.PerformanceOptions{
		WindowDays: days,
		Platform:   platform,
		Limit:      limit,
		Now:        s.now(),
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func queryPositiveInt(r *http.Request, name string, def, maxVal int) (int, error) {
	v := strings.TrimSpace(r.URL.Query().Get(name))
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, invalid(name, "Gib eine ganze Zahl ab 1 an.")
	}
	if maxVal > 0 && n > maxVal {
		n = maxVal
	}
	return n, nil
}
