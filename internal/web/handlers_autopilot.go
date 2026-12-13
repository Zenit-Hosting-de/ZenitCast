package web

import (
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/pipeline"
)

func (s *Server) autopilotStatus(w http.ResponseWriter, r *http.Request) {
	if s.opts.Schedule == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	ctx := r.Context()
	st, err := s.opts.Schedule.AutopilotStatus(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if s.opts.Queue != nil {
		st.WorkerAlive, _ = s.opts.Queue.WorkerAlive(ctx)
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) autopilotTokenRefresh(w http.ResponseWriter, r *http.Request) {
	if s.opts.Schedule == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	var in struct {
		AccountID string `json:"accountId"`
		Force     bool   `json:"force"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	var accID *uuid.UUID
	if raw := strings.TrimSpace(in.AccountID); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			s.fail(w, r, invalid("accountId", "Ungültige Konto-ID."))
			return
		}
		accID = &id
	}
	res, err := s.opts.Schedule.RefreshTokens(r.Context(), accID, in.Force)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	targetType := audit.TargetSystem
	targetID := "token-refresh"
	if accID != nil {
		targetType = audit.TargetAccount
		targetID = accID.String()
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionAutopilotTokenRefresh, targetType, targetID,
		map[string]any{
			"force":     in.Force,
			"checked":   res.Checked,
			"refreshed": res.Refreshed,
			"failed":    res.Failed,
		})
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) autopilotCrosspost(w http.ResponseWriter, r *http.Request) {
	if s.opts.Pipeline == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	var in pipeline.CrosspostRequest
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.opts.Pipeline.CrosspostTopic(r.Context(), in, auth.Actor(r.Context()))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	platforms := make([]string, 0, len(res.Platforms))
	for _, p := range res.Platforms {
		platforms = append(platforms, p.Platform)
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionAutopilotCrosspost, audit.TargetPost, res.PostID.String(),
		map[string]any{
			"ideaId":       res.IdeaID,
			"platforms":    platforms,
			"jobCount":     len(res.JobIDs),
			"autoApprove":  res.AutoApprove,
			"autoSchedule": res.AutoSchedule,
		})
	writeJSON(w, http.StatusAccepted, res)
}

func (s *Server) autopilotRetryFailed(w http.ResponseWriter, r *http.Request) {
	if s.opts.Schedule == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	var in struct {
		EntryIDs []string `json:"entryIds"`
		All      bool     `json:"all"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if !in.All && len(in.EntryIDs) == 0 {
		s.fail(w, r, invalid("entryIds", "Wähle mindestens einen fehlgeschlagenen Termin aus oder aktiviere „all“."))
		return
	}
	ids := make([]uuid.UUID, 0, len(in.EntryIDs))
	for _, raw := range in.EntryIDs {
		id, err := uuid.Parse(strings.TrimSpace(raw))
		if err != nil {
			s.fail(w, r, invalid("entryIds", "Mindestens eine Termin-ID ist ungültig."))
			return
		}
		ids = append(ids, id)
	}
	res, err := s.opts.Schedule.RetryFailedBatch(r.Context(), ids, in.All, auth.Actor(r.Context()))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionAutopilotRetryFailed, audit.TargetSystem, "retry-failed",
		map[string]any{
			"all":          in.All,
			"requested":    len(ids),
			"retriedCount": len(res.Retried),
			"failedCount":  len(res.Failed),
		})
	writeJSON(w, http.StatusOK, res)
}
