package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/env"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/web"
)

// seedOldKey stores a secret and an account encrypted with oldKey in the
// (migrated) database at dbURL.
func seedOldKey(t *testing.T, dbURL string, oldKey []byte) *store.Store {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	kr, err := crypto.NewKeyring(oldKey, nil)
	if err != nil {
		t.Fatal(err)
	}
	v := web.NewVault(st, kr)
	if err := v.PutSecret(ctx, web.ScopeLLMToken, "claude", []byte("tok-old")); err != nil {
		t.Fatal(err)
	}
	acc := &domain.PlatformAccount{Platform: "discord", DisplayName: "Hook"}
	if err := v.CreateAccount(ctx, acc, json.RawMessage(`{"webhookUrl":"https://example.org/hook"}`)); err != nil {
		t.Fatal(err)
	}
	return st
}

// onlyNewKey checks that every stored value is readable with newKey alone.
func onlyNewKey(t *testing.T, st *store.Store, newKey []byte) {
	t.Helper()
	ctx := context.Background()
	kr, _ := crypto.NewKeyring(newKey, nil)
	v := web.NewVault(st, kr)
	if tok, err := v.LLMToken(ctx, "claude"); err != nil || tok != "tok-old" {
		t.Fatalf("secret not rotated: %q %v", tok, err)
	}
	accs, err := st.ListPlatformAccounts(ctx, "")
	if err != nil || len(accs) != 1 {
		t.Fatalf("accounts: %v %v", accs, err)
	}
	if creds, err := v.Credentials(&accs[0]); err != nil || !strings.Contains(string(creds), "example.org/hook") {
		t.Fatalf("account not rotated: %s %v", creds, err)
	}
}

func TestAdminRotateKeys(t *testing.T) {
	_, dbURL := storetest.NewUnmigrated(t)
	oldKey, _ := crypto.RandomBytes(32)
	newKey, _ := crypto.RandomBytes(32)
	st := seedOldKey(t, dbURL, oldKey)

	t.Setenv(env.VarDatabaseURL, dbURL)
	t.Setenv(env.VarEncryptionKey, base64.StdEncoding.EncodeToString(newKey))
	var out, errOut bytes.Buffer
	if code := run([]string{"admin", "rotate-keys"}, nil, &out, &errOut); code != 1 ||
		!strings.Contains(errOut.String(), env.VarEncryptionKeyOld) {
		t.Fatalf("without old key: %d %q", code, errOut.String())
	}
	t.Setenv(env.VarEncryptionKeyOld, base64.StdEncoding.EncodeToString(oldKey))
	out.Reset()
	if code := run([]string{"admin", "rotate-keys"}, nil, &out, &errOut); code != 0 ||
		!strings.Contains(out.String(), "Re-encrypted 1 secrets and 1 account credentials") {
		t.Fatalf("rotate-keys: %d %q %q", code, out.String(), errOut.String())
	}
	onlyNewKey(t, st, newKey)
	out.Reset()
	if code := run([]string{"admin", "rotate-keys"}, nil, &out, &errOut); code != 0 ||
		!strings.Contains(out.String(), "Re-encrypted 0 secrets and 0 account credentials") {
		t.Fatalf("second run: %d %q", code, out.String())
	}
	if code := run([]string{"admin", "bogus"}, nil, &out, &errOut); code != 1 {
		t.Fatalf("unknown admin command: %d", code)
	}
}

func TestStartupRotation(t *testing.T) {
	newKey, _ := crypto.RandomBytes(32)
	oldKey, _ := crypto.RandomBytes(32)
	var st *store.Store
	startInstanceWith(t, func(cfg *env.Config, o *Options) {
		st = seedOldKey(t, cfg.DatabaseURL, oldKey)
		cfg.EncryptionKey, cfg.EncryptionKeyOld = newKey, oldKey
	})
	// The app rotated the values before it started serving.
	onlyNewKey(t, st, newKey)
}
