package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/pipeline"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/source"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

const (
	maxBulkIDs     = 50
	pollAllTimeout = 2 * time.Minute
)

type bulkIDsRequest struct {
	IDs      []string       `json:"ids"`
	Versions map[string]int `json:"versions,omitempty"`
}

type bulkDiscardRequest struct {
	IDs []string `json:"ids"`
}

type bulkFailure struct {
	ID      string `json:"id"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type bulkApproveResponse struct {
	Approved []string      `json:"approved"`
	Failed   []bulkFailure `json:"failed"`
}

type bulkDiscardResponse struct {
	Discarded []string      `json:"discarded"`
	Failed    []bulkFailure `json:"failed"`
}

type pollAllSourceResult struct {
	SourceID string `json:"sourceId"`
	Name     string `json:"name"`
	NewItems int    `json:"newItems"`
	Error    string `json:"error,omitempty"`
}

type pollAllSourcesResponse struct {
	Polled   int                   `json:"polled"`
	Failed   int                   `json:"failed"`
	NewItems int                   `json:"newItems"`
	Results  []pollAllSourceResult `json:"results"`
}

func parseBulkIDs(raw []string) ([]uuid.UUID, error) {
	if len(raw) == 0 {
		return nil, invalid("ids", "Gib mindestens eine ID an.")
	}
	if len(raw) > maxBulkIDs {
		return nil, invalid("ids", fmt.Sprintf("Es können höchstens %d Einträge auf einmal verarbeitet werden.", maxBulkIDs))
	}
	seen := make(map[uuid.UUID]struct{}, len(raw))
	ids := make([]uuid.UUID, 0, len(raw))
	for i, s := range raw {
		id, err := uuid.Parse(strings.TrimSpace(s))
		if err != nil {
			return nil, invalid(fmt.Sprintf("ids[%d]", i), "Gib eine gültige UUID an.")
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids, nil
}

func parseBulkVersions(raw map[string]int) (map[uuid.UUID]int, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(map[uuid.UUID]int, len(raw))
	for k, v := range raw {
		id, err := uuid.Parse(strings.TrimSpace(k))
		if err != nil {
			return nil, invalid("versions", "Gib gültige UUID-Schlüssel in versions an.")
		}
		if v < 0 {
			return nil, invalid("versions", "Versionsnummern dürfen nicht negativ sein.")
		}
		if _, dup := out[id]; dup {
			return nil, invalid("versions", "Doppelte ID in versions.")
		}
		out[id] = v
	}
	return out, nil
}

func (s *Server) bulkApproveError(id uuid.UUID, err error) (string, string) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return "not_found", "Entwurf nicht gefunden."
	case errors.Is(err, store.ErrVersionConflict):
		return "version_conflict", "Der Entwurf wurde inzwischen geändert. Lade ihn neu."
	case errors.Is(err, review.ErrNotSelected):
		return "not_selected", "Nur die ausgewählte Variante kann freigegeben werden."
	case errors.Is(err, review.ErrInvalidTransition):
		return "invalid_transition", "Dieser Entwurf kann im aktuellen Status nicht freigegeben werden."
	case errors.Is(err, review.ErrNotApproved):
		return "not_approved", "Die aktuelle Version ist nicht freigegeben."
	case errors.Is(err, store.ErrConflict):
		return "conflict", "Der Vorgang steht im Konflikt mit dem aktuellen Zustand."
	default:
		s.log.Error("bulk approve draft failed", "draftId", id, "err", publish.Redact(err.Error()))
		return "internal", "Interner Fehler."
	}
}

func (s *Server) bulkDiscardError(id uuid.UUID, err error) (string, string) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return "not_found", "Idee nicht gefunden."
	case errors.Is(err, pipeline.ErrIdeaState), errors.Is(err, store.ErrConflict):
		return "conflict", "Die Idee wurde bereits angenommen oder verworfen."
	default:
		s.log.Error("bulk discard idea failed", "ideaId", id, "err", publish.Redact(err.Error()))
		return "internal", "Interner Fehler."
	}
}

func (s *Server) pollAllError(id uuid.UUID, err error) string {
	var fe *source.FetchError
	switch {
	case errors.As(err, &fe):
		return publish.Redact(fe.Message)
	case errors.Is(err, source.ErrPollInProgress):
		return "Die Quelle wird gerade schon abgerufen."
	case errors.Is(err, source.ErrInvalidConfig):
		return publish.Redact(trimPrefix(err.Error()))
	case errors.Is(err, context.DeadlineExceeded):
		return "Keine Antwort in der vorgesehenen Zeit."
	case errors.Is(err, store.ErrNotFound):
		return "Quelle nicht gefunden."
	default:
		s.log.Error("poll-all source failed", "sourceId", id, "err", publish.Redact(err.Error()))
		return "Die Quelle konnte nicht abgerufen werden."
	}
}

// bulkApproveDrafts handles POST /api/drafts/bulk-approve (reviewer).
func (s *Server) bulkApproveDrafts(w http.ResponseWriter, r *http.Request) {
	if s.review == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	var in bulkIDsRequest
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	ids, err := parseBulkIDs(in.IDs)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	versions, err := parseBulkVersions(in.Versions)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	actor := auth.Actor(r.Context())
	approved := make([]string, 0, len(ids))
	failed := make([]bulkFailure, 0)
	for _, id := range ids {
		if r.Context().Err() != nil {
			return
		}
		d, err := s.st.GetDraft(r.Context(), id)
		if err != nil {
			if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
				return
			}
			code, msg := s.bulkApproveError(id, err)
			failed = append(failed, bulkFailure{ID: id.String(), Code: code, Message: msg})
			continue
		}
		if v, ok := versions[id]; ok && d.Version != v {
			code, msg := s.bulkApproveError(id, store.ErrVersionConflict)
			failed = append(failed, bulkFailure{ID: id.String(), Code: code, Message: msg})
			continue
		}
		if tooLong(s.draftValidation(r.Context(), d)) {
			failed = append(failed, bulkFailure{
				ID:      id.String(),
				Code:    "over_limit",
				Message: "Der Entwurf überschreitet das Zeichenlimit der Plattform. Kürze den Text vor der Freigabe.",
			})
			continue
		}
		ver := d.Version
		if _, err := s.review.ApproveVersion(r.Context(), id, &ver, actor, ""); err != nil {
			if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
				return
			}
			code, msg := s.bulkApproveError(id, err)
			failed = append(failed, bulkFailure{ID: id.String(), Code: code, Message: msg})
			continue
		}
		approved = append(approved, id.String())
	}
	_ = s.opts.Audit.Log(r.Context(), actor, "draft.bulk_approve", audit.TargetDraft, "bulk", map[string]any{
		"requested":   len(ids),
		"approved":    len(approved),
		"failed":      len(failed),
		"approvedIds": approved,
	})
	writeJSON(w, http.StatusOK, bulkApproveResponse{Approved: approved, Failed: failed})
}

// bulkDiscardIdeas handles POST /api/ideas/bulk-discard (editor).
func (s *Server) bulkDiscardIdeas(w http.ResponseWriter, r *http.Request) {
	if s.opts.Pipeline == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	var in bulkDiscardRequest
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	ids, err := parseBulkIDs(in.IDs)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	actor := auth.Actor(r.Context())
	discarded := make([]string, 0, len(ids))
	failed := make([]bulkFailure, 0)
	for _, id := range ids {
		if r.Context().Err() != nil {
			return
		}
		if _, err := s.opts.Pipeline.DiscardIdea(r.Context(), id); err != nil {
			if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
				return
			}
			code, msg := s.bulkDiscardError(id, err)
			failed = append(failed, bulkFailure{ID: id.String(), Code: code, Message: msg})
			continue
		}
		discarded = append(discarded, id.String())
	}
	_ = s.opts.Audit.Log(r.Context(), actor, "idea.bulk_discard", "idea", "bulk", map[string]any{
		"requested":    len(ids),
		"discarded":    len(discarded),
		"failed":       len(failed),
		"discardedIds": discarded,
	})
	writeJSON(w, http.StatusOK, bulkDiscardResponse{Discarded: discarded, Failed: failed})
}

// pollAllSources handles POST /api/sources/poll-all (editor).
func (s *Server) pollAllSources(w http.ResponseWriter, r *http.Request) {
	if s.opts.Poller == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	var in struct{}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	sources, err := s.st.ListSources(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), pollAllTimeout)
	defer cancel()

	results := make([]pollAllSourceResult, 0, len(sources))
	polled := 0
	failed := 0
	totalNew := 0
	for _, src := range sources {
		if !src.Enabled {
			continue
		}
		if r.Context().Err() != nil {
			return
		}
		n, err := s.opts.Poller.PollNow(ctx, src.ID)
		if err != nil {
			if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
				return
			}
			failed++
			results = append(results, pollAllSourceResult{
				SourceID: src.ID.String(),
				Name:     src.Name,
				Error:    s.pollAllError(src.ID, err),
			})
			continue
		}
		polled++
		totalNew += n
		results = append(results, pollAllSourceResult{
			SourceID: src.ID.String(),
			Name:     src.Name,
			NewItems: n,
		})
	}
	actor := auth.Actor(r.Context())
	_ = s.opts.Audit.Log(r.Context(), actor, "source.poll_all", audit.TargetSource, "all", map[string]any{
		"polled":   polled,
		"failed":   failed,
		"newItems": totalNew,
	})
	writeJSON(w, http.StatusOK, pollAllSourcesResponse{
		Polled:   polled,
		Failed:   failed,
		NewItems: totalNew,
		Results:  results,
	})
}
