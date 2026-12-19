// Package discordbot implements the stateless, HTTP-based Discord Interactions
// endpoint and review notification helpers for ZenitCast.
package discordbot

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// MaxInteractionBodyBytes caps the incoming Discord interaction request body (256 KiB).
const MaxInteractionBodyBytes int64 = 256 << 10

// MaxTimestampSkew defines the allowed clock skew for replay protection.
const MaxTimestampSkew = 5 * time.Minute

var (
	// ErrMissingSignature is returned when signature or timestamp headers are empty.
	ErrMissingSignature = errors.New("missing discord signature or timestamp")
	// ErrInvalidSignature is returned when the Ed25519 signature or key is malformed or fails verification.
	ErrInvalidSignature = errors.New("invalid discord signature")
	// ErrStaleTimestamp is returned when the request timestamp is invalid or outside MaxTimestampSkew.
	ErrStaleTimestamp = errors.New("stale discord interaction timestamp")
)

// ParsePublicKey parses a hex-encoded 32-byte Ed25519 public key without ever echoing the input.
func ParsePublicKey(hexKey string) (ed25519.PublicKey, error) {
	trimmed := strings.TrimSpace(hexKey)
	if len(trimmed) != ed25519.PublicKeySize*2 {
		return nil, fmt.Errorf("%w: public key must be %d hex characters", ErrInvalidSignature, ed25519.PublicKeySize*2)
	}
	raw, err := hex.DecodeString(trimmed)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("%w: malformed public key hex", ErrInvalidSignature)
	}
	return ed25519.PublicKey(raw), nil
}

// VerifySignature validates a Discord interaction's Ed25519 signature and timestamp replay window.
// Errors never include the public key or signature bytes.
func VerifySignature(pubKey ed25519.PublicKey, signatureHex, timestamp string, rawBody []byte, now time.Time) error {
	if len(pubKey) != ed25519.PublicKeySize {
		return fmt.Errorf("%w: invalid public key length", ErrInvalidSignature)
	}

	sigStr := signatureHex
	tsStr := timestamp
	if strings.TrimSpace(sigStr) == "" || strings.TrimSpace(tsStr) == "" {
		return ErrMissingSignature
	}
	if sigStr != strings.TrimSpace(sigStr) || tsStr != strings.TrimSpace(tsStr) {
		return ErrInvalidSignature
	}

	if len(sigStr) != ed25519.SignatureSize*2 {
		return fmt.Errorf("%w: signature must be %d hex characters", ErrInvalidSignature, ed25519.SignatureSize*2)
	}
	sig, err := hex.DecodeString(sigStr)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("%w: malformed signature hex", ErrInvalidSignature)
	}

	if !isAllASCIIDigits(tsStr) {
		return fmt.Errorf("%w: invalid timestamp format", ErrStaleTimestamp)
	}
	unixTS, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return fmt.Errorf("%w: invalid timestamp format", ErrStaleTimestamp)
	}
	tsTime := time.Unix(unixTS, 0)
	if now.Sub(tsTime) > MaxTimestampSkew || tsTime.Sub(now) > MaxTimestampSkew {
		return ErrStaleTimestamp
	}

	message := make([]byte, len(tsStr)+len(rawBody))
	copy(message, tsStr)
	copy(message[len(tsStr):], rawBody)

	if !ed25519.Verify(pubKey, message, sig) {
		return ErrInvalidSignature
	}
	return nil
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
