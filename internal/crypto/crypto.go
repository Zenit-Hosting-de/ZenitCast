// Package crypto seals secrets (platform tokens, webhook URLs, OAuth client
// secrets, CLI tokens) with AES-256-GCM before they are stored in the
// database, and offers small constant-time and random-token helpers.
//
// Every sealed value records the version of the key that sealed it. The
// version is derived from the key itself (a 31-bit fingerprint), so no
// version numbers have to be configured: during a rotation the new key is
// ZENITCAST_ENCRYPTION_KEY, the previous one ZENITCAST_ENCRYPTION_KEY_OLD,
// and values sealed with the old key can still be opened and re-sealed.
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

// KeySize is the AES-256 key length in bytes.
const KeySize = 32

var (
	// ErrUnknownKey means the value was sealed with a key version that is
	// neither the current nor the old key.
	ErrUnknownKey = errors.New("crypto: value sealed with an unknown key version")
	// ErrDecrypt means authentication failed (wrong key, wrong associated
	// data or tampered ciphertext).
	ErrDecrypt = errors.New("crypto: decryption failed")
	// ErrKeySize means a key is not KeySize bytes long.
	ErrKeySize = errors.New("crypto: key must be 32 bytes")
)

// Sealed is an encrypted value as stored in the database (columns
// value_enc/credentials_enc, nonce and key_version).
type Sealed struct {
	Ciphertext []byte
	Nonce      []byte
	KeyVersion int
}

const mediaSignDomain = "zenitcast:media-public-url:v1:"

type key struct {
	version      int
	aead         cipher.AEAD
	mediaSignKey []byte
}

// Keyring holds the current key and, during a rotation, the old one. It is
// safe for concurrent use.
type Keyring struct {
	current key
	old     *key
}

// KeyVersion returns the version number recorded for values sealed with k:
// the first 31 bits of SHA-256(k), never 0.
func KeyVersion(k []byte) int {
	sum := sha256.Sum256(k)
	v := int(binary.BigEndian.Uint32(sum[:4]) & 0x7fffffff)
	if v == 0 {
		v = 1
	}
	return v
}

func newKey(k []byte) (key, error) {
	if len(k) != KeySize {
		return key{}, ErrKeySize
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return key{}, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return key{}, err
	}
	buf := make([]byte, len(mediaSignDomain)+len(k))
	copy(buf, mediaSignDomain)
	copy(buf[len(mediaSignDomain):], k)
	sum := sha256.Sum256(buf)
	mediaSignKey := make([]byte, len(sum))
	copy(mediaSignKey, sum[:])
	return key{version: KeyVersion(k), aead: aead, mediaSignKey: mediaSignKey}, nil
}

// NewKeyring creates a keyring. old may be nil.
func NewKeyring(current, old []byte) (*Keyring, error) {
	cur, err := newKey(current)
	if err != nil {
		return nil, fmt.Errorf("current key: %w", err)
	}
	kr := &Keyring{current: cur}
	if old != nil {
		o, err := newKey(old)
		if err != nil {
			return nil, fmt.Errorf("old key: %w", err)
		}
		if o.version == cur.version {
			return nil, errors.New("crypto: old key equals current key")
		}
		kr.old = &o
	}
	return kr, nil
}

// CurrentVersion returns the version of the current key.
func (k *Keyring) CurrentVersion() int { return k.current.version }

// Seal encrypts plaintext with the current key and a fresh random nonce.
// aad (optional) is authenticated but not stored; the same aad must be
// passed to Open, e.g. "account:<id>" to bind a value to its row.
func (k *Keyring) Seal(plaintext, aad []byte) (Sealed, error) {
	nonce := make([]byte, k.current.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return Sealed{}, err
	}
	return Sealed{
		Ciphertext: k.current.aead.Seal(nil, nonce, plaintext, aad),
		Nonce:      nonce,
		KeyVersion: k.current.version,
	}, nil
}

// Open decrypts a sealed value with the key matching its version.
func (k *Keyring) Open(s Sealed, aad []byte) ([]byte, error) {
	var kk *key
	switch {
	case s.KeyVersion == k.current.version:
		kk = &k.current
	case k.old != nil && s.KeyVersion == k.old.version:
		kk = k.old
	default:
		return nil, ErrUnknownKey
	}
	if len(s.Nonce) != kk.aead.NonceSize() {
		return nil, ErrDecrypt
	}
	pt, err := kk.aead.Open(nil, s.Nonce, s.Ciphertext, aad)
	if err != nil {
		return nil, ErrDecrypt
	}
	return pt, nil
}

// SealString is Seal for strings.
func (k *Keyring) SealString(plaintext string, aad []byte) (Sealed, error) {
	return k.Seal([]byte(plaintext), aad)
}

// OpenString is Open returning a string.
func (k *Keyring) OpenString(s Sealed, aad []byte) (string, error) {
	b, err := k.Open(s, aad)
	return string(b), err
}

// SealJSON marshals v and seals it.
func (k *Keyring) SealJSON(v any, aad []byte) (Sealed, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return Sealed{}, err
	}
	return k.Seal(b, aad)
}

// OpenJSON opens s and unmarshals the plaintext into v.
func (k *Keyring) OpenJSON(s Sealed, aad []byte, v any) error {
	b, err := k.Open(s, aad)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// NeedsRotation reports whether s was sealed with a key other than the
// current one.
func (k *Keyring) NeedsRotation(s Sealed) bool { return s.KeyVersion != k.current.version }

// Rotate re-seals s with the current key. It returns s unchanged and false
// when s already uses the current key.
func (k *Keyring) Rotate(s Sealed, aad []byte) (Sealed, bool, error) {
	if !k.NeedsRotation(s) {
		return s, false, nil
	}
	pt, err := k.Open(s, aad)
	if err != nil {
		return Sealed{}, false, err
	}
	out, err := k.Seal(pt, aad)
	return out, err == nil, err
}

// GenerateKey returns a new random key, base64 encoded (standard alphabet),
// suitable for ZENITCAST_ENCRYPTION_KEY.
func GenerateKey() (string, error) {
	b := make([]byte, KeySize)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// RandomBytes returns n random bytes.
func RandomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

// RandomToken returns n random bytes encoded as unpadded base64url.
func RandomToken(n int) (string, error) {
	b, err := RandomBytes(n)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// HashToken returns the hex SHA-256 of a high-entropy token (session
// tokens, setup keys). Not suitable for passwords.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Equal compares two strings in constant time. The lengths are not leaked
// either, because both values are hashed before the comparison.
func Equal(a, b string) bool {
	ha := sha256.Sum256([]byte(a))
	hb := sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}

// EqualBytes compares two byte slices in constant time (lengths hidden as
// in Equal).
func EqualBytes(a, b []byte) bool {
	ha := sha256.Sum256(a)
	hb := sha256.Sum256(b)
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
}
