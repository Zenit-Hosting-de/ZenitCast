package meta

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// graphError is the error envelope of the Graph API:
// {"error":{"message":…,"type":…,"code":…,"error_subcode":…,"is_transient":…}}.
type graphError struct {
	Message      string `json:"message"`
	Type         string `json:"type"`
	Code         int    `json:"code"`
	Subcode      int    `json:"error_subcode"`
	IsTransient  bool   `json:"is_transient"`
	ErrorUserMsg string `json:"error_user_msg"`
}

// Graph API error codes that need a classification different from the HTTP
// status Meta sends (mostly 400 for everything).
const (
	codeUnknown           = 1
	codeService           = 2
	codeAppRateLimit      = 4
	codePermission        = 10
	codeUserRateLimit     = 17
	codeParam             = 100
	codeSessionKey        = 102
	codeObjectMissing     = 33 // error_subcode with code 100
	codePageRateLimit     = 32
	codeAccessToken       = 190
	codeCustomRateLimit   = 613
	codeAliasNotFound     = 803
	codeTooManyCalls      = 341
	codeBUCRateLimitFirst = 80001
	codeBUCRateLimitLast  = 80014
)

// statusFor maps a Graph API error to the HTTP status whose classification
// in publish.HTTP matches it: rate limits → 429, invalid tokens → 401,
// missing permissions → 403, unknown objects → 404, transient platform
// errors → 503. Everything else keeps its original status.
func statusFor(e graphError, orig int) int {
	switch {
	case e.Code == codeAppRateLimit || e.Code == codeUserRateLimit || e.Code == codePageRateLimit ||
		e.Code == codeCustomRateLimit || e.Code == codeTooManyCalls ||
		(e.Code >= codeBUCRateLimitFirst && e.Code <= codeBUCRateLimitLast):
		return http.StatusTooManyRequests
	case e.Code == codeAccessToken || e.Code == codeSessionKey:
		return http.StatusUnauthorized
	case e.Code == codePermission || (e.Code >= 200 && e.Code <= 299):
		return http.StatusForbidden
	case e.Code == codeAliasNotFound ||
		(e.Code == codeParam && (e.Subcode == codeObjectMissing ||
			(e.Subcode == 0 && strings.Contains(strings.ToLower(e.Message), "does not exist")))):
		return http.StatusNotFound
	case e.IsTransient || e.Code == codeUnknown || e.Code == codeService:
		return http.StatusServiceUnavailable
	}
	return orig
}

// graphTransport rewrites Graph API error responses before publish.HTTP
// classifies them: the status is set according to the Graph error code
// (statusFor), a Retry-After header is derived from the business use case
// usage headers for rate limits, and the body is reduced to
// {"error":"message (#code)"} so the shared client shows Meta's message.
type graphTransport struct {
	base http.RoundTripper
}

func (t graphTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil || resp == nil || resp.StatusCode < 400 {
		return resp, err
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		setUsageRetryAfter(resp)
	}
	if resp.Body == nil {
		return resp, nil
	}
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if rerr != nil {
		// Drop partial error bytes so truncated secrets cannot leak.
		resp.Body = http.NoBody
		resp.ContentLength = 0
		if resp.Header != nil {
			resp.Header.Del("Content-Length")
		}
		return resp, nil
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	var env struct {
		Error *graphError `json:"error"`
	}
	if json.Unmarshal(body, &env) != nil || env.Error == nil {
		if jsonSecretRe.Match(body) || metaTokenRe.Match(body) {
			redacted := []byte(redactMetaText(string(body)))
			resp.Body = io.NopCloser(bytes.NewReader(redacted))
			resp.ContentLength = int64(len(redacted))
			if resp.Header != nil {
				resp.Header.Del("Content-Length")
			}
		}
		return resp, nil
	}
	ge := *env.Error
	status := statusFor(ge, resp.StatusCode)
	if status != resp.StatusCode {
		resp.StatusCode = status
		resp.Status = fmt.Sprintf("%d %s", status, http.StatusText(status))
	}
	if status == http.StatusTooManyRequests {
		setUsageRetryAfter(resp)
	}
	msg := ge.ErrorUserMsg
	if msg == "" {
		msg = ge.Message
	}
	if msg == "" {
		msg = "Graph-API-Fehler"
	}
	msg = redactMetaText(msg)
	if ge.Code != 0 {
		msg = fmt.Sprintf("%s (#%d)", msg, ge.Code)
	}
	nb, _ := json.Marshal(map[string]string{"error": msg})
	resp.Body = io.NopCloser(bytes.NewReader(nb))
	resp.ContentLength = int64(len(nb))
	if resp.Header != nil {
		resp.Header.Del("Content-Length")
	}
	return resp, nil
}

func setUsageRetryAfter(resp *http.Response) {
	if resp.Header == nil {
		return
	}
	ra := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if ra != "" && ra != "0" {
		return
	}
	if d := usageRetryAfter(resp.Header); d > 0 {
		resp.Header.Set("Retry-After", strconv.FormatInt(int64(math.Ceil(d.Seconds())), 10))
	}
}

// usageRetryAfter reads estimated_time_to_regain_access (minutes) from the
// X-Business-Use-Case-Usage header, or the Page/App usage headers when they
// carry it, and returns the longest wait.
func usageRetryAfter(h http.Header) time.Duration {
	var maxMin float64
	if v := h.Get("X-Business-Use-Case-Usage"); v != "" {
		var buc map[string][]struct {
			Minutes float64 `json:"estimated_time_to_regain_access"`
		}
		if json.Unmarshal([]byte(v), &buc) == nil {
			for _, entries := range buc {
				for _, e := range entries {
					maxMin = math.Max(maxMin, e.Minutes)
				}
			}
		}
	}
	for _, name := range []string{"X-Page-Usage", "X-App-Usage", "X-Ad-Account-Usage"} {
		var u struct {
			Minutes float64 `json:"estimated_time_to_regain_access"`
		}
		if v := h.Get(name); v != "" && json.Unmarshal([]byte(v), &u) == nil {
			maxMin = math.Max(maxMin, u.Minutes)
		}
	}
	if math.IsNaN(maxMin) || math.IsInf(maxMin, 0) || maxMin <= 0 || maxMin > 24*60 {
		return 0
	}
	return time.Duration(maxMin * float64(time.Minute))
}

var (
	jsonSecretRe      = regexp.MustCompile(`(?i)"(access_token|pageAccessToken|client_secret|appsecret_proof|fb_exchange_token|refresh_token|id_token)"\s*:\s*"(?:\\.|[^"\\])*(?:"|$)`)
	metaTokenRe       = regexp.MustCompile(`\bEAA[A-Za-z0-9_-]{20,}\b`)
	quoteEscaper      = strings.NewReplacer("\\", "\\\\", `"`, `\"`, "\r", "", "\n", "")
	headerLineCleaner = strings.NewReplacer("\r", "", "\n", "")
)

// redactMetaText removes JSON-encoded Meta credentials and Graph API token
// prefixes (EAA...) that publish.Redact's query/bearer patterns do not cover.
func redactMetaText(s string) string {
	if s == "" {
		return s
	}
	s = jsonSecretRe.ReplaceAllString(s, `"$1":"`+publish.Redacted+`"`)
	s = metaTokenRe.ReplaceAllString(s, publish.Redacted)
	return s
}

// newHTTP builds the connector's publish.HTTP with graphTransport in front
// of o.Transport (or a transport with publish's default timeouts).
func newHTTP(o publish.HTTPOptions) *publish.HTTP {
	base := o.Transport
	if base == nil {
		base = publish.NewTransport(o)
	}
	o.Transport = graphTransport{base: base}
	return publish.NewHTTP(o)
}

// appSecretProof is hex(HMAC-SHA256(appSecret, accessToken)), sent as
// appsecret_proof with every token-authenticated call when the app secret
// is known (required when "Require App Secret" is enabled for the app).
func appSecretProof(appSecret, token string) string {
	m := hmac.New(sha256.New, []byte(appSecret))
	m.Write([]byte(token))
	return hex.EncodeToString(m.Sum(nil))
}

// graphCall is one Graph API request. Tokens travel in the Authorization
// header, never in the URL.
type graphCall struct {
	method string
	path   string // e.g. "/123/feed", without version
	params url.Values
	token  string
	proof  string
	redact []string // extra secrets to redact from errors (never sent)
}

func callSecrets(gc graphCall, extra []string) []string {
	raw := make([]string, 0, len(extra)+len(gc.redact)+2)
	raw = append(raw, extra...)
	raw = append(raw, gc.redact...)
	raw = append(raw, gc.token, gc.proof)
	out := make([]string, 0, len(raw)*2)
	for _, s := range raw {
		if s == "" {
			continue
		}
		out = append(out, s)
		if enc := url.QueryEscape(s); enc != s {
			out = append(out, enc)
		}
	}
	return out
}

func (c *Connector) do(ctx context.Context, gc graphCall, out any, secrets ...string) (*publish.Response, error) {
	params := url.Values{}
	for k, v := range gc.params {
		params[k] = v
	}
	if gc.proof != "" {
		params.Set("appsecret_proof", gc.proof)
	}
	endpoint := c.graphBase + "/" + c.version + gc.path
	var body io.Reader
	if gc.method == http.MethodGet {
		if len(params) > 0 {
			endpoint += "?" + params.Encode()
		}
	} else {
		body = strings.NewReader(params.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, gc.method, endpoint, body)
	if err != nil {
		return nil, publish.Permanent(publish.CodeInvalidAccount, "Anfrage konnte nicht erstellt werden.", nil)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if gc.token != "" {
		req.Header.Set("Authorization", "Bearer "+gc.token)
	}
	return c.http.Do(req, out, callSecrets(gc, secrets)...)
}

// doMultipart sends a multipart/form-data POST request to the Graph API with a
// single file field ("source").
func (c *Connector) doMultipart(ctx context.Context, gc graphCall, field, filename, contentType string, data []byte, out any, secrets ...string) (*publish.Response, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, vals := range gc.params {
		for _, v := range vals {
			if err := mw.WriteField(k, v); err != nil {
				return nil, publish.Permanent(publish.CodeInvalidContent, "Medienanfrage konnte nicht vorbereitet werden.", err)
			}
		}
	}
	if gc.proof != "" {
		if err := mw.WriteField("appsecret_proof", gc.proof); err != nil {
			return nil, publish.Permanent(publish.CodeInvalidContent, "Medienanfrage konnte nicht vorbereitet werden.", err)
		}
	}
	fh := make(textproto.MIMEHeader)
	fh.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, quoteEscaper.Replace(field), quoteEscaper.Replace(filename)))
	fh.Set("Content-Type", strings.TrimSpace(headerLineCleaner.Replace(contentType)))
	part, err := mw.CreatePart(fh)
	if err != nil {
		return nil, publish.Permanent(publish.CodeInvalidContent, "Medienanhang konnte nicht vorbereitet werden.", err)
	}
	if _, err := part.Write(data); err != nil {
		return nil, publish.Permanent(publish.CodeInvalidContent, "Medienanhang konnte nicht vorbereitet werden.", err)
	}
	if err := mw.Close(); err != nil {
		return nil, publish.Permanent(publish.CodeInvalidContent, "Multipart-Anfrage konnte nicht abgeschlossen werden.", err)
	}
	endpoint := c.graphBase + "/" + c.version + gc.path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &buf)
	if err != nil {
		return nil, publish.Permanent(publish.CodeInvalidAccount, "Anfrage konnte nicht erstellt werden.", nil)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if gc.token != "" {
		req.Header.Set("Authorization", "Bearer "+gc.token)
	}
	return c.http.Do(req, out, callSecrets(gc, secrets)...)
}
