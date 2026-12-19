package crypto

import (
	"bytes"
	"encoding/base64"
	"errors"
	"testing"
)

func testKey(b byte) []byte { return bytes.Repeat([]byte{b}, KeySize) }

func TestSealOpen(t *testing.T) {
	kr, err := NewKeyring(testKey(1), nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := kr.SealString("hunter2", []byte("account:1"))
	if err != nil {
		t.Fatal(err)
	}
	if s.KeyVersion != kr.CurrentVersion() || s.KeyVersion == 0 || len(s.Nonce) != 12 {
		t.Fatalf("unexpected sealed value %+v", s)
	}
	if bytes.Contains(s.Ciphertext, []byte("hunter2")) {
		t.Fatal("plaintext visible")
	}
	got, err := kr.OpenString(s, []byte("account:1"))
	if err != nil || got != "hunter2" {
		t.Fatalf("open: %q %v", got, err)
	}
	if _, err := kr.Open(s, []byte("account:2")); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("wrong aad: %v", err)
	}
	s.Ciphertext[0] ^= 1
	if _, err := kr.Open(s, []byte("account:1")); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("tampered: %v", err)
	}
	s2, _ := kr.SealString("hunter2", nil)
	s3, _ := kr.SealString("hunter2", nil)
	if bytes.Equal(s2.Nonce, s3.Nonce) || bytes.Equal(s2.Ciphertext, s3.Ciphertext) {
		t.Fatal("nonce reuse")
	}
}

func TestRotation(t *testing.T) {
	oldRing, _ := NewKeyring(testKey(1), nil)
	sealed, err := oldRing.SealJSON(map[string]string{"token": "abc"}, nil)
	if err != nil {
		t.Fatal(err)
	}

	other, _ := NewKeyring(testKey(2), nil)
	if _, err := other.Open(sealed, nil); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("expected ErrUnknownKey, got %v", err)
	}

	kr, err := NewKeyring(testKey(2), testKey(1))
	if err != nil {
		t.Fatal(err)
	}
	if !kr.NeedsRotation(sealed) {
		t.Fatal("expected rotation needed")
	}
	var v map[string]string
	if err := kr.OpenJSON(sealed, nil, &v); err != nil || v["token"] != "abc" {
		t.Fatalf("open old: %v %v", v, err)
	}
	rotated, changed, err := kr.Rotate(sealed, nil)
	if err != nil || !changed || rotated.KeyVersion != kr.CurrentVersion() {
		t.Fatalf("rotate: %+v %v %v", rotated, changed, err)
	}
	same, changed, err := kr.Rotate(rotated, nil)
	if err != nil || changed || !bytes.Equal(same.Ciphertext, rotated.Ciphertext) {
		t.Fatal("second rotation must be a no-op")
	}
	if _, err := other.Open(rotated, nil); err != nil {
		t.Fatalf("new-key-only ring cannot open rotated value: %v", err)
	}
}

func TestKeyringErrors(t *testing.T) {
	if _, err := NewKeyring([]byte("short"), nil); !errors.Is(err, ErrKeySize) {
		t.Fatal(err)
	}
	if _, err := NewKeyring(testKey(1), []byte("x")); !errors.Is(err, ErrKeySize) {
		t.Fatal(err)
	}
	if _, err := NewKeyring(testKey(1), testKey(1)); err == nil {
		t.Fatal("identical keys must fail")
	}
	if KeyVersion(testKey(1)) == KeyVersion(testKey(2)) {
		t.Fatal("versions must differ")
	}
	if KeyVersion(testKey(1)) == 0 || KeyVersion(nil) == 0 {
		t.Fatal("key version must never be zero")
	}
}

func TestOpenEdgeCases(t *testing.T) {
	kr, err := NewKeyring(testKey(7), nil)
	if err != nil {
		t.Fatal(err)
	}
	s, err := kr.SealString("top-secret", []byte("aad:1"))
	if err != nil {
		t.Fatal(err)
	}
	// Wrong nonce lengths must return ErrDecrypt without panicking.
	for _, nonce := range [][]byte{nil, {}, {1, 2, 3}, bytes.Repeat([]byte{9}, 24)} {
		bad := Sealed{Ciphertext: s.Ciphertext, Nonce: nonce, KeyVersion: s.KeyVersion}
		if _, err := kr.Open(bad, []byte("aad:1")); !errors.Is(err, ErrDecrypt) {
			t.Errorf("nonce len %d: got %v, want ErrDecrypt", len(nonce), err)
		}
	}
	// Tampered nonce must fail authentication.
	badNonce := append([]byte(nil), s.Nonce...)
	badNonce[0] ^= 0xff
	if _, err := kr.Open(Sealed{Ciphertext: s.Ciphertext, Nonce: badNonce, KeyVersion: s.KeyVersion}, []byte("aad:1")); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("tampered nonce: %v", err)
	}
	// Unmarshalable JSON must fail SealJSON.
	if _, err := kr.SealJSON(make(chan int), nil); err == nil {
		t.Fatal("SealJSON accepted chan")
	}
	// OpenJSON with unknown key and invalid JSON payload.
	var dst map[string]string
	if err := kr.OpenJSON(Sealed{KeyVersion: s.KeyVersion + 1}, nil, &dst); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("OpenJSON unknown key: %v", err)
	}
	raw, _ := kr.SealString("not-json", nil)
	if err := kr.OpenJSON(raw, nil, &dst); err == nil {
		t.Fatal("OpenJSON accepted invalid JSON")
	}
}

func TestHelpers(t *testing.T) {
	if !Equal("abc", "abc") || Equal("abc", "abd") || Equal("abc", "abcd") || !EqualBytes(nil, []byte{}) {
		t.Fatal("Equal broken")
	}
	if Equal("", "a") || Equal("prefix", "prefix-extended") || EqualBytes([]byte{1, 2}, []byte{1, 2, 3}) {
		t.Fatal("Equal length-mismatch broken")
	}
	tok, err := RandomToken(32)
	if err != nil || len(tok) != 43 {
		t.Fatalf("token %q %v", tok, err)
	}
	if HashToken(tok) == HashToken(tok+"x") || len(HashToken(tok)) != 64 {
		t.Fatal("HashToken broken")
	}
	k, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(k)
	if err != nil || len(raw) != KeySize {
		t.Fatal("GenerateKey broken")
	}
}
