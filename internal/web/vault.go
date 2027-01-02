package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcp"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/mastodon"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Secret scopes used by the Vault (table secret).
const (
	ScopeOAuthClient       = "oauth.client"              // name = platform, value {"clientId","clientSecret"}
	ScopeLLMToken          = "llm.token"                 // name = adapter id, value = token
	ScopeMastodonApps      = "mastodon.app"              // name = instance + " " + redirect URI, value = mastodon.App
	ScopeSourceKey         = "source.key"                // name = source id, value = access key of a context feed
	ScopeMediaProviderKey  = "media.provider"            // name = provider id, value = API key
	ScopeMCPSecret         = "media.mcp"                 // name = MCP server id, value = JSON mcp.ServerSecret
	ScopeMediaStorage      = "media.storage"             // name = "s3", value = JSON S3 credentials
	ScopeGoogleOAuthClient = "media.google.oauth.client" // name = "default", value = JSON provider.GoogleOAuthClient
	ScopeGoogleOAuthToken  = "media.google.oauth.token"  // name = "default", value = JSON provider.GoogleOAuthToken
	ScopeMediaBrowser      = "media.browser"             // name = synthetic_token | login_password | cookie_header
	ScopeCommunityBackend  = "community.backend"         // name = "api_key", value = external backend API key
)

const (
	mediaStorageSecretName       = "s3"
	googleOAuthSecretName        = "default"
	communityBackendKeyName      = "api_key"
	mediaBrowserSyntheticName    = "synthetic_token"
	mediaBrowserPasswordName     = "login_password"
	mediaBrowserCookieHeaderName = "cookie_header"
	googleOAuthRefreshMargin     = 2 * time.Minute
)

type vaultS3Credentials struct {
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string `json:"secretAccessKey"`
	SessionToken    string `json:"sessionToken,omitempty"`
}

var _ media.StorageSecretResolver = (*Vault)(nil)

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

// WithStore returns a copy of v bound to q (for use inside a store transaction).
func (v *Vault) WithStore(q *store.Store) *Vault { return &Vault{st: q, kr: v.kr} }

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
// refresh) and marks it connected atomically.
func (v *Vault) UpdateCredentials(ctx context.Context, id uuid.UUID, credentials json.RawMessage, expiresAt *time.Time) error {
	sealed, err := v.kr.Seal(credentials, accountAAD(id))
	if err != nil {
		return err
	}
	return v.st.WithTx(ctx, func(q *store.Store) error {
		if err := q.UpdatePlatformAccountCredentials(ctx, id, sealed.Ciphertext, sealed.Nonce, sealed.KeyVersion, expiresAt); err != nil {
			return err
		}
		return q.SetPlatformAccountStatus(ctx, id, AccountConnected)
	})
}

// UpdateCredentialsIfUnchanged replaces the stored credentials of an account
// only while its stored ciphertext still equals oldEnc (compare-and-swap) and
// marks it connected atomically. It returns store.ErrNotFound when the account
// was changed or deleted meanwhile.
func (v *Vault) UpdateCredentialsIfUnchanged(ctx context.Context, id uuid.UUID, credentials json.RawMessage, expiresAt *time.Time, oldEnc []byte) error {
	sealed, err := v.kr.Seal(credentials, accountAAD(id))
	if err != nil {
		return err
	}
	return v.st.WithTx(ctx, func(q *store.Store) error {
		if err := q.ReplaceAccountCredentialsIfUnchanged(ctx, id, sealed.Ciphertext, sealed.Nonce, sealed.KeyVersion, expiresAt, oldEnc); err != nil {
			return err
		}
		return q.SetPlatformAccountStatus(ctx, id, AccountConnected)
	})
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
	if err := v.UpdateCredentials(ctx, accountID, credentials, nil); err != nil {
		slog.Warn("failed to persist updated session credentials", "account_id", accountID, "err", err)
	}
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

// --- media provider keys & MCP server secrets ---------------------------------

// SetMediaProviderKey encrypts and stores the API key for providerID.
func (v *Vault) SetMediaProviderKey(ctx context.Context, providerID, key string) error {
	return v.PutSecret(ctx, ScopeMediaProviderKey, providerID, []byte(key))
}

// DeleteMediaProviderKey removes the API key for providerID.
func (v *Vault) DeleteMediaProviderKey(ctx context.Context, providerID string) error {
	return v.DeleteSecret(ctx, ScopeMediaProviderKey, providerID)
}

// MediaProviderKey returns the decrypted API key of providerID ("" when none is stored).
func (v *Vault) MediaProviderKey(ctx context.Context, providerID string) (string, error) {
	raw, err := v.GetSecret(ctx, ScopeMediaProviderKey, providerID)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// HasMediaProviderKey reports whether an API key is stored for providerID
// without decrypting it.
func (v *Vault) HasMediaProviderKey(ctx context.Context, providerID string) (bool, error) {
	_, err := v.st.GetSecret(ctx, ScopeMediaProviderKey, providerID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// --- community backend API key -----------------------------------------------

// PutCommunityBackendKey encrypts and stores the external Zenit-Hosting backend
// API key; an empty key removes it.
func (v *Vault) PutCommunityBackendKey(ctx context.Context, key string) error {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return v.DeleteSecret(ctx, ScopeCommunityBackend, communityBackendKeyName)
	}
	return v.PutSecret(ctx, ScopeCommunityBackend, communityBackendKeyName, []byte(trimmed))
}

// LoadCommunityBackendKey returns the decrypted external backend API key ("" if absent).
func (v *Vault) LoadCommunityBackendKey(ctx context.Context) (string, error) {
	raw, err := v.GetSecret(ctx, ScopeCommunityBackend, communityBackendKeyName)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(raw)), nil
}

// HasCommunityBackendKey reports whether an external backend API key is stored
// without decrypting it.
func (v *Vault) HasCommunityBackendKey(ctx context.Context) (bool, error) {
	_, err := v.st.GetSecret(ctx, ScopeCommunityBackend, communityBackendKeyName)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// SetMCPSecret encrypts and stores the secret material for an MCP server.
func (v *Vault) SetMCPSecret(ctx context.Context, serverID string, sec mcp.ServerSecret) error {
	raw, err := json.Marshal(sec)
	if err != nil {
		return err
	}
	return v.PutSecret(ctx, ScopeMCPSecret, serverID, raw)
}

// DeleteMCPSecret removes the stored secret for an MCP server.
func (v *Vault) DeleteMCPSecret(ctx context.Context, serverID string) error {
	return v.DeleteSecret(ctx, ScopeMCPSecret, serverID)
}

// MCPSecret returns the decrypted secret for serverID (empty struct when none is stored).
func (v *Vault) MCPSecret(ctx context.Context, serverID string) (mcp.ServerSecret, error) {
	raw, err := v.GetSecret(ctx, ScopeMCPSecret, serverID)
	if errors.Is(err, store.ErrNotFound) {
		return mcp.ServerSecret{}, nil
	}
	if err != nil {
		return mcp.ServerSecret{}, err
	}
	var sec mcp.ServerSecret
	if err := json.Unmarshal(raw, &sec); err != nil {
		return mcp.ServerSecret{}, err
	}
	return sec, nil
}

// HasMCPSecret reports whether a secret is stored for serverID without
// decrypting it.
func (v *Vault) HasMCPSecret(ctx context.Context, serverID string) (bool, error) {
	_, err := v.st.GetSecret(ctx, ScopeMCPSecret, serverID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// SetMediaStorageCredentials encrypts and stores S3-compatible object storage
// credentials under ScopeMediaStorage using secretAAD. If both access key ID
// and secret access key are empty, existing credentials are deleted.
func (v *Vault) SetMediaStorageCredentials(ctx context.Context, creds media.S3Credentials) error {
	accessKeyID := strings.TrimSpace(creds.AccessKeyID)
	secretAccessKey := strings.TrimSpace(creds.SecretAccessKey)
	sessionToken := strings.TrimSpace(creds.SessionToken)
	if accessKeyID == "" && secretAccessKey == "" {
		return v.DeleteMediaStorageCredentials(ctx)
	}
	if accessKeyID == "" || secretAccessKey == "" {
		return errors.New("vault: s3 access key ID and secret access key must both be set")
	}
	raw, err := json.Marshal(vaultS3Credentials{
		AccessKeyID:     accessKeyID,
		SecretAccessKey: secretAccessKey,
		SessionToken:    sessionToken,
	})
	if err != nil {
		return err
	}
	return v.PutSecret(ctx, ScopeMediaStorage, mediaStorageSecretName, raw)
}

// DeleteMediaStorageCredentials removes stored S3-compatible object storage
// credentials. A missing entry is not an error.
func (v *Vault) DeleteMediaStorageCredentials(ctx context.Context) error {
	return v.DeleteSecret(ctx, ScopeMediaStorage, mediaStorageSecretName)
}

// MediaStorageCredentials returns the decrypted S3-compatible object storage
// credentials (empty struct when none are stored).
func (v *Vault) MediaStorageCredentials(ctx context.Context) (media.S3Credentials, error) {
	raw, err := v.GetSecret(ctx, ScopeMediaStorage, mediaStorageSecretName)
	if errors.Is(err, store.ErrNotFound) {
		return media.S3Credentials{}, nil
	}
	if err != nil {
		return media.S3Credentials{}, err
	}
	var payload vaultS3Credentials
	if err := json.Unmarshal(raw, &payload); err != nil {
		return media.S3Credentials{}, err
	}
	return media.S3Credentials{
		AccessKeyID:     payload.AccessKeyID,
		SecretAccessKey: payload.SecretAccessKey,
		SessionToken:    payload.SessionToken,
	}, nil
}

// HasMediaStorageCredentials reports whether S3-compatible object storage
// credentials are stored without decrypting them.
func (v *Vault) HasMediaStorageCredentials(ctx context.Context) (bool, error) {
	_, err := v.st.GetSecret(ctx, ScopeMediaStorage, mediaStorageSecretName)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// BrowserCredentials holds write-only secrets for headless-Chrome captures.
type BrowserCredentials struct {
	SyntheticToken string
	LoginPassword  string
	CookieHeader   string
}

// SetBrowserCredential stores (or deletes when empty) one named browser
// capture secret in the vault.
func (v *Vault) SetBrowserCredential(ctx context.Context, name, value string) error {
	val := strings.TrimSpace(value)
	if val == "" {
		return v.DeleteSecret(ctx, ScopeMediaBrowser, name)
	}
	return v.PutSecret(ctx, ScopeMediaBrowser, name, []byte(val))
}

// BrowserCredentials loads all stored browser capture secrets (empty strings
// for unset keys).
func (v *Vault) BrowserCredentials(ctx context.Context) (BrowserCredentials, error) {
	read := func(name string) (string, error) {
		raw, err := v.GetSecret(ctx, ScopeMediaBrowser, name)
		if errors.Is(err, store.ErrNotFound) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		return string(raw), nil
	}
	syn, err := read(mediaBrowserSyntheticName)
	if err != nil {
		return BrowserCredentials{}, err
	}
	pw, err := read(mediaBrowserPasswordName)
	if err != nil {
		return BrowserCredentials{}, err
	}
	ck, err := read(mediaBrowserCookieHeaderName)
	if err != nil {
		return BrowserCredentials{}, err
	}
	return BrowserCredentials{SyntheticToken: syn, LoginPassword: pw, CookieHeader: ck}, nil
}

// BrowserCredentialsPresence reports which browser capture secrets are stored
// without decrypting their values.
func (v *Vault) BrowserCredentialsPresence(ctx context.Context) (hasSynthetic, hasPassword, hasCookie bool, err error) {
	exists := func(name string) (bool, error) {
		_, gerr := v.st.GetSecret(ctx, ScopeMediaBrowser, name)
		if errors.Is(gerr, store.ErrNotFound) {
			return false, nil
		}
		return gerr == nil, gerr
	}
	if hasSynthetic, err = exists(mediaBrowserSyntheticName); err != nil {
		return false, false, false, err
	}
	if hasPassword, err = exists(mediaBrowserPasswordName); err != nil {
		return false, false, false, err
	}
	if hasCookie, err = exists(mediaBrowserCookieHeaderName); err != nil {
		return false, false, false, err
	}
	return hasSynthetic, hasPassword, hasCookie, nil
}

// --- Google OAuth 2.0 + PKCE (single-account Google Flow) ---------------------

// SetGoogleOAuthClient encrypts and stores the Google OAuth client configuration
// under ScopeGoogleOAuthClient using secretAAD.
func (v *Vault) SetGoogleOAuthClient(ctx context.Context, c provider.GoogleOAuthClient) error {
	clean := provider.GoogleOAuthClient{
		ClientID:     strings.TrimSpace(c.ClientID),
		ClientSecret: strings.TrimSpace(c.ClientSecret),
		GCPProjectID: strings.TrimSpace(c.GCPProjectID),
		GCPLocation:  strings.TrimSpace(c.GCPLocation),
	}
	raw, err := json.Marshal(clean)
	if err != nil {
		return err
	}
	return v.PutSecret(ctx, ScopeGoogleOAuthClient, googleOAuthSecretName, raw)
}

// GoogleOAuthClient returns the decrypted Google OAuth client configuration
// (empty struct when none is stored).
func (v *Vault) GoogleOAuthClient(ctx context.Context) (provider.GoogleOAuthClient, error) {
	raw, err := v.GetSecret(ctx, ScopeGoogleOAuthClient, googleOAuthSecretName)
	if errors.Is(err, store.ErrNotFound) {
		return provider.GoogleOAuthClient{}, nil
	}
	if err != nil {
		return provider.GoogleOAuthClient{}, err
	}
	var c provider.GoogleOAuthClient
	if err := json.Unmarshal(raw, &c); err != nil {
		return provider.GoogleOAuthClient{}, err
	}
	return c, nil
}

// HasGoogleOAuthClient reports whether a Google OAuth client is stored without
// decrypting it.
func (v *Vault) HasGoogleOAuthClient(ctx context.Context) (bool, error) {
	_, err := v.st.GetSecret(ctx, ScopeGoogleOAuthClient, googleOAuthSecretName)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// DeleteGoogleOAuthClient removes the stored Google OAuth client configuration.
// A missing entry is not an error.
func (v *Vault) DeleteGoogleOAuthClient(ctx context.Context) error {
	return v.DeleteSecret(ctx, ScopeGoogleOAuthClient, googleOAuthSecretName)
}

func normalizeGoogleOAuthToken(tok provider.GoogleOAuthToken) provider.GoogleOAuthToken {
	clean := provider.GoogleOAuthToken{
		AccessToken:  strings.TrimSpace(tok.AccessToken),
		RefreshToken: strings.TrimSpace(tok.RefreshToken),
		TokenType:    strings.TrimSpace(tok.TokenType),
		Scope:        strings.TrimSpace(tok.Scope),
		Email:        strings.TrimSpace(tok.Email),
		DisplayName:  strings.TrimSpace(tok.DisplayName),
		ExpiresAt:    tok.ExpiresAt.UTC(),
	}
	if tok.ExpiresAt.IsZero() {
		clean.ExpiresAt = time.Time{}
	}
	return clean
}

// SetGoogleOAuthToken encrypts and stores the Google OAuth token under
// ScopeGoogleOAuthToken using secretAAD.
func (v *Vault) SetGoogleOAuthToken(ctx context.Context, tok provider.GoogleOAuthToken) error {
	clean := normalizeGoogleOAuthToken(tok)
	raw, err := json.Marshal(clean)
	if err != nil {
		return err
	}
	return v.PutSecret(ctx, ScopeGoogleOAuthToken, googleOAuthSecretName, raw)
}

// GoogleOAuthToken returns the decrypted Google OAuth token (empty struct when
// none is stored).
func (v *Vault) GoogleOAuthToken(ctx context.Context) (provider.GoogleOAuthToken, error) {
	raw, err := v.GetSecret(ctx, ScopeGoogleOAuthToken, googleOAuthSecretName)
	if errors.Is(err, store.ErrNotFound) {
		return provider.GoogleOAuthToken{}, nil
	}
	if err != nil {
		return provider.GoogleOAuthToken{}, err
	}
	var tok provider.GoogleOAuthToken
	if err := json.Unmarshal(raw, &tok); err != nil {
		return provider.GoogleOAuthToken{}, err
	}
	return tok, nil
}

// HasGoogleOAuthToken reports whether a Google OAuth token is stored without
// decrypting it.
func (v *Vault) HasGoogleOAuthToken(ctx context.Context) (bool, error) {
	_, err := v.st.GetSecret(ctx, ScopeGoogleOAuthToken, googleOAuthSecretName)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// DeleteGoogleOAuthToken removes the stored Google OAuth token. A missing entry
// is not an error.
func (v *Vault) DeleteGoogleOAuthToken(ctx context.Context) error {
	return v.DeleteSecret(ctx, ScopeGoogleOAuthToken, googleOAuthSecretName)
}

// RefreshableGoogleOAuth wraps a *Vault to implement media.GoogleOAuthResolver
// with mutex-serialized silent token refresh when the stored access token is
// empty or expires within two minutes. Renewed tokens are persisted back to the
// Vault encrypted at rest.
type RefreshableGoogleOAuth struct {
	vault         *Vault
	mu            sync.Mutex
	opts          []provider.Option
	now           func() time.Time
	refreshMargin time.Duration
}

var _ media.GoogleOAuthResolver = (*RefreshableGoogleOAuth)(nil)

// NewRefreshableGoogleOAuth returns a RefreshableGoogleOAuth backed by v.
// Optional provider.Option values are forwarded to provider.RefreshGoogleToken
// (primarily for httptest endpoints in tests).
func NewRefreshableGoogleOAuth(v *Vault, opts ...provider.Option) *RefreshableGoogleOAuth {
	var copied []provider.Option
	if len(opts) > 0 {
		copied = make([]provider.Option, len(opts))
		copy(copied, opts)
	}
	return &RefreshableGoogleOAuth{
		vault:         v,
		opts:          copied,
		now:           time.Now,
		refreshMargin: googleOAuthRefreshMargin,
	}
}

// GoogleOAuthClient returns the stored Google OAuth client configuration.
func (r *RefreshableGoogleOAuth) GoogleOAuthClient(ctx context.Context) (provider.GoogleOAuthClient, error) {
	if r == nil || r.vault == nil {
		return provider.GoogleOAuthClient{}, nil
	}
	return r.vault.GoogleOAuthClient(ctx)
}

// HasGoogleOAuthClient reports whether a Google OAuth client is stored.
func (r *RefreshableGoogleOAuth) HasGoogleOAuthClient(ctx context.Context) (bool, error) {
	if r == nil || r.vault == nil {
		return false, nil
	}
	return r.vault.HasGoogleOAuthClient(ctx)
}

// HasGoogleOAuthToken reports whether a Google OAuth token is stored.
func (r *RefreshableGoogleOAuth) HasGoogleOAuthToken(ctx context.Context) (bool, error) {
	if r == nil || r.vault == nil {
		return false, nil
	}
	return r.vault.HasGoogleOAuthToken(ctx)
}

// GoogleOAuthToken returns a valid Google OAuth token, silently refreshing and
// persisting it when it expires within the refresh margin.
func (r *RefreshableGoogleOAuth) GoogleOAuthToken(ctx context.Context) (provider.GoogleOAuthToken, error) {
	if r == nil || r.vault == nil {
		return provider.GoogleOAuthToken{}, nil
	}
	tok, err := r.vault.GoogleOAuthToken(ctx)
	if err != nil {
		return provider.GoogleOAuthToken{}, err
	}
	if !r.needsRefresh(tok) {
		return tok, nil
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	// Re-read raw secret under lock so concurrent callers share a freshly
	// renewed token and compare-and-swap never resurrects or clobbers a
	// deleted or replaced token.
	aad := secretAAD(ScopeGoogleOAuthToken, googleOAuthSecretName)
	const maxCASAttempts = 3
	var cachedRenewed provider.GoogleOAuthToken
	var cachedRefreshToken string
	for range maxCASAttempts {
		sec, err := r.vault.st.GetSecret(ctx, ScopeGoogleOAuthToken, googleOAuthSecretName)
		if errors.Is(err, store.ErrNotFound) {
			return provider.GoogleOAuthToken{}, nil
		}
		if err != nil {
			return provider.GoogleOAuthToken{}, err
		}
		rawTok, err := r.vault.kr.Open(crypto.Sealed{
			Ciphertext: sec.ValueEnc,
			Nonce:      sec.Nonce,
			KeyVersion: sec.KeyVersion,
		}, aad)
		if err != nil {
			return provider.GoogleOAuthToken{}, err
		}
		var cur provider.GoogleOAuthToken
		if err := json.Unmarshal(rawTok, &cur); err != nil {
			return provider.GoogleOAuthToken{}, err
		}
		if !r.needsRefresh(cur) {
			return cur, nil
		}
		var renewed provider.GoogleOAuthToken
		if cachedRefreshToken != "" && cur.RefreshToken == cachedRefreshToken {
			renewed = cachedRenewed
		} else {
			client, err := r.vault.GoogleOAuthClient(ctx)
			if err != nil {
				return provider.GoogleOAuthToken{}, err
			}
			if strings.TrimSpace(client.ClientID) == "" || strings.TrimSpace(client.ClientSecret) == "" {
				return provider.GoogleOAuthToken{}, errors.New("google oauth refresh: client not configured")
			}
			renewed, err = provider.RefreshGoogleToken(ctx, client, cur.RefreshToken, r.opts...)
			if err != nil {
				return provider.GoogleOAuthToken{}, err
			}
			cachedRenewed = renewed
			cachedRefreshToken = cur.RefreshToken
		}
		merged := renewed
		if strings.TrimSpace(merged.RefreshToken) == "" {
			merged.RefreshToken = cur.RefreshToken
		}
		if strings.TrimSpace(merged.Email) == "" {
			merged.Email = cur.Email
		}
		if strings.TrimSpace(merged.DisplayName) == "" {
			merged.DisplayName = cur.DisplayName
		}
		clean := normalizeGoogleOAuthToken(merged)
		encoded, err := json.Marshal(clean)
		if err != nil {
			return provider.GoogleOAuthToken{}, err
		}
		sealed, err := r.vault.kr.Seal(encoded, aad)
		if err != nil {
			return provider.GoogleOAuthToken{}, err
		}
		err = r.vault.st.ReplaceSecretIfUnchanged(ctx, &store.Secret{
			Scope:      ScopeGoogleOAuthToken,
			Name:       googleOAuthSecretName,
			ValueEnc:   sealed.Ciphertext,
			Nonce:      sealed.Nonce,
			KeyVersion: sealed.KeyVersion,
		}, sec.ValueEnc)
		if err == nil {
			return clean, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return provider.GoogleOAuthToken{}, err
		}
	}
	return provider.GoogleOAuthToken{}, errors.New("google oauth refresh: secret changed concurrently")
}

func (r *RefreshableGoogleOAuth) needsRefresh(tok provider.GoogleOAuthToken) bool {
	if strings.TrimSpace(tok.RefreshToken) == "" {
		return false
	}
	if strings.TrimSpace(tok.AccessToken) == "" {
		return true
	}
	if tok.ExpiresAt.IsZero() {
		return false
	}
	now := time.Now().UTC()
	if r.now != nil {
		now = r.now().UTC()
	}
	margin := r.refreshMargin
	if margin <= 0 {
		margin = googleOAuthRefreshMargin
	}
	return !now.Add(margin).Before(tok.ExpiresAt)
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
// the ciphertext that was read (compare-and-swap), so a concurrently saved
// secret or renewed token is never overwritten; a later run rotates them.
// auth.setup-key entries are skipped because they hold salted hashes rather
// than keyring-encrypted secrets.
func (v *Vault) RotateKeys(ctx context.Context) (RotationResult, error) {
	var res RotationResult
	var errs []error
	secrets, err := v.st.ListSecrets(ctx, "")
	if err != nil {
		return res, err
	}
	for _, sec := range secrets {
		if sec.Scope == auth.SetupKeyScope {
			continue
		}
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
		done, err := v.rotateAccount(ctx, acc)
		if err != nil {
			res.Failed++
			errs = append(errs, fmt.Errorf("account %s: %w", acc.ID, err))
			continue
		}
		if done {
			res.Accounts++
		}
	}
	return res, errors.Join(errs...)
}

// rotateAccount re-encrypts acc's credentials (as listed by RotateKeys) with
// the current key using an atomic compare-and-swap. It reports false without
// error when the stored value changed or the account was deleted since it was
// listed.
func (v *Vault) rotateAccount(ctx context.Context, acc domain.PlatformAccount) (bool, error) {
	old := crypto.Sealed{Ciphertext: acc.CredentialsEnc, Nonce: acc.Nonce, KeyVersion: acc.KeyVersion}
	sealed, _, err := v.kr.Rotate(old, accountAAD(acc.ID))
	if err != nil {
		return false, err
	}
	err = v.st.ReplaceAccountCredentialsIfUnchanged(ctx, acc.ID, sealed.Ciphertext, sealed.Nonce, sealed.KeyVersion,
		nil, acc.CredentialsEnc)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil // deleted or refreshed meanwhile
	}
	return err == nil, err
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
