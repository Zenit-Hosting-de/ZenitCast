package web

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/autopilot"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

const (
	auditActionAutopilotRun = "autopilot.run"
	auditTargetAutopilot    = "autopilot"

	maxAutopilotRunLimit = 200
	maxTopicHintRunes    = 500
)

func (s *Server) requireAutopilot(w http.ResponseWriter, r *http.Request) AutopilotService {
	if s.opts.Autopilot == nil {
		s.fail(w, r, errUnavailable)
		return nil
	}
	return s.opts.Autopilot
}

func (s *Server) autopilotStatus(w http.ResponseWriter, r *http.Request) {
	svc := s.requireAutopilot(w, r)
	if svc == nil {
		return
	}
	status, err := svc.Status(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

func (s *Server) runAutopilot(w http.ResponseWriter, r *http.Request) {
	svc := s.requireAutopilot(w, r)
	if svc == nil {
		return
	}
	if !s.allowAutopilotRun(w, r) {
		return
	}
	var req autopilot.RunRequest
	if err := s.decode(w, r, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if kind := strings.ToLower(strings.TrimSpace(req.MediaKind)); kind != "" {
		switch kind {
		case "auto", "none", "image", "video", "audio":
			req.MediaKind = kind
		default:
			s.fail(w, r, invalid("mediaKind", "Wähle auto, none, image, video oder audio."))
			return
		}
	}
	req.TopicHint = strings.TrimSpace(req.TopicHint)
	if utf8.RuneCountInString(req.TopicHint) > maxTopicHintRunes || hasControlChar(req.TopicHint) {
		s.fail(w, r, invalid("topicHint", "Der Themenhinweis ist ungültig oder zu lang."))
		return
	}
	req.EventID = strings.TrimSpace(req.EventID)
	if req.EventID != "" && (len(req.EventID) > 128 || hasControlChar(req.EventID)) {
		s.fail(w, r, invalid("eventId", "Ungültige Event-ID."))
		return
	}
	if len(req.Platforms) > 0 {
		cleaned := make([]string, 0, len(req.Platforms))
		for _, p := range req.Platforms {
			p = strings.ToLower(strings.TrimSpace(p))
			if p == "" || len(p) > maxPlatformParamLen || hasControlChar(p) {
				s.fail(w, r, invalid("platforms", "Ungültiger Plattformname."))
				return
			}
			cleaned = append(cleaned, p)
		}
		req.Platforms = cleaned
	}
	run, err := svc.RunNow(r.Context(), req, auth.Actor(r.Context()))
	if err != nil {
		if errors.Is(err, autopilot.ErrAlreadyRunning) {
			writeErr(w, http.StatusConflict, "already_running", "Der Autopilot läuft bereits.", nil)
			return
		}
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionAutopilotRun, auditTargetAutopilot, run.ID.String(),
		map[string]any{
			"status":     run.Status,
			"trigger":    run.Trigger,
			"force":      req.Force,
			"mediaKind":  run.SelectedMediaKind,
			"draftCount": len(run.DraftIDs),
		})
	writeJSON(w, http.StatusOK, map[string]any{"run": run})
}

func (s *Server) listAutopilotRuns(w http.ResponseWriter, r *http.Request) {
	svc := s.requireAutopilot(w, r)
	if svc == nil {
		return
	}
	limit, err := queryInt(r, "limit", autopilot.DefaultRunListLimit, maxAutopilotRunLimit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if r.URL.Query().Get("limit") != "" && limit < 1 {
		s.fail(w, r, invalid("limit", "Gib eine ganze Zahl zwischen 1 und 200 an."))
		return
	}
	items, err := svc.ListRuns(r.Context(), limit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if items == nil {
		items = []domain.AutopilotRun{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}
