package web

import (
	"context"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
)

// healthz is the liveness probe: it only reports that the process serves
// HTTP. It never depends on the database, Redis or the CLIs.
func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// readyz checks the database and Redis.
func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	checks := map[string]string{"database": "ok", "redis": "ok"}
	ok := true
	if err := s.st.Ping(ctx); err != nil {
		checks["database"], ok = "unavailable", false
	}
	if err := s.opts.Redis.Ping(ctx).Err(); err != nil {
		checks["redis"], ok = "unavailable", false
	}
	status := http.StatusOK
	if !ok {
		status = http.StatusServiceUnavailable
	}
	writeJSON(w, status, map[string]any{"status": map[bool]string{true: "ok", false: "unavailable"}[ok], "checks": checks})
}

// WorkerHandler returns the HTTP handler of a worker-only process:
// /healthz (liveness), /readyz (Redis) and /metrics (reg; omitted when reg
// is nil, e.g. because metrics are served on their own listener).
func WorkerHandler(rdb redis.UniversalClient, reg *prometheus.Registry) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if err := rdb.Ping(ctx).Err(); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "unavailable", "checks": map[string]string{"redis": "unavailable"}})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "checks": map[string]string{"redis": "ok"}})
	})
	msg := "Der Worker bietet nur /healthz und /readyz an."
	if reg != nil {
		mux.Handle("GET /metrics", MetricsHandler(reg))
		msg = "Der Worker bietet nur /healthz, /readyz und /metrics an."
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, "not_found", msg, nil)
	})
	return mux
}
