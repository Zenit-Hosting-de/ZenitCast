package publish

import (
	"context"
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
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
)

// HTTPOptions configures NewHTTP. Zero values select the defaults.
type HTTPOptions struct {
	Timeout       time.Duration    // whole request, default 30s
	DialTimeout   time.Duration    // default 10s
	HeaderTimeout time.Duration    // response headers, default 20s
	UserAgent     string           // default "ZenitCast"
	MaxBodyBytes  int64            // response body limit, default 1 MiB
	Now           func() time.Time // clock for Retry-After dates, default time.Now
	// Transport replaces the default transport (NewTransport). A custom
	// transport is responsible for its own address checks.
	Transport http.RoundTripper
	// AllowInternalAddresses turns off the address guard of the default
	// transport so that tests can reach httptest servers on loopback. Never
	// set it in production.
	AllowInternalAddresses bool
}

// HTTP is the shared HTTP client of all connectors: timeouts, a body size
// limit, status classification into *Error and redaction of secrets. It never
// logs. Safe for concurrent use.
type HTTP struct {
	client       *http.Client
	userAgent    string
	maxBodyBytes int64
	now          func() time.Time
}

// NewHTTP returns a client with the given options.
func NewHTTP(o HTTPOptions) *HTTP {
	if o.Timeout <= 0 {
		o.Timeout = 30 * time.Second
	}
	if o.DialTimeout <= 0 {
		o.DialTimeout = 10 * time.Second
	}
	if o.HeaderTimeout <= 0 {
		o.HeaderTimeout = 20 * time.Second
	}
	if o.UserAgent == "" {
		o.UserAgent = "ZenitCast"
	}
	if o.MaxBodyBytes <= 0 {
		o.MaxBodyBytes = 1 << 20
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	rt := o.Transport
	if rt == nil {
		rt = NewTransport(o)
	}
	return &HTTP{
		client: &http.Client{
			Timeout:   o.Timeout,
			Transport: rt,
			// Never follow redirects with credentials to other hosts; a
			// redirect from a platform API is unexpected anyway.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		userAgent:    o.UserAgent,
		maxBodyBytes: o.MaxBodyBytes,
		now:          o.Now,
	}
}

// NewTransport returns the default transport of the connectors with the
// dial and header timeouts of o (defaults 10s and 20s). Unless
// o.AllowInternalAddresses is set, every connection it opens is checked on
// the resolved socket address: loopback, link-local (including the
// 169.254.169.254 cloud metadata endpoint), unspecified, multicast and other
// cloud metadata addresses are refused, so an account URL cannot be used to
// reach the server itself or its cloud metadata. Private ranges stay allowed
// for self-hosted instances on a LAN. Connections to an HTTP proxy from the
// environment are not checked.
func NewTransport(o HTTPOptions) *http.Transport {
	if o.DialTimeout <= 0 {
		o.DialTimeout = 10 * time.Second
	}
	if o.HeaderTimeout <= 0 {
		o.HeaderTimeout = 20 * time.Second
	}
	dialer := &net.Dialer{Timeout: o.DialTimeout, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   o.DialTimeout,
		ResponseHeaderTimeout: o.HeaderTimeout,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   4,
		ForceAttemptHTTP2:     true,
	}
	if !o.AllowInternalAddresses {
		netguard.Guard(tr, dialer, checkAddr)
	}
	return tr
}

// TestingAllowInternalAddresses turns off the address guard of every
// transport from NewTransport while it is set. Only for tests (usually set in
// TestMain) that reach httptest servers on loopback; never set it in
// production code.
var TestingAllowInternalAddresses atomic.Bool

// checkAddr refuses addresses a platform API is never reachable on.
func checkAddr(ap netip.AddrPort) error {
	if TestingAllowInternalAddresses.Load() {
		return nil
	}
	return netguard.Check(ap, false)
}

// blockedAddressMessage is the UI text for a connection refused by the
// address guard.
const blockedAddressMessage = "Die Adresse des Servers ist nicht erlaubt (lokale oder interne Adresse)."

var defaultHTTP = NewHTTP(HTTPOptions{})

// DefaultHTTP returns a process-wide client with default options.
func DefaultHTTP() *HTTP { return defaultHTTP }

// Response is the successful result of Do.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// Do sends req and returns the response for 2xx statuses. When out is
// non-nil the body is JSON-decoded into it. Every other outcome is an *Error:
//   - network failures, timeouts, 408, 425, 429 and 5xx are transient; 429 and
//     503 carry RetryAfter and RetryAt from Retry-After, the rate-limit reset
//     headers of the platforms (see retryAfter) or a JSON "retry_after" field;
//   - 401/403 → CodeAuth, 404/410 → CodeNotFound, other 4xx → CodeRejected,
//     all permanent;
//   - a 2xx body that cannot be decoded → CodeInvalidResponse, permanent
//     (the request may have had an effect, so it must not be repeated).
//
// secrets are additional strings (tokens, webhook URLs) redacted from every
// error message; the request URL and Authorization header are always redacted.
func (h *HTTP) Do(req *http.Request, out any, secrets ...string) (*Response, error) {
	return h.DoStatus(req, func(code int) bool { return code >= 200 && code < 300 }, out, secrets...)
}

// DoStatus is like Do, but treats every status for which accept(status) is
// true as a successful response (e.g. HTTP 308 Resume Incomplete during
// resumable uploads). out is JSON-decoded only on 2xx responses when non-nil.
func (h *HTTP) DoStatus(req *http.Request, accept func(status int) bool, out any, secrets ...string) (*Response, error) {
	secrets = append(secrets, req.URL.String(), req.URL.Path, req.URL.RawQuery, req.Header.Get("Authorization"))
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", h.userAgent)
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json")
	}
	host := req.URL.Host

	resp, err := h.client.Do(req)
	if err != nil {
		return nil, networkError(req.Context(), host, err, secrets)
	}
	defer resp.Body.Close()
	okStatus := accept != nil && accept(resp.StatusCode)
	body, err := io.ReadAll(io.LimitReader(resp.Body, h.maxBodyBytes))
	if err != nil {
		if okStatus {
			return nil, Permanent(CodeInvalidResponse,
				fmt.Sprintf("Antwort von %s konnte nicht gelesen werden.", host), redactErr(err, secrets))
		}
		body = nil
	}

	if okStatus {
		r := &Response{Status: resp.StatusCode, Header: resp.Header, Body: body}
		if out != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if err := json.Unmarshal(body, out); err != nil {
				return r, Permanent(CodeInvalidResponse,
					fmt.Sprintf("Antwort von %s ist kein gültiges JSON.", host), nil)
			}
		}
		return r, nil
	}
	return nil, h.statusError(host, resp.StatusCode, resp.Header, body, secrets)
}

// Download streams a 2xx response body into dst up to maxBytes (0 selects
// h.maxBodyBytes), preserving the client's transport guards (netguard),
// redirect policy, timeouts and secret redaction. If the response exceeds
// maxBytes, it returns a permanent CodeInvalidContent error instead of
// silently truncating the payload.
func (h *HTTP) Download(req *http.Request, dst io.Writer, maxBytes int64, secrets ...string) (int64, *Response, error) {
	secrets = append(secrets, req.URL.String(), req.URL.Path, req.URL.RawQuery, req.Header.Get("Authorization"))
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", h.userAgent)
	}
	if maxBytes <= 0 {
		maxBytes = h.maxBodyBytes
	}
	host := req.URL.Host

	resp, err := h.client.Do(req)
	if err != nil {
		return 0, nil, networkError(req.Context(), host, err, secrets)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, h.maxBodyBytes))
		return 0, nil, h.statusError(host, resp.StatusCode, resp.Header, body, secrets)
	}
	if resp.ContentLength > maxBytes {
		return 0, nil, Permanent(CodeInvalidContent,
			fmt.Sprintf("Die Mediendatei von %s überschreitet die maximal erlaubte Größe.", host), nil)
	}
	limit := maxBytes
	if limit < math.MaxInt64 {
		limit++
	}
	dw := &downloadWriter{w: dst}
	n, err := io.Copy(dw, io.LimitReader(resp.Body, limit))
	if err != nil {
		if dw.err != nil {
			return 0, nil, Transient(CodeServer,
				"Die heruntergeladene Mediendatei konnte nicht gespeichert werden.", redactErr(dw.err, secrets))
		}
		var ne net.Error
		if req.Context().Err() != nil || errors.As(err, &ne) || errors.Is(err, io.ErrUnexpectedEOF) {
			return 0, nil, networkError(req.Context(), host, err, secrets)
		}
		return 0, nil, Permanent(CodeInvalidResponse,
			fmt.Sprintf("Antwort von %s konnte nicht gelesen werden.", host), redactErr(err, secrets))
	}
	if n > maxBytes {
		return 0, nil, Permanent(CodeInvalidContent,
			fmt.Sprintf("Die Mediendatei von %s überschreitet die maximal erlaubte Größe.", host), nil)
	}
	return n, &Response{Status: resp.StatusCode, Header: resp.Header}, nil
}

type downloadWriter struct {
	w   io.Writer
	err error
}

func (d *downloadWriter) Write(p []byte) (int, error) {
	n, err := d.w.Write(p)
	if err != nil {
		d.err = err
	}
	return n, err
}

func networkError(ctx context.Context, host string, err error, secrets []string) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err // drop the URL, it may contain a webhook token
	}
	if errors.Is(err, netguard.ErrBlocked) {
		return Permanent(CodeInvalidAccount, blockedAddressMessage, nil)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return Transient(CodeNetwork, fmt.Sprintf("Anfrage an %s abgebrochen.", host), ctxErr)
	}
	msg := fmt.Sprintf("Verbindung zu %s fehlgeschlagen.", host)
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		msg = fmt.Sprintf("Zeitüberschreitung bei der Anfrage an %s.", host)
	}
	return Transient(CodeNetwork, msg, redactErr(err, secrets))
}

func (h *HTTP) statusError(host string, status int, hdr http.Header, body []byte, secrets []string) *Error {
	detail := Redact(platformMessage(body), secrets...)
	e := &Error{Status: status}
	switch {
	case status == http.StatusTooManyRequests:
		e.Kind, e.Code = KindTransient, CodeRateLimit
		e.Message = fmt.Sprintf("%s: Rate-Limit erreicht (HTTP 429)", host)
		e.RetryAfter = h.retryAfter(hdr, body)
	case status >= 500 || status == http.StatusRequestTimeout || status == http.StatusTooEarly:
		e.Kind, e.Code = KindTransient, CodeServer
		e.Message = fmt.Sprintf("%s: Serverfehler (HTTP %d)", host, status)
		if status == http.StatusServiceUnavailable {
			// Platforms send their rate-limit window headers on every
			// response; with quota left, the window reset says nothing
			// about when the server recovers.
			if quotaLeft(hdr) {
				e.RetryAfter = h.retryAfter(http.Header{"Retry-After": hdr.Values("Retry-After")}, nil)
			} else {
				e.RetryAfter = h.retryAfter(hdr, body)
			}
		}
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		e.Kind, e.Code = KindPermanent, CodeAuth
		e.Message = fmt.Sprintf("%s: Zugriff verweigert (HTTP %d)", host, status)
	case status == http.StatusNotFound || status == http.StatusGone:
		e.Kind, e.Code = KindPermanent, CodeNotFound
		e.Message = fmt.Sprintf("%s: nicht gefunden (HTTP %d)", host, status)
	default:
		e.Kind, e.Code = KindPermanent, CodeRejected
		e.Message = fmt.Sprintf("%s: Anfrage abgelehnt (HTTP %d)", host, status)
	}
	if e.RetryAfter > 0 {
		e.RetryAt = h.now().Add(e.RetryAfter)
	}
	if detail != "" {
		e.Message += ": " + detail
	}
	if !strings.HasSuffix(e.Message, ".") {
		e.Message += "."
	}
	if e.Code == CodeAuth {
		e.Message += " Verbinde das Konto neu."
	}
	return e
}

// maxRetryWait bounds every wait derived from response headers or bodies so
// a bogus value (a reset far in the future, a misread timestamp) cannot park
// a publication for months.
const maxRetryWait = 7 * 24 * time.Hour

// epochThreshold separates Unix timestamps from deltas in reset headers:
// values above it (2001-09-09) are absolute times, smaller ones are seconds
// from now.
const epochThreshold = 1e9

// retryAfter evaluates, in order:
//   - Retry-After: seconds or HTTP date (RFC 9110);
//   - X-RateLimit-Reset-After: seconds (Discord);
//   - RateLimit-Reset: seconds (IETF draft) or Unix seconds;
//   - RateLimit: the structured IETF field ("limit=100, remaining=0, t=30" or
//     "reset=30");
//   - X-RateLimit-Reset: ISO 8601 (Mastodon), Unix seconds or seconds;
//   - X-Rate-Limit-Reset: Unix seconds (X), or seconds;
//   - a JSON body field "retry_after" in seconds (Discord).
//
// Numeric reset values above epochThreshold are Unix timestamps (or Unix
// milliseconds above 1e12), smaller ones are deltas in seconds.
func (h *HTTP) retryAfter(hdr http.Header, body []byte) time.Duration {
	now := h.now()
	d := func() time.Duration {
		if v := strings.TrimSpace(hdr.Get("Retry-After")); v != "" {
			if d, ok := parseSeconds(v); ok {
				return d
			}
			if t, err := http.ParseTime(v); err == nil {
				return clampPositive(t.Sub(now))
			}
		}
		if d, ok := parseSeconds(hdr.Get("X-RateLimit-Reset-After")); ok {
			return d
		}
		if d, ok := parseReset(hdr.Get("RateLimit-Reset"), now); ok {
			return d
		}
		if d, ok := parseRateLimitField(hdr.Get("RateLimit")); ok {
			return d
		}
		if v := strings.TrimSpace(hdr.Get("X-RateLimit-Reset")); v != "" {
			if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
				return clampPositive(t.Sub(now))
			}
			if d, ok := parseReset(v, now); ok {
				return d
			}
		}
		if d, ok := parseReset(hdr.Get("X-Rate-Limit-Reset"), now); ok {
			return d
		}
		var b struct {
			RetryAfter *float64 `json:"retry_after"`
		}
		if json.Unmarshal(body, &b) == nil && b.RetryAfter != nil && *b.RetryAfter > 0 && *b.RetryAfter < 1e7 {
			return time.Duration(*b.RetryAfter * float64(time.Second))
		}
		return 0
	}()
	return min(d, maxRetryWait)
}

// quotaLeft reports whether a rate-limit remaining header (RateLimit-Remaining,
// X-RateLimit-Remaining, X-Rate-Limit-Remaining or the remaining/r parameter
// of the structured RateLimit field) says requests are left in the window.
func quotaLeft(hdr http.Header) bool {
	for _, k := range []string{"RateLimit-Remaining", "X-RateLimit-Remaining", "X-Rate-Limit-Remaining"} {
		if n, err := strconv.ParseFloat(strings.TrimSpace(hdr.Get(k)), 64); err == nil && n > 0 {
			return true
		}
	}
	for _, part := range strings.FieldsFunc(hdr.Get("RateLimit"), func(r rune) bool { return r == ',' || r == ';' }) {
		k, val, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "remaining", "r":
			if n, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil && n > 0 {
				return true
			}
		}
	}
	return false
}

// parseReset reads a numeric rate-limit reset value: a Unix timestamp in
// seconds (or milliseconds) when it exceeds epochThreshold, otherwise a delta
// in seconds.
func parseReset(v string, now time.Time) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0 || math.IsInf(f, 0) || math.IsNaN(f) {
		return 0, false
	}
	switch {
	case f > 1e12: // Unix milliseconds
		return clampPositive(time.UnixMilli(int64(f)).Sub(now)), true
	case f > epochThreshold:
		sec, frac := math.Modf(f)
		return clampPositive(time.Unix(int64(sec), int64(frac*1e9)).Sub(now)), true
	default:
		return time.Duration(f * float64(time.Second)), true
	}
}

// parseRateLimitField reads the reset delta from the structured IETF
// "RateLimit" header. Draft 07 and earlier use "reset=<seconds>", later drafts
// a policy item with a "t=<seconds>" parameter, e.g.
// `"default";r=0;t=30`. Only deltas are accepted.
func parseRateLimitField(v string) (time.Duration, bool) {
	if strings.TrimSpace(v) == "" {
		return 0, false
	}
	for _, part := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ';' }) {
		k, val, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "reset", "t":
			if d, ok := parseSeconds(val); ok {
				return d, true
			}
		}
	}
	return 0, false
}

func parseSeconds(v string) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0 || f > 1e7 {
		return 0, false
	}
	return time.Duration(f * float64(time.Second)), true
}

func clampPositive(d time.Duration) time.Duration {
	if d < 0 {
		return 0
	}
	return d
}

// platformMessage extracts a short error message from common JSON error
// bodies ({"error": …}, {"message": …}, {"error_description": …}) or returns
// a truncated plain-text body.
func platformMessage(body []byte) string {
	body = []byte(strings.TrimSpace(string(body)))
	if len(body) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(body, &m) == nil {
		for _, k := range []string{"error_description", "error", "message", "detail"} {
			if s, ok := m[k].(string); ok && s != "" {
				return truncate(s, 300)
			}
		}
		return ""
	}
	if body[0] == '<' { // HTML error page, not useful
		return ""
	}
	return truncate(string(body), 300)
}

func truncate(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// Redacted replaces secrets in messages.
const Redacted = "[REDACTED]"

var (
	webhookPathRe = regexp.MustCompile(`/api/webhooks/[0-9]+/[A-Za-z0-9_.\-]+`)
	bearerRe      = regexp.MustCompile(`(?i)\b(bearer|token)\s+[A-Za-z0-9_.~+/=\-]{8,}`)
	queryTokenRe  = regexp.MustCompile(`(?i)\b(access_token|client_secret|code|token)=[^&\s"]+`)
)

// Redact removes the given secrets (strings of at least 6 characters) and
// well-known secret patterns (Discord webhook paths, bearer tokens, token
// query parameters) from s.
func Redact(s string, secrets ...string) string {
	if s == "" {
		return s
	}
	for _, sec := range secrets {
		if len(sec) >= 6 {
			s = strings.ReplaceAll(s, sec, Redacted)
		}
	}
	s = webhookPathRe.ReplaceAllString(s, "/api/webhooks/"+Redacted)
	s = bearerRe.ReplaceAllString(s, "$1 "+Redacted)
	s = queryTokenRe.ReplaceAllString(s, "$1="+Redacted)
	return s
}

// RedactURL returns only scheme and host of raw, suitable for logs and UI
// ("https://discord.com/…"). Invalid URLs yield Redacted.
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return Redacted
	}
	s := u.Scheme + "://" + u.Host
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
		s += "/…"
	}
	return s
}

type redactedError struct{ msg string }

func (e redactedError) Error() string { return e.msg }

func redactErr(err error, secrets []string) error {
	if err == nil {
		return nil
	}
	return redactedError{msg: Redact(err.Error(), secrets...)}
}
