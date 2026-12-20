package crypto

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"testing"
	"time"
)

func mediaTestKey(seed byte) []byte {
	k := make([]byte, KeySize)
	for i := range k {
		k[i] = seed + byte(i)
	}
	return k
}

func TestMediaTokenSignAndVerify(t *testing.T) {
	raw := mediaTestKey(1)
	rawCopy := append([]byte(nil), raw...)
	kr, err := NewKeyring(raw, nil)
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	if !bytes.Equal(raw, rawCopy) {
		t.Fatalf("NewKeyring mutated input key")
	}

	now := time.Unix(1700000000, 0)
	exp := now.Add(5 * time.Minute)
	sig := kr.SignMediaToken("asset-123", "jpg", exp)
	if len(sig) != 64 || sig != strings.ToLower(sig) {
		t.Fatalf("unexpected sig format: %q", sig)
	}

	// Verify exact domain-separated derivation and canonical payload format.
	wantDerived := sha256.Sum256(append([]byte("zenitcast:media-public-url:v1:"), raw...))
	wantPayload := "v1:asset-123:jpg:" + strconv.FormatInt(exp.Unix(), 10)
	mac := hmac.New(sha256.New, wantDerived[:])
	mac.Write([]byte(wantPayload))
	wantSig := hex.EncodeToString(mac.Sum(nil))
	if sig != wantSig {
		t.Fatalf("sig mismatch: got %q, want %q", sig, wantSig)
	}

	if !kr.VerifyMediaToken("asset-123", "jpg", exp.Unix(), sig, now) {
		t.Fatalf("expected valid token to verify")
	}
	// Just before expiration is still valid.
	if !kr.VerifyMediaToken("asset-123", "jpg", exp.Unix(), sig, exp.Add(-time.Second)) {
		t.Fatalf("expected token 1s before expiry to verify")
	}
}

func TestMediaTokenRejectsInvalidCases(t *testing.T) {
	kr, err := NewKeyring(mediaTestKey(10), nil)
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	now := time.Unix(1700000000, 0)
	exp := now.Add(time.Minute)
	sig := kr.SignMediaToken("asset-1", "png", exp)

	cases := []struct {
		name    string
		kr      *Keyring
		assetID string
		format  string
		expUnix int64
		sig     string
		now     time.Time
	}{
		{"nil keyring", nil, "asset-1", "png", exp.Unix(), sig, now},
		{"expired", kr, "asset-1", "png", exp.Unix(), sig, exp.Add(time.Second)},
		{"exp equals now", kr, "asset-1", "png", exp.Unix(), sig, exp},
		{"tampered assetID", kr, "asset-2", "png", exp.Unix(), sig, now},
		{"tampered format", kr, "asset-1", "webp", exp.Unix(), sig, now},
		{"tampered exp", kr, "asset-1", "png", exp.Add(time.Second).Unix(), sig, now},
		{"tampered sig", kr, "asset-1", "png", exp.Unix(), "00" + sig[2:], now},
		{"uppercase sig", kr, "asset-1", "png", exp.Unix(), strings.ToUpper(sig), now},
		{"short sig", kr, "asset-1", "png", exp.Unix(), sig[:62], now},
		{"long sig", kr, "asset-1", "png", exp.Unix(), sig + "00", now},
		{"non-hex sig", kr, "asset-1", "png", exp.Unix(), strings.Repeat("z", 64), now},
		{"empty assetID", kr, "", "png", exp.Unix(), sig, now},
		{"empty format", kr, "asset-1", "", exp.Unix(), sig, now},
		{"empty sig", kr, "asset-1", "png", exp.Unix(), "", now},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.kr.VerifyMediaToken(tc.assetID, tc.format, tc.expUnix, tc.sig, tc.now) {
				t.Fatalf("expected verification to fail for %s", tc.name)
			}
		})
	}
	if (*Keyring)(nil).SignMediaToken("asset-1", "png", exp) != "" {
		t.Fatalf("expected nil keyring SignMediaToken to return empty string")
	}
}

func TestMediaTokenRotation(t *testing.T) {
	oldKey := mediaTestKey(20)
	newKey := mediaTestKey(90)
	otherKey := mediaTestKey(150)

	oldKR, err := NewKeyring(oldKey, nil)
	if err != nil {
		t.Fatalf("NewKeyring old: %v", err)
	}
	rotatedKR, err := NewKeyring(newKey, oldKey)
	if err != nil {
		t.Fatalf("NewKeyring rotated: %v", err)
	}
	unrelatedKR, err := NewKeyring(otherKey, nil)
	if err != nil {
		t.Fatalf("NewKeyring unrelated: %v", err)
	}

	now := time.Unix(1700000000, 0)
	exp := now.Add(10 * time.Minute)
	oldSig := oldKR.SignMediaToken("asset-rot", "mp4", exp)
	newSig := rotatedKR.SignMediaToken("asset-rot", "mp4", exp)

	if oldSig == newSig {
		t.Fatalf("expected distinct signatures across rotated keys")
	}
	if !rotatedKR.VerifyMediaToken("asset-rot", "mp4", exp.Unix(), oldSig, now) {
		t.Fatalf("expected old key signature to verify during rotation")
	}
	if !rotatedKR.VerifyMediaToken("asset-rot", "mp4", exp.Unix(), newSig, now) {
		t.Fatalf("expected current key signature to verify during rotation")
	}
	if oldKR.VerifyMediaToken("asset-rot", "mp4", exp.Unix(), newSig, now) {
		t.Fatalf("expected old-only keyring to reject new key signature")
	}
	if unrelatedKR.VerifyMediaToken("asset-rot", "mp4", exp.Unix(), oldSig, now) {
		t.Fatalf("expected unrelated keyring to reject old signature")
	}
}

func TestMediaTokenRejectsDelimiterCollision(t *testing.T) {
	raw := mediaTestKey(42)
	kr, err := NewKeyring(raw, nil)
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	now := time.Unix(1700000000, 0)
	exp := now.Add(time.Minute)

	if sig := kr.SignMediaToken("a:b", "c", exp); sig != "" {
		t.Fatalf("expected empty sig for assetID containing ':', got %q", sig)
	}
	if sig := kr.SignMediaToken("a", "b:c", exp); sig != "" {
		t.Fatalf("expected empty sig for format containing ':', got %q", sig)
	}

	// Even a signature computed directly over the colliding raw payload must be rejected.
	derived := sha256.Sum256(append([]byte("zenitcast:media-public-url:v1:"), raw...))
	mac := hmac.New(sha256.New, derived[:])
	mac.Write([]byte("v1:a:b:c:" + strconv.FormatInt(exp.Unix(), 10)))
	forgedSig := hex.EncodeToString(mac.Sum(nil))

	if kr.VerifyMediaToken("a:b", "c", exp.Unix(), forgedSig, now) {
		t.Fatal("expected VerifyMediaToken to reject assetID containing ':'")
	}
	if kr.VerifyMediaToken("a", "b:c", exp.Unix(), forgedSig, now) {
		t.Fatal("expected VerifyMediaToken to reject format containing ':'")
	}
}
