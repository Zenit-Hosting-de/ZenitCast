package store_test

import (
	"bytes"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/mastodon"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func keyring(t *testing.T, current, old byte) *crypto.Keyring {
	t.Helper()
	var oldKey []byte
	if old != 0 {
		oldKey = bytes.Repeat([]byte{old}, crypto.KeySize)
	}
	k, err := crypto.NewKeyring(bytes.Repeat([]byte{current}, crypto.KeySize), oldKey)
	must(t, err)
	return k
}

const (
	instA    = "https://social.example"
	instB    = "https://mastodon.example"
	redirect = "https://zenit.example/api/v1/oauth/mastodon/callback"
)

func TestMastodonAppStoreRoundTrip(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	apps := s.MastodonApps(keyring(t, 1, 0))

	if _, ok, err := apps.GetApp(c, instA, redirect); err != nil || ok {
		t.Fatalf("empty store: ok=%v err=%v", ok, err)
	}
	want := mastodon.App{ClientID: "cid-1", ClientSecret: "very-secret-value", Scopes: "read write"}
	must(t, apps.PutApp(c, instA, redirect, want))
	got, ok, err := apps.GetApp(c, instA, redirect)
	if err != nil || !ok || got != want {
		t.Fatalf("got %+v ok=%v err=%v", got, ok, err)
	}
	// Other instance and other redirect URI are separate keys.
	if _, ok, _ := apps.GetApp(c, instB, redirect); ok {
		t.Fatal("app leaked to other instance")
	}
	if _, ok, _ := apps.GetApp(c, instA, redirect+"x"); ok {
		t.Fatal("app leaked to other redirect URI")
	}

	// The secret is not stored in plain text.
	var enc []byte
	must(t, s.Pool().QueryRow(c, `SELECT client_secret_enc FROM mastodon_app WHERE instance_url = $1`, instA).Scan(&enc))
	if bytes.Contains(enc, []byte(want.ClientSecret)) {
		t.Fatal("client secret stored in plain text")
	}

	// Replace.
	repl := mastodon.App{ClientID: "cid-2", ClientSecret: "other-secret", Scopes: "write"}
	must(t, apps.PutApp(c, instA, redirect, repl))
	if got, _, _ := apps.GetApp(c, instA, redirect); got != repl {
		t.Fatalf("after replace: %+v", got)
	}

	// Delete, also idempotently.
	must(t, apps.DeleteApp(c, instA, redirect))
	must(t, apps.DeleteApp(c, instA, redirect))
	if _, ok, _ := apps.GetApp(c, instA, redirect); ok {
		t.Fatal("app still present after delete")
	}

	if err := apps.PutApp(c, instA, redirect, mastodon.App{}); err == nil {
		t.Fatal("app without client id accepted")
	}
}

func TestMastodonAppStoreBindsSecretToRow(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	apps := s.MastodonApps(keyring(t, 1, 0))
	must(t, apps.PutApp(c, instA, redirect, mastodon.App{ClientID: "a", ClientSecret: "secret-a"}))
	must(t, apps.PutApp(c, instB, redirect, mastodon.App{ClientID: "b", ClientSecret: "secret-b"}))
	// Copy A's ciphertext into B's row: it must not open there.
	_, err := s.Pool().Exec(c, `
		UPDATE mastodon_app SET client_secret_enc = a.client_secret_enc, nonce = a.nonce
		FROM mastodon_app a WHERE a.instance_url = $1 AND mastodon_app.instance_url = $2`, instA, instB)
	must(t, err)
	if _, _, err := apps.GetApp(c, instB, redirect); err == nil {
		t.Fatal("swapped ciphertext opened")
	}
}

func TestMastodonAppStoreKeyRotation(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ctx(t)
	old := s.MastodonApps(keyring(t, 1, 0))
	must(t, old.PutApp(c, instA, redirect, mastodon.App{ClientID: "a", ClientSecret: "secret-a"}))

	// A keyring with an unrelated key cannot open the row.
	if _, _, err := s.MastodonApps(keyring(t, 3, 0)).GetApp(c, instA, redirect); err == nil {
		t.Fatal("opened with an unknown key")
	}

	// Seal one row with a key that will be lost before rotation.
	must(t, s.MastodonApps(keyring(t, 4, 0)).PutApp(c, instB, redirect, mastodon.App{ClientID: "b", ClientSecret: "secret-b"}))

	rotating := s.MastodonApps(keyring(t, 2, 1))
	if got, ok, err := rotating.GetApp(c, instA, redirect); err != nil || !ok || got.ClientSecret != "secret-a" {
		t.Fatalf("old-key value via rotating ring: %+v %v %v", got, ok, err)
	}
	rotated, dropped, err := rotating.RotateKeys(c)
	must(t, err)
	if rotated != 1 || dropped != 1 {
		t.Fatalf("rotated=%d dropped=%d", rotated, dropped)
	}
	if _, ok, _ := rotating.GetApp(c, instB, redirect); ok {
		t.Fatal("undecryptable app not dropped")
	}
	// Only the new key is needed now.
	if got, _, err := s.MastodonApps(keyring(t, 2, 0)).GetApp(c, instA, redirect); err != nil || got.ClientSecret != "secret-a" {
		t.Fatalf("after rotation: %+v %v", got, err)
	}
	if r, d, err := rotating.RotateKeys(c); err != nil || r != 0 || d != 0 {
		t.Fatalf("second rotation: %d %d %v", r, d, err)
	}
}
