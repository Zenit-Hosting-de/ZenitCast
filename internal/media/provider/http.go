package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
)

const userAgent = "ZenitCast-Media/1.0"

// newGuardedClient returns an *http.Client whose transport enforces
// netguard.Check on every connected socket address. If override is non-nil
// (explicit test hook for httptest.Server), it is returned as-is (shallow
// copy only when timeout needs applying).
func newGuardedClient(timeout time.Duration, allowPrivate bool, override *http.Client) *http.Client {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	if override != nil {
		if override.Timeout > 0 {
			return override
		}
		cp := *override
		cp.Timeout = timeout
		return &cp
	}
	var tr *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok && base != nil {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	netguard.Guard(tr, dialer, func(ap netip.AddrPort) error {
		return netguard.Check(ap, !allowPrivate)
	})
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
	}
}

func validateBaseURL(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return "", ErrNotConfigured
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: invalid base url", ErrNotConfigured)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("%w: base url must use http or https with a host", ErrNotConfigured)
	}
	return trimmed, nil
}

// validateOriginBaseURL validates raw as an http(s) URL and strips trailing
// version path segments (e.g. "/v1" or "/v1beta") so callers configured with
// either origin-only or versioned base URLs never hit double "/v1/v1" paths.
func validateOriginBaseURL(raw string, suffixes ...string) (string, error) {
	base, err := validateBaseURL(raw)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("%w: invalid base url", ErrNotConfigured)
	}
	p := strings.TrimRight(u.Path, "/")
	for _, s := range suffixes {
		if strings.HasSuffix(strings.ToLower(p), strings.ToLower(s)) {
			p = strings.TrimRight(p[:len(p)-len(s)], "/")
			break
		}
	}
	u.Path = p
	u.RawPath = ""
	return strings.TrimRight(u.String(), "/"), nil
}

// readCapped reads up to limit bytes from r. If r yields more than limit bytes,
// ErrMediaTooLarge is returned.
func readCapped(r io.Reader, limit int64) ([]byte, error) {
	if limit <= 0 {
		limit = DefaultMaxResponseBytes
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: exceeded %d bytes", ErrMediaTooLarge, limit)
	}
	return data, nil
}

// detectMIME performs magic-byte sniffing for supported image, video, and audio
// formats so providers never blindly trust HTTP Content-Type headers.
func detectMIME(data []byte) string {
	n := len(data)
	if n == 0 {
		return ""
	}
	// PNG
	if n >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return "image/png"
	}
	// JPEG
	if n >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return "image/jpeg"
	}
	// GIF
	if n >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a") {
		return "image/gif"
	}
	// RIFF container: WEBP or WAVE
	if n >= 12 && string(data[0:4]) == "RIFF" {
		switch string(data[8:12]) {
		case "WEBP":
			return "image/webp"
		case "WAVE":
			return "audio/wav"
		}
	}
	// ISO BMFF (ftyp): MP4 video vs M4A/M4B/M4P audio
	if n >= 12 && string(data[4:8]) == "ftyp" {
		brand := string(data[8:12])
		switch brand {
		case "M4A ", "M4B ", "M4P ":
			return "audio/mp4"
		default:
			return "video/mp4"
		}
	}
	// WebM / EBML
	if n >= 4 && data[0] == 0x1a && data[1] == 0x45 && data[2] == 0xdf && data[3] == 0xa3 {
		head := data
		if len(head) > 64 {
			head = head[:64]
		}
		if bytes.Contains(bytes.ToLower(head), []byte("webm")) {
			return "video/webm"
		}
	}
	// Ogg
	if n >= 4 && string(data[0:4]) == "OggS" {
		return "audio/ogg"
	}
	// MP3 with ID3 tag
	if n >= 3 && string(data[0:3]) == "ID3" {
		return "audio/mpeg"
	}
	// AAC ADTS frame sync (check before generic MP3 sync because ADTS has layer=00)
	if n >= 2 && data[0] == 0xff && (data[1]&0xf6) == 0xf0 {
		return "audio/aac"
	}
	// MP3 raw MPEG audio frame sync
	if n >= 3 && data[0] == 0xff && (data[1]&0xe0) == 0xe0 {
		layer := (data[1] >> 1) & 0x03
		bitrateIdx := (data[2] >> 4) & 0x0f
		sampleIdx := (data[2] >> 2) & 0x03
		if layer != 0 && bitrateIdx != 0x0f && sampleIdx != 0x03 {
			return "audio/mpeg"
		}
	}
	return ""
}

func validateMediaBytes(data []byte, expectedKind string) (string, error) {
	if len(data) == 0 {
		return "", fmt.Errorf("%w: empty media payload", ErrInvalidResponse)
	}
	mime := detectMIME(data)
	if mime == "" {
		return "", fmt.Errorf("%w: unrecognized media format (got %s)", ErrInvalidResponse, snippetForError(data))
	}
	gotKind := KindForMIME(mime)
	if expectedKind != "" && gotKind != expectedKind {
		return "", fmt.Errorf("%w: expected %s media, detected %s (%s)", ErrInvalidResponse, expectedKind, gotKind, mime)
	}
	return mime, nil
}

func snippetForError(data []byte) string {
	s := strings.TrimSpace(string(data))
	if len(s) > 80 {
		s = s[:80] + "..."
	}
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	if s == "" {
		return "binary"
	}
	return fmt.Sprintf("%q", s)
}

var (
	reBearer       = regexp.MustCompile(`(?i)(bearer\s+)[^\s"',;}]+`)
	reHeaderSecret = regexp.MustCompile(`(?i)((?:xi-api-key|x-goog-api-key|authorization)\s*[:=]\s*)[^\s"',;}]+`)
	reQuerySecret  = regexp.MustCompile(`(?i)([?&](?:api_?key|key|token|access_token)=)[^&\s"',;}]+`)
	reSKToken      = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{12,}\b`)
	reAIzaToken    = regexp.MustCompile(`\bAIza[A-Za-z0-9_-]{12,}\b`)
)

// redact removes explicit secrets and common credential patterns from text.
func redact(s string, secrets ...string) string {
	if s == "" {
		return ""
	}
	// Replace longer secrets first so shorter substrings do not leave fragments.
	clean := make([]string, 0, len(secrets))
	seen := make(map[string]struct{}, len(secrets))
	for _, sec := range secrets {
		if sec == "" {
			continue
		}
		if _, ok := seen[sec]; ok {
			continue
		}
		seen[sec] = struct{}{}
		clean = append(clean, sec)
	}
	sort.Slice(clean, func(i, j int) bool {
		return len(clean[i]) > len(clean[j])
	})
	for _, sec := range clean {
		s = strings.ReplaceAll(s, sec, "[REDACTED]")
	}
	s = reBearer.ReplaceAllString(s, "${1}[REDACTED]")
	s = reHeaderSecret.ReplaceAllString(s, "${1}[REDACTED]")
	s = reQuerySecret.ReplaceAllString(s, "${1}[REDACTED]")
	s = reSKToken.ReplaceAllString(s, "[REDACTED]")
	s = reAIzaToken.ReplaceAllString(s, "[REDACTED]")
	return s
}

// downloadMedia fetches a remote media URL via client, enforces maxBytes, and
// validates the downloaded bytes with magic-byte MIME sniffing.
func downloadMedia(ctx context.Context, client *http.Client, rawURL string, maxBytes int64, expectedKind string, secrets ...string) ([]byte, string, error) {
	return downloadMediaWithHeaders(ctx, client, rawURL, nil, maxBytes, expectedKind, secrets...)
}

func downloadMediaWithHeaders(ctx context.Context, client *http.Client, rawURL string, headers map[string]string, maxBytes int64, expectedKind string, secrets ...string) ([]byte, string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, "", fmt.Errorf("%w: invalid media URL", ErrInvalidResponse)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", fmt.Errorf("create download request: %s", redact(err.Error(), secrets...))
	}
	req.Header.Set("User-Agent", userAgent)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, "", ctxErr
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, "", err
		}
		return nil, "", fmt.Errorf("download media: %s", redact(err.Error(), secrets...))
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, "", fmt.Errorf("%w: download returned HTTP 429", ErrRateLimited)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := readCapped(resp.Body, 4096)
		return nil, "", fmt.Errorf("%w: download returned HTTP %d: %s",
			ErrInvalidResponse, resp.StatusCode, redact(string(errBody), secrets...))
	}
	data, err := readCapped(resp.Body, maxBytes)
	if err != nil {
		return nil, "", err
	}
	mime, err := validateMediaBytes(data, expectedKind)
	if err != nil {
		return nil, "", err
	}
	return data, mime, nil
}

func doJSONRequest(ctx context.Context, client *http.Client, providerID, method, rawURL string, headers map[string]string, body any, maxBytes int64, secrets ...string) ([]byte, http.Header, error) {
	var bodyReader io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return nil, nil, newProviderError(providerID, 0, "marshal request failed: "+err.Error(), err, secrets...)
		}
		bodyReader = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bodyReader)
	if err != nil {
		return nil, nil, newProviderError(providerID, 0, err.Error(), err, secrets...)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, nil, ctxErr
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, nil, err
		}
		return nil, nil, newProviderError(providerID, 0, err.Error(), err, secrets...)
	}
	defer resp.Body.Close()

	if maxBytes <= 0 {
		maxBytes = DefaultMaxResponseBytes
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		errBody, _ := readCapped(resp.Body, 4096)
		return nil, resp.Header, newProviderError(providerID, resp.StatusCode, extractErrorMessage(errBody), ErrRateLimited, secrets...)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := readCapped(resp.Body, 8192)
		return nil, resp.Header, newProviderError(providerID, resp.StatusCode, extractErrorMessage(errBody), nil, secrets...)
	}
	data, err := readCapped(resp.Body, maxBytes)
	if err != nil {
		return nil, resp.Header, newProviderError(providerID, resp.StatusCode, err.Error(), err, secrets...)
	}
	return data, resp.Header, nil
}

func doBinaryRequest(ctx context.Context, client *http.Client, providerID, method, rawURL string, headers map[string]string, body any, maxBytes int64, secrets ...string) ([]byte, string, error) {
	var bodyReader io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return nil, "", newProviderError(providerID, 0, "marshal request failed: "+err.Error(), err, secrets...)
		}
		bodyReader = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bodyReader)
	if err != nil {
		return nil, "", newProviderError(providerID, 0, err.Error(), err, secrets...)
	}
	req.Header.Set("User-Agent", userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, "", ctxErr
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, "", err
		}
		return nil, "", newProviderError(providerID, 0, err.Error(), err, secrets...)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests {
		errBody, _ := readCapped(resp.Body, 4096)
		return nil, "", newProviderError(providerID, resp.StatusCode, extractErrorMessage(errBody), ErrRateLimited, secrets...)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := readCapped(resp.Body, 8192)
		return nil, "", newProviderError(providerID, resp.StatusCode, extractErrorMessage(errBody), nil, secrets...)
	}
	data, err := readCapped(resp.Body, maxBytes)
	if err != nil {
		return nil, "", newProviderError(providerID, resp.StatusCode, err.Error(), err, secrets...)
	}
	return data, resp.Header.Get("Content-Type"), nil
}

func extractErrorMessage(body []byte) string {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return "empty error response"
	}
	// Try common JSON error envelopes.
	var envelope struct {
		Error   any    `json:"error"`
		Message string `json:"message"`
		Detail  any    `json:"detail"`
	}
	if json.Unmarshal(body, &envelope) == nil {
		switch e := envelope.Error.(type) {
		case string:
			if e != "" {
				return e
			}
		case map[string]any:
			if m, ok := e["message"].(string); ok && m != "" {
				return m
			}
		}
		if envelope.Message != "" {
			return envelope.Message
		}
		if s, ok := envelope.Detail.(string); ok && s != "" {
			return s
		}
		if m, ok := envelope.Detail.(map[string]any); ok {
			if msg, ok := m["message"].(string); ok && msg != "" {
				return msg
			}
		}
	}
	return trimmed
}

func decodeBase64Payload(s string) ([]byte, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty base64 payload", ErrInvalidResponse)
	}
	if strings.HasPrefix(trimmed, "data:") {
		idx := strings.Index(trimmed, ",")
		if idx < 0 {
			return nil, fmt.Errorf("%w: invalid data URI", ErrInvalidResponse)
		}
		trimmed = trimmed[idx+1:]
	}
	if b, err := base64.StdEncoding.DecodeString(trimmed); err == nil {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(trimmed); err == nil {
		return b, nil
	}
	if b, err := base64.URLEncoding.DecodeString(trimmed); err == nil {
		return b, nil
	}
	return nil, fmt.Errorf("%w: invalid base64 payload", ErrInvalidResponse)
}

func resolveURL(base, maybeRelative string) string {
	trimmed := strings.TrimSpace(maybeRelative)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		return trimmed
	}
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(trimmed, "/")
}
