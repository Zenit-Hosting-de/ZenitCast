package mcpclient

import (
	"errors"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// RedactedPlaceholder replaces sensitive values in error messages and diagnostics.
const RedactedPlaceholder = "[REDACTED]"

var (
	bearerPattern   = regexp.MustCompile(`(?i)\b(Bearer\s+)([^\s"',;]+)`)
	apiKeyHeaderPat = regexp.MustCompile(`(?i)\b(x-goog-api-key|xi-api-key|x-api-key|api-key|authorization)(\s*[:=]\s*)([^\s"',;]+)`)
	apiKeyQueryPat  = regexp.MustCompile(`(?i)([?&](?:key|api_key|apikey)=)([^&\s"',;]+)`)
	googleAPIKeyPat = regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{20,}\b`)
	basicAuthURLPat = regexp.MustCompile(`(https?://[^/\s:@]+:)([^/\s@]+)(@)`)
)

// Redactor masks registered secrets and common credential patterns in strings
// and errors. Safe for concurrent use.
type Redactor struct {
	mu      sync.RWMutex
	secrets []string
	seen    map[string]struct{}
}

// NewRedactor creates a Redactor seeded with secrets.
func NewRedactor(secrets ...string) *Redactor {
	r := &Redactor{seen: map[string]struct{}{}}
	r.Add(secrets...)
	return r
}

// Add registers one or more sensitive values to be redacted. Empty values and
// values shorter than 3 bytes are ignored so normal text is not corrupted.
func (r *Redactor) Add(secrets ...string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seen == nil {
		r.seen = map[string]struct{}{}
	}
	changed := false
	addOne := func(v string) {
		v = strings.TrimSpace(v)
		if len(v) < 3 {
			return
		}
		if _, ok := r.seen[v]; ok {
			return
		}
		r.seen[v] = struct{}{}
		r.secrets = append(r.secrets, v)
		changed = true
	}
	for _, s := range secrets {
		addOne(s)
		if esc := url.QueryEscape(strings.TrimSpace(s)); esc != strings.TrimSpace(s) {
			addOne(esc)
		}
	}
	if changed {
		sort.Slice(r.secrets, func(i, j int) bool {
			return len(r.secrets[i]) > len(r.secrets[j])
		})
	}
}

// Redact replaces all registered secrets and common auth patterns in s.
func (r *Redactor) Redact(s string) string {
	if s == "" {
		return ""
	}
	out := s
	if r != nil {
		r.mu.RLock()
		secrets := append([]string(nil), r.secrets...)
		r.mu.RUnlock()
		for _, sec := range secrets {
			out = strings.ReplaceAll(out, sec, RedactedPlaceholder)
		}
	}
	out = bearerPattern.ReplaceAllString(out, "${1}"+RedactedPlaceholder)
	out = apiKeyHeaderPat.ReplaceAllString(out, "${1}${2}"+RedactedPlaceholder)
	out = apiKeyQueryPat.ReplaceAllString(out, "${1}"+RedactedPlaceholder)
	out = googleAPIKeyPat.ReplaceAllString(out, RedactedPlaceholder)
	out = basicAuthURLPat.ReplaceAllString(out, "${1}"+RedactedPlaceholder+"${3}")
	return out
}

// RedactError returns an error whose text has all registered secrets redacted,
// preserving nil and wrapped sentinel errors when possible.
func (r *Redactor) RedactError(err error) error {
	if err == nil {
		return nil
	}
	orig := err.Error()
	clean := r.Redact(orig)
	if clean == orig {
		return err
	}
	if errors.Is(err, contextDeadlineSentinel) {
		return &redactedError{msg: clean, cause: ErrTimeout}
	}
	var target *RPCError
	if errors.As(err, &target) {
		return &RPCError{Code: target.Code, Message: r.Redact(target.Message)}
	}
	return errors.New(clean)
}

var contextDeadlineSentinel = ErrTimeout

type redactedError struct {
	msg   string
	cause error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.cause }

// RedactSecrets is a convenience helper that redacts the given secret values
// and common credential patterns from text.
func RedactSecrets(text string, secrets ...string) string {
	return NewRedactor(secrets...).Redact(text)
}
