package main

import (
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
)

func newTestMediaKeyring(t *testing.T) *crypto.Keyring {
	t.Helper()
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	kr, err := crypto.NewKeyring(key, nil)
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	return kr
}

func TestBuildSignedMediaPublicURLFormatsAndSignature(t *testing.T) {
	kr := newTestMediaKeyring(t)
	assetID := uuid.MustParse("550e8400-e29b-41d4-a716-446655440000")
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	wantExp := now.Add(15 * time.Minute).Unix()

	cases := []struct {
		name       string
		base       string
		assetID    string
		mimeType   string
		wantPrefix string
		wantFmt    string
	}{
		{
			name:       "png converts to jpeg",
			base:       "https://cast.example.com",
			assetID:    assetID.String(),
			mimeType:   "image/png",
			wantPrefix: "https://cast.example.com/api/media/public/" + assetID.String(),
			wantFmt:    "jpeg",
		},
		{
			name:       "png uppercase with params converts to jpeg",
			base:       "https://cast.example.com/",
			assetID:    strings.ToUpper(assetID.String()),
			mimeType:   " IMAGE/PNG; charset=binary ",
			wantPrefix: "https://cast.example.com/api/media/public/" + assetID.String(),
			wantFmt:    "jpeg",
		},
		{
			name:       "gif converts to jpeg",
			base:       "https://cast.example.com///",
			assetID:    assetID.String(),
			mimeType:   "image/gif",
			wantPrefix: "https://cast.example.com/api/media/public/" + assetID.String(),
			wantFmt:    "jpeg",
		},
		{
			name:       "jpeg stays orig",
			base:       " https://cast.example.com/ ",
			assetID:    assetID.String(),
			mimeType:   "image/jpeg",
			wantPrefix: "https://cast.example.com/api/media/public/" + assetID.String(),
			wantFmt:    "orig",
		},
		{
			name:       "mp4 video stays orig",
			base:       "https://cast.example.com/sub/",
			assetID:    assetID.String(),
			mimeType:   "video/mp4",
			wantPrefix: "https://cast.example.com/sub/api/media/public/" + assetID.String(),
			wantFmt:    "orig",
		},
		{
			name:       "webp image transcodes to jpeg",
			base:       "https://cast.example.com",
			assetID:    assetID.String(),
			mimeType:   "image/webp",
			wantPrefix: "https://cast.example.com/api/media/public/" + assetID.String(),
			wantFmt:    "jpeg",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildSignedMediaPublicURL(tc.base, kr, tc.assetID, tc.mimeType, now)
			if got == "" {
				t.Fatalf("got empty URL, want signed URL")
			}
			parsed, err := url.Parse(got)
			if err != nil {
				t.Fatalf("url.Parse(%q): %v", got, err)
			}
			gotWithoutQuery := parsed.Scheme + "://" + parsed.Host + parsed.Path
			if gotWithoutQuery != tc.wantPrefix {
				t.Fatalf("URL path = %q, want %q", gotWithoutQuery, tc.wantPrefix)
			}
			q := parsed.Query()
			if gotFmt := q.Get("fmt"); gotFmt != tc.wantFmt {
				t.Fatalf("fmt = %q, want %q", gotFmt, tc.wantFmt)
			}
			expUnix, err := strconv.ParseInt(q.Get("exp"), 10, 64)
			if err != nil {
				t.Fatalf("parse exp %q: %v", q.Get("exp"), err)
			}
			if expUnix != wantExp {
				t.Fatalf("exp = %d, want %d (exact 15m TTL)", expUnix, wantExp)
			}
			sig := q.Get("sig")
			if !kr.VerifyMediaToken(assetID.String(), tc.wantFmt, expUnix, sig, now) {
				t.Fatalf("VerifyMediaToken failed at now for sig=%q", sig)
			}
			if !kr.VerifyMediaToken(assetID.String(), tc.wantFmt, expUnix, sig, now.Add(15*time.Minute-time.Second)) {
				t.Fatalf("VerifyMediaToken failed 1s before expiry")
			}
			if kr.VerifyMediaToken(assetID.String(), tc.wantFmt, expUnix, sig, now.Add(15*time.Minute)) {
				t.Fatalf("VerifyMediaToken unexpectedly accepted token at exact expiry")
			}
		})
	}
}

func TestBuildSignedMediaPublicURLRejectsInvalidInputs(t *testing.T) {
	kr := newTestMediaKeyring(t)
	validID := uuid.MustParse("550e8400-e29b-41d4-a716-446655440000").String()
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)

	cases := []struct {
		name     string
		base     string
		kr       *crypto.Keyring
		assetID  string
		mimeType string
	}{
		{name: "http rejected", base: "http://cast.example.com", kr: kr, assetID: validID, mimeType: "image/jpeg"},
		{name: "empty base", base: "", kr: kr, assetID: validID, mimeType: "image/jpeg"},
		{name: "whitespace base", base: "   ", kr: kr, assetID: validID, mimeType: "image/jpeg"},
		{name: "scheme only", base: "https://", kr: kr, assetID: validID, mimeType: "image/jpeg"},
		{name: "bare host", base: "cast.example.com", kr: kr, assetID: validID, mimeType: "image/jpeg"},
		{name: "nil keyring", base: "https://cast.example.com", kr: nil, assetID: validID, mimeType: "image/jpeg"},
		{name: "empty asset id", base: "https://cast.example.com", kr: kr, assetID: "", mimeType: "image/jpeg"},
		{name: "invalid uuid", base: "https://cast.example.com", kr: kr, assetID: "not-a-uuid", mimeType: "image/jpeg"},
		{name: "nil uuid", base: "https://cast.example.com", kr: kr, assetID: uuid.Nil.String(), mimeType: "image/jpeg"},
		{name: "empty mime", base: "https://cast.example.com", kr: kr, assetID: validID, mimeType: ""},
		{name: "audio mime", base: "https://cast.example.com", kr: kr, assetID: validID, mimeType: "audio/mpeg"},
		{name: "pdf mime", base: "https://cast.example.com", kr: kr, assetID: validID, mimeType: "application/pdf"},
		{name: "text mime", base: "https://cast.example.com", kr: kr, assetID: validID, mimeType: "text/plain"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := buildSignedMediaPublicURL(tc.base, tc.kr, tc.assetID, tc.mimeType, now); got != "" {
				t.Fatalf("got %q, want empty string", got)
			}
		})
	}
}
