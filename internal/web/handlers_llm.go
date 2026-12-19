package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/sessions"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// TokenEnvVars maps a preset id to the environment variable that carries a
// CLI token stored with PUT /api/llm/adapters/{id}/token. Adapters whose
// preset is not listed use the variable ZENITCAST_CLI_TOKEN.
var TokenEnvVars = map[string]string{
	"claude": "CLAUDE_CODE_OAUTH_TOKEN",
}

// DefaultTokenEnv is the variable for presets without an entry in
// TokenEnvVars.
const DefaultTokenEnv = "ZENITCAST_CLI_TOKEN"

// TokenEnv returns the environment variable for a token of an adapter with
// the given preset.
func TokenEnv(preset string) string {
	if v, ok := TokenEnvVars[preset]; ok {
		return v
	}
	return DefaultTokenEnv
}

// AdapterEnv returns the function for jobs.ClientOptions.Secrets: it injects
// the decrypted CLI token of an adapter (if one is stored) under TokenEnv.
func (v *Vault) AdapterEnv(cfg func() llm.Config) func(ctx context.Context, adapterID string) (map[string]string, error) {
	return func(ctx context.Context, adapterID string) (map[string]string, error) {
		tok, err := v.LLMToken(ctx, adapterID)
		if err != nil || tok == "" {
			return nil, err
		}
		preset := ""
		if ac, ok := cfg().Adapters[adapterID]; ok {
			preset = ac.Preset
		}
		return map[string]string{TokenEnv(preset): tok}, nil
	}
}

// adapterStates returns the state of every configured adapter, in id order.
// Adapters without a stored state are NOT_INSTALLED; disabled adapters are
// reported as DISABLED.
func (s *Server) adapterStates(ctx context.Context) ([]domain.AdapterState, error) {
	cfg := s.opts.Settings.LLM()
	stored, err := s.st.ListAdapterStates(ctx)
	if err != nil {
		return nil, err
	}
	byID := map[string]domain.AdapterState{}
	for _, st := range stored {
		byID[st.Adapter] = st
	}
	ids := make([]string, 0, len(cfg.Adapters))
	for id := range cfg.Adapters {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]domain.AdapterState, 0, len(ids))
	for _, id := range ids {
		st, ok := byID[id]
		if !ok {
			st = domain.AdapterState{Adapter: id, Health: domain.HealthNotInstalled}
		}
		if st.Health == "" {
			st.Health = domain.HealthNotInstalled
		}
		if !cfg.Adapters[id].Enabled {
			st.Health = domain.HealthDisabled
		}
		if st.Health == domain.HealthPaused && st.PausedUntil != nil && !st.PausedUntil.After(s.now()) {
			st.Health = domain.HealthUp
			st.PausedUntil = nil
		}
		out = append(out, st)
	}
	return out, nil
}

func (s *Server) adapterViews(ctx context.Context) ([]adapterView, error) {
	cfg := s.opts.Settings.LLM()
	states, err := s.adapterStates(ctx)
	if err != nil {
		return nil, err
	}
	tokens := map[string]bool{}
	if secs, err := s.st.ListSecrets(ctx, ScopeLLMToken); err == nil {
		for _, sec := range secs {
			tokens[sec.Name] = true
		}
	}
	out := make([]adapterView, 0, len(states))
	for _, st := range states {
		ac := cfg.Adapters[st.Adapter]
		v := adapterView{ID: st.Adapter, DisplayName: st.Adapter, Preset: ac.Preset, Enabled: ac.Enabled,
			State: st, HasToken: tokens[st.Adapter]}
		if s.opts.Presets != nil {
			p, err := s.opts.Presets.Resolve(st.Adapter, ac, llm.ResolveOptions{AllowCustomCommands: true})
			if err != nil && ac.Preset != "" {
				p, _ = s.opts.Presets.Get(ac.Preset)
			}
			if p.DisplayName != "" {
				v.DisplayName = p.DisplayName
			}
			v.Vendor = vendorView{Name: p.Vendor.Name, TermsURL: p.Vendor.TermsURL}
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Server) listAdapters(w http.ResponseWriter, r *http.Request) {
	views, err := s.adapterViews(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, views)
}

// adapterID returns the path adapter id if it is configured.
func (s *Server) adapterID(r *http.Request) (string, llm.AdapterConfig, error) {
	id := r.PathValue("id")
	ac, ok := s.opts.Settings.LLM().Adapters[id]
	if !ok {
		return "", ac, newError(http.StatusNotFound, "not_found", "Diesen Adapter gibt es nicht.")
	}
	return id, ac, nil
}

// workerFail maps worker rejections ("sessions: <reason>") to 502.
func (s *Server) workerFail(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil && strings.HasPrefix(err.Error(), "sessions: ") &&
		!errors.Is(err, sessions.ErrWorkerUnavailable) && !errors.Is(err, sessions.ErrUnknownSession) &&
		!errors.Is(err, sessions.ErrNotInteractive) && !errors.Is(err, sessions.ErrTimeout) {
		writeErr(w, http.StatusBadGateway, "worker_error",
			"Der Worker hat die Anfrage abgelehnt: "+truncateRunes(publish.Redact(strings.TrimPrefix(err.Error(), "sessions: ")), 300), nil)
		return
	}
	s.fail(w, r, err)
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request) {
	if s.opts.Sessions == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id, _, err := s.adapterID(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	actor := auth.Actor(r.Context())
	var kind sessions.Kind
	var action string
	switch {
	case strings.HasSuffix(r.URL.Path, "/install"):
		kind, action = sessions.KindInstall, audit.ActionAdapterInstall
		var in struct {
			AcceptTerms bool `json:"acceptTerms"`
		}
		if err := s.decode(w, r, &in); err != nil {
			s.fail(w, r, err)
			return
		}
		if !in.AcceptTerms {
			s.fail(w, r, invalid("acceptTerms", "Bestätige die Nutzungsbedingungen des Anbieters."))
			return
		}
	case strings.HasSuffix(r.URL.Path, "/uninstall"):
		kind, action = sessions.KindUninstall, audit.ActionAdapterUninstall
	default:
		kind, action = sessions.KindLogin, audit.ActionAdapterLogin
	}
	sid, err := s.opts.Sessions.Start(r.Context(), id, kind, actor)
	if err != nil {
		s.workerFail(w, r, err)
		return
	}
	if kind == sessions.KindInstall {
		if err := s.confirmInstall(r.Context(), id, actor); err != nil {
			s.log.Warn("record install confirmation", "adapter", id, "err", err)
		}
	}
	_ = s.opts.Audit.Log(r.Context(), actor, action, audit.TargetAdapter, id, map[string]any{"sessionId": sid, "acceptTerms": kind == sessions.KindInstall})
	writeJSON(w, http.StatusOK, map[string]string{"sessionId": sid})
}

func (s *Server) confirmInstall(ctx context.Context, adapter, actor string) error {
	st, err := s.st.GetAdapterState(ctx, adapter)
	if errors.Is(err, store.ErrNotFound) {
		st = &domain.AdapterState{Adapter: adapter, Health: domain.HealthNotInstalled}
	} else if err != nil {
		return err
	}
	now := s.now()
	st.InstallConfirmedBy, st.InstallConfirmedAt = actor, &now
	return s.st.UpsertAdapterState(ctx, st)
}

// maxProbeMessage bounds the probe message stored and shown on the LLM page.
const maxProbeMessage = 300

// probeMessage returns the message of a state update as stored in
// lastProbeMessage: empty for UP, otherwise redacted (the adapter's token
// and well-known secret patterns) and shortened to maxProbeMessage runes.
func (s *Server) probeMessage(ctx context.Context, adapter string, u *jobs.AdapterStateUpdate) string {
	if u.Health == domain.HealthUp || u.Message == "" {
		return ""
	}
	var secrets []string
	if env, err := s.vault.AdapterEnv(s.opts.Settings.LLM)(ctx, adapter); err == nil {
		for _, v := range env {
			secrets = append(secrets, v)
		}
	}
	msg := strings.TrimSpace(publish.Redact(u.Message, secrets...))
	return truncateRunes(msg, maxProbeMessage)
}

// applyState persists a state update reported by the worker and returns
// the stored state.
func (s *Server) applyState(ctx context.Context, adapter string, u *jobs.AdapterStateUpdate) (*domain.AdapterState, error) {
	if u != nil {
		if u.Adapter == "" {
			u.Adapter = adapter
		}
		if err := jobs.ApplyState(ctx, s.st, *u); err != nil {
			return nil, err
		}
		if u.Health != "" && (u.Health == domain.HealthUp || u.Message != "" || u.ProbedAt != nil) {
			if err := s.st.SetAdapterProbeMessage(ctx, adapter, s.probeMessage(ctx, adapter, u)); err != nil {
				return nil, err
			}
		}
	}
	st, err := s.st.GetAdapterState(ctx, adapter)
	if errors.Is(err, store.ErrNotFound) {
		return &domain.AdapterState{Adapter: adapter, Health: domain.HealthNotInstalled}, nil
	}
	return st, err
}

func (s *Server) importCredentials(w http.ResponseWriter, r *http.Request) {
	if s.opts.Sessions == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id, _, err := s.adapterID(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.opts.MaxUploadBytes+uploadMultipartOverhead)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			s.fail(w, r, err)
			return
		}
		s.fail(w, r, invalid("archive", "Lade ein Archiv (tar.gz oder zip) hoch."))
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	f, _, err := r.FormFile("archive")
	if err != nil {
		s.fail(w, r, invalid("archive", "Lade ein Archiv (tar.gz oder zip) hoch."))
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, s.opts.MaxUploadBytes+1))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if int64(len(data)) > s.opts.MaxUploadBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "Das Archiv ist zu groß.", nil)
		return
	}
	actor := auth.Actor(r.Context())
	u, err := s.opts.Sessions.ImportCredentials(r.Context(), id, data, actor)
	if err != nil {
		s.workerFail(w, r, err)
		return
	}
	if _, err := s.applyState(r.Context(), id, u); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), actor, audit.ActionAdapterLogin, audit.TargetAdapter, id,
		map[string]any{"method": "import", "bytes": len(data)})
	noContent(w)
}

// tokenChanged probes an enabled adapter in the background after its token
// was stored or deleted. The probe carries the current token (or none), so
// the worker replaces or drops the token it cached for probes and login
// sessions right away instead of at its next job.
func (s *Server) tokenChanged(id string, ac llm.AdapterConfig) {
	if s.probe == nil || !ac.Enabled {
		return
	}
	s.bgMu.Lock()
	defer s.bgMu.Unlock()
	if s.bgClosed {
		return
	}
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		s.autoProbe(id)
	}()
}

func (s *Server) putToken(w http.ResponseWriter, r *http.Request) {
	id, ac, err := s.adapterID(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in struct {
		Token string `json:"token"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	tok := strings.TrimSpace(in.Token)
	if tok == "" || len(tok) > 8192 || strings.ContainsAny(tok, "\r\n\x00") {
		s.fail(w, r, invalid("token", "Gib ein gültiges Token ein."))
		return
	}
	if err := s.vault.PutSecret(r.Context(), ScopeLLMToken, id, []byte(tok)); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionAdapterToken, audit.TargetAdapter, id, map[string]any{"set": true})
	s.tokenChanged(id, ac)
	noContent(w)
}

func (s *Server) deleteToken(w http.ResponseWriter, r *http.Request) {
	id, ac, err := s.adapterID(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.vault.DeleteSecret(r.Context(), ScopeLLMToken, id); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionAdapterToken, audit.TargetAdapter, id, map[string]any{"set": false})
	s.tokenChanged(id, ac)
	noContent(w)
}

func (s *Server) unpauseAdapter(w http.ResponseWriter, r *http.Request) {
	id, _, err := s.adapterID(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if s.opts.Sessions != nil {
		if err := s.opts.Sessions.Unpause(r.Context(), id); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	st, err := s.st.GetAdapterState(r.Context(), id)
	if err == nil && st.Health == domain.HealthPaused {
		err = s.st.SetAdapterHealth(r.Context(), id, domain.HealthUp, nil)
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionAdapterUnpause, audit.TargetAdapter, id, nil)
	noContent(w)
}

func (s *Server) probeAdapter(w http.ResponseWriter, r *http.Request) {
	if s.opts.Sessions == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id, _, err := s.adapterID(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	env, err := s.vault.AdapterEnv(s.opts.Settings.LLM)(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	u, err := s.opts.Sessions.Probe(r.Context(), id, env)
	if err != nil {
		s.workerFail(w, r, err)
		return
	}
	st, err := s.applyState(r.Context(), id, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionAdapterProbe, audit.TargetAdapter, id,
		map[string]any{"health": st.Health})
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) llmStats(w http.ResponseWriter, r *http.Request) {
	days, err := queryInt(r, "days", 7, 365)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	stats, err := s.st.LLMStatsByAdapter(r.Context(), s.now(), days)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) llmCalls(w http.ResponseWriter, r *http.Request) {
	limit, err := queryInt(r, "limit", 50, 500)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	before, err := queryTime(r, "before")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	beforeID, err := queryUUID(r, "beforeId")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	jobID, err := queryUUID(r, "jobId")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	calls, err := s.st.ListLLMCalls(r.Context(), store.LLMCallFilter{
		Adapter: r.URL.Query().Get("adapter"), Status: domain.LLMCallStatus(r.URL.Query().Get("status")),
		JobID: jobID, Before: before, BeforeID: beforeID, Limit: limit,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, calls)
}

func (s *Server) llmJobs(w http.ResponseWriter, r *http.Request) {
	limit, err := queryInt(r, "limit", 50, 500)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	before, err := queryTime(r, "before")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	beforeID, err := queryUUID(r, "beforeId")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	list, err := s.st.ListLLMJobs(r.Context(), store.LLMJobFilter{
		Status: domain.LLMJobStatus(r.URL.Query().Get("status")), Task: r.URL.Query().Get("task"),
		Before: before, BeforeID: beforeID, Limit: limit,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) retryJob(w http.ResponseWriter, r *http.Request) {
	if s.opts.Jobs == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	job, err := s.opts.Jobs.Retry(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeErr(w, http.StatusConflict, "conflict", "Nur fehlgeschlagene Jobs können erneut gestartet werden.", nil)
			return
		}
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionJobRetry, audit.TargetJob, id.String(),
		map[string]any{"task": job.Task})
	writeJSON(w, http.StatusOK, job)
}

// healthLLM serves GET /api/health/llm: the overall status (UP, DEGRADED
// when an enabled adapter is not UP, DOWN when none is usable) and the
// health of every adapter. The route is public for monitoring, so an
// anonymous caller gets only id and health per adapter; installed version,
// pause end and last probe need a valid session.
func (s *Server) healthLLM(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	states, err := s.adapterStates(ctx)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "unavailable", "Der Adapter-Status ist nicht abrufbar.", nil)
		return
	}
	type entry struct {
		Adapter     string               `json:"adapter"`
		Health      domain.AdapterHealth `json:"health"`
		PausedUntil *time.Time           `json:"pausedUntil,omitempty"`
		Version     string               `json:"version,omitempty"`
		LastProbeAt *time.Time           `json:"lastProbeAt,omitempty"`
	}
	out := struct {
		Status   string  `json:"status"`
		Adapters []entry `json:"adapters"`
	}{Status: "UP", Adapters: make([]entry, 0, len(states))}
	_, detail := auth.PrincipalFrom(r.Context())
	up, enabled := 0, 0
	for _, st := range states {
		e := entry{Adapter: st.Adapter, Health: st.Health}
		if detail {
			e.PausedUntil, e.Version, e.LastProbeAt = st.PausedUntil, st.InstalledVersion, st.LastProbeAt
		}
		out.Adapters = append(out.Adapters, e)
		if st.Health == domain.HealthDisabled {
			continue
		}
		enabled++
		if st.Health == domain.HealthUp {
			up++
		}
	}
	switch {
	case up == 0:
		out.Status = "DOWN"
	case up < enabled:
		out.Status = "DEGRADED"
	}
	writeJSON(w, http.StatusOK, out)
}
