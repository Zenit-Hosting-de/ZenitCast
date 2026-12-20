// Package auth implements first-run setup with a setup key, local users
// with argon2id passwords, roles, cookie sessions with CSRF tokens, per-IP
// rate limits and net/http middleware.
package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Errors returned by the Service. Map them to HTTP statuses as noted.
var (
	ErrSetupNotRequired   = errors.New("auth: setup already completed")                                         // 409
	ErrInvalidSetupKey    = errors.New("auth: invalid setup key")                                               // 401
	ErrInvalidCredentials = errors.New("auth: invalid username or password")                                    // 401
	ErrUnauthenticated    = errors.New("auth: not authenticated")                                               // 401
	ErrRateLimited        = errors.New("auth: too many attempts")                                               // 429
	ErrLastAdmin          = errors.New("auth: the last active admin cannot be removed, demoted or deactivated") // 409
	ErrUserExists         = errors.New("auth: username already taken")                                          // 409
	ErrNotFound           = store.ErrNotFound                                                                   // 404
	ErrInvalidPassword    = errors.New("auth: current password is wrong")                                       // 422
)

// RateLimitError wraps ErrRateLimited with the time until the next attempt.
type RateLimitError struct{ RetryAfter time.Duration }

func (e *RateLimitError) Error() string { return ErrRateLimited.Error() }
func (e *RateLimitError) Unwrap() error { return ErrRateLimited }

// FieldError is one invalid input field (JSON as in 422 details).
type FieldError struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// ValidationError reports invalid user input (HTTP 422). Messages are
// German.
type ValidationError struct{ Fields []FieldError }

func (e *ValidationError) Error() string {
	parts := make([]string, len(e.Fields))
	for i, f := range e.Fields {
		parts[i] = f.Path + ": " + f.Message
	}
	return "auth: invalid input: " + strings.Join(parts, "; ")
}

func (e *ValidationError) add(path, msg string) { e.Fields = append(e.Fields, FieldError{path, msg}) }
func (e *ValidationError) orNil() error {
	if len(e.Fields) == 0 {
		return nil
	}
	return e
}

// Input limits.
const (
	MinPasswordLength = 12
	MaxPasswordLength = 1024
	MaxDisplayName    = 200
)

var usernameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,63}$`)

// Defaults.
const (
	DefaultSessionTTL = 7 * 24 * time.Hour
	// DefaultSessionMaxAge is the absolute lifetime of a session: sliding
	// expiry never keeps a session alive longer than this after login.
	DefaultSessionMaxAge = 30 * 24 * time.Hour
	DefaultCookieName    = "zc_session"
	// SecureCookieName is the default with SecureCookies: the __Host-
	// prefix makes browsers insist on Secure, Path=/ and no Domain, so a
	// sibling subdomain or a plain-HTTP response cannot plant the cookie.
	SecureCookieName = "__Host-zc_session"
	// SetupKeyScope is the secret scope holding hashes of generated setup
	// keys until setup is completed.
	SetupKeyScope = "auth.setup-key"
	// CLIActor is the audit actor of the admin reset subcommand.
	CLIActor = "cli"
)

// Options configure a Service.
type Options struct {
	Store  *store.Store
	Audit  *audit.Logger // optional
	Logger *slog.Logger  // optional
	// SetupKey from ZENITCAST_SETUP_KEY. Empty: EnsureSetupKey generates
	// one and logs it once.
	SetupKey string
	// SessionTTL is the idle lifetime of a session (sliding).
	SessionTTL time.Duration
	// SessionMaxAge is the absolute lifetime of a session, counted from its
	// creation; zero means DefaultSessionMaxAge.
	SessionMaxAge time.Duration
	// CookieName defaults to "zc_session" ("__Host-zc_session" with
	// SecureCookies).
	CookieName string
	// SecureCookies sets the Secure attribute (true for https public URLs).
	SecureCookies bool
	// TrustedProxies are CIDRs (e.g. "10.0.0.0/8") or single addresses
	// whose X-Forwarded-For header is trusted to determine the client IP
	// (ZENITCAST_TRUSTED_PROXIES). Empty: the direct peer is the client.
	TrustedProxies []string
	LoginLimit     RateLimit
	// LoginUserLimit limits login attempts per username, across all IPs.
	LoginUserLimit RateLimit
	// PasswordLimit limits ChangePassword attempts per user ID, independent
	// of login rate limits.
	PasswordLimit RateLimit
	SetupLimit    RateLimit
	Argon2        Argon2Params
	Now           func() time.Time
}

// NewSession is a freshly created session. Token goes into the cookie and
// is never stored; CSRFToken must be sent as X-CSRF-Token.
type NewSession struct {
	Token     string
	CSRFToken string
	ExpiresAt time.Time
}

// Principal is the authenticated user of a request.
type Principal struct {
	User      domain.User
	SessionID uuid.UUID
	CSRFToken string
	ExpiresAt time.Time
	// Extended is true when Authenticate moved ExpiresAt forward (the
	// cookie should be re-sent).
	Extended bool
}

// HasRole reports whether the principal may act in one of roles. Admins
// pass every role check.
func (p *Principal) HasRole(roles ...domain.Role) bool {
	if p == nil {
		return false
	}
	if p.User.Role == domain.RoleAdmin {
		return true
	}
	for _, r := range roles {
		if p.User.Role == r {
			return true
		}
	}
	return false
}

// ClientInfo describes the client of a request.
type ClientInfo struct {
	IP        string
	UserAgent string
}

// Service is safe for concurrent use.
type Service struct {
	st          *store.Store
	audit       *audit.Logger
	log         *slog.Logger
	setupKey    string
	ttl         time.Duration
	maxAge      time.Duration
	cookieName  string
	secure      bool
	proxies     proxyList
	argon       Argon2Params
	now         func() time.Time
	loginLim    *Limiter
	userLim     *Limiter
	passwordLim *Limiter
	setupLim    *Limiter
	dummyHash   string

	setupDone atomic.Bool // cached: once true it stays true
	keyOnce   sync.Mutex
	keyMade   bool
	userMu    sync.Mutex // serialises last-admin checks within this instance
}

// New creates a Service.
func New(opts Options) (*Service, error) {
	if opts.Store == nil {
		return nil, errors.New("auth: store is required")
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.SessionTTL <= 0 {
		opts.SessionTTL = DefaultSessionTTL
	}
	if opts.SessionMaxAge <= 0 {
		opts.SessionMaxAge = DefaultSessionMaxAge
	}
	if opts.CookieName == "" {
		opts.CookieName = DefaultCookieName
		if opts.SecureCookies {
			opts.CookieName = SecureCookieName
		}
	}
	if opts.LoginLimit.Burst == 0 {
		opts.LoginLimit = DefaultLoginLimit
	}
	if opts.LoginUserLimit.Burst == 0 {
		opts.LoginUserLimit = DefaultLoginUserLimit
	}
	if opts.PasswordLimit.Burst == 0 {
		opts.PasswordLimit = DefaultPasswordLimit
	}
	if opts.SetupLimit.Burst == 0 {
		opts.SetupLimit = DefaultSetupLimit
	}
	if opts.Argon2.SaltLength == 0 {
		opts.Argon2 = DefaultArgon2Params
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	proxies, err := parseProxies(opts.TrustedProxies)
	if err != nil {
		return nil, err
	}
	dummy, err := HashPassword("dummy password for timing", opts.Argon2)
	if err != nil {
		return nil, err
	}
	return &Service{
		st: opts.Store, audit: opts.Audit, log: opts.Logger.With("component", "auth"),
		setupKey: strings.TrimSpace(opts.SetupKey), ttl: opts.SessionTTL, maxAge: opts.SessionMaxAge, cookieName: opts.CookieName,
		secure: opts.SecureCookies, proxies: proxies, argon: opts.Argon2, now: opts.Now,
		loginLim: NewLimiter(opts.LoginLimit, opts.Now), userLim: NewLimiter(opts.LoginUserLimit, opts.Now),
		passwordLim: NewLimiter(opts.PasswordLimit, opts.Now), setupLim: NewLimiter(opts.SetupLimit, opts.Now),
		dummyHash: dummy,
	}, nil
}

// --- setup -----------------------------------------------------------------

// SetupRequired reports whether the instance is in setup mode: setup was
// never completed and no user exists. Once false it stays false (cached).
func (s *Service) SetupRequired(ctx context.Context) (bool, error) {
	if s.setupDone.Load() {
		return false, nil
	}
	st, err := s.st.GetSetupState(ctx)
	if err != nil {
		return false, err
	}
	if st.Completed() {
		s.setupDone.Store(true)
		return false, nil
	}
	n, err := s.st.CountUsers(ctx)
	if err != nil {
		return false, err
	}
	if n > 0 {
		s.setupDone.Store(true)
		return false, nil
	}
	return true, nil
}

// EnsureSetupKey must be called once at start of the app role. While setup
// is required and no key was configured, it generates a random setup key,
// stores only its salted hash (so every instance accepts it) and writes the
// key to the log exactly once. It returns the generated key ("" when none
// was generated). After setup, leftover key hashes are removed.
func (s *Service) EnsureSetupKey(ctx context.Context) (string, error) {
	required, err := s.SetupRequired(ctx)
	if err != nil {
		return "", err
	}
	if !required {
		return "", s.dropSetupKeys(ctx)
	}
	if s.setupKey != "" {
		s.log.Info("setup required: open /setup and enter the configured setup key (ZENITCAST_SETUP_KEY)")
		return "", nil
	}
	s.keyOnce.Lock()
	defer s.keyOnce.Unlock()
	if s.keyMade {
		return "", nil
	}
	key, err := crypto.RandomToken(24)
	if err != nil {
		return "", err
	}
	salt, err := crypto.RandomBytes(16)
	if err != nil {
		return "", err
	}
	sec := &store.Secret{Scope: SetupKeyScope, Name: uuid.NewString(), ValueEnc: saltedHash(salt, key), Nonce: salt}
	if err := s.st.PutSecret(ctx, sec); err != nil {
		return "", fmt.Errorf("auth: store setup key: %w", err)
	}
	s.keyMade = true
	s.log.Warn("setup required: no ZENITCAST_SETUP_KEY configured, generated a one-time setup key. "+
		"Open /setup and enter it. This key is logged only once.", "setupKey", key)
	return key, nil
}

func saltedHash(salt []byte, key string) []byte {
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte(key))
	return h.Sum(nil)
}

func (s *Service) checkSetupKey(ctx context.Context, key string) (bool, error) {
	if s.setupKey != "" {
		return crypto.Equal(key, s.setupKey), nil
	}
	secrets, err := s.st.ListSecrets(ctx, SetupKeyScope)
	if err != nil {
		return false, err
	}
	ok := 0
	for _, sec := range secrets {
		ok |= subtle.ConstantTimeCompare(saltedHash(sec.Nonce, key), sec.ValueEnc)
	}
	return ok == 1 && key != "", nil
}

func (s *Service) dropSetupKeys(ctx context.Context) error {
	secrets, err := s.st.ListSecrets(ctx, SetupKeyScope)
	if err != nil {
		return err
	}
	for _, sec := range secrets {
		if err := s.st.DeleteSecret(ctx, sec.Scope, sec.Name); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	return nil
}

// SetupInput is the body of POST /api/setup.
type SetupInput struct {
	SetupKey    string `json:"setupKey"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Password    string `json:"password"`
}

// CompleteSetup checks the setup key (constant time, rate limited per IP),
// creates the first admin, permanently ends setup mode and logs the admin
// in. Errors: *RateLimitError, ErrSetupNotRequired, ErrInvalidSetupKey,
// *ValidationError.
func (s *Service) CompleteSetup(ctx context.Context, in SetupInput, client ClientInfo) (*domain.User, *NewSession, error) {
	if ok, wait := s.setupLim.Allow(rateKey(client.IP)); !ok {
		return nil, nil, &RateLimitError{RetryAfter: wait}
	}
	required, err := s.SetupRequired(ctx)
	if err != nil {
		return nil, nil, err
	}
	if !required {
		return nil, nil, ErrSetupNotRequired
	}
	ok, err := s.checkSetupKey(ctx, strings.TrimSpace(in.SetupKey))
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		_ = s.audit.Log(ctx, "anonymous", audit.ActionLoginFailed, audit.TargetSystem, "setup",
			map[string]string{"ip": client.IP, "reason": "invalid setup key"})
		return nil, nil, ErrInvalidSetupKey
	}
	u, err := s.newUser(UserInput{Username: in.Username, DisplayName: in.DisplayName, Password: in.Password, Role: domain.RoleAdmin})
	if err != nil {
		return nil, nil, err
	}
	err = s.st.WithTx(ctx, func(q *store.Store) error {
		if err := q.CompleteSetup(ctx, u.Username, s.now().UTC()); err != nil {
			if errors.Is(err, store.ErrConflict) {
				return ErrSetupNotRequired
			}
			return err
		}
		if n, err := q.CountUsers(ctx); err != nil {
			return err
		} else if n > 0 {
			return ErrSetupNotRequired
		}
		return mapUserErr(q.CreateUser(ctx, u))
	})
	if err != nil {
		return nil, nil, err
	}
	s.setupDone.Store(true)
	s.setupLim.Reset(rateKey(client.IP))
	if err := s.dropSetupKeys(ctx); err != nil {
		s.log.Warn("removing setup key hashes failed", "err", err)
	}
	_ = s.audit.Log(ctx, u.Username, audit.ActionSetupComplete, audit.TargetUser, u.ID.String(),
		map[string]string{"ip": client.IP})
	ns, err := s.createSession(ctx, u, client)
	if err != nil {
		return nil, nil, err
	}
	return u, ns, nil
}

// --- login and sessions ------------------------------------------------------

// Login checks username and password (rate limited per IP and per
// username) and creates a session. Errors: *RateLimitError (also when
// password hashing stays busy for a short wait), ErrInvalidCredentials
// (also for inactive users).
func (s *Service) Login(ctx context.Context, username, password string, client ClientInfo) (*domain.User, *NewSession, error) {
	ipKey := rateKey(client.IP)
	if ok, wait := s.loginLim.Allow(ipKey); !ok {
		return nil, nil, &RateLimitError{RetryAfter: wait}
	}
	name := normalizeUsername(username)
	// Every submitted name gets a bucket, existing or not, so the limit does
	// not reveal which accounts exist.
	// Valid names have at most 64 bytes; longer input is capped so a
	// bucket key stays small.
	userKey := truncate(name, 128)
	if ok, wait := s.userLim.Allow(userKey); !ok {
		s.loginLim.Refund(ipKey)
		return nil, nil, &RateLimitError{RetryAfter: wait}
	}
	u, err := s.st.GetUserByUsername(ctx, name)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, nil, err
	}
	hash := s.dummyHash
	if u != nil {
		hash = u.PasswordHash
	}
	match, err := verifyPasswordWait(ctx, password, hash)
	if err != nil {
		// Server busy, not a guess: give both tokens back.
		s.loginLim.Refund(ipKey)
		s.userLim.Refund(userKey)
		if errors.Is(err, errArgonBusy) {
			return nil, nil, &RateLimitError{RetryAfter: argonWait}
		}
		return nil, nil, err
	}
	valid := match && u != nil && u.Active
	if !valid {
		// Record the submitted name only if it is an existing account: an
		// unknown "username" is often a password typed into the wrong field.
		actor := "anonymous"
		if u != nil {
			actor = u.Username
		}
		_ = s.audit.Log(ctx, actor, audit.ActionLoginFailed, audit.TargetUser, "", map[string]string{"ip": client.IP})
		return nil, nil, ErrInvalidCredentials
	}
	// Give back only this attempt's token: resetting the per-IP bucket would
	// let one account holder interleave guesses against other accounts with
	// own successful logins and never be limited.
	s.loginLim.Refund(ipKey)
	s.userLim.Refund(userKey)
	oldHash := u.PasswordHash
	if NeedsRehash(oldHash, s.argon) {
		h, err := hashPasswordWait(ctx, password, s.argon)
		if err != nil {
			if errors.Is(err, errArgonBusy) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				s.log.Warn("password rehash skipped", "user", u.Username, "err", err)
			} else {
				s.log.Warn("password rehash failed", "user", u.Username, "err", err)
			}
		} else {
			var updated *domain.User
			err := s.st.WithTx(ctx, func(q *store.Store) error {
				cur, err := q.GetUser(ctx, u.ID)
				if err != nil {
					return err
				}
				if !cur.Active || cur.PasswordHash != oldHash {
					return ErrInvalidCredentials
				}
				cur.PasswordHash = h
				if err := q.UpdateUser(ctx, cur); err != nil {
					return err
				}
				updated = cur
				return nil
			})
			if err != nil {
				if errors.Is(err, ErrInvalidCredentials) || errors.Is(err, store.ErrNotFound) {
					return nil, nil, ErrInvalidCredentials
				}
				s.log.Warn("password rehash failed", "user", u.Username, "err", err)
			} else {
				u = updated
			}
		}
	}
	now := s.now().UTC()
	if err := s.st.SetUserLastLogin(ctx, u.ID, now); err != nil {
		return nil, nil, err
	}
	u.LastLoginAt = &now
	ns, err := s.createSession(ctx, u, client)
	if err != nil {
		return nil, nil, err
	}
	_ = s.audit.Log(ctx, u.Username, audit.ActionLogin, audit.TargetUser, u.ID.String(), map[string]string{"ip": client.IP})
	return u, ns, nil
}

func (s *Service) createSession(ctx context.Context, u *domain.User, client ClientInfo) (*NewSession, error) {
	token, err := crypto.RandomToken(32)
	if err != nil {
		return nil, err
	}
	csrf, err := crypto.RandomToken(32)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	sess := &store.Session{
		UserID: u.ID, TokenHash: crypto.HashToken(token), CSRFToken: csrf,
		ExpiresAt: s.expiry(now, now), CreatedAt: now, IP: client.IP, UserAgent: truncate(client.UserAgent, 512),
	}
	if err := s.st.CreateSession(ctx, sess); err != nil {
		return nil, err
	}
	return &NewSession{Token: token, CSRFToken: csrf, ExpiresAt: sess.ExpiresAt}, nil
}

// expiry returns the idle expiry of a session created at created when it is
// used at now: now plus the TTL, but never past created plus the maximum age.
func (s *Service) expiry(created, now time.Time) time.Time {
	exp := now.Add(s.ttl)
	if limit := created.Add(s.maxAge); exp.After(limit) {
		return limit
	}
	return exp
}

// Authenticate resolves a session token. Expired sessions and sessions
// older than the maximum age are deleted. Inactive users are rejected. The
// session is extended (sliding expiry) at most once per hour, but never
// past its creation plus the maximum age. Error: ErrUnauthenticated.
func (s *Service) Authenticate(ctx context.Context, token string) (*Principal, error) {
	if token == "" {
		return nil, ErrUnauthenticated
	}
	hash := crypto.HashToken(token)
	sess, err := s.st.GetSessionByTokenHash(ctx, hash)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrUnauthenticated
	}
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	if !now.Before(sess.ExpiresAt) || now.Sub(sess.CreatedAt) >= s.maxAge {
		_ = s.st.DeleteSession(ctx, sess.ID)
		return nil, ErrUnauthenticated
	}
	u, err := s.st.GetUser(ctx, sess.UserID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrUnauthenticated
	}
	if err != nil {
		return nil, err
	}
	if !u.Active {
		return nil, ErrUnauthenticated
	}
	p := &Principal{User: *u, SessionID: sess.ID, CSRFToken: sess.CSRFToken, ExpiresAt: sess.ExpiresAt}
	if exp := s.expiry(sess.CreatedAt, now); sess.ExpiresAt.Sub(now) < s.ttl-time.Hour && exp.After(sess.ExpiresAt) {
		if err := s.st.ExtendSession(ctx, sess.ID, exp); err == nil {
			p.ExpiresAt, p.Extended = exp, true
		}
	}
	return p, nil
}

// Logout deletes the session of token (no error when it does not exist).
func (s *Service) Logout(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	hash := crypto.HashToken(token)
	sess, err := s.st.GetSessionByTokenHash(ctx, hash)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := s.st.DeleteSession(ctx, sess.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if u, err := s.st.GetUser(ctx, sess.UserID); err == nil {
		_ = s.audit.Log(ctx, u.Username, audit.ActionLogout, audit.TargetUser, u.ID.String(), nil)
	}
	return nil
}

// ChangePassword lets the user of p replace their own password. token is
// the session token of the request; that session stays valid while every
// other session of the user ends. The current password is checked against
// the per-user password-change limit (separate from login). Errors:
// *RateLimitError, ErrInvalidPassword, *ValidationError, ErrUnauthenticated.
func (s *Service) ChangePassword(ctx context.Context, p *Principal, token, current, next string, client ClientInfo) error {
	if p == nil || token == "" {
		return ErrUnauthenticated
	}
	userKey := p.User.ID.String()
	if ok, wait := s.passwordLim.Allow(userKey); !ok {
		return &RateLimitError{RetryAfter: wait}
	}
	u, err := s.st.GetUser(ctx, p.User.ID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && !u.Active) {
		return ErrUnauthenticated
	}
	if err != nil {
		return err
	}
	match, err := verifyPasswordWait(ctx, current, u.PasswordHash)
	if err != nil {
		s.passwordLim.Refund(userKey)
		if errors.Is(err, errArgonBusy) {
			return &RateLimitError{RetryAfter: argonWait}
		}
		return err
	}
	if !match {
		return ErrInvalidPassword
	}
	s.passwordLim.Refund(userKey)
	verr := &ValidationError{}
	validatePassword(verr, "newPassword", next)
	if err := verr.orNil(); err != nil {
		return err
	}
	hash, err := HashPassword(next, s.argon)
	if err != nil {
		return err
	}
	var ended int64
	err = s.st.WithTx(ctx, func(q *store.Store) error {
		sess, err := q.GetSessionByTokenHash(ctx, crypto.HashToken(token))
		if errors.Is(err, store.ErrNotFound) {
			return ErrUnauthenticated
		}
		if err != nil {
			return err
		}
		if sess.ID != p.SessionID || sess.UserID != u.ID {
			return ErrUnauthenticated
		}
		cur, err := q.GetUser(ctx, u.ID)
		if err != nil {
			return err
		}
		if !cur.Active {
			return ErrUnauthenticated
		}
		cur.PasswordHash = hash
		if err := q.UpdateUser(ctx, cur); err != nil {
			return err
		}
		// The store has no "all but one" delete: remove every session and
		// put the current one back unchanged, all in one transaction.
		n, err := q.DeleteUserSessions(ctx, u.ID)
		if err != nil {
			return err
		}
		ended = max(n-1, 0)
		return q.CreateSession(ctx, sess)
	})
	if err != nil {
		return err
	}
	_ = s.audit.Log(ctx, u.Username, audit.ActionUserPasswordChange, audit.TargetUser, u.ID.String(),
		map[string]any{"ip": client.IP, "sessionsEnded": ended})
	return nil
}

// CleanupExpiredSessions deletes expired sessions (run periodically).
func (s *Service) CleanupExpiredSessions(ctx context.Context) (int64, error) {
	return s.st.DeleteExpiredSessions(ctx, s.now().UTC())
}

// --- users -------------------------------------------------------------------

// UserInput creates a user (POST /api/users).
type UserInput struct {
	Username    string      `json:"username"`
	DisplayName string      `json:"displayName"`
	Password    string      `json:"password"`
	Role        domain.Role `json:"role"`
}

// UserUpdate changes a user (PATCH /api/users/{id}); nil fields stay.
type UserUpdate struct {
	DisplayName *string      `json:"displayName,omitempty"`
	Role        *domain.Role `json:"role,omitempty"`
	Active      *bool        `json:"active,omitempty"`
	Password    *string      `json:"password,omitempty"`
}

func normalizeUsername(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func validRole(r domain.Role) bool {
	return r == domain.RoleAdmin || r == domain.RoleEditor || r == domain.RoleReviewer
}

func validatePassword(verr *ValidationError, path, pw string) {
	n := utf8.RuneCountInString(pw)
	switch {
	case n < MinPasswordLength:
		verr.add(path, fmt.Sprintf("Das Passwort muss mindestens %d Zeichen lang sein.", MinPasswordLength))
	case n > MaxPasswordLength:
		verr.add(path, fmt.Sprintf("Das Passwort darf höchstens %d Zeichen lang sein.", MaxPasswordLength))
	}
}

func validateDisplayName(verr *ValidationError, name string) {
	if utf8.RuneCountInString(name) > MaxDisplayName {
		verr.add("displayName", fmt.Sprintf("Der Anzeigename darf höchstens %d Zeichen lang sein.", MaxDisplayName))
	}
}

// newUser validates input and hashes the password.
func (s *Service) newUser(in UserInput) (*domain.User, error) {
	verr := &ValidationError{}
	name := normalizeUsername(in.Username)
	if !usernameRe.MatchString(name) {
		verr.add("username", "Der Benutzername muss 2 bis 64 Zeichen lang sein und darf nur Buchstaben a–z, Ziffern, Punkt, Binde- und Unterstrich enthalten.")
	}
	validatePassword(verr, "password", in.Password)
	display := strings.TrimSpace(in.DisplayName)
	validateDisplayName(verr, display)
	if !validRole(in.Role) {
		verr.add("role", "Die Rolle muss ADMIN, EDITOR oder REVIEWER sein.")
	}
	if err := verr.orNil(); err != nil {
		return nil, err
	}
	if display == "" {
		display = name
	}
	hash, err := HashPassword(in.Password, s.argon)
	if err != nil {
		return nil, err
	}
	return &domain.User{Username: name, DisplayName: display, PasswordHash: hash, Role: in.Role, Active: true,
		CreatedAt: s.now().UTC()}, nil
}

func mapUserErr(err error) error {
	if errors.Is(err, store.ErrConflict) {
		return ErrUserExists
	}
	return err
}

// ListUsers returns all users.
func (s *Service) ListUsers(ctx context.Context) ([]domain.User, error) { return s.st.ListUsers(ctx) }

// GetUser returns one user (ErrNotFound).
func (s *Service) GetUser(ctx context.Context, id uuid.UUID) (*domain.User, error) {
	return s.st.GetUser(ctx, id)
}

// CreateUser creates a user. actor is the acting username (audit).
// Errors: *ValidationError, ErrUserExists.
func (s *Service) CreateUser(ctx context.Context, actor string, in UserInput) (*domain.User, error) {
	u, err := s.newUser(in)
	if err != nil {
		return nil, err
	}
	if err := mapUserErr(s.st.CreateUser(ctx, u)); err != nil {
		return nil, err
	}
	_ = s.audit.Log(ctx, actor, audit.ActionUserCreate, audit.TargetUser, u.ID.String(),
		map[string]string{"username": u.Username, "role": string(u.Role)})
	return u, nil
}

// UpdateUser applies upd. Demoting or deactivating the last active admin
// fails with ErrLastAdmin. Changing the password or deactivating ends all
// sessions of the user. Errors: ErrNotFound, *ValidationError, ErrLastAdmin.
func (s *Service) UpdateUser(ctx context.Context, actor string, id uuid.UUID, upd UserUpdate) (*domain.User, error) {
	verr := &ValidationError{}
	if upd.DisplayName != nil {
		validateDisplayName(verr, strings.TrimSpace(*upd.DisplayName))
	}
	if upd.Role != nil && !validRole(*upd.Role) {
		verr.add("role", "Die Rolle muss ADMIN, EDITOR oder REVIEWER sein.")
	}
	if upd.Password != nil {
		validatePassword(verr, "password", *upd.Password)
	}
	if err := verr.orNil(); err != nil {
		return nil, err
	}
	var hash string
	if upd.Password != nil {
		h, err := HashPassword(*upd.Password, s.argon)
		if err != nil {
			return nil, err
		}
		hash = h
	}

	s.userMu.Lock()
	defer s.userMu.Unlock()
	var out *domain.User
	changes := map[string]any{}
	err := s.st.WithTx(ctx, func(q *store.Store) error {
		u, err := q.GetUser(ctx, id)
		if err != nil {
			return err
		}
		wasAdmin := u.Active && u.Role == domain.RoleAdmin
		if upd.DisplayName != nil {
			u.DisplayName = strings.TrimSpace(*upd.DisplayName)
			if u.DisplayName == "" {
				u.DisplayName = u.Username
			}
			changes["displayName"] = u.DisplayName
		}
		if upd.Role != nil {
			u.Role = *upd.Role
			changes["role"] = u.Role
		}
		if upd.Active != nil {
			u.Active = *upd.Active
			changes["active"] = u.Active
		}
		if hash != "" {
			u.PasswordHash = hash
			changes["password"] = "changed"
		}
		if wasAdmin && !(u.Active && u.Role == domain.RoleAdmin) {
			n, err := q.CountActiveAdmins(ctx)
			if err != nil {
				return err
			}
			if n <= 1 {
				return ErrLastAdmin
			}
		}
		if err := q.UpdateUser(ctx, u); err != nil {
			return err
		}
		if hash != "" || !u.Active {
			if _, err := q.DeleteUserSessions(ctx, u.ID); err != nil {
				return err
			}
		}
		out = u
		return nil
	})
	if err != nil {
		return nil, err
	}
	_ = s.audit.Log(ctx, actor, audit.ActionUserUpdate, audit.TargetUser, id.String(), changes)
	return out, nil
}

// DeleteUser removes a user and its sessions. The last active admin cannot
// be deleted (ErrLastAdmin).
func (s *Service) DeleteUser(ctx context.Context, actor string, id uuid.UUID) error {
	s.userMu.Lock()
	defer s.userMu.Unlock()
	var username string
	err := s.st.WithTx(ctx, func(q *store.Store) error {
		u, err := q.GetUser(ctx, id)
		if err != nil {
			return err
		}
		username = u.Username
		if u.Active && u.Role == domain.RoleAdmin {
			n, err := q.CountActiveAdmins(ctx)
			if err != nil {
				return err
			}
			if n <= 1 {
				return ErrLastAdmin
			}
		}
		return q.DeleteUser(ctx, id)
	})
	if err != nil {
		return err
	}
	_ = s.audit.Log(ctx, actor, audit.ActionUserDelete, audit.TargetUser, id.String(), map[string]string{"username": username})
	return nil
}

// ResetPassword is used by "zenitcast admin reset --user <name>". It sets a
// new password (a random one when password is empty), re-activates the
// account and ends all its sessions. It returns the password that was set.
// It works in setup mode too and does not need the setup key.
// Errors: ErrNotFound, *ValidationError.
func (s *Service) ResetPassword(ctx context.Context, username, password string) (string, error) {
	if password == "" {
		p, err := crypto.RandomToken(15)
		if err != nil {
			return "", err
		}
		password = p
	}
	verr := &ValidationError{}
	validatePassword(verr, "password", password)
	if err := verr.orNil(); err != nil {
		return "", err
	}
	hash, err := HashPassword(password, s.argon)
	if err != nil {
		return "", err
	}
	var id uuid.UUID
	err = s.st.WithTx(ctx, func(q *store.Store) error {
		u, err := q.GetUserByUsername(ctx, normalizeUsername(username))
		if err != nil {
			return err
		}
		id = u.ID
		u.PasswordHash = hash
		u.Active = true
		if err := q.UpdateUser(ctx, u); err != nil {
			return err
		}
		_, err = q.DeleteUserSessions(ctx, u.ID)
		return err
	})
	if err != nil {
		return "", err
	}
	_ = s.audit.Log(ctx, CLIActor, audit.ActionUserPasswordReset, audit.TargetUser, id.String(),
		map[string]string{"username": normalizeUsername(username)})
	return password, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
