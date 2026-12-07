package bluesky

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

func TestTokenErrorClassification(t *testing.T) {
	status := func(code int, msg string) error {
		return &publish.Error{Kind: publish.KindPermanent, Code: publish.CodeRejected, Status: code, Message: msg}
	}
	tests := []struct {
		name        string
		err         error
		expired     bool
		authFailure bool
	}{
		{"nil", nil, false, false},
		{"plain error", errors.New("ExpiredToken"), false, false},
		{"401", status(http.StatusUnauthorized, "whatever"), true, true},
		{"400 ExpiredToken", status(http.StatusBadRequest, "bsky.social: ExpiredToken: Token has expired"), true, true},
		{"400 InvalidToken", status(http.StatusBadRequest, "InvalidToken"), true, true},
		{"400 other", status(http.StatusBadRequest, "InvalidRequest: bad record"), false, false},
		{"403 ExpiredToken is not a renewal", status(http.StatusForbidden, "ExpiredToken"), false, false},
		{"wrapped 401", fmt.Errorf("call: %w", status(http.StatusUnauthorized, "")), true, true},
		{"auth code without status", publish.Permanent(publish.CodeAuth, "Konto deaktiviert", nil), false, true},
		{"transient server error", publish.Transient(publish.CodeServer, "502", nil), false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isExpiredToken(tt.err); got != tt.expired {
				t.Errorf("isExpiredToken = %v, want %v", got, tt.expired)
			}
			if got := isAuthFailure(tt.err); got != tt.authFailure {
				t.Errorf("isAuthFailure = %v, want %v", got, tt.authFailure)
			}
		})
	}
}

func TestJWTExpiryEdgeCases(t *testing.T) {
	enc := func(payload string) string {
		return "eyJhbGciOiJIUzI1NiJ9." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".sig"
	}
	padded := "eyJhbGciOiJIUzI1NiJ9." + base64.URLEncoding.EncodeToString([]byte(`{"exp":1700000000}`)) + ".sig"
	tests := []struct {
		name string
		tok  string
		want time.Time
		ok   bool
	}{
		{"valid", enc(`{"exp":1700000000}`), time.Unix(1700000000, 0), true},
		{"padded base64", padded, time.Unix(1700000000, 0), true},
		{"two parts", "a.b", time.Time{}, false},
		{"four parts", "a.b.c.d", time.Time{}, false},
		{"bad base64", "a.!!!.c", time.Time{}, false},
		{"not json", enc(`exp`), time.Time{}, false},
		{"no exp", enc(`{"sub":"did:plc:x"}`), time.Time{}, false},
		{"zero exp", enc(`{"exp":0}`), time.Time{}, false},
		{"negative exp", enc(`{"exp":-5}`), time.Time{}, false},
		{"string exp", enc(`{"exp":"1700000000"}`), time.Time{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := jwtExpiry(tt.tok)
			if ok != tt.ok || !got.Equal(tt.want) {
				t.Fatalf("got %v %v, want %v %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}
