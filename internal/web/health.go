package web

import (
	"context"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// healthz is the liveness probe: it only reports that the process serves
// HTTP. It never depends on the database, Redis or the CLIs.
func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// readyz checks the database, Redis and that the configured encryption
// keys can open every stored secret and account credential
// (encryption_key: ok or mismatch). A mismatch keeps the instance unready:
// it would otherwise serve while every platform token is unreadable, e.g.
// after a database restore without the matching ZENITCAST_ENCRYPTION_KEY.
func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	checks := map[string]string{"database": "ok", "redis": "ok", "encryption_key": "ok"}
	ok := true
	if err := s.st.Ping(ctx); err != nil {
		checks["database"], ok = "unavailable", false
		delete(checks, "encryption_key")
	} else if mismatch, err := s.keyMismatch(ctx); err != nil {
		checks["encryption_key"], ok = "unavailable", false
	} else if mismatch {
		checks["encryption_key"], ok = "mismatch", false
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

// keyMismatch reports whether stored values are sealed with a key version
// that none of the configured keys has.
func (s *Server) keyMismatch(ctx context.Context) (bool, error) {
	inUse, err := s.st.KeyVersionsInUse(ctx)
	if err != nil {
		return false, err
	}
	known := s.opts.KeyVersions
	if len(known) == 0 {
		known = []int{s.opts.Keyring.CurrentVersion()}
	}
	_, n := store.UnknownKeyVersions(inUse, known...)
	return n > 0, nil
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
		if rdb == nil || rdb.Ping(ctx).Err() != nil {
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
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Permissions-Policy", permissionsPolicy)
		h.Set("Content-Security-Policy", apiCSP)
		h.Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}
