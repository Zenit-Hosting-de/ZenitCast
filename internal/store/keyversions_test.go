package store_test

import (
	"reflect"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func TestKeyVersionsInUse(t *testing.T) {
	s := storetest.New(t)
	c := ctx(t)

	got, err := s.KeyVersionsInUse(c)
	must(t, err)
	if len(got) != 0 {
		t.Fatalf("empty database: got %v, want no versions", got)
	}

	must(t, s.PutSecret(c, &store.Secret{Scope: "oauth", Name: "a", ValueEnc: []byte{1}, Nonce: []byte{1}, KeyVersion: 11}))
	must(t, s.PutSecret(c, &store.Secret{Scope: "oauth", Name: "b", ValueEnc: []byte{1}, Nonce: []byte{1}, KeyVersion: 22}))
	// Setup key hashes are not keyring-encrypted and must be ignored.
	must(t, s.PutSecret(c, &store.Secret{Scope: "auth.setup-key", Name: "setup", ValueEnc: []byte{1}, Nonce: []byte{1}, KeyVersion: 0}))
	must(t, s.CreatePlatformAccount(c, &domain.PlatformAccount{Platform: domain.PlatformX, DisplayName: "x",
		CredentialsEnc: []byte{1}, Nonce: []byte{1}, KeyVersion: 11}))
	// An account without credentials does not count, whatever its version.
	must(t, s.CreatePlatformAccount(c, &domain.PlatformAccount{Platform: domain.PlatformX, DisplayName: "empty", KeyVersion: 33}))

	got, err = s.KeyVersionsInUse(c)
	must(t, err)
	if want := map[string]int{"11": 2, "22": 1}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	unknown, n := store.UnknownKeyVersions(got, 11)
	if want := map[string]int{"22": 1}; !reflect.DeepEqual(unknown, want) || n != 1 {
		t.Fatalf("unknown = %v (%d), want %v (1)", unknown, n, want)
	}
	if unknown, n := store.UnknownKeyVersions(got, 22, 11); len(unknown) != 0 || n != 0 {
		t.Fatalf("all known: got %v (%d)", unknown, n)
	}
	if v := store.SortedKeyVersions(map[string]int{"100": 1, "9": 1, "22": 1}); !reflect.DeepEqual(v, []string{"9", "22", "100"}) {
		t.Fatalf("sorted = %v", v)
	}
}
