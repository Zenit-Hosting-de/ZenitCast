package web

import (
	"net/http"
	"time"
)

const (
	defaultUpcomingEventsDays = 60
	maxUpcomingEventsDays     = 365
)

func (s *Server) listUpcomingEvents(w http.ResponseWriter, r *http.Request) {
	if s.opts.Events == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	days, err := queryInt(r, "days", defaultUpcomingEventsDays, 0)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if r.URL.Query().Get("days") != "" && (days < 1 || days > maxUpcomingEventsDays) {
		s.fail(w, r, invalid("days", "Gib eine ganze Zahl zwischen 1 und 365 an."))
		return
	}
	resp, err := s.opts.Events.Upcoming(r.Context(), time.Now().UTC(), days)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}
