package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcpclient"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/pipeline"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// draftMediaStore abstracts draft lookup and review-guarded media edits so
// handlers can be unit-tested without PostgreSQL.
type draftMediaStore interface {
	GetDraft(ctx context.Context, id uuid.UUID) (*domain.PlatformDraft, error)
	EditDraft(ctx context.Context, id uuid.UUID, in review.EditInput, actor string) (*domain.PlatformDraft, error)
}

type prodDraftMediaStore struct {
	st *store.Store
	rv *review.Service
}

func (p prodDraftMediaStore) GetDraft(ctx context.Context, id uuid.UUID) (*domain.PlatformDraft, error) {
	return p.st.GetDraft(ctx, id)
}

func (p prodDraftMediaStore) EditDraft(ctx context.Context, id uuid.UUID, in review.EditInput, actor string) (*domain.PlatformDraft, error) {
	return p.rv.Edit(ctx, id, in, actor)
}

func (s *Server) mediaGenerator() pipeline.MediaGenerator {
	if s.mediaGen != nil {
		return s.mediaGen
	}
	if s.mediaReg == nil && s.mediaRouter == nil {
		return nil
	}
	return pipeline.NewMediaOrchestrator(pipeline.MediaOrchestratorOptions{
		Registry: s.mediaReg,
		Router:   s.mediaRouter,
		Store:    s.assetStore,
		Logger:   s.log,
	})
}

// getMediaAsset serves GET /api/media/assets/{id} with Content-Type, nosniff
// and HTTP Range support (http.ServeContent) for video/audio playback.
func (s *Server) getMediaAsset(w http.ResponseWriter, r *http.Request) {
	if s.assetStore == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		s.fail(w, r, errNotFound)
		return
	}
	rc, asset, err := s.assetStore.Open(r.Context(), id)
	if err != nil {
		if errors.Is(err, media.ErrAssetNotFound) || errors.Is(err, media.ErrInvalidAssetID) {
			s.fail(w, r, errNotFound)
			return
		}
		s.fail(w, r, err)
		return
	}
	defer rc.Close()

	ct := strings.TrimSpace(asset.MimeType)
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")

	name := asset.Path
	if name == "" {
		name = asset.ID
	}
	modTime := asset.CreatedAt
	if rs, ok := rc.(io.ReadSeeker); ok {
		http.ServeContent(w, r, name, modTime, rs)
		return
	}
	data, err := io.ReadAll(rc)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	http.ServeContent(w, r, name, modTime, bytes.NewReader(data))
}

// regenerateDraftMedia handles POST /api/drafts/{id}/media/regenerate.
func (s *Server) regenerateDraftMedia(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if s.draftMedia == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	var in struct {
		Kind           string `json:"kind"`
		Prompt         string `json:"prompt"`
		AspectRatio    string `json:"aspectRatio"`
		ProviderID     string `json:"providerId"`
		ReplaceAssetID string `json:"replaceAssetId"`
		Version        int    `json:"version"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}

	cap := media.Capability(strings.ToLower(strings.TrimSpace(in.Kind)))
	if !media.ValidCapability(cap) {
		s.fail(w, r, invalid("kind", "Erlaubte Medientypen sind image, video oder audio."))
		return
	}
	aspectIn := strings.TrimSpace(in.AspectRatio)
	if aspectIn != "" && !pipeline.ValidAspectRatio(aspectIn) {
		s.fail(w, r, invalid("aspectRatio", "Erlaubte Seitenverhältnisse sind 9:16, 4:5, 1:1 oder 16:9."))
		return
	}

	d, err := s.draftMedia.GetDraft(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := precheckDraftEditable(d, in.Version); err != nil {
		s.fail(w, r, err)
		return
	}

	dm, _ := publish.ParseDraftMedia(d.Media)
	prompt := strings.TrimSpace(in.Prompt)
	if prompt == "" {
		prompt = existingPromptForKind(dm.Prompts, cap)
	}
	if prompt == "" {
		s.fail(w, r, invalid("prompt", "Gib einen Prompt für die Generierung ein."))
		return
	}
	if len([]rune(prompt)) > 4000 {
		s.fail(w, r, invalid("prompt", "Der Prompt darf höchstens 4000 Zeichen lang sein."))
		return
	}

	aspectRatio := pickAspectRatio(d.Platform, aspectIn, dm.AspectRatio, dm.Prompts.AspectRatio)
	gen := s.mediaGenerator()
	if gen == nil {
		s.fail(w, r, newError(http.StatusServiceUnavailable, "no_media_provider", "Kein passender Media-Provider konfiguriert."))
		return
	}

	att, err := gen.GenerateAsset(r.Context(), pipeline.AssetGenerateRequest{
		Platform:    d.Platform,
		Kind:        cap,
		Prompt:      prompt,
		AspectRatio: aspectRatio,
		ProviderID:  strings.TrimSpace(in.ProviderID),
	})
	if err != nil {
		if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
			s.fail(w, r, err)
			return
		}
		if errors.Is(err, pipeline.ErrNoMediaProvider) {
			s.fail(w, r, newError(http.StatusServiceUnavailable, "no_media_provider", "Kein passender Media-Provider konfiguriert."))
			return
		}
		if errors.Is(err, media.ErrBudgetExceeded) {
			msg := mcpclient.RedactSecrets(err.Error())
			s.fail(w, r, newError(http.StatusTooManyRequests, "budget_exceeded", msg))
			return
		}
		if errors.Is(err, media.ErrRateLimited) {
			msg := mcpclient.RedactSecrets(err.Error())
			s.fail(w, r, newError(http.StatusTooManyRequests, "rate_limited", msg))
			return
		}
		if errors.Is(err, media.ErrTimeout) || errors.Is(err, context.DeadlineExceeded) {
			msg := mcpclient.RedactSecrets(err.Error())
			s.fail(w, r, newError(http.StatusGatewayTimeout, "timeout", msg))
			return
		}
		var ie *pipeline.InputError
		if errors.As(err, &ie) {
			s.fail(w, r, ie)
			return
		}
		msg := mcpclient.RedactSecrets(err.Error())
		s.fail(w, r, newError(http.StatusBadGateway, "media_generation_failed", msg))
		return
	}

	dm.AspectRatio = aspectRatio
	dm.Prompts.AspectRatio = aspectRatio
	setPromptForKind(&dm.Prompts, cap, prompt)
	dm.Assets = replaceDraftAsset(dm.Assets, att, strings.TrimSpace(in.ReplaceAssetID), true)
	dm.Errors = filterOutMediaErrors(dm.Errors, string(cap))

	raw, err := publish.EncodeDraftMedia(dm)
	if err != nil {
		if s.assetStore != nil && att.ID != "" {
			_ = s.assetStore.Delete(context.WithoutCancel(r.Context()), att.ID)
		}
		s.fail(w, r, err)
		return
	}
	upd, err := s.draftMedia.EditDraft(r.Context(), id, review.EditInput{
		Version: in.Version,
		Media:   &raw,
		Comment: fmt.Sprintf("Medium (%s) neu generiert", cap),
	}, auth.Actor(r.Context()))
	if err != nil {
		if s.assetStore != nil && att.ID != "" {
			_ = s.assetStore.Delete(context.WithoutCancel(r.Context()), att.ID)
		}
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, upd)
}

// uploadDraftMedia handles POST /api/drafts/{id}/media/upload (multipart/form-data).
func (s *Server) uploadDraftMedia(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if s.assetStore == nil || s.draftMedia == nil {
		s.fail(w, r, errUnavailable)
		return
	}

	maxMem := int64(8 << 20)
	if s.opts.MaxUploadBytes > 0 && s.opts.MaxUploadBytes < maxMem {
		maxMem = s.opts.MaxUploadBytes
	}
	if err := r.ParseMultipartForm(maxMem); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			s.fail(w, r, err)
			return
		}
		s.fail(w, r, newError(http.StatusBadRequest, "bad_request", "Die Anfrage enthält keine gültigen Formulardaten."))
		return
	}
	if r.MultipartForm != nil {
		defer func() { _ = r.MultipartForm.RemoveAll() }()
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		if errors.Is(err, http.ErrMissingFile) {
			s.fail(w, r, invalid("file", "Wähle eine Datei zum Hochladen aus."))
			return
		}
		s.fail(w, r, newError(http.StatusBadRequest, "bad_request", "Die hochgeladene Datei konnte nicht gelesen werden."))
		return
	}
	defer file.Close()

	var reqKind media.Capability
	if k := strings.ToLower(strings.TrimSpace(r.FormValue("kind"))); k != "" {
		reqKind = media.Capability(k)
		if !media.ValidCapability(reqKind) {
			s.fail(w, r, invalid("kind", "Erlaubte Medientypen sind image, video oder audio."))
			return
		}
	}
	altText := strings.TrimSpace(r.FormValue("altText"))
	if len([]rune(altText)) > 500 {
		s.fail(w, r, invalid("altText", "Der Alt-Text darf höchstens 500 Zeichen lang sein."))
		return
	}
	aspectIn := strings.TrimSpace(r.FormValue("aspectRatio"))
	if aspectIn != "" && !pipeline.ValidAspectRatio(aspectIn) {
		s.fail(w, r, invalid("aspectRatio", "Erlaubte Seitenverhältnisse sind 9:16, 4:5, 1:1 oder 16:9."))
		return
	}
	replaceAssetID := strings.TrimSpace(r.FormValue("replaceAssetId"))

	version := 0
	if vs := strings.TrimSpace(r.FormValue("version")); vs != "" {
		v, perr := strconv.Atoi(vs)
		if perr != nil || v < 1 {
			s.fail(w, r, invalid("version", "Gib eine gültige Versionsnummer ab 1 an."))
			return
		}
		version = v
	}

	d, err := s.draftMedia.GetDraft(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := precheckDraftEditable(d, version); err != nil {
		s.fail(w, r, err)
		return
	}

	mimeHint := detectUploadMimeHint(header.Header.Get("Content-Type"), header.Filename)
	asset, err := s.assetStore.Save(r.Context(), media.SaveAssetInput{
		ProviderID: "upload",
		Kind:       reqKind,
		MimeType:   mimeHint,
		Data:       file,
	})
	if err != nil {
		switch {
		case errors.Is(err, media.ErrAssetTooLarge):
			s.fail(w, r, newError(http.StatusRequestEntityTooLarge, "too_large", "Die Datei überschreitet das Größenlimit."))
		case errors.Is(err, media.ErrUnsupportedMimeType):
			s.fail(w, r, invalid("file", "Dieser Dateityp wird nicht unterstützt."))
		default:
			s.fail(w, r, err)
		}
		return
	}

	if reqKind != "" && !strings.HasPrefix(strings.ToLower(asset.MimeType), string(reqKind)+"/") {
		_ = s.assetStore.Delete(context.WithoutCancel(r.Context()), asset.ID)
		s.fail(w, r, invalid("file", "Der Dateityp passt nicht zum angegebenen Medientyp."))
		return
	}

	dm, _ := publish.ParseDraftMedia(d.Media)
	aspectRatio := pickAspectRatio(d.Platform, aspectIn, dm.AspectRatio, dm.Prompts.AspectRatio)
	if aspectIn != "" || dm.AspectRatio == "" {
		dm.AspectRatio = aspectRatio
	}

	createdAt := asset.CreatedAt
	if createdAt.IsZero() {
		createdAt = s.now()
	}
	att := publish.MediaAttachment{
		ID:          asset.ID,
		Kind:        string(asset.Kind),
		MimeType:    asset.MimeType,
		SizeBytes:   asset.SizeBytes,
		URL:         "/api/media/assets/" + asset.ID,
		AltText:     altText,
		AspectRatio: aspectRatio,
		ProviderID:  "upload",
		Status:      publish.MediaStatusReady,
		CreatedAt:   createdAt.UTC().Format(time.RFC3339),
	}
	dm.Assets = replaceDraftAsset(dm.Assets, att, replaceAssetID, false)
	dm.Errors = filterOutMediaErrors(dm.Errors, att.Kind)

	raw, err := publish.EncodeDraftMedia(dm)
	if err != nil {
		_ = s.assetStore.Delete(context.WithoutCancel(r.Context()), asset.ID)
		s.fail(w, r, err)
		return
	}
	upd, err := s.draftMedia.EditDraft(r.Context(), id, review.EditInput{
		Version: version,
		Media:   &raw,
		Comment: "Medium hochgeladen",
	}, auth.Actor(r.Context()))
	if err != nil {
		_ = s.assetStore.Delete(context.WithoutCancel(r.Context()), asset.ID)
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, upd)
}

// deleteDraftMedia handles DELETE /api/drafts/{id}/media/{assetId}.
func (s *Server) deleteDraftMedia(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if s.draftMedia == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	assetID := strings.TrimSpace(r.PathValue("assetId"))
	if assetID == "" {
		s.fail(w, r, errNotFound)
		return
	}

	version := 0
	if vs := strings.TrimSpace(r.URL.Query().Get("version")); vs != "" {
		v, perr := strconv.Atoi(vs)
		if perr != nil || v < 1 {
			s.fail(w, r, invalid("version", "Gib eine gültige Versionsnummer ab 1 an."))
			return
		}
		version = v
	}

	d, err := s.draftMedia.GetDraft(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := precheckDraftEditable(d, version); err != nil {
		s.fail(w, r, err)
		return
	}

	dm, err := publish.ParseDraftMedia(d.Media)
	if err != nil {
		s.fail(w, r, errNotFound)
		return
	}
	filtered := make([]publish.MediaAttachment, 0, len(dm.Assets))
	removed := false
	for _, a := range dm.Assets {
		if a.ID == assetID {
			removed = true
			continue
		}
		filtered = append(filtered, a)
	}
	if !removed {
		s.fail(w, r, errNotFound)
		return
	}
	dm.Assets = filtered

	raw, err := publish.EncodeDraftMedia(dm)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	upd, err := s.draftMedia.EditDraft(r.Context(), id, review.EditInput{
		Version: version,
		Media:   &raw,
		Comment: "Medium entfernt",
	}, auth.Actor(r.Context()))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, upd)
}

func precheckDraftEditable(d *domain.PlatformDraft, expectedVersion int) error {
	if d.Status == domain.DraftPublishing || d.Status == domain.DraftPublished {
		return &review.TransitionError{Action: review.ActionEdit, From: d.Status}
	}
	if expectedVersion != 0 && expectedVersion != d.Version {
		return fmt.Errorf("%w: draft is at version %d, not %d", store.ErrVersionConflict, d.Version, expectedVersion)
	}
	return nil
}

func existingPromptForKind(p publish.MediaPrompts, cap media.Capability) string {
	switch cap {
	case media.CapabilityImage:
		return strings.TrimSpace(p.ImagePrompt)
	case media.CapabilityVideo:
		return strings.TrimSpace(p.VideoPrompt)
	case media.CapabilityAudio:
		return strings.TrimSpace(p.VoiceoverScript)
	default:
		return ""
	}
}

func setPromptForKind(p *publish.MediaPrompts, cap media.Capability, prompt string) {
	switch cap {
	case media.CapabilityImage:
		p.ImagePrompt = prompt
	case media.CapabilityVideo:
		p.VideoPrompt = prompt
	case media.CapabilityAudio:
		p.VoiceoverScript = prompt
	}
}

func pickAspectRatio(platform string, candidates ...string) string {
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if pipeline.ValidAspectRatio(c) {
			return c
		}
	}
	return pipeline.PlatformMediaSpec(platform).AspectRatio
}

func replaceDraftAsset(assets []publish.MediaAttachment, att publish.MediaAttachment, replaceID string, replaceSameKind bool) []publish.MediaAttachment {
	out := append([]publish.MediaAttachment(nil), assets...)
	if replaceID != "" {
		for i := range out {
			if out[i].ID == replaceID {
				out[i] = att
				return out
			}
		}
	}
	if replaceSameKind {
		for i := range out {
			if strings.EqualFold(out[i].Kind, att.Kind) {
				out[i] = att
				return out
			}
		}
	}
	return append(out, att)
}

func filterOutMediaErrors(errs []publish.MediaError, kind string) []publish.MediaError {
	if len(errs) == 0 {
		return nil
	}
	out := make([]publish.MediaError, 0, len(errs))
	for _, e := range errs {
		if !strings.EqualFold(e.Kind, kind) {
			out = append(out, e)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func detectUploadMimeHint(headerContentType, filename string) string {
	if ct := normalizeUploadMime(headerContentType); ct != "" && ct != "application/octet-stream" {
		return ct
	}
	if ext := filepath.Ext(strings.TrimSpace(filename)); ext != "" {
		if byExt := normalizeUploadMime(mime.TypeByExtension(ext)); byExt != "" && byExt != "application/octet-stream" {
			return byExt
		}
	}
	return ""
}

func normalizeUploadMime(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	mt, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return strings.ToLower(raw)
	}
	return strings.ToLower(mt)
}
