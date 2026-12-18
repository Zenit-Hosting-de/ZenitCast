package web

import (
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcp"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Compile-time check that *Vault satisfies media.SecretResolver.
var _ media.SecretResolver = (*Vault)(nil)

const (
	auditActionMediaProviderKey = "media.provider_key"
	auditTargetMediaProvider    = "media_provider"
	maxMediaSecretLen           = 8192
)

func isMediaUploadPath(method, path string) bool {
	if method != http.MethodPost {
		return false
	}
	rest, ok := strings.CutPrefix(path, "/api/drafts/")
	if !ok {
		return false
	}
	id, ok := strings.CutSuffix(rest, "/media/upload")
	return ok && id != "" && !strings.Contains(id, "/")
}

func (s *Server) maxMediaUploadBytes() int64 {
	if s.opts.MaxMediaUploadBytes > 0 {
		return s.opts.MaxMediaUploadBytes
	}
	if s.opts.Settings != nil {
		if mb := s.opts.Settings.Media().Defaults.MaxVideoMB; mb > 0 {
			return int64(mb) << 20
		}
	}
	return media.DefaultMaxVideoBytes
}

// limitBodyWithMedia allows larger multipart bodies on POST /api/drafts/{id}/media/upload
// while delegating all other routes to limitBody.
func (s *Server) limitBodyWithMedia(next http.Handler) http.Handler {
	defaultLimited := s.limitBody(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isMediaUploadPath(r.Method, r.URL.Path) {
			defaultLimited.ServeHTTP(w, r)
			return
		}
		limit := s.maxMediaUploadBytes() + uploadMultipartOverhead
		if r.ContentLength > limit {
			writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "Die Mediendatei ist zu groß.", nil)
			return
		}
		if r.Body != nil && r.Body != http.NoBody {
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireMedia(w http.ResponseWriter, r *http.Request) MediaService {
	if s.opts.Media == nil {
		s.fail(w, r, errUnavailable)
		return nil
	}
	return s.opts.Media
}

func (s *Server) mediaFail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, media.ErrTooLarge), errors.Is(err, provider.ErrMediaTooLarge), errors.Is(err, mcp.ErrMediaTooLarge):
		writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "Die Mediendatei ist zu groß.", nil)
	case errors.Is(err, media.ErrUnsupportedMIME):
		writeErr(w, http.StatusUnprocessableEntity, "unsupported_mime", "Dieses Medienformat wird nicht unterstützt oder passt nicht zum gewählten Typ.", nil)
	case errors.Is(err, media.ErrInvalidMedia):
		writeErr(w, http.StatusBadRequest, "invalid_media", "Die Medienanfrage ist ungültig.", nil)
	case errors.Is(err, media.ErrPathTraversal):
		writeErr(w, http.StatusBadRequest, "invalid", "Ungültiger Dateipfad.", nil)
	case errors.Is(err, mcp.ErrToolNotAllowed):
		writeErr(w, http.StatusForbidden, "tool_not_allowed", "Dieses MCP-Tool ist nicht freigegeben.", nil)
	case errors.Is(err, mcp.ErrServerNotFound):
		writeErr(w, http.StatusNotFound, "not_found", "Dieser MCP-Server wurde nicht gefunden.", nil)
	case errors.Is(err, mcp.ErrServerDisabled):
		writeErr(w, http.StatusConflict, "server_disabled", "Dieser MCP-Server ist deaktiviert.", nil)
	case errors.Is(err, provider.ErrNotConfigured):
		writeErr(w, http.StatusUnprocessableEntity, "not_configured", "Der Medienanbieter ist nicht vollständig konfiguriert.", nil)
	case errors.Is(err, provider.ErrNotSupported):
		writeErr(w, http.StatusUnprocessableEntity, "not_supported", "Diese Funktion wird vom gewählten Anbieter nicht unterstützt.", nil)
	case errors.Is(err, provider.ErrRateLimited):
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "Ratenlimit des Medienanbieters erreicht. Versuche es später erneut.", nil)
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "not_found", "Nicht gefunden.", nil)
	default:
		s.fail(w, r, err)
	}
}

func (s *Server) mediaCapabilities(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMedia(w, r)
	if svc == nil {
		return
	}
	writeJSON(w, http.StatusOK, svc.Capabilities(r.Context()))
}

func (s *Server) suggestMediaPrompt(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMedia(w, r)
	if svc == nil {
		return
	}
	draftID, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in media.PromptSuggestInput
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if !in.Kind.Valid() {
		s.fail(w, r, invalid("kind", "Wähle image, video oder audio."))
		return
	}
	res, err := svc.SuggestPrompt(r.Context(), draftID, in)
	if err != nil {
		s.mediaFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) generateMedia(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMedia(w, r)
	if svc == nil {
		return
	}
	draftID, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in media.GenerateInput
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if !in.Kind.Valid() {
		s.fail(w, r, invalid("kind", "Wähle image, video oder audio."))
		return
	}
	res, err := svc.Generate(r.Context(), draftID, in, auth.Actor(r.Context()))
	if err != nil {
		s.mediaFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, res)
}

func (s *Server) uploadMedia(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMedia(w, r)
	if svc == nil {
		return
	}
	draftID, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	maxBytes := s.maxMediaUploadBytes()
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes+uploadMultipartOverhead)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "Die Mediendatei ist zu groß.", nil)
			return
		}
		s.fail(w, r, invalid("file", "Lade eine gültige Mediendatei hoch."))
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	f, _, err := r.FormFile("file")
	if err != nil {
		s.fail(w, r, invalid("file", "Es fehlt die Datei im Feld „file“."))
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if int64(len(data)) > maxBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "Die Mediendatei ist zu groß.", nil)
		return
	}
	kind := domain.MediaKind(strings.TrimSpace(r.FormValue("kind")))
	if kind == "" {
		detected := media.DetectMIME(data)
		var ok bool
		kind, ok = media.KindForMIME(detected)
		if !ok {
			writeErr(w, http.StatusUnprocessableEntity, "unsupported_mime", "Dieses Dateiformat wird nicht unterstützt.", nil)
			return
		}
	} else if !kind.Valid() {
		s.fail(w, r, invalid("kind", "Wähle image, video oder audio."))
		return
	}
	altText := strings.TrimSpace(r.FormValue("altText"))
	asset, err := svc.Upload(r.Context(), draftID, data, kind, altText, auth.Actor(r.Context()))
	if err != nil {
		s.mediaFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, asset)
}

func (s *Server) listDraftMedia(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMedia(w, r)
	if svc == nil {
		return
	}
	draftID, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := svc.ListByDraft(r.Context(), draftID)
	if err != nil {
		s.mediaFail(w, r, err)
		return
	}
	if items == nil {
		items = []domain.MediaAsset{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) serveMedia(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMedia(w, r)
	if svc == nil {
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	asset, rs, fi, err := svc.OpenAsset(r.Context(), id)
	if err != nil {
		s.mediaFail(w, r, err)
		return
	}
	defer rs.Close()

	mime := strings.TrimSpace(asset.MIMEType)
	if mime == "" {
		mime = "application/octet-stream"
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	ext := media.ExtensionForMIME(mime)
	name := filepath.Base(asset.ID.String() + ext)
	var modTime time.Time
	if fi != nil {
		modTime = fi.ModTime()
	} else {
		modTime = asset.UpdatedAt
	}
	http.ServeContent(w, r, name, modTime, rs)
}

func (s *Server) patchMedia(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMedia(w, r)
	if svc == nil {
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var patch media.AssetPatch
	if err := s.decode(w, r, &patch); err != nil {
		s.fail(w, r, err)
		return
	}
	asset, err := svc.PatchAsset(r.Context(), id, patch)
	if err != nil {
		s.mediaFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, asset)
}

func (s *Server) deleteMedia(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMedia(w, r)
	if svc == nil {
		return
	}
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := svc.DeleteAsset(r.Context(), id); err != nil {
		s.mediaFail(w, r, err)
		return
	}
	noContent(w)
}

func (s *Server) mediaProviderID(r *http.Request) (string, error) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" || strings.ContainsAny(id, "/\\\r\n\x00") {
		return "", errNotFound
	}
	if s.opts.Settings != nil {
		if _, ok := s.opts.Settings.Media().Providers[id]; !ok {
			return "", newError(http.StatusNotFound, "not_found", "Diesen Medienanbieter gibt es nicht.")
		}
	}
	return id, nil
}

func (s *Server) putMediaProviderKey(w http.ResponseWriter, r *http.Request) {
	if s.requireMedia(w, r) == nil {
		return
	}
	id, err := s.mediaProviderID(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in struct {
		APIKey string `json:"apiKey"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	key := strings.TrimSpace(in.APIKey)
	if key == "" || len(key) > maxMediaSecretLen || strings.ContainsAny(key, "\r\n\x00") {
		s.fail(w, r, invalid("apiKey", "Gib einen gültigen API-Schlüssel ein."))
		return
	}
	if err := s.vault.SetMediaProviderKey(r.Context(), id, key); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionMediaProviderKey, auditTargetMediaProvider, id,
		map[string]any{"set": true})
	noContent(w)
}

func (s *Server) deleteMediaProviderKey(w http.ResponseWriter, r *http.Request) {
	if s.requireMedia(w, r) == nil {
		return
	}
	id, err := s.mediaProviderID(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.vault.DeleteMediaProviderKey(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionMediaProviderKey, auditTargetMediaProvider, id,
		map[string]any{"set": false})
	noContent(w)
}

func (s *Server) listMediaVoices(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMedia(w, r)
	if svc == nil {
		return
	}
	id, err := s.mediaProviderID(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	voices, err := svc.ListVoices(r.Context(), id)
	if err != nil {
		s.mediaFail(w, r, err)
		return
	}
	if voices == nil {
		voices = []domain.MediaVoice{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"voices": voices})
}
