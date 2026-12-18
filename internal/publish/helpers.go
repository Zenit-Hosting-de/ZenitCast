package publish

import (
	"encoding/json"
	"net/url"
	"strings"
	"time"
)

// FirstAttemptSkew tolerates clock differences to a platform when comparing a
// post timestamp with Attempt.FirstAttemptAt.
const FirstAttemptSkew = time.Minute

// ValidLink reports whether raw is a URL with a non-empty hostname and an
// https scheme (or http when httpsOnly is false).
func ValidLink(raw string, httpsOnly bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return false
	}
	return u.Scheme == "https" || (!httpsOnly && u.Scheme == "http")
}

// MustJSON marshals v to JSON, ignoring any error.
func MustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// NormalizeText collapses runs of whitespace into single spaces and trims
// leading and trailing whitespace.
func NormalizeText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
