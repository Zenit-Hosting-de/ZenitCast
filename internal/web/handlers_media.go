package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcp"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Compile-time check that *Vault satisfies media.SecretResolver.
var _ media.SecretResolver = (*Vault)(nil)

const (
	auditActionMediaProviderKey  = "media.provider_key"
	auditActionMediaProviderTest = "media.provider.test"
	auditTargetMediaProvider     = "media_provider"
	auditActionMediaStorageTest  = "media.storage.test"
	auditActionMediaStorageCreds = "media.storage.credentials"
	auditTargetMediaStorage      = "media_storage"
	auditActionMediaPiperInstall = "media.piper.install"
	auditActionMediaVoiceover    = "media.voiceover"
	auditTargetMediaPiper        = "media_piper"
	auditTargetMediaAsset        = "media_asset"
	maxMediaSecretLen            = 8192
	maxS3AccessKeyLen            = 256
	maxS3SecretKeyLen            = 512
	maxS3SessionTokenLen         = 4096
	maxMediaProviderIDLen        = 64
	mediaProviderTestTimeout     = 30 * time.Second
	mediaLogSSEKeepalive         = 15 * time.Second
	mediaLogSSEWriteTimeout      = 5 * time.Second

	piperInstallTimeout     = 5 * time.Minute
	piperPreviewTimeout     = 45 * time.Second
	mediaVoiceoverTimeout   = 3 * time.Minute
	maxPiperVoiceIDInputLen = 120
	maxPiperPreviewRunes    = 400
	maxVoiceoverScriptRunes = 1200
	defaultPiperPreviewText = "Hallo! Das ist deine neue deutsche Stimme für Zenit Hosting Reels."

	mediaGenRatePerMin          = 20
	mediaGenBurst               = 6
	mcpProbeRatePerMin          = 10
	mcpProbeBurst               = 3
	mediaProviderTestRatePerMin = 10
	mediaProviderTestBurst      = 3
	storageProbeRatePerMin      = 10
	storageProbeBurst           = 3
	autopilotRatePerMin         = 6
	autopilotBurst              = 2
	piperInstallRatePerMin      = 3
	piperInstallBurst           = 1
	piperPreviewRatePerMin      = 10
	piperPreviewBurst           = 3
	mediaUploadMaxConcurrent    = 4
	mediaLimiterTTL             = 5 * time.Minute
	mediaLimiterMaxItems        = 4096
)

var piperVoiceIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,80}$`)

type mediaBucket struct {
	tokens float64
	last   time.Time
}

// mediaLimiter is a lightweight, thread-safe, bounded-memory per-actor token
// bucket limiter for expensive media and MCP endpoints.
type mediaLimiter struct {
	mu         sync.Mutex
	ratePerSec float64
	burst      float64
	ttl        time.Duration
	maxBuckets int
	buckets    map[string]*mediaBucket
	lastPrune  time.Time
}

func newMediaLimiter(perMin, burst int, ttl time.Duration, maxBuckets int) *mediaLimiter {
	return &mediaLimiter{
		ratePerSec: float64(perMin) / 60.0,
		burst:      float64(burst),
		ttl:        ttl,
		maxBuckets: maxBuckets,
		buckets:    make(map[string]*mediaBucket),
	}
}

func (l *mediaLimiter) allow(key string, now time.Time) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.lastPrune.IsZero() {
		l.lastPrune = now
	}
	if now.Sub(l.lastPrune) >= l.ttl || len(l.buckets) >= l.maxBuckets {
		for k, b := range l.buckets {
			if now.Sub(b.last) >= l.ttl {
				delete(l.buckets, k)
			}
		}
		l.lastPrune = now
	}

	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= l.maxBuckets {
			var oldestKey string
			var oldestTime time.Time
			for k, cand := range l.buckets {
				if oldestKey == "" || cand.last.Before(oldestTime) {
					oldestKey = k
					oldestTime = cand.last
				}
			}
			if oldestKey != "" {
				delete(l.buckets, oldestKey)
			}
		}
		b = &mediaBucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	} else if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens = min(l.burst, b.tokens+elapsed*l.ratePerSec)
		b.last = now
	}

	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	waitSec := int(math.Ceil((1 - b.tokens) / l.ratePerSec))
	if waitSec < 1 {
		waitSec = 1
	}
	return false, waitSec
}

func (s *Server) initMediaLimiters() {
	s.mediaLimitOnce.Do(func() {
		s.mediaGenLimiter = newMediaLimiter(mediaGenRatePerMin, mediaGenBurst, mediaLimiterTTL, mediaLimiterMaxItems)
		s.mediaProbeLimiter = newMediaLimiter(mcpProbeRatePerMin, mcpProbeBurst, mediaLimiterTTL, mediaLimiterMaxItems)
		s.mediaProviderTestLimiter = newMediaLimiter(mediaProviderTestRatePerMin, mediaProviderTestBurst, mediaLimiterTTL, mediaLimiterMaxItems)
		s.storageProbeLimiter = newMediaLimiter(storageProbeRatePerMin, storageProbeBurst, mediaLimiterTTL, mediaLimiterMaxItems)
		s.autopilotLimiter = newMediaLimiter(autopilotRatePerMin, autopilotBurst, mediaLimiterTTL, mediaLimiterMaxItems)
		s.mediaUploadSem = make(chan struct{}, mediaUploadMaxConcurrent)
	})
}

func (s *Server) mediaRateLimitKey(r *http.Request) string {
	if actor := strings.TrimSpace(auth.Actor(r.Context())); actor != "" && actor != "anonymous" {
		return actor
	}
	if s.opts.Auth != nil {
		if ip := strings.TrimSpace(s.opts.Auth.ClientIP(r)); ip != "" {
			return "ip:" + ip
		}
	}
	if host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr)); err == nil && host != "" {
		return "ip:" + host
	}
	if addr := strings.TrimSpace(r.RemoteAddr); addr != "" {
		return "ip:" + addr
	}
	return "anonymous"
}

func (s *Server) allowMediaRequest(w http.ResponseWriter, r *http.Request, limiter *mediaLimiter) bool {
	if s.opts.DisableMediaRateLimit {
		return true
	}
	now := time.Now().UTC()
	if s.opts.Now != nil {
		now = s.now()
	}
	if ok, retrySec := limiter.allow(s.mediaRateLimitKey(r), now); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "Zu viele Anfragen. Bitte warte einen Moment und versuche es erneut.", nil)
		return false
	}
	return true
}

func (s *Server) allowMediaGen(w http.ResponseWriter, r *http.Request) bool {
	s.initMediaLimiters()
	return s.allowMediaRequest(w, r, s.mediaGenLimiter)
}

func (s *Server) allowMCPProbe(w http.ResponseWriter, r *http.Request) bool {
	s.initMediaLimiters()
	return s.allowMediaRequest(w, r, s.mediaProbeLimiter)
}

func (s *Server) allowMediaProviderTest(w http.ResponseWriter, r *http.Request) bool {
	s.initMediaLimiters()
	return s.allowMediaRequest(w, r, s.mediaProviderTestLimiter)
}

func (s *Server) acquireMediaUploadSlot(w http.ResponseWriter) (func(), bool) {
	s.initMediaLimiters()
	select {
	case s.mediaUploadSem <- struct{}{}:
		return func() { <-s.mediaUploadSem }, true
	default:
		w.Header().Set("Retry-After", "2")
		writeErr(w, http.StatusTooManyRequests, "upload_busy", "Zu viele gleichzeitige Uploads. Bitte warte einen Moment und versuche es erneut.", nil)
		return nil, false
	}
}

func (s *Server) allowStorageProbe(w http.ResponseWriter, r *http.Request) bool {
	s.initMediaLimiters()
	return s.allowMediaRequest(w, r, s.storageProbeLimiter)
}

func (s *Server) allowAutopilotRun(w http.ResponseWriter, r *http.Request) bool {
	s.initMediaLimiters()
	return s.allowMediaRequest(w, r, s.autopilotLimiter)
}

func (s *Server) allowPiperInstall(w http.ResponseWriter, r *http.Request) bool {
	s.piperInstallLimitOnce.Do(func() {
		s.piperInstallLimiter = newMediaLimiter(piperInstallRatePerMin, piperInstallBurst, mediaLimiterTTL, mediaLimiterMaxItems)
	})
	return s.allowMediaRequest(w, r, s.piperInstallLimiter)
}

func (s *Server) allowPiperPreview(w http.ResponseWriter, r *http.Request) bool {
	s.piperPreviewLimitOnce.Do(func() {
		s.piperPreviewLimiter = newMediaLimiter(piperPreviewRatePerMin, piperPreviewBurst, mediaLimiterTTL, mediaLimiterMaxItems)
	})
	return s.allowMediaRequest(w, r, s.piperPreviewLimiter)
}

func (s *Server) piperTTSService() PiperTTSService {
	if s.opts.PiperTTS != nil {
		return s.opts.PiperTTS
	}
	if p, ok := s.opts.Media.(PiperTTSService); ok {
		return p
	}
	return nil
}

func (s *Server) requirePiperTTS(w http.ResponseWriter, r *http.Request) PiperTTSService {
	svc := s.piperTTSService()
	if svc == nil {
		s.fail(w, r, errUnavailable)
		return nil
	}
	return svc
}

func (s *Server) requireMediaStorage(w http.ResponseWriter, r *http.Request) MediaStorageService {
	if s.opts.MediaStorage == nil {
		s.fail(w, r, errUnavailable)
		return nil
	}
	return s.opts.MediaStorage
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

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

// limitBodyWithMedia allows larger multipart bodies on media upload endpoints
// while delegating all other routes to limitBody.
func (s *Server) limitBodyWithMedia(next http.Handler) http.Handler {
	defaultLimited := s.limitBody(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var limit int64
		switch {
		case isMediaUploadPath(r.Method, r.URL.Path):
			limit = s.maxMediaUploadBytes() + uploadMultipartOverhead
		case r.Method == http.MethodPost && r.URL.Path == "/api/media/style/import-images":
			limit = maxStyleImagesMultipartBytes
		default:
			defaultLimited.ServeHTTP(w, r)
			return
		}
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
	case errors.Is(err, media.ErrUnsafeMedia):
		writeErr(w, http.StatusUnprocessableEntity, "unsafe_media", "Die Mediendatei wurde aus Sicherheitsgründen abgelehnt.", nil)
	case errors.Is(err, media.ErrUnsupportedMIME):
		writeErr(w, http.StatusUnprocessableEntity, "unsupported_mime", "Dieses Medienformat wird nicht unterstützt oder passt nicht zum gewählten Typ.", nil)
	case errors.Is(err, media.ErrInvalidMedia):
		writeErr(w, http.StatusBadRequest, "invalid_media", "Die Medienanfrage ist ungültig.", nil)
	case errors.Is(err, media.ErrPathTraversal):
		writeErr(w, http.StatusBadRequest, "invalid", "Ungültiger Dateipfad.", nil)
	case errors.Is(err, mcp.ErrToolNotAllowed):
		writeErr(w, http.StatusForbidden, "tool_not_allowed", "Dieses MCP-Tool ist nicht freigegeben.", nil)
	case errors.Is(err, mcp.ErrInvalidArgs):
		writeErr(w, http.StatusBadRequest, "invalid_args", "Es fehlen erforderliche Parameter für das MCP-Tool.", nil)
	case errors.Is(err, mcp.ErrServerNotFound):
		writeErr(w, http.StatusNotFound, "not_found", "Dieser MCP-Server wurde nicht gefunden.", nil)
	case errors.Is(err, mcp.ErrServerDisabled):
		writeErr(w, http.StatusConflict, "server_disabled", "Dieser MCP-Server ist deaktiviert.", nil)
	case errors.Is(err, media.ErrFFmpegUnavailable):
		writeErr(w, http.StatusUnprocessableEntity, "ffmpeg_unavailable", "ffmpeg ist auf dem Server nicht verfügbar.", nil)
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

func (s *Server) mediaLogs(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMedia(w, r)
	if svc == nil {
		return
	}
	q := r.URL.Query()
	var draftID *uuid.UUID
	if raw := strings.TrimSpace(q.Get("draftId")); raw != "" {
		parsed, err := uuid.Parse(raw)
		if err != nil {
			s.fail(w, r, invalid("draftId", "Gib eine gültige Draft-ID ein."))
			return
		}
		draftID = &parsed
	}
	var status domain.MediaStatus
	if raw := strings.TrimSpace(q.Get("status")); raw != "" {
		st := domain.MediaStatus(raw)
		if !st.Valid() {
			s.fail(w, r, invalid("status", "Wähle queued, generating, ready oder failed."))
			return
		}
		status = st
	}
	var kind domain.MediaKind
	if raw := strings.TrimSpace(q.Get("kind")); raw != "" {
		k := domain.MediaKind(raw)
		if !k.Valid() {
			s.fail(w, r, invalid("kind", "Wähle image, video oder audio."))
			return
		}
		kind = k
	}
	limit := 30
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 100 {
			s.fail(w, r, invalid("limit", "Gib eine Zahl zwischen 1 und 100 ein."))
			return
		}
		limit = n
	}
	items := svc.RecentLogsFiltered(draftID, status, kind, limit)
	if items == nil {
		items = []domain.MediaActivityEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) mediaLogsStream(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMedia(w, r)
	if svc == nil {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusNotImplemented, "streaming_unsupported", "Streaming wird nicht unterstützt.", nil)
		return
	}
	ch, unsub := svc.SubscribeLogs(r.Context())
	if ch == nil {
		writeErr(w, http.StatusServiceUnavailable, "too_many_subscribers", "Zu viele aktive Live-Streams. Bitte versuche es gleich erneut.", nil)
		return
	}
	if unsub != nil {
		defer unsub()
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)
	writeFrame := func(frame string) bool {
		if err := rc.SetWriteDeadline(time.Now().Add(mediaLogSSEWriteTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return false
		}
		if _, err := io.WriteString(w, frame); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	if !writeFrame(": connected\n\n") {
		return
	}

	ticker := time.NewTicker(mediaLogSSEKeepalive)
	defer ticker.Stop()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case entry, ok := <-ch:
			if !ok {
				return
			}
			payload, err := json.Marshal(entry)
			if err != nil {
				continue
			}
			if !writeFrame(fmt.Sprintf("event: media_log\ndata: %s\n\n", payload)) {
				return
			}
		case <-ticker.C:
			if !writeFrame(": keepalive\n\n") {
				return
			}
		}
	}
}

func (s *Server) suggestMediaPrompt(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMedia(w, r)
	if svc == nil {
		return
	}
	if !s.allowMediaGen(w, r) {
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
	if !s.allowMediaGen(w, r) {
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
	if strings.ContainsRune(in.VoiceoverScript, '\x00') || utf8.RuneCountInString(in.VoiceoverScript) > maxVoiceoverScriptRunes {
		s.fail(w, r, invalid("voiceoverScript", "Das Voiceover-Skript ist ungültig oder zu lang (max. 1200 Zeichen)."))
		return
	}
	// Empty prompt is forwarded to svc.Generate (required for mux-only video+audio jobs).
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
	release, ok := s.acquireMediaUploadSlot(w)
	if !ok {
		return
	}
	defer release()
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
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "Die Mediendatei ist zu groß.", nil)
			return
		}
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
		if errors.Is(err, os.ErrNotExist) {
			writeErr(w, http.StatusNotFound, "not_found", "Die Mediendatei ist nicht mehr verfügbar.", nil)
			return
		}
		s.mediaFail(w, r, err)
		return
	}
	defer rs.Close()

	mime := normalizeMediaMIME(asset.MIMEType)
	if mime == "" {
		mime = "application/octet-stream"
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "private, no-cache")
	if sha := strings.TrimSpace(asset.SHA256); sha != "" {
		w.Header().Set("ETag", `"`+sha+`"`)
	}
	ext := media.ExtensionForMIME(mime)
	name := filepath.Base(asset.ID.String() + ext)
	modTime := asset.UpdatedAt
	if fi != nil && !fi.ModTime().IsZero() {
		modTime = fi.ModTime()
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
	switch strings.TrimSpace(r.PathValue("id")) {
	case "antigravity":
		writeErr(w, http.StatusBadRequest, "invalid_provider", "Antigravity (agy) nutzt die CLI-Anmeldung unter LLM statt eines API-Schlüssels.", nil)
		return
	case "piper":
		writeErr(w, http.StatusBadRequest, "invalid_provider", "Piper TTS läuft lokal ohne API-Schlüssel.", nil)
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
	switch strings.TrimSpace(r.PathValue("id")) {
	case "antigravity":
		writeErr(w, http.StatusBadRequest, "invalid_provider", "Antigravity (agy) nutzt die CLI-Anmeldung unter LLM statt eines API-Schlüssels.", nil)
		return
	case "piper":
		writeErr(w, http.StatusBadRequest, "invalid_provider", "Piper TTS läuft lokal ohne API-Schlüssel.", nil)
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

func isValidMediaProviderID(id string) bool {
	if len(id) == 0 || len(id) > maxMediaProviderIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func (s *Server) testMediaProvider(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMedia(w, r)
	if svc == nil {
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if !isValidMediaProviderID(id) {
		s.fail(w, r, invalid("id", "Ungültige Anbieter-ID."))
		return
	}
	if !s.allowMediaProviderTest(w, r) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), mediaProviderTestTimeout)
	defer cancel()
	res := svc.TestProvider(ctx, id)
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionMediaProviderTest, auditTargetMediaProvider, id,
		map[string]any{"ok": res.OK, "authMode": res.AuthMode, "latencyMs": res.LatencyMS})
	writeJSON(w, http.StatusOK, res)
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

func (s *Server) mediaProviderAccount(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMedia(w, r)
	if svc == nil {
		return
	}
	id, err := s.mediaProviderID(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), mediaProviderTestTimeout)
	defer cancel()
	info, err := svc.ProviderAccountInfo(ctx, id)
	if err != nil {
		s.mediaFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) mediaStorageStatus(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMediaStorage(w, r)
	if svc == nil {
		return
	}
	writeJSON(w, http.StatusOK, svc.StorageStatus(r.Context()))
}

func (s *Server) testMediaStorage(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMediaStorage(w, r)
	if svc == nil {
		return
	}
	if !s.allowStorageProbe(w, r) {
		return
	}
	res, err := svc.TestStorage(r.Context())
	if err != nil {
		_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionMediaStorageTest, auditTargetMediaStorage, "storage",
			map[string]any{"ok": false})
		s.mediaFail(w, r, err)
		return
	}
	targetID := strings.TrimSpace(res.Backend)
	if targetID == "" {
		targetID = "storage"
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionMediaStorageTest, auditTargetMediaStorage, targetID,
		map[string]any{"ok": res.OK, "latencyMs": res.LatencyMS})
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) putMediaStorageCredentials(w http.ResponseWriter, r *http.Request) {
	if s.requireMediaStorage(w, r) == nil {
		return
	}
	if s.vault == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	var in struct {
		AccessKeyID     string `json:"accessKeyId"`
		SecretAccessKey string `json:"secretAccessKey"`
		SessionToken    string `json:"sessionToken,omitempty"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	accessKey := strings.TrimSpace(in.AccessKeyID)
	secretKey := strings.TrimSpace(in.SecretAccessKey)
	sessionToken := strings.TrimSpace(in.SessionToken)
	if accessKey == "" || len(accessKey) > maxS3AccessKeyLen || hasControlChar(accessKey) {
		s.fail(w, r, invalid("accessKeyId", "Gib eine gültige Access Key ID ein."))
		return
	}
	if secretKey == "" || len(secretKey) > maxS3SecretKeyLen || hasControlChar(secretKey) {
		s.fail(w, r, invalid("secretAccessKey", "Gib einen gültigen Secret Access Key ein."))
		return
	}
	if sessionToken != "" && (len(sessionToken) > maxS3SessionTokenLen || hasControlChar(sessionToken)) {
		s.fail(w, r, invalid("sessionToken", "Ungültiges Session-Token."))
		return
	}
	creds := media.S3Credentials{
		AccessKeyID:     accessKey,
		SecretAccessKey: secretKey,
		SessionToken:    sessionToken,
	}
	if err := s.vault.SetMediaStorageCredentials(r.Context(), creds); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionMediaStorageCreds, auditTargetMediaStorage, "s3",
		map[string]any{"set": true, "hasSessionToken": sessionToken != ""})
	noContent(w)
}

func (s *Server) deleteMediaStorageCredentials(w http.ResponseWriter, r *http.Request) {
	if s.requireMediaStorage(w, r) == nil {
		return
	}
	if s.vault == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	if err := s.vault.DeleteMediaStorageCredentials(r.Context()); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionMediaStorageCreds, auditTargetMediaStorage, "s3",
		map[string]any{"set": false})
	noContent(w)
}

func writePrivateNoStoreJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if v == nil {
		return
	}
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) mediaPiperStatus(w http.ResponseWriter, r *http.Request) {
	svc := s.requirePiperTTS(w, r)
	if svc == nil {
		return
	}
	st := svc.PiperStatus(r.Context())
	if st.Voices == nil {
		st.Voices = []domain.PiperVoiceStatus{}
	}
	writePrivateNoStoreJSON(w, http.StatusOK, st)
}

func (s *Server) installMediaPiper(w http.ResponseWriter, r *http.Request) {
	svc := s.requirePiperTTS(w, r)
	if svc == nil {
		return
	}
	if !s.allowPiperInstall(w, r) {
		return
	}
	var in struct {
		VoiceID string `json:"voiceId"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	voiceID := strings.TrimSpace(in.VoiceID)
	if voiceID != "" && (len(voiceID) > maxPiperVoiceIDInputLen || !piperVoiceIDRe.MatchString(voiceID)) {
		s.fail(w, r, invalid("voiceId", "Ungültige Stimmen-ID."))
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), piperInstallTimeout)
	defer cancel()

	targetID := voiceID
	if targetID == "" {
		targetID = "default"
	}
	st, err := svc.InstallPiper(ctx, voiceID)
	if err != nil {
		_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionMediaPiperInstall, auditTargetMediaPiper, targetID,
			map[string]any{"voiceId": voiceID, "ok": false})
		switch {
		case errors.Is(err, store.ErrConflict):
			writeErr(w, http.StatusConflict, "conflict", "Eine Piper-Installation läuft bereits.", nil)
		case errors.Is(err, media.ErrInvalidMedia):
			writeErr(w, http.StatusBadRequest, "invalid_media", "Die gewählte Piper-Stimme ist ungültig.", nil)
		case errors.Is(err, provider.ErrInvalidResponse) && strings.Contains(strings.ToLower(err.Error()), "unknown piper voice"):
			writeErr(w, http.StatusBadRequest, "invalid_voice", "Die gewählte Piper-Stimme ist nicht im Katalog.", nil)
		case errors.Is(err, provider.ErrNotSupported):
			writeErr(w, http.StatusUnprocessableEntity, "not_supported", "Piper TTS wird auf dieser Plattform nicht unterstützt.", nil)
		case errors.Is(err, provider.ErrNotConfigured):
			writeErr(w, http.StatusUnprocessableEntity, "not_configured", "Piper TTS ist nicht konfiguriert.", nil)
		case errors.Is(err, context.DeadlineExceeded):
			writeErr(w, http.StatusGatewayTimeout, "timeout", "Die Piper-Installation hat das Zeitlimit überschritten.", nil)
		case errors.Is(err, context.Canceled) && r.Context().Err() != nil:
			// Client disconnected.
		default:
			if s.log != nil {
				s.log.Warn("piper install failed", "voiceId", voiceID, "err", publish.Redact(err.Error()))
			}
			writeErr(w, http.StatusBadGateway, "piper_install_failed", "Piper TTS oder das Sprachmodell konnte nicht heruntergeladen oder installiert werden.", nil)
		}
		return
	}
	if st.Voices == nil {
		st.Voices = []domain.PiperVoiceStatus{}
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionMediaPiperInstall, auditTargetMediaPiper, targetID,
		map[string]any{"voiceId": voiceID, "installed": st.Installed, "ok": true})
	writePrivateNoStoreJSON(w, http.StatusOK, st)
}

func (s *Server) previewMediaPiper(w http.ResponseWriter, r *http.Request) {
	svc := s.requirePiperTTS(w, r)
	if svc == nil {
		return
	}
	if !s.allowPiperPreview(w, r) {
		return
	}
	var in struct {
		Text    string `json:"text"`
		VoiceID string `json:"voiceId"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		text = defaultPiperPreviewText
	}
	if strings.ContainsRune(text, '\x00') || utf8.RuneCountInString(text) > maxPiperPreviewRunes {
		s.fail(w, r, invalid("text", "Der Vorschautext ist ungültig oder zu lang (max. 400 Zeichen)."))
		return
	}
	voiceID := strings.TrimSpace(in.VoiceID)
	if voiceID != "" && (len(voiceID) > maxPiperVoiceIDInputLen || !piperVoiceIDRe.MatchString(voiceID)) {
		s.fail(w, r, invalid("voiceId", "Ungültige Stimmen-ID."))
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), piperPreviewTimeout)
	defer cancel()

	audioBytes, mimeType, err := svc.PreviewPiperVoice(ctx, text, voiceID)
	if err != nil {
		if errors.Is(err, provider.ErrInvalidResponse) && strings.Contains(strings.ToLower(err.Error()), "unknown piper voice") {
			writeErr(w, http.StatusBadRequest, "invalid_voice", "Die gewählte Piper-Stimme ist nicht im Katalog.", nil)
			return
		}
		s.mediaFail(w, r, err)
		return
	}

	mime := normalizeMediaMIME(mimeType)
	if !isSafeAudioMIME(mime) {
		mime = "audio/wav"
	}

	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", `inline; filename="piper-preview.wav"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(audioBytes)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(audioBytes)
}

func isSafeAudioMIME(mime string) bool {
	sub, ok := strings.CutPrefix(mime, "audio/")
	if !ok || len(sub) == 0 || len(sub) > 64 {
		return false
	}
	for i := 0; i < len(sub); i++ {
		c := sub[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '.' || c == '+' || c == '_') {
			return false
		}
	}
	return true
}

func (s *Server) addMediaVoiceover(w http.ResponseWriter, r *http.Request) {
	svc := s.requirePiperTTS(w, r)
	if svc == nil {
		return
	}
	if !s.allowMediaGen(w, r) {
		return
	}
	assetID, err := uuid.Parse(strings.TrimSpace(r.PathValue("id")))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_id", "Ungültige Medien-ID.", nil)
		return
	}
	var in struct {
		Script    string `json:"script"`
		VoiceID   string `json:"voiceId"`
		Provider  string `json:"provider"`
		AudioMode string `json:"audioMode"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	script := strings.TrimSpace(in.Script)
	if strings.ContainsRune(script, '\x00') || utf8.RuneCountInString(script) > maxVoiceoverScriptRunes {
		s.fail(w, r, invalid("script", "Das Voiceover-Skript ist ungültig oder zu lang (max. 1200 Zeichen)."))
		return
	}
	voiceID := strings.TrimSpace(in.VoiceID)
	if voiceID != "" && (len(voiceID) > maxPiperVoiceIDInputLen || !piperVoiceIDRe.MatchString(voiceID)) {
		s.fail(w, r, invalid("voiceId", "Ungültige Stimmen-ID."))
		return
	}
	prov := strings.ToLower(strings.TrimSpace(in.Provider))
	if prov != "" && !isValidMediaProviderID(prov) {
		s.fail(w, r, invalid("provider", "Ungültiger Audio-Anbieter."))
		return
	}
	audioMode := strings.ToLower(strings.TrimSpace(in.AudioMode))
	switch audioMode {
	case "", "voiceover", "voiceover_bed":
	default:
		s.fail(w, r, invalid("audioMode", "Ungültiger Audiomodus (erlaubt: voiceover, voiceover_bed)."))
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), mediaVoiceoverTimeout)
	defer cancel()

	actor := auth.Actor(r.Context())
	req := media.VoiceoverRequest{
		Script:    script,
		VoiceID:   voiceID,
		Provider:  prov,
		AudioMode: audioMode,
	}
	asset, err := svc.AddVoiceoverToAsset(ctx, assetID, req, actor)
	if err != nil {
		s.mediaFail(w, r, err)
		return
	}
	targetID := asset.ID.String()
	if asset.ID == uuid.Nil {
		targetID = assetID.String()
	}
	_ = s.opts.Audit.Log(r.Context(), actor, auditActionMediaVoiceover, auditTargetMediaAsset, targetID,
		map[string]any{
			"sourceAssetId": assetID.String(),
			"provider":      prov,
			"voiceId":       voiceID,
			"hasScript":     script != "",
		})
	writeJSON(w, http.StatusCreated, asset)
}
