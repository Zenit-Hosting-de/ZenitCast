package web

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcp"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/mastodon"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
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
	// Setup key hashes are not keyring-encrypted and must be skipped.
	if err := st.PutSecret(ctx, &store.Secret{Scope: auth.SetupKeyScope, Name: "setup", ValueEnc: []byte{1, 2, 3}, Nonce: []byte{4, 5, 6}, KeyVersion: 0}); err != nil {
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

// Account credentials refreshed (or deleted) after RotateKeys listed them
// must not be overwritten with the re-encrypted stale ciphertext.
func TestVaultRotateAccountKeepsConcurrentChange(t *testing.T) {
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
	changed := &domain.PlatformAccount{Platform: "discord", DisplayName: "Changed"}
	deleted := &domain.PlatformAccount{Platform: "discord", DisplayName: "Deleted"}
	for _, acc := range []*domain.PlatformAccount{changed, deleted} {
		if err := vOld.CreateAccount(ctx, acc, json.RawMessage(`{"webhookUrl":"https://example.org/stale"}`)); err != nil {
			t.Fatal(err)
		}
	}
	listed, err := st.ListPlatformAccounts(ctx, "")
	if err != nil || len(listed) != 2 {
		t.Fatalf("list: %v %v", listed, err)
	}
	if err := vRot.UpdateCredentials(ctx, changed.ID, json.RawMessage(`{"webhookUrl":"https://example.org/fresh"}`), nil); err != nil {
		t.Fatal(err)
	}
	if err := st.DeletePlatformAccount(ctx, deleted.ID); err != nil {
		t.Fatal(err)
	}
	for _, acc := range listed {
		if done, err := vRot.rotateAccount(ctx, acc); err != nil || done {
			t.Fatalf("rotate %s: %v %v", acc.DisplayName, done, err)
		}
	}
	got, err := st.GetPlatformAccount(ctx, changed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if creds, err := vRot.Credentials(got); err != nil || string(creds) != `{"webhookUrl":"https://example.org/fresh"}` {
		t.Fatalf("concurrent account refresh overwritten: %s %v", creds, err)
	}
	if _, err := st.GetPlatformAccount(ctx, deleted.ID); err != store.ErrNotFound {
		t.Fatalf("deleted account still present: %v", err)
	}
}

func TestVaultMediaAndMCPSecrets(t *testing.T) {
	ctx := context.Background()
	st := storetest.New(t)
	key, _ := crypto.RandomBytes(32)
	kr, err := crypto.NewKeyring(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	v := NewVault(st, kr)

	// Provider API key round-trip.
	if has, err := v.HasMediaProviderKey(ctx, "openai"); err != nil || has {
		t.Fatalf("expected missing key: %v %v", has, err)
	}
	if got, err := v.MediaProviderKey(ctx, "openai"); err != nil || got != "" {
		t.Fatalf("expected empty key: %q %v", got, err)
	}
	if err := v.SetMediaProviderKey(ctx, "openai", "sk-secret-123"); err != nil {
		t.Fatal(err)
	}
	if has, err := v.HasMediaProviderKey(ctx, "openai"); err != nil || !has {
		t.Fatalf("expected key present: %v %v", has, err)
	}
	if got, err := v.MediaProviderKey(ctx, "openai"); err != nil || got != "sk-secret-123" {
		t.Fatalf("got key %q %v", got, err)
	}
	if err := v.DeleteMediaProviderKey(ctx, "openai"); err != nil {
		t.Fatal(err)
	}
	if has, err := v.HasMediaProviderKey(ctx, "openai"); err != nil || has {
		t.Fatalf("expected key deleted: %v %v", has, err)
	}

	// MCP server secret round-trip.
	if has, err := v.HasMCPSecret(ctx, "fal"); err != nil || has {
		t.Fatalf("expected missing mcp secret: %v %v", has, err)
	}
	sec := mcp.ServerSecret{
		Token:   "tok-xyz",
		Headers: map[string]string{"X-API-Key": "hdr-1"},
		Env:     map[string]string{"API_KEY": "env-1"},
	}
	if err := v.SetMCPSecret(ctx, "fal", sec); err != nil {
		t.Fatal(err)
	}
	if has, err := v.HasMCPSecret(ctx, "fal"); err != nil || !has {
		t.Fatalf("expected mcp secret present: %v %v", has, err)
	}
	got, err := v.MCPSecret(ctx, "fal")
	if err != nil || got.Token != "tok-xyz" || got.Headers["X-API-Key"] != "hdr-1" || got.Env["API_KEY"] != "env-1" {
		t.Fatalf("got mcp secret %+v %v", got, err)
	}
	if err := v.DeleteMCPSecret(ctx, "fal"); err != nil {
		t.Fatal(err)
	}
	if has, err := v.HasMCPSecret(ctx, "fal"); err != nil || has {
		t.Fatalf("expected mcp secret deleted: %v %v", has, err)
	}
}

func TestVaultMediaStorageCredentials(t *testing.T) {
	ctx := context.Background()
	st := storetest.New(t)
	key, _ := crypto.RandomBytes(32)
	kr, err := crypto.NewKeyring(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	v := NewVault(st, kr)

	if has, err := v.HasMediaStorageCredentials(ctx); err != nil || has {
		t.Fatalf("expected missing s3 credentials: %v %v", has, err)
	}
	if got, err := v.MediaStorageCredentials(ctx); err != nil || got != (media.S3Credentials{}) {
		t.Fatalf("expected empty s3 credentials: %+v %v", got, err)
	}

	if err := v.SetMediaStorageCredentials(ctx, media.S3Credentials{AccessKeyID: "only-key"}); err == nil {
		t.Fatal("expected error when secret access key is missing")
	}

	creds := media.S3Credentials{
		AccessKeyID:     "AKIAIOSFODNN7EXAMPLE",
		SecretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		SessionToken:    "tok-session-123",
	}
	if err := v.SetMediaStorageCredentials(ctx, creds); err != nil {
		t.Fatal(err)
	}
	if has, err := v.HasMediaStorageCredentials(ctx); err != nil || !has {
		t.Fatalf("expected s3 credentials present: %v %v", has, err)
	}

	// Verify decrypted JSON keys and round-trip.
	raw, err := v.GetSecret(ctx, ScopeMediaStorage, mediaStorageSecretName)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m["accessKeyId"] != creds.AccessKeyID || m["secretAccessKey"] != creds.SecretAccessKey || m["sessionToken"] != creds.SessionToken {
		t.Fatalf("unexpected stored json keys/values: %+v", m)
	}

	got, err := v.MediaStorageCredentials(ctx)
	if err != nil || got != creds {
		t.Fatalf("got s3 credentials %+v %v, want %+v", got, err, creds)
	}

	// AAD isolation: reading ciphertext under another scope/name must fail.
	sec, err := st.GetSecret(ctx, ScopeMediaStorage, mediaStorageSecretName)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.PutSecret(ctx, &store.Secret{
		Scope:      ScopeMediaProviderKey,
		Name:       "wrong",
		ValueEnc:   sec.ValueEnc,
		Nonce:      sec.Nonce,
		KeyVersion: sec.KeyVersion,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := v.GetSecret(ctx, ScopeMediaProviderKey, "wrong"); err == nil {
		t.Fatal("expected AAD mismatch decryption error when moving ciphertext across scopes")
	}

	if err := v.DeleteMediaStorageCredentials(ctx); err != nil {
		t.Fatal(err)
	}
	if has, err := v.HasMediaStorageCredentials(ctx); err != nil || has {
		t.Fatalf("expected s3 credentials deleted: %v %v", has, err)
	}
}
