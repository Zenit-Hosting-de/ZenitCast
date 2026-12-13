package web

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
)

func configKey(r *http.Request) (string, error) {
	key := r.PathValue("key")
	if !settings.IsKey(key) {
		return "", settings.ErrUnknownKey
	}
	return key, nil
}

func (s *Server) listConfig(w http.ResponseWriter, r *http.Request) {
	docs, err := s.opts.Settings.List(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if docs == nil {
		docs = []domain.ConfigDocument{}
	}
	writeJSON(w, http.StatusOK, docs)
}

func (s *Server) getConfig(w http.ResponseWriter, r *http.Request) {
	key, err := configKey(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	doc, err := s.opts.Settings.Get(r.Context(), key)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

func (s *Server) putConfig(w http.ResponseWriter, r *http.Request) {
	key, err := configKey(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in struct {
		Data    json.RawMessage `json:"data"`
		Version int             `json:"version"`
		Comment string          `json:"comment"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if len(in.Data) == 0 || string(in.Data) == "null" {
		s.fail(w, r, invalid("data", "Gib das Konfigurationsdokument an."))
		return
	}
	before, isLLM := s.configChanging(key)
	doc, err := s.opts.Settings.Save(r.Context(), key, in.Data, in.Version, auth.Actor(r.Context()), in.Comment)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if isLLM {
		s.llmChanged(before)
	}
	if key == settings.KeyMedia {
		s.syncMediaRegistry(s.opts.Settings.Media())
	}
	writeJSON(w, http.StatusOK, doc)
}

func (s *Server) configHistory(w http.ResponseWriter, r *http.Request) {
	key, err := configKey(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	hist, err := s.opts.Settings.History(r.Context(), key)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	type entry struct {
		Version   int    `json:"version"`
		ChangedBy string `json:"changedBy"`
		ChangedAt string `json:"changedAt"`
		Comment   string `json:"comment,omitempty"`
	}
	out := make([]entry, 0, len(hist))
	for _, h := range hist {
		out = append(out, entry{Version: h.Version, ChangedBy: h.ChangedBy,
			ChangedAt: h.ChangedAt.UTC().Format("2006-01-02T15:04:05.999999999Z07:00"), Comment: h.Comment})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) restoreConfig(w http.ResponseWriter, r *http.Request) {
	key, err := configKey(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v, err := strconv.Atoi(r.PathValue("version"))
	if err != nil || v < 1 {
		s.fail(w, r, errNotFound)
		return
	}
	before, isLLM := s.configChanging(key)
	doc, err := s.opts.Settings.Restore(r.Context(), key, v, auth.Actor(r.Context()))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if isLLM {
		s.llmChanged(before)
	}
	if key == settings.KeyMedia {
		s.syncMediaRegistry(s.opts.Settings.Media())
	}
	writeJSON(w, http.StatusOK, doc)
}

func (s *Server) configSchema(w http.ResponseWriter, r *http.Request) {
	key, err := configKey(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	schema, err := s.opts.Settings.Schema(key)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/schema+json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(schema)
}

func (s *Server) exportConfig(w http.ResponseWriter, r *http.Request) {
	exp, err := s.opts.Settings.Export(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="zenitcast-config.json"`)
	writeJSON(w, http.StatusOK, exp)
}

func (s *Server) importConfig(w http.ResponseWriter, r *http.Request) {
	var exp settings.Export
	if err := s.decode(w, r, &exp); err != nil {
		s.fail(w, r, err)
		return
	}
	if len(exp.Documents) == 0 {
		s.fail(w, r, invalid("documents", "Die Datei enthält keine Konfigurationsdokumente."))
		return
	}
	before, _ := s.configChanging(settings.KeyLLM)
	changed, err := s.opts.Settings.Import(r.Context(), exp, auth.Actor(r.Context()))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.llmChanged(before)
	for _, k := range changed {
		if k == settings.KeyMedia {
			s.syncMediaRegistry(s.opts.Settings.Media())
			break
		}
	}
	// Documents equal to the current version are skipped; report which changed.
	writeJSON(w, http.StatusOK, map[string]any{"changed": changed})
}

func (s *Server) listAudit(w http.ResponseWriter, r *http.Request) {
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
	entries, err := s.st.ListAuditBefore(r.Context(), limit, before, beforeID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, entries)
}
