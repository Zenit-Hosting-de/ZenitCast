package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
)

const (
	userAgent         = "ZenitCast-Media/1.0"
	maxHTTPRetries    = 2
	maxRetryAfterWait = 10 * time.Second
)

var retryBaseBackoff = 250 * time.Millisecond

func isRetryableStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func isIdempotentMethod(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodPut, http.MethodDelete:
		return true
	default:
		return false
	}
}

func parseRetryAfter(h string) (time.Duration, bool) {
	s := strings.TrimSpace(h)
	if s == "" {
		return 0, false
	}
	secs, err := strconv.ParseInt(s, 10, 64)
	if err != nil || secs < 0 {
		return 0, false
	}
	maxSecs := int64(maxRetryAfterWait / time.Second)
	if secs > maxSecs {
		return maxRetryAfterWait, true
	}
	return time.Duration(secs) * time.Second, true
}

func retryDelay(attempt int, retryAfter string) time.Duration {
	if d, ok := parseRetryAfter(retryAfter); ok {
		return d
	}
	d := retryBaseBackoff << attempt
	if d <= 0 || d > maxRetryAfterWait {
		return maxRetryAfterWait
	}
	return d
}

// doWithRetry executes req via client with bounded retries (maxHTTPRetries) on
// transient HTTP 429/502/503/504 responses when retryable is true and the body
// is absent or rewindable via req.GetBody. Backoff honors numeric Retry-After
// headers (capped at maxRetryAfterWait) and aborts promptly on ctx.Done().
// On exhausted retries the final response is returned so callers preserve
// status codes, ErrRateLimited wrapping, and secret redaction.
func doWithRetry(ctx context.Context, client *http.Client, req *http.Request, retryable bool) (*http.Response, error) {
	canReplay := req.Body == nil || req.Body == http.NoBody || req.GetBody != nil
	getBody := req.GetBody
	cur := req
	for attempt := 0; ; attempt++ {
		resp, err := client.Do(cur)
		if err != nil {
			return nil, err
		}
		if !retryable || !canReplay || !isRetryableStatus(resp.StatusCode) || attempt >= maxHTTPRetries {
			return resp, nil
		}
		wait := retryDelay(attempt, resp.Header.Get("Retry-After"))
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()

		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		} else if err := ctx.Err(); err != nil {
			return nil, err
		}

		next := req.Clone(ctx)
		if getBody != nil {
			body, gErr := getBody()
			if gErr != nil {
				return nil, gErr
			}
			next.Body = body
			next.GetBody = getBody
		}
		cur = next
	}
}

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
		tr = netguard.CloneTransport(base)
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
		Transport:     tr,
		Timeout:       timeout,
		CheckRedirect: crossOriginRedirectGuard(nil, allowPrivate),
	}
}

var defaultSensitiveHeaders = []string{
	"Authorization",
	"Proxy-Authorization",
	"Cookie",
	"xi-api-key",
	"x-goog-api-key",
	"x-api-key",
	"x-goog-user-project",
}

func sameOrigin(baseURL, targetURL string) bool {
	bu, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || bu.Scheme == "" || bu.Host == "" {
		return false
	}
	tu, err := url.Parse(strings.TrimSpace(targetURL))
	if err != nil || tu.Scheme == "" || tu.Host == "" {
		return false
	}
	return strings.EqualFold(bu.Scheme, tu.Scheme) && strings.EqualFold(bu.Host, tu.Host)
}

func crossOriginRedirectGuard(extraHeaders []string, rejectCrossOrigin bool) func(req *http.Request, via []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if len(via) == 0 || via[0].URL == nil || req.URL == nil {
			return nil
		}
		if !sameOrigin(via[0].URL.String(), req.URL.String()) {
			if rejectCrossOrigin {
				return fmt.Errorf("%w: cross-origin redirect rejected when allowPrivate is enabled", ErrInvalidResponse)
			}
			for _, h := range defaultSensitiveHeaders {
				req.Header.Del(h)
			}
			for _, h := range extraHeaders {
				if trimmed := strings.TrimSpace(h); trimmed != "" {
					req.Header.Del(trimmed)
				}
			}
		}
		return nil
	}
}

func withExtraRedirectStrip(client *http.Client, extraHeaders ...string) *http.Client {
	if client == nil || len(extraHeaders) == 0 {
		return client
	}
	cp := *client
	prev := client.CheckRedirect
	guard := crossOriginRedirectGuard(extraHeaders, false)
	cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := guard(req, via); err != nil {
			return err
		}
		if prev != nil {
			return prev(req, via)
		}
		return nil
	}
	return &cp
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
	if u.User != nil {
		return "", fmt.Errorf("%w: base url must not contain embedded credentials", ErrNotConfigured)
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
	reHeaderSecret = regexp.MustCompile(`(?i)((?:xi-api-key|x-goog-api-key|x-api-key|proxy-authorization|authorization)\s*[:=]\s*(?:(?:basic|bearer|digest|token)\s+)?)[^\s"',;}]+`)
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
		for _, candidate := range []string{sec, url.QueryEscape(sec), url.PathEscape(sec)} {
			if candidate == "" {
				continue
			}
			if _, ok := seen[candidate]; ok {
				continue
			}
			seen[candidate] = struct{}{}
			clean = append(clean, candidate)
		}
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
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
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
	resp, err := doWithRetry(ctx, client, req, true)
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
		return nil, "", newProviderError("", resp.StatusCode, "download returned HTTP 429", ErrRateLimited, secrets...)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := readCapped(resp.Body, 4096)
		msg := fmt.Sprintf("download returned HTTP %d: %s", resp.StatusCode, redact(string(errBody), secrets...))
		return nil, "", newProviderError("", resp.StatusCode, msg, ErrInvalidResponse, secrets...)
	}
	data, err := readCapped(resp.Body, maxBytes)
	if err != nil {
		return nil, "", err
	}
	mime, err := validateMediaBytes(data, expectedKind)
	if err != nil {
		return nil, "", &wrappedRedactedError{msg: redact(err.Error(), secrets...), err: err}
	}
	return data, mime, nil
}

func wrapDownloadError(providerID string, err error, secrets ...string) error {
	var pe *ProviderError
	if errors.As(err, &pe) && pe.StatusCode > 0 {
		return newProviderError(providerID, pe.StatusCode, pe.Message, pe.Err, secrets...)
	}
	return newProviderError(providerID, 0, err.Error(), err, secrets...)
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
	resp, err := doWithRetry(ctx, client, req, isIdempotentMethod(method))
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
	resp, err := doWithRetry(ctx, client, req, isIdempotentMethod(method))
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

// enrichOutput populates missing MIME/extension, pixel dimensions (PNG, JPEG,
// GIF, WebP), duration (WAV, MP4), and a concise non-dollar CostHint on out.
// Existing non-zero fields supplied by the provider are preserved.
func enrichOutput(out *Output) {
	if out == nil {
		return
	}
	if len(out.Data) > 0 {
		if out.MIMEType == "" {
			out.MIMEType = detectMIME(out.Data)
		}
		if out.Extension == "" && out.MIMEType != "" {
			out.Extension = ExtensionForMIME(out.MIMEType)
		}
		if out.Kind == KindImage && (out.Width <= 0 || out.Height <= 0) {
			if w, h := extractImageDimensions(out.Data); w > 0 && h > 0 {
				out.Width = w
				out.Height = h
			}
		}
		if (out.Kind == KindAudio || out.Kind == KindVideo) && out.DurationMS <= 0 {
			if d := extractMediaDurationMS(out.Data); d > 0 {
				out.DurationMS = d
			}
		}
	}
	if out.CostHint == "" && out.Provider != "" {
		switch {
		case out.Provider == "stub":
			out.CostHint = "stub:free"
		case out.Model != "":
			out.CostHint = out.Provider + ":" + out.Model
		case out.Kind != "":
			out.CostHint = out.Provider + ":" + out.Kind
		default:
			out.CostHint = out.Provider
		}
	}
}

// extractImageDimensions extracts pixel width and height from PNG, JPEG, GIF,
// or WebP headers without external dependencies. Returns (0, 0) on truncated
// or malformed inputs.
func extractImageDimensions(data []byte) (int, int) {
	n := len(data)
	// PNG (IHDR)
	if n >= 24 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		if string(data[12:16]) != "IHDR" {
			return 0, 0
		}
		chunkLen := binary.BigEndian.Uint32(data[8:12])
		if chunkLen < 13 {
			return 0, 0
		}
		w := binary.BigEndian.Uint32(data[16:20])
		h := binary.BigEndian.Uint32(data[20:24])
		if w == 0 || h == 0 || w > math.MaxInt32 || h > math.MaxInt32 {
			return 0, 0
		}
		return int(w), int(h)
	}
	// GIF (logical screen descriptor)
	if n >= 10 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a") {
		w := int(binary.LittleEndian.Uint16(data[6:8]))
		h := int(binary.LittleEndian.Uint16(data[8:10]))
		if w > 0 && h > 0 {
			return w, h
		}
		return 0, 0
	}
	// JPEG (SOF0/SOF1/SOF2/SOF3)
	if n >= 4 && data[0] == 0xff && data[1] == 0xd8 {
		return extractJPEGDimensions(data)
	}
	// WebP (VP8 / VP8L / VP8X)
	if n >= 20 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return extractWebPDimensions(data)
	}
	return 0, 0
}

func extractJPEGDimensions(data []byte) (int, int) {
	n := len(data)
	pos := 2
	for pos < n {
		if data[pos] != 0xff {
			return 0, 0
		}
		for pos < n && data[pos] == 0xff {
			pos++
		}
		if pos >= n {
			return 0, 0
		}
		marker := data[pos]
		pos++
		switch {
		case marker == 0x00, marker == 0xd9, marker == 0xda:
			return 0, 0
		case marker == 0x01 || (marker >= 0xd0 && marker <= 0xd7):
			continue
		}
		if pos+2 > n {
			return 0, 0
		}
		segLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
		if segLen < 2 || segLen > n-pos {
			return 0, 0
		}
		if marker == 0xc0 || marker == 0xc1 || marker == 0xc2 || marker == 0xc3 {
			if segLen < 7 {
				return 0, 0
			}
			h := int(binary.BigEndian.Uint16(data[pos+3 : pos+5]))
			w := int(binary.BigEndian.Uint16(data[pos+5 : pos+7]))
			if w > 0 && h > 0 {
				return w, h
			}
			return 0, 0
		}
		pos += segLen
	}
	return 0, 0
}

func extractWebPDimensions(data []byte) (int, int) {
	n := len(data)
	for pos := 12; pos+8 <= n; {
		fourCC := string(data[pos : pos+4])
		chunkSize := uint64(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		payloadStart := pos + 8
		avail := uint64(n - payloadStart)
		switch fourCC {
		case "VP8X":
			if chunkSize < 10 || avail < 10 {
				return 0, 0
			}
			p := data[payloadStart : payloadStart+10]
			w := 1 + (int(p[4]) | int(p[5])<<8 | int(p[6])<<16)
			h := 1 + (int(p[7]) | int(p[8])<<8 | int(p[9])<<16)
			if w > 0 && h > 0 {
				return w, h
			}
			return 0, 0
		case "VP8L":
			if chunkSize < 5 || avail < 5 {
				return 0, 0
			}
			p := data[payloadStart : payloadStart+5]
			if p[0] != 0x2f {
				return 0, 0
			}
			bits := binary.LittleEndian.Uint32(p[1:5])
			w := int(bits&0x3fff) + 1
			h := int((bits>>14)&0x3fff) + 1
			if w > 0 && h > 0 {
				return w, h
			}
			return 0, 0
		case "VP8 ":
			if chunkSize < 10 || avail < 10 {
				return 0, 0
			}
			p := data[payloadStart : payloadStart+10]
			// Key frames have bit 0 cleared and start code 0x9d 0x01 0x2a.
			if p[0]&0x01 != 0 || p[3] != 0x9d || p[4] != 0x01 || p[5] != 0x2a {
				return 0, 0
			}
			w := int(binary.LittleEndian.Uint16(p[6:8]) & 0x3fff)
			h := int(binary.LittleEndian.Uint16(p[8:10]) & 0x3fff)
			if w > 0 && h > 0 {
				return w, h
			}
			return 0, 0
		}
		step := 8 + chunkSize + (chunkSize & 1)
		if step > uint64(n-pos) {
			return 0, 0
		}
		pos += int(step)
	}
	return 0, 0
}

// extractMediaDurationMS extracts duration in milliseconds from WAV (fmt+data
// byte rate) or MP4 (moov/mvhd v0 and v1). Returns 0 on unsupported, truncated,
// or malformed inputs.
func extractMediaDurationMS(data []byte) int64 {
	n := len(data)
	if n >= 12 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WAVE" {
		return extractWAVDurationMS(data)
	}
	if n >= 12 && string(data[4:8]) == "ftyp" {
		return extractMP4DurationMS(data)
	}
	return 0
}

func extractWAVDurationMS(data []byte) int64 {
	n := len(data)
	var byteRate uint64
	var dataSize uint64
	var haveData bool
	for pos := 12; pos+8 <= n; {
		id := string(data[pos : pos+4])
		size := uint64(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		payloadStart := pos + 8
		avail := uint64(n - payloadStart)
		switch id {
		case "fmt ":
			if size >= 16 && avail >= 16 {
				byteRate = uint64(binary.LittleEndian.Uint32(data[payloadStart+8 : payloadStart+12]))
			}
		case "data":
			if size <= avail {
				dataSize = size
				haveData = true
			}
		}
		step := 8 + size + (size & 1)
		if step > uint64(n-pos) {
			break
		}
		pos += int(step)
	}
	if byteRate == 0 || !haveData || dataSize == 0 {
		return 0
	}
	ms := (dataSize/byteRate)*1000 + ((dataSize%byteRate)*1000)/byteRate
	if ms > math.MaxInt64 {
		return 0
	}
	return int64(ms)
}

func extractMP4DurationMS(data []byte) int64 {
	moov, ok := findMP4Box(data, "moov")
	if !ok {
		return 0
	}
	mvhd, ok := findMP4Box(moov, "mvhd")
	if !ok || len(mvhd) < 20 {
		return 0
	}
	var timescale uint64
	var duration uint64
	switch mvhd[0] {
	case 0:
		timescale = uint64(binary.BigEndian.Uint32(mvhd[12:16]))
		duration = uint64(binary.BigEndian.Uint32(mvhd[16:20]))
		if duration == 0xffffffff {
			return 0
		}
	case 1:
		if len(mvhd) < 32 {
			return 0
		}
		timescale = uint64(binary.BigEndian.Uint32(mvhd[20:24]))
		duration = binary.BigEndian.Uint64(mvhd[24:32])
		if duration == 0xffffffffffffffff {
			return 0
		}
	default:
		return 0
	}
	if timescale == 0 || duration == 0 {
		return 0
	}
	q := duration / timescale
	r := duration % timescale
	const maxSec = uint64(math.MaxInt64) / 1000
	if q > maxSec {
		return 0
	}
	whole := q * 1000
	frac := (r * 1000) / timescale
	if frac > uint64(math.MaxInt64)-whole {
		return 0
	}
	return int64(whole + frac)
}

func findMP4Box(data []byte, target string) ([]byte, bool) {
	n := len(data)
	for pos := 0; pos+8 <= n; {
		size := uint64(binary.BigEndian.Uint32(data[pos : pos+4]))
		boxType := string(data[pos+4 : pos+8])
		headerSize := uint64(8)
		switch size {
		case 1:
			if pos+16 > n {
				return nil, false
			}
			size = binary.BigEndian.Uint64(data[pos+8 : pos+16])
			headerSize = 16
		case 0:
			size = uint64(n - pos)
		}
		if size < headerSize || size > uint64(n-pos) {
			return nil, false
		}
		if boxType == target {
			return data[pos+int(headerSize) : pos+int(size)], true
		}
		pos += int(size)
	}
	return nil, false
}
