package discordbot

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

func generateTestKeypair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 keypair: %v", err)
	}
	return pub, priv, hex.EncodeToString(pub)
}

func signBody(priv ed25519.PrivateKey, timestamp string, body []byte) string {
	msg := make([]byte, len(timestamp)+len(body))
	copy(msg, timestamp)
	copy(msg[len(timestamp):], body)
	return hex.EncodeToString(ed25519.Sign(priv, msg))
}

func TestParsePublicKey(t *testing.T) {
	pub, _, hexKey := generateTestKeypair(t)

	parsed, err := ParsePublicKey(hexKey)
	if err != nil {
		t.Fatalf("expected valid key, got error: %v", err)
	}
	if !pub.Equal(parsed) {
		t.Fatalf("parsed public key does not match original")
	}

	// Whitespace around a valid key should be trimmed.
	parsed, err = ParsePublicKey("  " + strings.ToUpper(hexKey) + "\n")
	if err != nil {
		t.Fatalf("expected trimmed uppercase key to parse, got: %v", err)
	}
	if !pub.Equal(parsed) {
		t.Fatalf("parsed uppercase key does not match original")
	}

	badKeys := []string{
		"",
		"abcd",
		strings.Repeat("z", 64),
		strings.Repeat("a", 63),
		strings.Repeat("a", 65),
	}
	for _, bad := range badKeys {
		_, err := ParsePublicKey(bad)
		if !errors.Is(err, ErrInvalidSignature) {
			t.Fatalf("ParsePublicKey(%q): expected ErrInvalidSignature, got %v", bad, err)
		}
		if len(bad) >= 8 && strings.Contains(err.Error(), bad) {
			t.Fatalf("error must never echo key material: %v", err)
		}
	}
}

func TestVerifySignature(t *testing.T) {
	pub, priv, _ := generateTestKeypair(t)
	otherPub, _, _ := generateTestKeypair(t)

	now := time.Unix(1700000000, 0)
	ts := strconv.FormatInt(now.Unix(), 10)
	body := []byte(`{"type":1}`)
	sig := signBody(priv, ts, body)

	t.Run("valid signature", func(t *testing.T) {
		if err := VerifySignature(pub, sig, ts, body, now); err != nil {
			t.Fatalf("expected valid signature, got: %v", err)
		}
	})

	t.Run("valid signature at exact skew boundary", func(t *testing.T) {
		pastTS := strconv.FormatInt(now.Add(-MaxTimestampSkew).Unix(), 10)
		pastSig := signBody(priv, pastTS, body)
		if err := VerifySignature(pub, pastSig, pastTS, body, now); err != nil {
			t.Fatalf("expected past boundary timestamp to succeed, got: %v", err)
		}

		futureTS := strconv.FormatInt(now.Add(MaxTimestampSkew).Unix(), 10)
		futureSig := signBody(priv, futureTS, body)
		if err := VerifySignature(pub, futureSig, futureTS, body, now); err != nil {
			t.Fatalf("expected future boundary timestamp to succeed, got: %v", err)
		}
	})

	t.Run("tampered body", func(t *testing.T) {
		tampered := []byte(`{"type":2}`)
		err := VerifySignature(pub, sig, ts, tampered, now)
		if !errors.Is(err, ErrInvalidSignature) {
			t.Fatalf("expected ErrInvalidSignature, got: %v", err)
		}
	})

	t.Run("wrong public key", func(t *testing.T) {
		err := VerifySignature(otherPub, sig, ts, body, now)
		if !errors.Is(err, ErrInvalidSignature) {
			t.Fatalf("expected ErrInvalidSignature, got: %v", err)
		}
		if strings.Contains(err.Error(), sig) {
			t.Fatalf("error must never echo signature: %v", err)
		}
	})

	t.Run("bad signature hex", func(t *testing.T) {
		badSig := strings.Repeat("g", 128)
		err := VerifySignature(pub, badSig, ts, body, now)
		if !errors.Is(err, ErrInvalidSignature) {
			t.Fatalf("expected ErrInvalidSignature, got: %v", err)
		}
		if strings.Contains(err.Error(), badSig) {
			t.Fatalf("error must never echo signature: %v", err)
		}
	})

	t.Run("stale timestamp past", func(t *testing.T) {
		oldTS := strconv.FormatInt(now.Add(-MaxTimestampSkew-time.Second).Unix(), 10)
		oldSig := signBody(priv, oldTS, body)
		err := VerifySignature(pub, oldSig, oldTS, body, now)
		if !errors.Is(err, ErrStaleTimestamp) {
			t.Fatalf("expected ErrStaleTimestamp, got: %v", err)
		}
	})

	t.Run("stale timestamp future", func(t *testing.T) {
		futureTS := strconv.FormatInt(now.Add(MaxTimestampSkew+time.Second).Unix(), 10)
		futureSig := signBody(priv, futureTS, body)
		err := VerifySignature(pub, futureSig, futureTS, body, now)
		if !errors.Is(err, ErrStaleTimestamp) {
			t.Fatalf("expected ErrStaleTimestamp, got: %v", err)
		}
	})

	t.Run("missing signature or timestamp", func(t *testing.T) {
		if err := VerifySignature(pub, "", ts, body, now); !errors.Is(err, ErrMissingSignature) {
			t.Fatalf("expected ErrMissingSignature for empty sig, got: %v", err)
		}
		if err := VerifySignature(pub, sig, "", body, now); !errors.Is(err, ErrMissingSignature) {
			t.Fatalf("expected ErrMissingSignature for empty ts, got: %v", err)
		}
	})

	t.Run("invalid timestamp format", func(t *testing.T) {
		err := VerifySignature(pub, sig, "not-a-timestamp", body, now)
		if !errors.Is(err, ErrStaleTimestamp) {
			t.Fatalf("expected ErrStaleTimestamp, got: %v", err)
		}
	})

	t.Run("extreme timestamp does not overflow", func(t *testing.T) {
		extremeTS := "-9223372036854775808"
		extremeSig := signBody(priv, extremeTS, body)
		err := VerifySignature(pub, extremeSig, extremeTS, body, now)
		if !errors.Is(err, ErrStaleTimestamp) {
			t.Fatalf("expected ErrStaleTimestamp for extreme timestamp, got: %v", err)
		}
	})

	t.Run("does not mutate rawBody backing array", func(t *testing.T) {
		buf := make([]byte, len(body), len(body)+64)
		copy(buf, body)
		extra := buf[:len(body)+4]
		copy(extra[len(body):], "XXXX")
		if err := VerifySignature(pub, sig, ts, buf, now); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if string(extra[len(body):]) != "XXXX" {
			t.Fatalf("rawBody spare capacity was mutated")
		}
	})
}
