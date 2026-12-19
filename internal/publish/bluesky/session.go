package bluesky

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// Authentication kinds stored in Credentials.AuthType.
const (
	// AuthTypeAppPassword sessions are created with handle + app password
	// (com.atproto.server.createSession) and renewed with refreshSession.
	AuthTypeAppPassword = "app-password"
	// AuthTypeOAuth is reserved for AT Protocol OAuth (DPoP-bound tokens).
	// Accounts with this type are rejected until it is implemented.
	AuthTypeOAuth = "oauth"
)

// refreshMargin renews an access token this long before it expires.
const refreshMargin = time.Minute

// authState is the live session of one account.
type authState struct {
	base   string
	creds  Credentials
	access string
	expiry time.Time // zero if unknown
}

func (s *authState) secrets() []string {
	return []string{s.creds.AppPassword, s.creds.AccessJwt, s.creds.RefreshJwt, s.access}
}

// maxSessions bounds the in-memory per-account session cache.
const maxSessions = 500

// onUpdateTimeout bounds the detached persistence callback after session renewal.
const onUpdateTimeout = 10 * time.Second

type sessionEntry struct {
	id          uuid.UUID
	elem        *list.Element
	refs        int           // protected by c.mu
	lock        chan struct{} // buffered size 1; serializes per-account session access
	fingerprint string
	state       *authState
}

// sessionResponse is the output of createSession and refreshSession.
type sessionResponse struct {
	AccessJwt  string `json:"accessJwt"`
	RefreshJwt string `json:"refreshJwt"`
	Handle     string `json:"handle"`
	DID        string `json:"did"`
	Active     *bool  `json:"active,omitempty"`
	Status     string `json:"status,omitempty"`
}

func fingerprint(base string, c Credentials) string {
	h := sha256.New()
	for _, s := range []string{base, c.AuthType, c.Identifier, c.AppPassword, c.AccessJwt, c.RefreshJwt} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (c *Connector) acquireEntry(id uuid.UUID) *sessionEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sessions == nil {
		c.sessions = map[uuid.UUID]*sessionEntry{}
	}
	if c.sessionList == nil {
		c.sessionList = list.New()
	}
	if e, ok := c.sessions[id]; ok {
		e.refs++
		c.sessionList.MoveToFront(e.elem)
		return e
	}
	if len(c.sessions) >= maxSessions {
		for el := c.sessionList.Back(); el != nil && len(c.sessions) >= maxSessions; {
			prev := el.Prev()
			cand := el.Value.(*sessionEntry)
			if cand.refs == 0 {
				c.sessionList.Remove(el)
				delete(c.sessions, cand.id)
			}
			el = prev
		}
	}
	e := &sessionEntry{id: id, refs: 1, lock: make(chan struct{}, 1)}
	e.elem = c.sessionList.PushFront(e)
	c.sessions[id] = e
	return e
}

func (c *Connector) releaseEntry(e *sessionEntry) {
	c.mu.Lock()
	e.refs--
	c.mu.Unlock()
}

// withSession runs fn with a valid session of the account. Calls of one
// account are serialized, so a rotating refresh token is never used twice.
// When fn fails because the access token expired, the session is renewed
// and fn runs once more.
func (c *Connector) withSession(ctx context.Context, acc publish.Account, cfg config, fn func(*authState) error) error {
	e := c.acquireEntry(acc.ID)
	defer c.releaseEntry(e)
	if err := ctx.Err(); err != nil {
		return publish.Transient(publish.CodeNetwork, "Anfrage an Bluesky abgebrochen.", err)
	}
	select {
	case e.lock <- struct{}{}:
	case <-ctx.Done():
		return publish.Transient(publish.CodeNetwork, "Anfrage an Bluesky abgebrochen.", ctx.Err())
	}
	defer func() { <-e.lock }()

	fp := fingerprint(cfg.base, cfg.creds)
	if e.state == nil || e.fingerprint != fp {
		e.fingerprint = fp
		creds := cfg.creds
		if creds.DID == "" && cfg.settings.DID != "" {
			creds.DID = cfg.settings.DID
		}
		e.state = &authState{base: cfg.base, creds: creds, access: creds.AccessJwt}
		e.state.expiry, _ = jwtExpiry(creds.AccessJwt)
	}
	s := e.state
	if s.creds.DID == "" && cfg.settings.DID != "" {
		s.creds.DID = cfg.settings.DID
	}
	if s.access == "" || (!s.expiry.IsZero() && c.now().Add(refreshMargin).After(s.expiry)) {
		if err := c.renew(ctx, acc.ID, s); err != nil {
			return err
		}
	}
	err := fn(s)
	if !isExpiredToken(err) {
		return err
	}
	if err := c.renew(ctx, acc.ID, s); err != nil {
		return err
	}
	return fn(s)
}

// renew refreshes the session, falling back to a new login with the app
// password when the refresh token is no longer valid.
func (c *Connector) renew(ctx context.Context, id uuid.UUID, s *authState) error {
	if s.creds.AuthType != "" && s.creds.AuthType != AuthTypeAppPassword {
		return publish.Permanent(publish.CodeInvalidAccount, "Diese Bluesky-Anmeldeart wird noch nicht unterstützt.", nil)
	}
	var resp sessionResponse
	var err error
	if s.creds.RefreshJwt != "" {
		resp, err = c.refreshSession(ctx, s.base, s.creds.RefreshJwt, s.secrets()...)
		if err != nil && !isAuthFailure(err) {
			return err
		}
	}
	if s.creds.RefreshJwt == "" || err != nil {
		if s.creds.Identifier == "" || s.creds.AppPassword == "" {
			return publish.Permanent(publish.CodeAuth, "Die Bluesky-Sitzung ist abgelaufen. Verbinde das Konto neu.", nil)
		}
		resp, err = c.createSession(ctx, s.base, s.creds.Identifier, s.creds.AppPassword, s.secrets()...)
		if err != nil {
			return err
		}
	}
	s.creds.AuthType = AuthTypeAppPassword
	s.creds.AccessJwt, s.creds.RefreshJwt = resp.AccessJwt, resp.RefreshJwt
	if resp.DID != "" {
		s.creds.DID = resp.DID
	}
	if resp.Handle != "" {
		s.creds.Handle = resp.Handle
	}
	s.access = resp.AccessJwt
	s.expiry, _ = jwtExpiry(resp.AccessJwt)
	if c.onUpdate != nil {
		blob, _ := json.Marshal(s.creds)
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), onUpdateTimeout)
		defer cancel()
		c.onUpdate(uctx, id, blob)
	}
	return nil
}

func (c *Connector) createSession(ctx context.Context, base, identifier, password string, secrets ...string) (sessionResponse, error) {
	body := map[string]string{"identifier": identifier, "password": password}
	var resp sessionResponse
	if err := c.xrpc(ctx, http.MethodPost, base, "com.atproto.server.createSession", nil, body, "", &resp, append(secrets, password)...); err != nil {
		var pe *publish.Error
		if errors.As(err, &pe) && (pe.Status == http.StatusUnauthorized || pe.Status == http.StatusBadRequest) {
			pe.Code, pe.Kind = publish.CodeAuth, publish.KindPermanent
			if strings.Contains(pe.Message, "AuthFactorTokenRequired") {
				pe.Message = "Bluesky verlangt einen Bestätigungscode. Verwende ein App-Passwort statt des Kontopassworts."
			}
		}
		return sessionResponse{}, err
	}
	return resp, checkSession(resp, append(secrets, password)...)
}

func (c *Connector) refreshSession(ctx context.Context, base, refreshJwt string, secrets ...string) (sessionResponse, error) {
	var resp sessionResponse
	if err := c.xrpc(ctx, http.MethodPost, base, "com.atproto.server.refreshSession", nil, nil, refreshJwt, &resp, secrets...); err != nil {
		return sessionResponse{}, err
	}
	return resp, checkSession(resp, append(secrets, refreshJwt)...)
}

func checkSession(resp sessionResponse, secrets ...string) error {
	if resp.Active != nil && !*resp.Active {
		msg := "Das Bluesky-Konto ist nicht aktiv"
		if resp.Status != "" {
			msg += " (" + publish.Redact(resp.Status, secrets...) + ")"
		}
		msg += "."
		return publish.Permanent(publish.CodeAuth, msg, nil)
	}
	if resp.AccessJwt == "" || resp.DID == "" {
		return publish.Permanent(publish.CodeInvalidResponse, "Bluesky hat keine gültige Sitzung zurückgegeben.", nil)
	}
	return nil
}

// isExpiredToken reports whether err means the access token must be renewed:
// HTTP 401 or 400 with the XRPC error ExpiredToken/InvalidToken.
func isExpiredToken(err error) bool {
	var pe *publish.Error
	if !errors.As(err, &pe) {
		return false
	}
	if pe.Status == http.StatusUnauthorized {
		return true
	}
	return pe.Status == http.StatusBadRequest &&
		(strings.Contains(pe.Message, "ExpiredToken") || strings.Contains(pe.Message, "InvalidToken"))
}

// isAuthFailure reports whether a refresh failed because the refresh token
// is invalid (rather than for a transient reason).
func isAuthFailure(err error) bool {
	if isExpiredToken(err) {
		return true
	}
	var pe *publish.Error
	return errors.As(err, &pe) && pe.Code == publish.CodeAuth
}

// jwtExpiry reads the exp claim of a JWT without verifying it. It is only
// used to renew tokens ahead of time.
func jwtExpiry(tok string) (time.Time, bool) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return time.Time{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return time.Time{}, false
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.Exp <= 0 {
		return time.Time{}, false
	}
	return time.Unix(claims.Exp, 0), true
}

// xrpc calls an XRPC method. body is JSON-encoded unless it is a rawBody.
func (c *Connector) xrpc(ctx context.Context, method, base, nsid string, query url.Values, body any, token string, out any, secrets ...string) error {
	endpoint := base + "/xrpc/" + nsid
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	var rd io.Reader
	contentType := ""
	switch b := body.(type) {
	case nil:
	case rawBody:
		rd, contentType = bytes.NewReader(b.data), b.contentType
	default:
		data, err := json.Marshal(b)
		if err != nil {
			return publish.Permanent(publish.CodeInvalidContent, "Anfrage konnte nicht erstellt werden.", nil)
		}
		rd, contentType = bytes.NewReader(data), "application/json"
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, rd)
	if err != nil {
		return publish.Permanent(publish.CodeInvalidAccount, "Anfrage konnte nicht erstellt werden.", nil)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
		secrets = append(secrets, token)
	}
	_, err = c.http.Do(req, out, secrets...)
	return err
}

type rawBody struct {
	data        []byte
	contentType string
}

// RateLimitTransport wraps rt so that the RateLimit-Reset header Bluesky
// sends with HTTP 429 (Unix seconds) is also exposed as X-RateLimit-Reset,
// which publish.HTTP evaluates for RetryAfter. A nil rt selects a transport
// with the same timeouts as publish.NewHTTP.
func RateLimitTransport(rt http.RoundTripper) http.RoundTripper {
	if rt == nil {
		rt = publish.NewTransport(publish.HTTPOptions{})
	}
	return rateLimitTransport{rt}
}

type rateLimitTransport struct{ next http.RoundTripper }

func (t rateLimitTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(req)
	if err == nil && resp != nil && resp.Header.Get("X-RateLimit-Reset") == "" {
		if v := resp.Header.Get("RateLimit-Reset"); v != "" {
			resp.Header.Set("X-RateLimit-Reset", v)
		}
	}
	return resp, err
}
