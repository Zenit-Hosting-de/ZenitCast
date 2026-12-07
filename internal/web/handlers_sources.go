package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/pipeline"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Source poll interval bounds.
const (
	DefaultPollInterval = 30 * time.Minute
	MinPollInterval     = time.Minute
)

// sourceInput is the body of POST and PATCH /api/sources. All fields are
// optional on PATCH; type cannot be changed.
type sourceInput struct {
	Type              *string          `json:"type"`
	Name              *string          `json:"name"`
	Config            json.RawMessage  `json:"config"`
	Enabled           *bool            `json:"enabled"`
	PollInterval      *time.Duration   `json:"pollInterval"`
	AutoGenerateIdeas *bool            `json:"autoGenerateIdeas"`
	AutoApprove       *bool            `json:"autoApprove"`
	DefaultCampaignID optionalUUID     `json:"defaultCampaignId"`
	TargetPlatforms   *[]string        `json:"targetPlatforms"`
	Cursor            *json.RawMessage `json:"cursor"`       // ignored (read-only)
	LastPolledAt      *json.RawMessage `json:"lastPolledAt"` // ignored (read-only)
	LastError         *json.RawMessage `json:"lastError"`    // ignored (read-only)
	ID                *json.RawMessage `json:"id"`           // ignored (read-only)
}

// optionalUUID distinguishes an absent field, null and a value.
type optionalUUID struct {
	Set   bool
	Value *uuid.UUID
}

func (o *optionalUUID) UnmarshalJSON(b []byte) error {
	o.Set = true
	if string(b) == "null" {
		o.Value = nil
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	if s == "" {
		return nil
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return err
	}
	o.Value = &id
	return nil
}

func (s *Server) applySource(r *http.Request, src *domain.Source, in sourceInput) error {
	if in.Name != nil {
		src.Name = strings.TrimSpace(*in.Name)
	}
	if src.Name == "" || len([]rune(src.Name)) > 200 {
		return invalid("name", "Bitte gib einen Namen mit höchstens 200 Zeichen ein.")
	}
	if len(in.Config) > 0 && string(in.Config) != "null" {
		src.Config = in.Config
	}
	if len(src.Config) == 0 {
		src.Config = json.RawMessage(`{}`)
	}
	if err := s.opts.Sources.ValidateConfig(src.Type, src.Config); err != nil {
		return err
	}
	if in.Enabled != nil {
		src.Enabled = *in.Enabled
	}
	if in.PollInterval != nil {
		src.PollInterval = *in.PollInterval
	}
	if src.PollInterval == 0 {
		src.PollInterval = DefaultPollInterval
	}
	if src.PollInterval < MinPollInterval {
		return invalid("pollInterval", "Das Abrufintervall muss mindestens eine Minute betragen.")
	}
	if in.AutoGenerateIdeas != nil {
		src.AutoGenerateIdeas = *in.AutoGenerateIdeas
	}
	if in.AutoApprove != nil {
		src.AutoApprove = *in.AutoApprove
	}
	if in.DefaultCampaignID.Set {
		src.DefaultCampaignID = in.DefaultCampaignID.Value
	}
	if src.DefaultCampaignID != nil {
		if _, err := s.st.GetCampaign(r.Context(), *src.DefaultCampaignID); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return invalid("defaultCampaignId", "Diese Kampagne gibt es nicht.")
			}
			return err
		}
	}
	if in.TargetPlatforms != nil {
		src.TargetPlatforms = *in.TargetPlatforms
	}
	if src.TargetPlatforms == nil {
		src.TargetPlatforms = []string{}
	}
	for i, p := range src.TargetPlatforms {
		if _, ok := s.opts.Registry.Get(p); !ok {
			return invalid("targetPlatforms."+itoa(i), "Diese Plattform gibt es nicht.")
		}
	}
	return nil
}

func (s *Server) listSources(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.ListSources(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for i := range list {
		list[i].Cursor = nil
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) sourceTypes(w http.ResponseWriter, r *http.Request) {
	type entry struct {
		Type   string          `json:"type"`
		Schema json.RawMessage `json:"schema,omitempty"`
	}
	out := []entry{}
	for _, t := range s.opts.Sources.Types() {
		sch, _ := s.opts.Sources.ConfigSchemaJSON(t)
		out = append(out, entry{Type: t, Schema: sch})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createSource(w http.ResponseWriter, r *http.Request) {
	in := sourceInput{}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	src := &domain.Source{Enabled: true, AutoGenerateIdeas: true}
	if in.Type == nil || strings.TrimSpace(*in.Type) == "" {
		s.fail(w, r, invalid("type", "Bitte wähle einen Quellentyp."))
		return
	}
	src.Type = strings.TrimSpace(*in.Type)
	if _, ok := s.opts.Sources.Get(src.Type); !ok {
		s.fail(w, r, invalid("type", "Diesen Quellentyp gibt es nicht."))
		return
	}
	if err := s.applySource(r, src, in); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.st.CreateSource(r.Context(), src); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), "source.create", "source", src.ID.String(), map[string]any{"type": src.Type, "name": src.Name})
	writeJSON(w, http.StatusCreated, src)
}

func (s *Server) getSource(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	src, err := s.st.GetSource(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	src.Cursor = nil
	writeJSON(w, http.StatusOK, src)
}

func (s *Server) updateSource(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	in := sourceInput{}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	src, err := s.st.GetSource(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if in.Type != nil && *in.Type != src.Type {
		s.fail(w, r, invalid("type", "Der Typ einer Quelle lässt sich nicht ändern."))
		return
	}
	if err := s.applySource(r, src, in); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.st.UpdateSource(r.Context(), src); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), "source.update", "source", src.ID.String(), map[string]any{"name": src.Name})
	src.Cursor = nil
	writeJSON(w, http.StatusOK, src)
}

func (s *Server) deleteSource(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.st.DeleteSource(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeErr(w, http.StatusConflict, "conflict", "Die Quelle wird noch verwendet. Deaktiviere sie stattdessen.", nil)
			return
		}
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), "source.delete", "source", id.String(), nil)
	noContent(w)
}

func (s *Server) pollSource(w http.ResponseWriter, r *http.Request) {
	if s.opts.Poller == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	n, err := s.opts.Poller.PollNow(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"newItems": n})
}

func (s *Server) sourceItems(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	limit, err := queryInt(r, "limit", 20, 200)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if _, err := s.st.GetSource(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := s.st.ListSourceItems(r.Context(), id, limit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

// --- ideas --------------------------------------------------------------------

func (s *Server) listIdeas(w http.ResponseWriter, r *http.Request) {
	limit, err := queryInt(r, "limit", 100, 500)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	campaign, err := queryUUID(r, "campaignId")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	item, err := queryUUID(r, "sourceItemId")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ideas, err := s.st.ListIdeas(r.Context(), store.IdeaFilter{
		Status: domain.IdeaStatus(r.URL.Query().Get("status")), CampaignID: campaign, SourceItemID: item, Limit: limit,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ideas)
}

func (s *Server) createIdea(w http.ResponseWriter, r *http.Request) {
	if s.opts.Pipeline == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	var in pipeline.ManualIdeaInput
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	idea, _, err := s.opts.Pipeline.CreateManualIdea(r.Context(), in, auth.Actor(r.Context()))
	if err != nil {
		if idea != nil {
			// The idea exists; report the enqueue problem but keep the idea.
			s.log.Warn("manual idea created but jobs failed", "idea", idea.ID, "err", err)
			writeJSON(w, http.StatusCreated, idea)
			return
		}
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, idea)
}

func (s *Server) acceptIdea(w http.ResponseWriter, r *http.Request) {
	if s.opts.Pipeline == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in struct {
		Platforms []string `json:"platforms"`
		Variants  bool     `json:"variants"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.opts.Pipeline.AcceptIdea(r.Context(), id, in.Platforms, in.Variants, auth.Actor(r.Context()))
	if err != nil {
		if errors.Is(err, pipeline.ErrIdeaState) {
			writeErr(w, http.StatusConflict, "conflict", "Die Idee wurde bereits angenommen oder verworfen.", nil)
			return
		}
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) discardIdea(w http.ResponseWriter, r *http.Request) {
	if s.opts.Pipeline == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	idea, err := s.opts.Pipeline.DiscardIdea(r.Context(), id)
	if err != nil {
		if errors.Is(err, pipeline.ErrIdeaState) || errors.Is(err, store.ErrConflict) {
			writeErr(w, http.StatusConflict, "conflict", "Die Idee wurde bereits angenommen oder verworfen.", nil)
			return
		}
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, idea)
}
