package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/source"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

const (
	// ScopeSourceWebhook stores the shared HMAC secret used to authenticate
	// push notifications sent to POST /api/webhooks/source-sync.
	ScopeSourceWebhook      = "source.webhook"
	sourceWebhookSecretName = "secret"

	maxWebhookBodyBytes      = 64 << 10 // 64 KiB
	webhookReplayWindow      = 5 * time.Minute
	webhookIdempotencyTTL    = 24 * time.Hour
	webhookRatePerMin        = 60
	webhookBurst             = 20
	webhookPollTimeout       = 2 * time.Minute
	minWebhookSecretLen      = 16
	maxWebhookSecretLen      = 4096
	maxIdempotencyKeyLen     = 256
	maxWebhookEventRunes     = 128
	maxWebhookSourceURLLen   = 2048
	auditActionWebhookSecret = "source.webhook.secret"
	auditTargetWebhookSource = "source_webhook"
)

type sourceSyncWebhookPayload struct {
	Event     string `json:"event"`
	SourceID  string `json:"sourceId"`
	SourceURL string `json:"sourceUrl"`
	Timestamp string `json:"timestamp"`
}

var reCanonicalUnixTS = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)

func (s *Server) webhookClientIP(r *http.Request) string {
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
	return "ip:unknown"
}

func (s *Server) allowWebhookRequest(w http.ResponseWriter, r *http.Request) bool {
	s.webhookLimitOnce.Do(func() {
		s.webhookLimiter = newMediaLimiter(webhookRatePerMin, webhookBurst, mediaLimiterTTL, mediaLimiterMaxItems)
	})
	now := time.Now().UTC()
	if s.opts.Now != nil {
		now = s.now()
	}
	if ok, retrySec := s.webhookLimiter.allow(s.webhookClientIP(r), now); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "Zu viele Anfragen. Bitte warte einen Moment und versuche es erneut.", nil)
		return false
	}
	return true
}

func (s *Server) sourceWebhookSecret(ctx context.Context) (string, error) {
	if s.vault == nil || s.vault.st == nil {
		return "", store.ErrNotFound
	}
	raw, err := s.vault.GetSecret(ctx, ScopeSourceWebhook, sourceWebhookSecretName)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(raw)), nil
}

func verifyWebhookSignature(secret, timestamp string, body []byte, signatureHeader string) bool {
	if secret == "" || timestamp == "" {
		return false
	}
	sigHex, ok := strings.CutPrefix(strings.TrimSpace(signatureHeader), "sha256=")
	if !ok || len(sigHex) != sha256.Size*2 {
		return false
	}
	gotMAC, err := hex.DecodeString(sigHex)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	expectedMAC := mac.Sum(nil)
	return hmac.Equal(gotMAC, expectedMAC)
}

func webhookIdempotencyRedisKey(prefix, idemKey string) string {
	sum := sha256.Sum256([]byte(idemKey))
	return prefix + "webhook:idem:" + hex.EncodeToString(sum[:])
}

func normalizeWebhookMatchURL(raw string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(raw)), "/")
}

func parseWebhookTimestamp(tsRaw string, now time.Time) (code, msg string, ok bool) {
	tsRaw = strings.TrimSpace(tsRaw)
	if !reCanonicalUnixTS.MatchString(tsRaw) {
		return "invalid_timestamp", "Fehlender oder ungültiger X-ZenitCast-Timestamp Header.", false
	}
	tsUnix, err := strconv.ParseInt(tsRaw, 10, 64)
	if err != nil || tsUnix <= 0 {
		return "invalid_timestamp", "Fehlender oder ungültiger X-ZenitCast-Timestamp Header.", false
	}
	tsTime := time.Unix(tsUnix, 0).UTC()
	if tsTime.Before(now.Add(-webhookReplayWindow)) || tsTime.After(now.Add(webhookReplayWindow)) {
		return "expired_timestamp", "Der Zeitstempel liegt außerhalb des zulässigen Zeitfensters.", false
	}
	return "", "", true
}

func (s *Server) sourceSyncWebhook(w http.ResponseWriter, r *http.Request) {
	if !s.allowWebhookRequest(w, r) {
		return
	}

	secret, err := s.sourceWebhookSecret(r.Context())
	if errors.Is(err, store.ErrNotFound) || (err == nil && secret == "") {
		writeErr(w, http.StatusServiceUnavailable, "not_configured", "Das Webhook-Secret ist nicht konfiguriert.", nil)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxWebhookBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "Die Webhook-Anfrage ist zu groß (max. 64 KiB).", nil)
			return
		}
		writeErr(w, http.StatusBadRequest, "invalid_body", "Der Anfrageinhalt konnte nicht gelesen werden.", nil)
		return
	}

	tsRaw := strings.TrimSpace(r.Header.Get("X-ZenitCast-Timestamp"))
	if code, msg, ok := parseWebhookTimestamp(tsRaw, s.now()); !ok {
		writeErr(w, http.StatusUnauthorized, code, msg, nil)
		return
	}

	sigHeader := r.Header.Get("X-ZenitCast-Signature")
	if !verifyWebhookSignature(secret, tsRaw, body, sigHeader) {
		writeErr(w, http.StatusUnauthorized, "invalid_signature", "Die Webhook-Signatur ist ungültig.", nil)
		return
	}

	idemKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if idemKey == "" || len(idemKey) > maxIdempotencyKeyLen || hasControlChar(idemKey) {
		writeErr(w, http.StatusBadRequest, "missing_idempotency_key", "Ein gültiger Idempotency-Key Header ist erforderlich.", nil)
		return
	}

	var payload sourceSyncWebhookPayload
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &payload); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid_json", "Ungültiger JSON-Inhalt.", nil)
			return
		}
		payload.Event = strings.TrimSpace(payload.Event)
		payload.SourceID = strings.TrimSpace(payload.SourceID)
		payload.SourceURL = strings.TrimSpace(payload.SourceURL)
		if utf8.RuneCountInString(payload.Event) > maxWebhookEventRunes || hasControlChar(payload.Event) {
			writeErr(w, http.StatusBadRequest, "invalid_event", "Ungültiger Event-Name.", nil)
			return
		}
		if len(payload.SourceURL) > maxWebhookSourceURLLen || hasControlChar(payload.SourceURL) {
			writeErr(w, http.StatusBadRequest, "invalid_source_url", "Ungültige Quell-URL.", nil)
			return
		}
	}

	var targetID uuid.UUID
	if payload.SourceID != "" {
		parsed, perr := uuid.Parse(payload.SourceID)
		if perr != nil {
			writeErr(w, http.StatusBadRequest, "invalid_source_id", "Ungültige Quell-ID.", nil)
			return
		}
		targetID = parsed
	}

	if s.opts.Poller == nil {
		writeErr(w, http.StatusServiceUnavailable, "unavailable", "Der Quellen-Poller ist derzeit nicht verfügbar.", nil)
		return
	}

	idemRedisKey := webhookIdempotencyRedisKey(s.opts.Prefix, idemKey)
	ok, err := s.opts.Redis.SetNX(r.Context(), idemRedisKey, "1", webhookIdempotencyTTL).Result()
	if err != nil {
		s.log.Warn("webhook idempotency check failed", "err", err)
		writeErr(w, http.StatusServiceUnavailable, "unavailable", "Idempotenzprüfung derzeit nicht verfügbar.", nil)
		return
	}
	if !ok {
		writeJSON(w, http.StatusAccepted, map[string]any{"status": "duplicate"})
		return
	}

	sources, err := s.st.ListSources(r.Context())
	if err != nil {
		delCtx, delCancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = s.opts.Redis.Del(delCtx, idemRedisKey).Err()
		delCancel()
		s.fail(w, r, err)
		return
	}

	matchURL := normalizeWebhookMatchURL(payload.SourceURL)
	var matchedIDs []uuid.UUID
	for _, src := range sources {
		if !src.Enabled || src.Type != source.TypeContext {
			continue
		}
		if targetID != uuid.Nil {
			if src.ID == targetID {
				matchedIDs = append(matchedIDs, src.ID)
				break
			}
			continue
		}
		if matchURL != "" {
			var cfg struct {
				URL string `json:"url"`
			}
			_ = json.Unmarshal(src.Config, &cfg)
			if normalizeWebhookMatchURL(cfg.URL) != matchURL {
				continue
			}
		}
		matchedIDs = append(matchedIDs, src.ID)
	}

	if len(matchedIDs) > 0 {
		s.enqueueWebhookPolls(matchedIDs, payload.Event)
	}

	writeJSON(w, http.StatusAccepted, map[string]any{
		"status":    "accepted",
		"event":     payload.Event,
		"triggered": len(matchedIDs),
	})
}

func (s *Server) enqueueWebhookPolls(ids []uuid.UUID, event string) {
	s.bgMu.Lock()
	if s.bgClosed {
		s.bgMu.Unlock()
		return
	}
	s.bg.Add(1)
	s.bgMu.Unlock()

	go func() {
		defer s.bg.Done()
		backoffs := []time.Duration{5 * time.Second, 10 * time.Second, 15 * time.Second}
		for _, id := range ids {
			if s.bgCtx.Err() != nil {
				return
			}
			var (
				n   int
				err error
			)
			for attempt := 0; attempt <= len(backoffs); attempt++ {
				pctx, cancel := context.WithTimeout(s.bgCtx, webhookPollTimeout)
				n, err = s.opts.Poller.PollNow(pctx, id)
				cancel()
				if !errors.Is(err, source.ErrPollInProgress) || attempt == len(backoffs) || s.bgCtx.Err() != nil {
					break
				}
				select {
				case <-s.bgCtx.Done():
					return
				case <-time.After(backoffs[attempt]):
				}
			}
			if err != nil && s.bgCtx.Err() == nil {
				s.log.Warn("webhook source poll failed", "source_id", id, "event", event, "err", err)
				continue
			}
			s.log.Info("webhook source poll finished", "source_id", id, "event", event, "new_items", n)
		}
	}()
}

func (s *Server) sourceSyncWebhookStatus(w http.ResponseWriter, r *http.Request) {
	secret, err := s.sourceWebhookSecret(r.Context())
	configured := false
	if err == nil && secret != "" {
		configured = true
	} else if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.fail(w, r, err)
		return
	}

	sourcesCount := 0
	if list, lerr := s.st.ListSources(r.Context()); lerr == nil {
		for _, src := range list {
			if src.Enabled && src.Type == source.TypeContext {
				sourcesCount++
			}
		}
	}

	webhookURL := ""
	if base := strings.TrimRight(strings.TrimSpace(s.opts.PublicURL), "/"); base != "" {
		webhookURL = base + "/api/webhooks/source-sync"
	}

	resp := map[string]any{
		"configured":   configured,
		"sourcesCount": sourcesCount,
	}
	if webhookURL != "" {
		resp["webhookUrl"] = webhookURL
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) putSourceSyncWebhookSecret(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Secret string `json:"secret"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	secret := strings.TrimSpace(in.Secret)
	if len(secret) < minWebhookSecretLen || len(secret) > maxWebhookSecretLen || hasControlChar(secret) {
		s.fail(w, r, invalid("secret", "Das Webhook-Secret muss zwischen 16 und 4096 Zeichen lang sein."))
		return
	}
	if err := s.vault.PutSecret(r.Context(), ScopeSourceWebhook, sourceWebhookSecretName, []byte(secret)); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionWebhookSecret, auditTargetWebhookSource, sourceWebhookSecretName,
		map[string]any{"set": true})
	noContent(w)
}

func (s *Server) deleteSourceSyncWebhookSecret(w http.ResponseWriter, r *http.Request) {
	if err := s.vault.DeleteSecret(r.Context(), ScopeSourceWebhook, sourceWebhookSecretName); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionWebhookSecret, auditTargetWebhookSource, sourceWebhookSecretName,
		map[string]any{"set": false})
	noContent(w)
}
