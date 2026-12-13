package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/pipeline"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/source"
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
	// AccessKey is write-only: a non-empty string sets or replaces the
	// key, null removes it, an absent field or a blank string keeps it
	// (like the empty field in the form; removing is always explicit).
	AccessKey        optionalString   `json:"accessKey"`
	AccessKeySet     *json.RawMessage `json:"accessKeySet"`     // ignored (read-only)
	ContextCount     *json.RawMessage `json:"contextCount"`     // ignored (read-only)
	ContextUpdatedAt *json.RawMessage `json:"contextUpdatedAt"` // ignored (read-only)
	SyncHealth       *json.RawMessage `json:"syncHealth"`       // ignored (read-only)
}

// optionalString distinguishes an absent field from null or a value.
type optionalString struct {
	Set   bool
	Value string
}

func (o *optionalString) UnmarshalJSON(b []byte) error {
	o.Set = true
	if string(b) == "null" {
		o.Value = ""
		return nil
	}
	if err := json.Unmarshal(b, &o.Value); err != nil {
		return err
	}
	// A blank string counts as absent, so it never removes anything.
	if strings.TrimSpace(o.Value) == "" {
		o.Set, o.Value = false, ""
	}
	return nil
}

// maxAccessKeyLen bounds an access key (bytes).
const maxAccessKeyLen = 4096

// sourceView is a source as the API returns it: never with cursor or
// access key, but with whether a key is set and, for context feeds, a
// summary of the stored background knowledge.
type sourceView struct {
	domain.Source
	AccessKeySet bool `json:"accessKeySet"`
	// ContextCount is the number of active (not expired) background
	// knowledge entries; only for source types with background knowledge.
	ContextCount *int `json:"contextCount,omitempty"`
	// ContextUpdatedAt is the time of the last stored snapshot.
	ContextUpdatedAt *time.Time `json:"contextUpdatedAt,omitempty"`
	// SyncHealth reports feed sync health, fallback state and counters.
	SyncHealth *domain.SourceSyncHealth `json:"syncHealth,omitempty"`
}

// sourceViews converts sources for the API.
func (s *Server) sourceViews(ctx context.Context, list []domain.Source) ([]sourceView, error) {
	keys, err := s.vault.SourcesWithAccessKey(ctx)
	if err != nil {
		return nil, err
	}
	contexts, err := s.st.ListSourceContexts(ctx, false)
	if err != nil {
		return nil, err
	}
	byID := make(map[uuid.UUID]domain.SourceContext, len(contexts))
	for _, c := range contexts {
		byID[c.SourceID] = c
	}
	healthByID, err := s.st.ListSourceSyncHealth(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	out := make([]sourceView, 0, len(list))
	for _, src := range list {
		src.Cursor = nil
		v := sourceView{Source: src, AccessKeySet: keys[src.ID]}
		if src.Type == source.TypeContext {
			n := 0
			if c, ok := byID[src.ID]; ok {
				for _, e := range c.Entries {
					if e.Active(now) {
						n++
					}
				}
				at := c.UpdatedAt
				v.ContextUpdatedAt = &at
			}
			v.ContextCount = &n
		}
		if h, ok := healthByID[src.ID]; ok {
			hc := h
			v.SyncHealth = &hc
		} else if s.opts.Poller != nil {
			if h, ok := s.opts.Poller.SyncHealth(src.ID); ok {
				hc := h
				v.SyncHealth = &hc
			}
		}
		if v.SyncHealth == nil {
			v.SyncHealth = defaultSyncHealth(src)
		}
		out = append(out, v)
	}
	return out, nil
}

func defaultSyncHealth(src domain.Source) *domain.SourceSyncHealth {
	if src.LastPolledAt == nil {
		return &domain.SourceSyncHealth{Status: domain.SyncHealthIdle}
	}
	if src.LastError != "" {
		return &domain.SourceSyncHealth{
			Status:              domain.SyncHealthError,
			ConsecutiveFailures: 1,
			TotalSyncs:          1,
			TotalErrors:         1,
		}
	}
	at := *src.LastPolledAt
	return &domain.SourceSyncHealth{
		Status:        domain.SyncHealthHealthy,
		TotalSyncs:    1,
		LastSuccessAt: &at,
	}
}

func (s *Server) sourceView(ctx context.Context, src *domain.Source) (sourceView, error) {
	list, err := s.sourceViews(ctx, []domain.Source{*src})
	if err != nil {
		return sourceView{}, err
	}
	return list[0], nil
}

// resolveAccessKey checks the access key part of in against the source
// (after applySource). stored tells whether a key is stored. It returns the
// key to store when the request changes it ("" = remove), else nil.
func (s *Server) resolveAccessKey(src *domain.Source, in sourceInput, stored bool) (*string, error) {
	effective := stored
	var change *string
	if in.AccessKey.Set {
		key := strings.TrimSpace(in.AccessKey.Value)
		if key != "" {
			if !s.opts.Sources.SupportsAccessKey(src.Type) {
				return nil, invalid("accessKey", "Dieser Quellentyp unterstützt keinen Zugangsschlüssel.")
			}
			if len(key) > maxAccessKeyLen {
				return nil, invalid("accessKey", "Der Zugangsschlüssel ist zu lang (höchstens 4096 Zeichen).")
			}
			for _, r := range key {
				if r <= ' ' || r > '~' {
					return nil, invalid("accessKey", "Der Zugangsschlüssel darf nur sichtbare ASCII-Zeichen ohne Leerzeichen enthalten.")
				}
			}
		}
		change, effective = &key, key != ""
	}
	if effective {
		if err := s.opts.Sources.ValidateAccessKey(src.Type, src.Config); err != nil {
			if errors.Is(err, source.ErrInvalidConfig) {
				return nil, invalid("accessKey", trimPrefix(err.Error()))
			}
			return nil, err
		}
	}
	return change, nil
}

// configOrigin returns scheme and host of the "url" of a source config in
// lower case ("" without a parsable URL).
func configOrigin(cfg json.RawMessage) string {
	var c struct {
		URL string `json:"url"`
	}
	if json.Unmarshal(cfg, &c) != nil {
		return ""
	}
	u, err := url.Parse(strings.TrimSpace(c.URL))
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

func keyAuditValue(change *string) string {
	switch {
	case change == nil:
		return ""
	case *change == "":
		return "cleared"
	default:
		return "set"
	}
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
		return invalid("name", "Gib einen Namen mit höchstens 200 Zeichen ein.")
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
	views, err := s.sourceViews(r.Context(), list)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, views)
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
		s.fail(w, r, invalid("type", "Wähle einen Quellentyp."))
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
	keyChange, err := s.resolveAccessKey(src, in, false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.st.CreateSource(r.Context(), src); err != nil {
		s.fail(w, r, err)
		return
	}
	if keyChange != nil && *keyChange != "" {
		if err := s.vault.SetSourceAccessKey(r.Context(), src.ID, *keyChange); err != nil {
			if derr := s.st.DeleteSource(r.Context(), src.ID); derr != nil {
				s.log.Warn("remove source after failed key save", "source", src.ID, "err", derr)
			}
			s.fail(w, r, err)
			return
		}
	}
	details := map[string]any{"type": src.Type, "name": src.Name}
	if keyChange != nil && *keyChange != "" {
		details["accessKey"] = "set"
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionSourceCreate, audit.TargetSource, src.ID.String(), details)
	view, err := s.sourceView(r.Context(), src)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, view)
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
	view, err := s.sourceView(r.Context(), src)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// sourceContext returns the stored background knowledge of a source:
// {"entries": [...], "updatedAt": time|null}; expired entries are marked
// with "active": false.
func (s *Server) sourceContext(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if _, err := s.st.GetSource(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	type entry struct {
		domain.ContextEntry
		Active bool `json:"active"`
	}
	out := struct {
		Entries   []entry    `json:"entries"`
		UpdatedAt *time.Time `json:"updatedAt"`
	}{Entries: []entry{}}
	c, err := s.st.GetSourceContext(r.Context(), id)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		s.fail(w, r, err)
		return
	default:
		now := time.Now()
		for _, e := range c.Entries {
			out.Entries = append(out.Entries, entry{ContextEntry: e, Active: e.Active(now)})
		}
		out.UpdatedAt = &c.UpdatedAt
	}
	writeJSON(w, http.StatusOK, out)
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
	oldConfig := src.Config
	if err := s.applySource(r, src, in); err != nil {
		s.fail(w, r, err)
		return
	}
	keys, err := s.vault.SourcesWithAccessKey(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// A stored key must not silently go to another server: when the URL
	// points to another origin, the key has to be entered again or removed.
	if keys[src.ID] && !in.AccessKey.Set && configOrigin(oldConfig) != configOrigin(src.Config) {
		s.fail(w, r, invalid("accessKey", "Die Adresse zeigt auf einen anderen Server. Gib den Zugangsschlüssel "+
			"erneut ein oder entferne ihn."))
		return
	}
	keyChange, err := s.resolveAccessKey(src, in, keys[src.ID])
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// A removed key goes before the update, a new key after it, so a failed
	// step never leaves a key with a config it is not valid for.
	if keyChange != nil && *keyChange == "" {
		if err := s.vault.SetSourceAccessKey(r.Context(), src.ID, ""); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if err := s.st.UpdateSource(r.Context(), src); err != nil {
		s.fail(w, r, err)
		return
	}
	if keyChange != nil && *keyChange != "" {
		if err := s.vault.SetSourceAccessKey(r.Context(), src.ID, *keyChange); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	details := map[string]any{"name": src.Name}
	if a := keyAuditValue(keyChange); a != "" {
		details["accessKey"] = a
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionSourceUpdate, audit.TargetSource, src.ID.String(), details)
	view, err := s.sourceView(r.Context(), src)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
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
	if err := s.vault.SetSourceAccessKey(r.Context(), id, ""); err != nil {
		s.log.Warn("remove access key of deleted source", "source", id, "err", err)
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionSourceDelete, audit.TargetSource, id.String(), nil)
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
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionSourcePoll, audit.TargetSource, id.String(),
		map[string]any{"newItems": n})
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

// generateItemIdeas enqueues an ideas job for a stored source item. It
// recovers items that have no ideas, e.g. after the process stopped between
// storing and enqueueing, after a failed job (no adapter available), or for
// sources without "autoGenerateIdeas". It is an explicit action: items are
// never re-enqueued on start, so no LLM call happens unasked.
func (s *Server) generateItemIdeas(w http.ResponseWriter, r *http.Request) {
	if s.opts.Pipeline == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	itemID, err := pathID(r, "itemId")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	item, err := s.st.GetSourceItem(r.Context(), itemID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if item.SourceID != id {
		s.fail(w, r, errNotFound)
		return
	}
	job, err := s.opts.Pipeline.GenerateIdeas(r.Context(), *item)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionSourceItemIdeas, audit.TargetSourceItem, item.ID.String(),
		map[string]any{"source": id.String(), "job": job.ID.String()})
	writeJSON(w, http.StatusAccepted, map[string]string{"jobId": job.ID.String()})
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
	ideas, err := s.st.ListIdeas(r.Context(), store.IdeaFilter{
		Status: domain.IdeaStatus(r.URL.Query().Get("status")), CampaignID: campaign, SourceItemID: item,
		Before: before, BeforeID: beforeID, Limit: limit,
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
