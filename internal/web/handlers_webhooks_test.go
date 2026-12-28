package web

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/source"
)

func signWebhookBody(secret, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestVerifyWebhookSignature(t *testing.T) {
	body := []byte(`{"event":"changelog.published","sourceUrl":"https://zenit-hosting.de/api/zenitcast/context.json"}`)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	secret := "super-secret-webhook-key-12345"
	validSig := signWebhookBody(secret, ts, body)

	if !verifyWebhookSignature(secret, ts, body, validSig) {
		t.Fatal("expected valid signature to pass")
	}
	if verifyWebhookSignature(secret, ts, append(bytes.Clone(body), ' '), validSig) {
		t.Fatal("tampered body must fail verification")
	}
	if verifyWebhookSignature(secret, strconv.FormatInt(time.Now().Unix()+1, 10), body, validSig) {
		t.Fatal("tampered timestamp must fail verification")
	}
	if verifyWebhookSignature("wrong-secret-key-99999", ts, body, validSig) {
		t.Fatal("wrong secret must fail verification")
	}
	if verifyWebhookSignature(secret, ts, body, strings.TrimPrefix(validSig, "sha256=")) {
		t.Fatal("signature missing sha256= prefix must fail")
	}
	if verifyWebhookSignature("", ts, body, validSig) {
		t.Fatal("empty secret must fail closed")
	}
}

func TestWebhookIdempotencyRedisKey(t *testing.T) {
	k1 := webhookIdempotencyRedisKey("zc:", "evt-123")
	k2 := webhookIdempotencyRedisKey("zc:", "evt-123")
	k3 := webhookIdempotencyRedisKey("zc:", "evt-456")
	if k1 != k2 || k1 == k3 {
		t.Fatalf("unexpected idempotency keys: k1=%q k2=%q k3=%q", k1, k2, k3)
	}
	if !strings.HasPrefix(k1, "zc:webhook:idem:") {
		t.Fatalf("unexpected prefix on key %q", k1)
	}
}

func TestParseWebhookTimestamp(t *testing.T) {
	now := time.Date(2026, 12, 28, 22, 0, 0, 0, time.UTC)
	cases := []struct {
		name     string
		raw      string
		wantOK   bool
		wantCode string
	}{
		{"valid exact", strconv.FormatInt(now.Unix(), 10), true, ""},
		{"valid minus 5m", strconv.FormatInt(now.Add(-5*time.Minute).Unix(), 10), true, ""},
		{"valid plus 5m", strconv.FormatInt(now.Add(5*time.Minute).Unix(), 10), true, ""},
		{"expired past", strconv.FormatInt(now.Add(-5*time.Minute-time.Second).Unix(), 10), false, "expired_timestamp"},
		{"expired future", strconv.FormatInt(now.Add(5*time.Minute+time.Second).Unix(), 10), false, "expired_timestamp"},
		{"max int64 overflow", "9223372036854775807", false, "expired_timestamp"},
		{"leading plus rejected", "+" + strconv.FormatInt(now.Unix(), 10), false, "invalid_timestamp"},
		{"leading zero rejected", "0" + strconv.FormatInt(now.Unix(), 10), false, "invalid_timestamp"},
		{"negative rejected", "-100", false, "invalid_timestamp"},
		{"empty rejected", "", false, "invalid_timestamp"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, _, ok := parseWebhookTimestamp(tc.raw, now)
			if ok != tc.wantOK || code != tc.wantCode {
				t.Fatalf("parseWebhookTimestamp(%q) = (ok=%v, code=%q), want (ok=%v, code=%q)", tc.raw, ok, code, tc.wantOK, tc.wantCode)
			}
		})
	}
}

func TestWebhookRateLimitIndependentOfDisableMediaRateLimit(t *testing.T) {
	now := time.Date(2026, 12, 28, 22, 0, 0, 0, time.UTC)
	s := &Server{
		opts: Options{
			DisableMediaRateLimit: true,
			Now:                   func() time.Time { return now },
		},
	}
	allowed := 0
	denied := 0
	for i := 0; i < webhookBurst+5; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/webhooks/source-sync", nil)
		req.RemoteAddr = "203.0.113.10:12345"
		w := httptest.NewRecorder()
		if s.allowWebhookRequest(w, req) {
			allowed++
		} else if w.Code == http.StatusTooManyRequests {
			denied++
		}
	}
	if allowed != webhookBurst || denied != 5 {
		t.Fatalf("expected %d allowed and 5 denied despite DisableMediaRateLimit=true, got allowed=%d denied=%d", webhookBurst, allowed, denied)
	}
}

func TestSourceSyncWebhookEndpoints(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	poller, err := source.NewPoller(source.PollerOptions{
		Store:  e.st,
		Redis:  e.srv.opts.Redis,
		Prefix: e.srv.opts.Prefix,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.srv.opts.Poller = poller

	// Create an enabled context source and an unrelated RSS source.
	ctxSrc := &domain.Source{
		Type:         source.TypeContext,
		Name:         "Zenit Context",
		Config:       json.RawMessage(`{"url":"https://zenit-hosting.de/api/zenitcast/context.json"}`),
		Enabled:      true,
		PollInterval: 30 * time.Minute,
	}
	if err := e.st.CreateSource(ctx, ctxSrc); err != nil {
		t.Fatal(err)
	}
	rssSrc := &domain.Source{
		Type:         source.TypeRSS,
		Name:         "Other RSS",
		Config:       json.RawMessage(`{"url":"https://example.org/rss.xml"}`),
		Enabled:      true,
		PollInterval: 30 * time.Minute,
	}
	if err := e.st.CreateSource(ctx, rssSrc); err != nil {
		t.Fatal(err)
	}

	postWebhook := func(body []byte, ts, sig, idemKey string) (int, []byte) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, e.ts.URL+"/api/webhooks/source-sync", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if ts != "" {
			req.Header.Set("X-ZenitCast-Timestamp", ts)
		}
		if sig != "" {
			req.Header.Set("X-ZenitCast-Signature", sig)
		}
		if idemKey != "" {
			req.Header.Set("Idempotency-Key", idemKey)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return resp.StatusCode, buf.Bytes()
	}

	// 1. Fail-closed when secret is unset.
	c, raw, _ := e.req("GET", "/api/webhooks/source-sync/status", nil, false)
	if c != http.StatusOK || !strings.Contains(string(raw), `"configured":false`) {
		t.Fatalf("status before secret: %d %s", c, raw)
	}
	nowTS := strconv.FormatInt(time.Now().Unix(), 10)
	body := []byte(`{"event":"changelog.published","sourceUrl":"https://zenit-hosting.de/api/zenitcast/context.json"}`)
	if code, resp := postWebhook(body, nowTS, signWebhookBody("unused", nowTS, body), "idem-unset"); code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when webhook secret unset, got %d %s", code, resp)
	}

	// 2. Short secret rejected; valid secret stored without leaking plaintext.
	if code, raw, _ := e.req("PUT", "/api/webhooks/source-sync/secret", map[string]string{"secret": "short"}, true); code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for short secret, got %d %s", code, raw)
	}
	const secret = "whsec_zenitcast_test_secret_1234567890"
	if code, raw, _ := e.req("PUT", "/api/webhooks/source-sync/secret", map[string]string{"secret": secret}, true); code != http.StatusNoContent {
		t.Fatalf("PUT secret: %d %s", code, raw)
	}
	c, raw, _ = e.req("GET", "/api/webhooks/source-sync/status", nil, false)
	if c != http.StatusOK || !strings.Contains(string(raw), `"configured":true`) || strings.Contains(string(raw), secret) {
		t.Fatalf("status after secret (must not leak): %d %s", c, raw)
	}

	// 3. Replay protection (>5 min old and >5 min future).
	oldTS := strconv.FormatInt(time.Now().Add(-6*time.Minute).Unix(), 10)
	if code, resp := postWebhook(body, oldTS, signWebhookBody(secret, oldTS, body), "idem-old"); code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for stale timestamp, got %d %s", code, resp)
	}
	futureTS := strconv.FormatInt(time.Now().Add(6*time.Minute).Unix(), 10)
	if code, resp := postWebhook(body, futureTS, signWebhookBody(secret, futureTS, body), "idem-future"); code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for future timestamp, got %d %s", code, resp)
	}

	// 4. Invalid signature rejected.
	if code, resp := postWebhook(body, nowTS, signWebhookBody("wrong-secret-0123456789", nowTS, body), "idem-badsig"); code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for invalid signature, got %d %s", code, resp)
	}

	// 5. Oversized body (> 64 KiB) rejected with 413.
	bigBody := bytes.Repeat([]byte("a"), maxWebhookBodyBytes+10)
	if code, resp := postWebhook(bigBody, nowTS, signWebhookBody(secret, nowTS, bigBody), "idem-big"); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized webhook body, got %d %s", code, resp)
	}

	// 6. Missing Idempotency-Key rejected with 400.
	if code, resp := postWebhook(body, nowTS, signWebhookBody(secret, nowTS, body), ""); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing Idempotency-Key, got %d %s", code, resp)
	}

	// 7. Valid signed request accepted (no CSRF required) and triggers only the matching context source.
	sig := signWebhookBody(secret, nowTS, body)
	code, resp := postWebhook(body, nowTS, sig, "idem-ok-1")
	if code != http.StatusAccepted {
		t.Fatalf("expected 202 for valid webhook, got %d %s", code, resp)
	}
	var accepted struct {
		Status    string `json:"status"`
		Event     string `json:"event"`
		Triggered int    `json:"triggered"`
	}
	if err := json.Unmarshal(resp, &accepted); err != nil {
		t.Fatal(err)
	}
	if accepted.Status != "accepted" || accepted.Event != "changelog.published" || accepted.Triggered != 1 {
		t.Fatalf("unexpected accepted response: %+v", accepted)
	}

	// 8. Duplicate Idempotency-Key returns 202 {"status":"duplicate"}.
	code, resp = postWebhook(body, nowTS, sig, "idem-ok-1")
	if code != http.StatusAccepted || !strings.Contains(string(resp), `"status":"duplicate"`) {
		t.Fatalf("expected 202 duplicate, got %d %s", code, resp)
	}

	// 9. Explicit sourceId targeting works for the matching context source and ignores RSS.
	targetBody, _ := json.Marshal(map[string]string{"event": "promo.updated", "sourceId": ctxSrc.ID.String()})
	code, resp = postWebhook(targetBody, nowTS, signWebhookBody(secret, nowTS, targetBody), "idem-by-id")
	if code != http.StatusAccepted || !strings.Contains(string(resp), `"triggered":1`) {
		t.Fatalf("expected triggered:1 by sourceId, got %d %s", code, resp)
	}
	rssBody, _ := json.Marshal(map[string]string{"event": "promo.updated", "sourceId": rssSrc.ID.String()})
	code, resp = postWebhook(rssBody, nowTS, signWebhookBody(secret, nowTS, rssBody), "idem-rss-id")
	if code != http.StatusAccepted || !strings.Contains(string(resp), `"triggered":0`) {
		t.Fatalf("expected triggered:0 for non-context sourceId, got %d %s", code, resp)
	}
	_ = uuid.Nil

	// 10. Deleting secret returns server to fail-closed 503.
	if code, raw, _ := e.req("DELETE", "/api/webhooks/source-sync/secret", nil, true); code != http.StatusNoContent {
		t.Fatalf("DELETE secret: %d %s", code, raw)
	}
	if code, resp := postWebhook(body, nowTS, sig, "idem-after-del"); code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 after secret delete, got %d %s", code, resp)
	}
}
