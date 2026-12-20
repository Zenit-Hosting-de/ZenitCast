package web

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store/storetest"
)

func TestVaultDiscordBotLifecycle(t *testing.T) {
	ctx := context.Background()
	st := storetest.New(t)
	key, err := crypto.RandomBytes(32)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := crypto.NewKeyring(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	v := NewVault(st, kr)

	// Empty state.
	if has, err := v.HasDiscordBot(ctx); err != nil || has {
		t.Fatalf("expected missing discord bot config: has=%v err=%v", has, err)
	}
	if cfg, err := v.LoadDiscordBot(ctx); err != nil || !reflect.DeepEqual(cfg, DiscordBotConfig{}) {
		t.Fatalf("expected zero config on missing entry: %+v err=%v", cfg, err)
	}
	if tok, err := v.GlobalBotToken(ctx); err != nil || tok != "" {
		t.Fatalf("expected empty global token: %q err=%v", tok, err)
	}
	if err := v.UpdateDiscordCommandsSyncedAt(ctx, "2026-12-19T00:00:00Z"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound updating syncedAt when missing, got %v", err)
	}
	if err := v.DeleteDiscordBot(ctx); err != nil {
		t.Fatalf("delete missing discord bot should be nil error, got %v", err)
	}

	// Create config with whitespace and duplicate role/user IDs.
	const initialToken = "discord-bot-secret-token-initial"
	const initialPubKey = "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	saved, err := v.SaveDiscordBot(ctx, DiscordBotConfig{
		ApplicationID:         " 123456789012345678 ",
		BotToken:              "  " + initialToken + "  ",
		PublicKey:             " " + initialPubKey + " ",
		ReviewGuildID:         " 111111111111111111 ",
		ReviewChannelID:       " 222222222222222222 ",
		AllowedRoleIDs:        []string{" 100 ", "", "200", "100", "   "},
		AllowedUserIDs:        []string{" 300", "300 ", " 400 "},
		DefaultEmbedColor:     " #5865F2 ",
		AllowEveryoneMentions: true,
		CommandsSyncedAt:      " 2026-12-19T01:00:00Z ",
	})
	if err != nil {
		t.Fatalf("SaveDiscordBot create: %v", err)
	}
	if saved.ApplicationID != "123456789012345678" ||
		saved.BotToken != initialToken ||
		saved.PublicKey != initialPubKey ||
		saved.ReviewGuildID != "111111111111111111" ||
		saved.ReviewChannelID != "222222222222222222" ||
		!reflect.DeepEqual(saved.AllowedRoleIDs, []string{"100", "200"}) ||
		!reflect.DeepEqual(saved.AllowedUserIDs, []string{"300", "400"}) ||
		saved.DefaultEmbedColor != "#5865F2" ||
		!saved.AllowEveryoneMentions ||
		saved.CommandsSyncedAt != "2026-12-19T01:00:00Z" {
		t.Fatalf("unexpected saved config: %+v", saved)
	}

	if has, err := v.HasDiscordBot(ctx); err != nil || !has {
		t.Fatalf("expected discord bot config present: has=%v err=%v", has, err)
	}
	if tok, err := v.GlobalBotToken(ctx); err != nil || tok != initialToken {
		t.Fatalf("GlobalBotToken = %q, want %q (err=%v)", tok, initialToken, err)
	}

	// Verify secrets are NOT stored as plaintext in DB ciphertext.
	sec, err := st.GetSecret(ctx, ScopeDiscordBot, discordBotSecretName)
	if err != nil {
		t.Fatalf("GetSecret raw: %v", err)
	}
	if bytes.Contains(sec.ValueEnc, []byte(initialToken)) {
		t.Fatal("plaintext botToken found in encrypted database column")
	}
	if bytes.Contains(sec.ValueEnc, []byte(initialPubKey)) {
		t.Fatal("plaintext publicKey found in encrypted database column")
	}

	// AAD isolation: moving ciphertext to another scope/name fails decryption.
	if err := st.PutSecret(ctx, &store.Secret{
		Scope:      ScopeMediaProviderKey,
		Name:       "discord-aad-test",
		ValueEnc:   sec.ValueEnc,
		Nonce:      sec.Nonce,
		KeyVersion: sec.KeyVersion,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := v.GetSecret(ctx, ScopeMediaProviderKey, "discord-aad-test"); err == nil {
		t.Fatal("expected AAD mismatch error when reading discord ciphertext under another scope")
	}
	if err := v.DeleteSecret(ctx, ScopeMediaProviderKey, "discord-aad-test"); err != nil {
		t.Fatal(err)
	}

	// Update with empty/whitespace secret fields preserves BotToken, PublicKey, CommandsSyncedAt.
	updated, err := v.SaveDiscordBot(ctx, DiscordBotConfig{
		ApplicationID:         "987654321098765432",
		BotToken:              "   ",
		PublicKey:             "",
		ReviewGuildID:         "",
		ReviewChannelID:       "333333333333333333",
		AllowedRoleIDs:        []string{},
		AllowedUserIDs:        nil,
		DefaultEmbedColor:     "#10B981",
		AllowEveryoneMentions: false,
		CommandsSyncedAt:      "",
	})
	if err != nil {
		t.Fatalf("SaveDiscordBot preserve: %v", err)
	}
	if updated.BotToken != initialToken {
		t.Fatalf("expected BotToken preserved, got %q", updated.BotToken)
	}
	if updated.PublicKey != initialPubKey {
		t.Fatalf("expected PublicKey preserved, got %q", updated.PublicKey)
	}
	if updated.CommandsSyncedAt != "2026-12-19T01:00:00Z" {
		t.Fatalf("expected CommandsSyncedAt preserved, got %q", updated.CommandsSyncedAt)
	}
	if updated.ApplicationID != "987654321098765432" ||
		updated.ReviewGuildID != "" ||
		updated.ReviewChannelID != "333333333333333333" ||
		len(updated.AllowedRoleIDs) != 0 ||
		len(updated.AllowedUserIDs) != 0 ||
		updated.DefaultEmbedColor != "#10B981" ||
		updated.AllowEveryoneMentions {
		t.Fatalf("unexpected updated non-secret fields: %+v", updated)
	}

	// UpdateDiscordCommandsSyncedAt updates only the timestamp.
	if err := v.UpdateDiscordCommandsSyncedAt(ctx, " 2026-12-19T02:30:00Z "); err != nil {
		t.Fatalf("UpdateDiscordCommandsSyncedAt: %v", err)
	}
	loaded, err := v.LoadDiscordBot(ctx)
	if err != nil {
		t.Fatalf("LoadDiscordBot after sync update: %v", err)
	}
	if loaded.CommandsSyncedAt != "2026-12-19T02:30:00Z" ||
		loaded.BotToken != initialToken ||
		loaded.PublicKey != initialPubKey ||
		loaded.ApplicationID != "987654321098765432" {
		t.Fatalf("unexpected config after sync update: %+v", loaded)
	}

	// Rotating BotToken and PublicKey replaces them.
	const rotatedToken = "discord-bot-secret-token-rotated"
	const rotatedPubKey = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	rotated, err := v.SaveDiscordBot(ctx, DiscordBotConfig{
		ApplicationID: loaded.ApplicationID,
		BotToken:      rotatedToken,
		PublicKey:     rotatedPubKey,
	})
	if err != nil {
		t.Fatalf("SaveDiscordBot rotate token: %v", err)
	}
	if rotated.BotToken != rotatedToken || rotated.PublicKey != rotatedPubKey {
		t.Fatalf("expected rotated secrets, got %+v", rotated)
	}
	if tok, err := v.GlobalBotToken(ctx); err != nil || tok != rotatedToken {
		t.Fatalf("GlobalBotToken after rotation = %q, want %q (err=%v)", tok, rotatedToken, err)
	}

	// Key rotation re-encrypts ScopeDiscordBot automatically.
	newKey, err := crypto.RandomBytes(32)
	if err != nil {
		t.Fatal(err)
	}
	krRot, err := crypto.NewKeyring(newKey, key)
	if err != nil {
		t.Fatal(err)
	}
	res, err := NewVault(st, krRot).RotateKeys(ctx)
	if err != nil || res.Secrets != 1 || res.Failed != 0 {
		t.Fatalf("RotateKeys: %+v err=%v", res, err)
	}
	krNew, _ := crypto.NewKeyring(newKey, nil)
	if tok, err := NewVault(st, krNew).GlobalBotToken(ctx); err != nil || tok != rotatedToken {
		t.Fatalf("GlobalBotToken after key rotation = %q, want %q (err=%v)", tok, rotatedToken, err)
	}

	// Delete is idempotent.
	if err := v.DeleteDiscordBot(ctx); err != nil {
		t.Fatalf("DeleteDiscordBot: %v", err)
	}
	if has, err := v.HasDiscordBot(ctx); err != nil || has {
		t.Fatalf("expected deleted discord bot config: has=%v err=%v", has, err)
	}
	if tok, err := v.GlobalBotToken(ctx); err != nil || tok != "" {
		t.Fatalf("expected empty token after delete: %q err=%v", tok, err)
	}
	if err := v.DeleteDiscordBot(ctx); err != nil {
		t.Fatalf("second DeleteDiscordBot should be idempotent, got %v", err)
	}
}

func TestVaultDiscordBotConcurrentUpdatesAndNoResurrect(t *testing.T) {
	ctx := context.Background()
	st := storetest.New(t)
	key, err := crypto.RandomBytes(32)
	if err != nil {
		t.Fatal(err)
	}
	kr, err := crypto.NewKeyring(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	v := NewVault(st, kr)

	const secretToken = "discord-cas-token-keep-me"
	const secretPubKey = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if _, err := v.SaveDiscordBot(ctx, DiscordBotConfig{
		ApplicationID: "123456789",
		BotToken:      secretToken,
		PublicKey:     secretPubKey,
	}); err != nil {
		t.Fatal(err)
	}

	// Concurrent SaveDiscordBot (blank secrets) + UpdateDiscordCommandsSyncedAt must preserve secrets.
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := range 6 {
		wg.Add(2)
		go func(n int) {
			defer wg.Done()
			_, err := v.SaveDiscordBot(ctx, DiscordBotConfig{
				ApplicationID:     "123456789",
				DefaultEmbedColor: "#5865F2",
				ReviewChannelID:   string(rune('0' + n)),
			})
			if err != nil && !errors.Is(err, store.ErrConflict) {
				errs <- err
			}
		}(i)
		go func(n int) {
			defer wg.Done()
			if err := v.UpdateDiscordCommandsSyncedAt(ctx, "2026-12-20T12:00:0"+string(rune('0'+n))+"Z"); err != nil && !errors.Is(err, store.ErrConflict) {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("unexpected concurrent error: %v", err)
	}
	cfg, err := v.LoadDiscordBot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BotToken != secretToken || cfg.PublicKey != secretPubKey {
		t.Fatalf("concurrent update lost secrets: token=%q pubKey=%q", cfg.BotToken, cfg.PublicKey)
	}
	if cfg.CommandsSyncedAt == "" {
		t.Fatalf("expected CommandsSyncedAt to be set, got empty")
	}

	// Delete followed by UpdateDiscordCommandsSyncedAt must not resurrect config.
	if err := v.DeleteDiscordBot(ctx); err != nil {
		t.Fatal(err)
	}
	if err := v.UpdateDiscordCommandsSyncedAt(ctx, "2026-12-20T12:59:59Z"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
	if has, err := v.HasDiscordBot(ctx); err != nil || has {
		t.Fatalf("expected config not resurrected: has=%v err=%v", has, err)
	}
}
