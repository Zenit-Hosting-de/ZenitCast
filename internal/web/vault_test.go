package web

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/mastodon"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func TestVaultRotateKeys(t *testing.T) {
	ctx := context.Background()
	st := storetest.New(t)
	oldKey, _ := crypto.RandomBytes(32)
	newKey, _ := crypto.RandomBytes(32)
	krOld, err := crypto.NewKeyring(oldKey, nil)
	if err != nil {
		t.Fatal(err)
	}
	v := NewVault(st, krOld)
	acc := &domain.PlatformAccount{Platform: "discord", DisplayName: "Hook"}
	if err := v.CreateAccount(ctx, acc, json.RawMessage(`{"webhookUrl":"https://example.org/hook"}`)); err != nil {
		t.Fatal(err)
	}
	if err := v.SetOAuthClient(ctx, "linkedin", OAuthClient{ClientID: "cid", ClientSecret: "csecret"}); err != nil {
		t.Fatal(err)
	}
	app := mastodon.App{ClientID: "mid", ClientSecret: "msecret"}
	if err := v.MastodonApps().PutApp(ctx, "https://social.example.org", "https://zc.example.org/cb", app); err != nil {
		t.Fatal(err)
	}

	// Rotation with the old key as previous key.
	krRot, err := crypto.NewKeyring(newKey, oldKey)
	if err != nil {
		t.Fatal(err)
	}
	res, err := NewVault(st, krRot).RotateKeys(ctx)
	if err != nil || res.Secrets != 2 || res.Accounts != 1 || res.Failed != 0 {
		t.Fatalf("rotate: %+v %v", res, err)
	}
	if res, err := NewVault(st, krRot).RotateKeys(ctx); err != nil || res != (RotationResult{}) {
		t.Fatalf("second rotation must be a no-op: %+v %v", res, err)
	}

	// Everything is readable with the new key alone.
	krNew, _ := crypto.NewKeyring(newKey, nil)
	vn := NewVault(st, krNew)
	stored, err := st.GetPlatformAccount(ctx, acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if creds, err := vn.Credentials(stored); err != nil || string(creds) != `{"webhookUrl":"https://example.org/hook"}` {
		t.Fatalf("account credentials: %s %v", creds, err)
	}
	if c, err := vn.OAuthClient(ctx, "linkedin"); err != nil || c.ClientSecret != "csecret" {
		t.Fatalf("oauth client: %+v %v", c, err)
	}
	got, ok, err := vn.MastodonApps().GetApp(ctx, "https://social.example.org/", "https://zc.example.org/cb")
	if err != nil || !ok || got.ClientSecret != "msecret" {
		t.Fatalf("mastodon app: %+v %v %v", got, ok, err)
	}

	// Without the previous key, values on an unknown key are reported.
	if err := v.PutSecret(ctx, ScopeLLMToken, "claude", []byte("tok")); err != nil {
		t.Fatal(err)
	}
	if res, err := vn.RotateKeys(ctx); err == nil || res.Failed != 1 {
		t.Fatalf("rotation without old key: %+v %v", res, err)
	}
}

// A secret saved (or deleted) after RotateKeys listed it must not be
// overwritten with the re-encrypted stale value.
func TestVaultRotateSecretKeepsConcurrentChange(t *testing.T) {
	ctx := context.Background()
	st := storetest.New(t)
	oldKey, _ := crypto.RandomBytes(32)
	newKey, _ := crypto.RandomBytes(32)
	krOld, _ := crypto.NewKeyring(oldKey, nil)
	krRot, err := crypto.NewKeyring(newKey, oldKey)
	if err != nil {
		t.Fatal(err)
	}
	vOld, vRot := NewVault(st, krOld), NewVault(st, krRot)
	for _, name := range []string{"changed", "deleted"} {
		if err := vOld.PutSecret(ctx, ScopeLLMToken, name, []byte("stale")); err != nil {
			t.Fatal(err)
		}
	}
	listed, err := st.ListSecrets(ctx, ScopeLLMToken)
	if err != nil || len(listed) != 2 {
		t.Fatalf("list: %v %v", listed, err)
	}
	// Another replica saves a new token and deletes the other one.
	if err := vRot.PutSecret(ctx, ScopeLLMToken, "changed", []byte("fresh")); err != nil {
		t.Fatal(err)
	}
	if err := vRot.DeleteSecret(ctx, ScopeLLMToken, "deleted"); err != nil {
		t.Fatal(err)
	}
	for _, sec := range listed {
		if done, err := vRot.rotateSecret(ctx, sec); err != nil || done {
			t.Fatalf("rotate %s: %v %v", sec.Name, done, err)
		}
	}
	if tok, err := vRot.LLMToken(ctx, "changed"); err != nil || tok != "fresh" {
		t.Fatalf("concurrent change overwritten: %q %v", tok, err)
	}
	if tok, err := vRot.LLMToken(ctx, "deleted"); err != nil || tok != "" {
		t.Fatalf("deleted secret resurrected: %q %v", tok, err)
	}
}
