package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

// Argon2Params are the argon2id cost parameters.
type Argon2Params struct {
	Memory      uint32 // KiB
	Iterations  uint32
	Parallelism uint8
	SaltLength  uint32
	KeyLength   uint32
}

// DefaultArgon2Params follow the OWASP recommendation (64 MiB, 3 passes).
var DefaultArgon2Params = Argon2Params{Memory: 64 * 1024, Iterations: 3, Parallelism: 2, SaltLength: 16, KeyLength: 32}

// argonSlots caps concurrent argon2id runs process-wide. Each run allocates
// the full Memory cost (64 MiB by default); without a cap, parallel login
// requests from many rate-limit keys could exhaust memory. Hashing for
// admin actions waits for a free slot; login verification waits at most
// argonWait and then gives up with errArgonBusy (the caller answers 429).
var argonSlots = make(chan struct{}, max(runtime.GOMAXPROCS(0), 2))

// argonWait is how long a login waits for a free argon2id slot.
var argonWait = 2 * time.Second

// errArgonBusy means no argon2id slot became free within argonWait.
var errArgonBusy = errors.New("auth: password hashing busy")

func idKey(password, salt []byte, time, memory uint32, threads uint8, keyLen uint32) []byte {
	argonSlots <- struct{}{}
	defer func() { <-argonSlots }()
	return argon2.IDKey(password, salt, time, memory, threads, keyLen)
}

// idKeyWait is idKey but waits at most wait (or until ctx ends) for a slot.
func idKeyWait(ctx context.Context, wait time.Duration, password, salt []byte, t, memory uint32, threads uint8, keyLen uint32) ([]byte, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case argonSlots <- struct{}{}:
	case <-timer.C:
		return nil, errArgonBusy
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-argonSlots }()
	return argon2.IDKey(password, salt, t, memory, threads, keyLen), nil
}

// ErrInvalidHash means a stored password hash cannot be parsed.
var ErrInvalidHash = errors.New("auth: invalid password hash")

// HashPassword returns an argon2id hash in PHC string format:
// $argon2id$v=19$m=65536,t=3,p=2$<salt>$<hash> (raw base64).
func HashPassword(password string, p Argon2Params) (string, error) {
	if p.SaltLength == 0 {
		p = DefaultArgon2Params
	}
	if p.Memory == 0 || p.Iterations == 0 || p.Parallelism == 0 || p.KeyLength == 0 {
		return "", errors.New("auth: invalid argon2 parameters")
	}
	salt := make([]byte, p.SaltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := idKey([]byte(password), salt, p.Iterations, p.Memory, p.Parallelism, p.KeyLength)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, p.Memory, p.Iterations, p.Parallelism, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// hashPasswordWait is HashPassword with a bounded wait for an argon2id slot.
// It returns errArgonBusy (or the context error) when none was free.
func hashPasswordWait(ctx context.Context, password string, p Argon2Params) (string, error) {
	if p.SaltLength == 0 {
		p = DefaultArgon2Params
	}
	if p.Memory == 0 || p.Iterations == 0 || p.Parallelism == 0 || p.KeyLength == 0 {
		return "", errors.New("auth: invalid argon2 parameters")
	}
	salt := make([]byte, p.SaltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := idKeyWait(ctx, argonWait, []byte(password), salt, p.Iterations, p.Memory, p.Parallelism, p.KeyLength)
	if err != nil {
		return "", err
	}
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, p.Memory, p.Iterations, p.Parallelism, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// VerifyPassword checks password against a hash created by HashPassword,
// in constant time. It returns false for malformed hashes.
func VerifyPassword(password, encoded string) bool {
	p, salt, key, err := decodeHash(encoded)
	if err != nil {
		return false
	}
	got := idKey([]byte(password), salt, p.Iterations, p.Memory, p.Parallelism, uint32(len(key)))
	return subtle.ConstantTimeCompare(got, key) == 1
}

// verifyPasswordWait is VerifyPassword with a bounded wait for an argon2id
// slot. It returns errArgonBusy (or the context error) when none was free.
func verifyPasswordWait(ctx context.Context, password, encoded string) (bool, error) {
	p, salt, key, err := decodeHash(encoded)
	if err != nil {
		return false, nil
	}
	got, err := idKeyWait(ctx, argonWait, []byte(password), salt, p.Iterations, p.Memory, p.Parallelism, uint32(len(key)))
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(got, key) == 1, nil
}

// NeedsRehash reports whether encoded uses parameters other than p.
func NeedsRehash(encoded string, p Argon2Params) bool {
	hp, salt, key, err := decodeHash(encoded)
	if err != nil {
		return true
	}
	return hp.Memory != p.Memory || hp.Iterations != p.Iterations || hp.Parallelism != p.Parallelism ||
		uint32(len(salt)) != p.SaltLength || uint32(len(key)) != p.KeyLength
}

func decodeHash(encoded string) (Argon2Params, []byte, []byte, error) {
	var p Argon2Params
	if strings.ContainsAny(encoded, "\r\n") {
		return p, nil, nil, ErrInvalidHash
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return p, nil, nil, ErrInvalidHash
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version ||
		parts[2] != fmt.Sprintf("v=%d", version) {
		return p, nil, nil, ErrInvalidHash
	}
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.Memory, &p.Iterations, &p.Parallelism); err != nil ||
		parts[3] != fmt.Sprintf("m=%d,t=%d,p=%d", p.Memory, p.Iterations, p.Parallelism) {
		return p, nil, nil, ErrInvalidHash
	}
	if p.Memory == 0 || p.Iterations == 0 || p.Parallelism == 0 || p.Memory > 4*1024*1024 || p.Iterations > 100 {
		return p, nil, nil, ErrInvalidHash
	}
	b64 := base64.RawStdEncoding.Strict()
	salt, err := b64.DecodeString(parts[4])
	if err != nil || len(salt) < 8 || len(salt) > 1024 {
		return p, nil, nil, ErrInvalidHash
	}
	key, err := b64.DecodeString(parts[5])
	if err != nil || len(key) < 16 || len(key) > 1024 {
		return p, nil, nil, ErrInvalidHash
	}
	p.SaltLength, p.KeyLength = uint32(len(salt)), uint32(len(key))
	return p, salt, key, nil
}
