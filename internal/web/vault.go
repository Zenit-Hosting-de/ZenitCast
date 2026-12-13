package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/mastodon"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Secret scopes used by the Vault (table secret).
const (
	ScopeOAuthClient  = "oauth.client" // name = platform, value {"clientId","clientSecret"}
	ScopeLLMToken     = "llm.token"    // name = adapter id, value = token
	ScopeMastodonApps = "mastodon.app" // name = instance + " " + redirect URI, value = mastodon.App
	ScopeSourceKey    = "source.key"   // name = source id, value = access key of a context feed
	ScopeMCPAPIKey    = "mcp.apikey"   // name = mcp server id, value = API key / bearer token
	ScopeMediaAPIKey  = "media.apikey" // name = native media provider id (e.g. "gemini"), value = API key
)

// Account status values.
const (
	AccountConnected = "connected"
	AccountExpired   = "expired"
	AccountError     = "error"
)

// OAuthClient is the OAuth client configuration of a platform as entered in
// the UI.
type OAuthClient struct {
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
}

// Vault encrypts and decrypts everything secret the app stores: account
// credentials (platform_account.credentials_enc), OAuth client secrets and
// CLI tokens (table secret). Plaintext never leaves it except towards
// connectors and the job queue. Safe for concurrent use.
type Vault struct {
	st *store.Store
	kr *crypto.Keyring
}

// NewVault returns a Vault on st using kr.
func NewVault(st *store.Store, kr *crypto.Keyring) *Vault { return &Vault{st: st, kr: kr} }

func accountAAD(id uuid.UUID) []byte { return []byte("account:" + id.String()) }

func secretAAD(scope, name string) []byte { return []byte("secret:" + scope + ":" + name) }

// CreateAccount encrypts credentials and stores a new account. acc.ID is
// assigned when zero; Status defaults to "connected".
func (v *Vault) CreateAccount(ctx context.Context, acc *domain.PlatformAccount, credentials json.RawMessage) error {
	if acc.ID == uuid.Nil {
		acc.ID = uuid.New()
	}
	if acc.Status == "" {
		acc.Status = AccountConnected
	}
	if len(acc.Settings) == 0 {
		acc.Settings = json.RawMessage(`{}`)
	}
	sealed, err := v.kr.Seal(credentials, accountAAD(acc.ID))
	if err != nil {
		return err
	}
	acc.CredentialsEnc, acc.Nonce, acc.KeyVersion = sealed.Ciphertext, sealed.Nonce, sealed.KeyVersion
	return v.st.CreatePlatformAccount(ctx, acc)
}

// UpdateCredentials replaces the stored credentials of an account (token
// refresh) and marks it connected.
func (v *Vault) UpdateCredentials(ctx context.Context, id uuid.UUID, credentials json.RawMessage, expiresAt *time.Time) error {
	sealed, err := v.kr.Seal(credentials, accountAAD(id))
	if err != nil {
		return err
	}
	if err := v.st.UpdatePlatformAccountCredentials(ctx, id, sealed.Ciphertext, sealed.Nonce, sealed.KeyVersion, expiresAt); err != nil {
		return err
	}
	return v.st.SetPlatformAccountStatus(ctx, id, AccountConnected)
}

// Credentials decrypts the credentials of acc.
func (v *Vault) Credentials(acc *domain.PlatformAccount) (json.RawMessage, error) {
	if len(acc.CredentialsEnc) == 0 {
		return nil, nil
	}
	pt, err := v.kr.Open(crypto.Sealed{Ciphertext: acc.CredentialsEnc, Nonce: acc.Nonce, KeyVersion: acc.KeyVersion}, accountAAD(acc.ID))
	if err != nil {
		return nil, err
	}
	return json.RawMessage(pt), nil
}

// Account converts a stored account into the connector view with
// decrypted credentials.
func (v *Vault) Account(acc *domain.PlatformAccount) (publish.Account, error) {
	creds, err := v.Credentials(acc)
	if err != nil {
		return publish.Account{}, publish.Permanent(publish.CodeInvalidAccount,
			"Die Zugangsdaten des Kontos lassen sich nicht entschlüsseln.", nil)
	}
	return publish.Account{ID: acc.ID, Platform: acc.Platform, DisplayName: acc.DisplayName,
		Settings: acc.Settings, Credentials: creds}, nil
}

// ResolveAccount implements schedule.AccountResolver and
// analytics.AccountResolver. Without accountID the first connected account
// of the platform is used.
func (v *Vault) ResolveAccount(ctx context.Context, platform string, accountID *uuid.UUID) (publish.Account, error) {
	var acc *domain.PlatformAccount
	if accountID != nil {
		a, err := v.st.GetPlatformAccount(ctx, *accountID)
		if errors.Is(err, store.ErrNotFound) {
			return publish.Account{}, publish.Permanent(publish.CodeInvalidAccount, "Das gewählte Konto gibt es nicht mehr.", nil)
		}
		if err != nil {
			return publish.Account{}, publish.Transient(publish.CodeNetwork, "Das Konto konnte nicht geladen werden.", err)
		}
		if a.Platform != platform {
			return publish.Account{}, publish.Permanent(publish.CodeInvalidAccount, "Das gewählte Konto gehört zu einer anderen Plattform.", nil)
		}
		acc = a
	} else {
		list, err := v.st.ListPlatformAccounts(ctx, platform)
		if err != nil {
			return publish.Account{}, publish.Transient(publish.CodeNetwork, "Die Konten konnten nicht geladen werden.", err)
		}
		for i := range list {
			if list[i].Status == AccountConnected {
				acc = &list[i]
				break
			}
		}
		if acc == nil && len(list) > 0 {
			acc = &list[0]
		}
		if acc == nil {
			return publish.Account{}, publish.Permanent(publish.CodeInvalidAccount,
				fmt.Sprintf("Für die Plattform „%s“ ist kein Konto verbunden.", platform), nil)
		}
	}
	return v.Account(acc)
}

// OnRefresh persists credentials renewed by a connector (LinkedIn, X,
// Reddit refresh callbacks).
func (v *Vault) OnRefresh(ctx context.Context, acc publish.Account, res publish.OAuthResult) error {
	if len(res.Credentials) == 0 {
		return nil
	}
	return v.UpdateCredentials(ctx, acc.ID, res.Credentials, res.ExpiresAt)
}

// OnSessionUpdate persists renewed Bluesky session credentials.
func (v *Vault) OnSessionUpdate(ctx context.Context, accountID uuid.UUID, credentials json.RawMessage) {
	_ = v.UpdateCredentials(ctx, accountID, credentials, nil)
}

// TokenRefresher returns a schedule.TokenRefresher that decrypts an account's
// credentials, renews them via reg and persists the updated credentials and
// expiry time encrypted back to the vault.
func (v *Vault) TokenRefresher(reg *publish.Registry) schedule.TokenRefresher {
	return schedule.TokenRefresherFunc(func(ctx context.Context, acc domain.PlatformAccount) (*time.Time, error) {
		if reg == nil {
			return nil, publish.Permanent(publish.CodeInvalidAccount, "Es sind keine Plattform-Connectoren registriert.", nil)
		}
		conn, err := reg.MustGet(acc.Platform)
		if err != nil {
			return nil, err
		}
		pubAcc, err := v.Account(&acc)
		if err != nil {
			return nil, err
		}
		res, err := publish.RefreshToken(ctx, conn, pubAcc)
		if err != nil {
			return nil, err
		}
		if len(res.Credentials) > 0 {
			if err := v.UpdateCredentials(ctx, acc.ID, res.Credentials, res.ExpiresAt); err != nil {
				return nil, err
			}
		} else if err := v.st.SetPlatformAccountStatus(ctx, acc.ID, AccountConnected); err != nil {
			return nil, err
		}
		return res.ExpiresAt, nil
	})
}

// --- generic secrets ----------------------------------------------------------

// PutSecret encrypts and stores value under (scope, name).
func (v *Vault) PutSecret(ctx context.Context, scope, name string, value []byte) error {
	sealed, err := v.kr.Seal(value, secretAAD(scope, name))
	if err != nil {
		return err
	}
	return v.st.PutSecret(ctx, &store.Secret{Scope: scope, Name: name, ValueEnc: sealed.Ciphertext,
		Nonce: sealed.Nonce, KeyVersion: sealed.KeyVersion})
}

// GetSecret returns the decrypted secret or store.ErrNotFound.
func (v *Vault) GetSecret(ctx context.Context, scope, name string) ([]byte, error) {
	sec, err := v.st.GetSecret(ctx, scope, name)
	if err != nil {
		return nil, err
	}
	return v.kr.Open(crypto.Sealed{Ciphertext: sec.ValueEnc, Nonce: sec.Nonce, KeyVersion: sec.KeyVersion}, secretAAD(scope, name))
}

// DeleteSecret removes a secret; a missing secret is not an error.
func (v *Vault) DeleteSecret(ctx context.Context, scope, name string) error {
	err := v.st.DeleteSecret(ctx, scope, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return err
}

// OAuthClient returns the OAuth client configured for platform. A missing
// configuration returns an empty client and no error.
func (v *Vault) OAuthClient(ctx context.Context, platform string) (OAuthClient, error) {
	raw, err := v.GetSecret(ctx, ScopeOAuthClient, platform)
	if errors.Is(err, store.ErrNotFound) {
		return OAuthClient{}, nil
	}
	if err != nil {
		return OAuthClient{}, err
	}
	var c OAuthClient
	if err := json.Unmarshal(raw, &c); err != nil {
		return OAuthClient{}, err
	}
	return c, nil
}

// SetOAuthClient stores the OAuth client of platform.
func (v *Vault) SetOAuthClient(ctx context.Context, platform string, c OAuthClient) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return v.PutSecret(ctx, ScopeOAuthClient, platform, raw)
}

// LLMToken returns the CLI token of an adapter ("" when none is stored).
func (v *Vault) LLMToken(ctx context.Context, adapterID string) (string, error) {
	raw, err := v.GetSecret(ctx, ScopeLLMToken, adapterID)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// SourceAccessKey returns the access key of a source ("" when none is
// stored). It implements source.AccessKeys.
func (v *Vault) SourceAccessKey(ctx context.Context, sourceID uuid.UUID) (string, error) {
	raw, err := v.GetSecret(ctx, ScopeSourceKey, sourceID.String())
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// SetSourceAccessKey stores the access key of a source; an empty key
// removes it.
func (v *Vault) SetSourceAccessKey(ctx context.Context, sourceID uuid.UUID, key string) error {
	if key == "" {
		return v.DeleteSecret(ctx, ScopeSourceKey, sourceID.String())
	}
	return v.PutSecret(ctx, ScopeSourceKey, sourceID.String(), []byte(key))
}

// SourcesWithAccessKey returns the ids of the sources that have an access
// key, without decrypting anything.
func (v *Vault) SourcesWithAccessKey(ctx context.Context) (map[uuid.UUID]bool, error) {
	list, err := v.st.ListSecrets(ctx, ScopeSourceKey)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]bool, len(list))
	for _, sec := range list {
		if id, err := uuid.Parse(sec.Name); err == nil {
			out[id] = true
		}
	}
	return out, nil
}

// PutMCPAPIKey encrypts and stores the API key of an MCP server. An empty key
// removes any stored secret.
func (v *Vault) PutMCPAPIKey(ctx context.Context, serverID, apiKey string) error {
	if apiKey == "" {
		return v.DeleteMCPAPIKey(ctx, serverID)
	}
	return v.PutSecret(ctx, ScopeMCPAPIKey, serverID, []byte(apiKey))
}

// MCPAPIKey returns the decrypted API key of an MCP server ("" when none is stored).
func (v *Vault) MCPAPIKey(ctx context.Context, serverID string) (string, error) {
	raw, err := v.GetSecret(ctx, ScopeMCPAPIKey, serverID)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// DeleteMCPAPIKey removes the stored API key of an MCP server.
func (v *Vault) DeleteMCPAPIKey(ctx context.Context, serverID string) error {
	return v.DeleteSecret(ctx, ScopeMCPAPIKey, serverID)
}

// MCPServersWithAPIKey returns the IDs of MCP servers that have an API key
// stored in the vault, without decrypting anything.
func (v *Vault) MCPServersWithAPIKey(ctx context.Context) (map[string]bool, error) {
	list, err := v.st.ListSecrets(ctx, ScopeMCPAPIKey)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(list))
	for _, sec := range list {
		out[sec.Name] = true
	}
	return out, nil
}

// PutMediaAPIKey encrypts and stores the API key of a native media provider
// (e.g. "gemini"). An empty key removes any stored secret.
func (v *Vault) PutMediaAPIKey(ctx context.Context, providerID, apiKey string) error {
	if apiKey == "" {
		return v.DeleteMediaAPIKey(ctx, providerID)
	}
	return v.PutSecret(ctx, ScopeMediaAPIKey, providerID, []byte(apiKey))
}

// MediaAPIKey returns the decrypted API key of a native media provider
// ("" when none is stored in the vault).
func (v *Vault) MediaAPIKey(ctx context.Context, providerID string) (string, error) {
	raw, err := v.GetSecret(ctx, ScopeMediaAPIKey, providerID)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// DeleteMediaAPIKey removes the stored API key of a native media provider.
func (v *Vault) DeleteMediaAPIKey(ctx context.Context, providerID string) error {
	return v.DeleteSecret(ctx, ScopeMediaAPIKey, providerID)
}

// MediaProvidersWithAPIKey returns the IDs of native media providers that have
// an API key stored in the vault, without decrypting anything.
func (v *Vault) MediaProvidersWithAPIKey(ctx context.Context) (map[string]bool, error) {
	list, err := v.st.ListSecrets(ctx, ScopeMediaAPIKey)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(list))
	for _, sec := range list {
		out[sec.Name] = true
	}
	return out, nil
}

// --- key rotation -------------------------------------------------------------

// RotationResult counts the values handled by RotateKeys.
type RotationResult struct {
	Secrets  int // secrets re-encrypted with the current key
	Accounts int // account credentials re-encrypted with the current key
	Failed   int // values that could not be re-encrypted (see the error)
}

// RotateKeys re-encrypts every stored secret (OAuth clients, CLI tokens,
// Mastodon apps, …) and all account credentials that are not sealed with
// the keyring's current key. It needs the previous key in the keyring
// (ZENITCAST_ENCRYPTION_KEY_OLD) and is idempotent: values already on the
// current key are skipped. Values that fail are counted and reported in the
// joined error; the others are still rotated.
//
// Secrets and account credentials are only replaced while they still hold
// the value that was read (secrets are swapped conditionally, accounts are
// re-read right before the write), so a concurrently saved secret or
// renewed token is never overwritten; a later run rotates them.
func (v *Vault) RotateKeys(ctx context.Context) (RotationResult, error) {
	var res RotationResult
	var errs []error
	secrets, err := v.st.ListSecrets(ctx, "")
	if err != nil {
		return res, err
	}
	for _, sec := range secrets {
		old := crypto.Sealed{Ciphertext: sec.ValueEnc, Nonce: sec.Nonce, KeyVersion: sec.KeyVersion}
		if !v.kr.NeedsRotation(old) {
			continue
		}
		done, err := v.rotateSecret(ctx, sec)
		if err != nil {
			res.Failed++
			errs = append(errs, fmt.Errorf("secret %s/%s: %w", sec.Scope, sec.Name, err))
			continue
		}
		if done {
			res.Secrets++
		}
	}
	accounts, err := v.st.ListPlatformAccounts(ctx, "")
	if err != nil {
		return res, errors.Join(append(errs, err)...)
	}
	for _, acc := range accounts {
		old := crypto.Sealed{Ciphertext: acc.CredentialsEnc, Nonce: acc.Nonce, KeyVersion: acc.KeyVersion}
		if len(acc.CredentialsEnc) == 0 || !v.kr.NeedsRotation(old) {
			continue
		}
		sealed, _, err := v.kr.Rotate(old, accountAAD(acc.ID))
		if err == nil {
			var cur *domain.PlatformAccount
			cur, err = v.st.GetPlatformAccount(ctx, acc.ID)
			if errors.Is(err, store.ErrNotFound) || (err == nil && !bytes.Equal(cur.CredentialsEnc, acc.CredentialsEnc)) {
				continue // deleted or refreshed meanwhile
			}
			if err == nil {
				err = v.st.UpdatePlatformAccountCredentials(ctx, acc.ID, sealed.Ciphertext, sealed.Nonce, sealed.KeyVersion,
					cur.TokenExpiresAt)
			}
		}
		if err != nil {
			res.Failed++
			errs = append(errs, fmt.Errorf("account %s: %w", acc.ID, err))
			continue
		}
		res.Accounts++
	}
	return res, errors.Join(errs...)
}

// rotateSecret re-encrypts sec (as listed by RotateKeys) with the current
// key. It reports false without error when the stored value changed or was
// deleted since it was listed, so a concurrently saved secret is never
// overwritten with the stale value.
func (v *Vault) rotateSecret(ctx context.Context, sec store.Secret) (bool, error) {
	old := crypto.Sealed{Ciphertext: sec.ValueEnc, Nonce: sec.Nonce, KeyVersion: sec.KeyVersion}
	sealed, _, err := v.kr.Rotate(old, secretAAD(sec.Scope, sec.Name))
	if err != nil {
		return false, err
	}
	err = v.st.ReplaceSecretIfUnchanged(ctx, &store.Secret{Scope: sec.Scope, Name: sec.Name, ValueEnc: sealed.Ciphertext,
		Nonce: sealed.Nonce, KeyVersion: sealed.KeyVersion}, sec.ValueEnc)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil // changed or deleted meanwhile
	}
	return err == nil, err
}

// --- Mastodon app store -------------------------------------------------------

// MastodonApps returns a mastodon.AppStore that keeps registered OAuth
// apps (including their client secrets) encrypted in the secret table, so
// that every app instance and every restart reuses them.
func (v *Vault) MastodonApps() mastodon.AppStore { return mastodonApps{v} }

type mastodonApps struct{ v *Vault }

func appName(instanceURL, redirectURI string) string {
	return strings.TrimRight(instanceURL, "/") + " " + redirectURI
}

func (m mastodonApps) GetApp(ctx context.Context, instanceURL, redirectURI string) (mastodon.App, bool, error) {
	raw, err := m.v.GetSecret(ctx, ScopeMastodonApps, appName(instanceURL, redirectURI))
	if errors.Is(err, store.ErrNotFound) {
		return mastodon.App{}, false, nil
	}
	if err != nil {
		return mastodon.App{}, false, err
	}
	var app mastodon.App
	if err := json.Unmarshal(raw, &app); err != nil {
		return mastodon.App{}, false, nil
	}
	return app, true, nil
}

func (m mastodonApps) PutApp(ctx context.Context, instanceURL, redirectURI string, app mastodon.App) error {
	raw, err := json.Marshal(app)
	if err != nil {
		return err
	}
	return m.v.PutSecret(ctx, ScopeMastodonApps, appName(instanceURL, redirectURI), raw)
}

func (m mastodonApps) DeleteApp(ctx context.Context, instanceURL, redirectURI string) error {
	return m.v.DeleteSecret(ctx, ScopeMastodonApps, appName(instanceURL, redirectURI))
}
