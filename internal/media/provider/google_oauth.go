package provider

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	googleOAuthProviderID = "google-oauth"
	googleOAuthTimeout    = 30 * time.Second
	googleOAuthMaxBytes   = int64(1 << 20)

	defaultGoogleAuthURL     = "https://accounts.google.com/o/oauth2/v2/auth"
	defaultGoogleTokenURL    = "https://oauth2.googleapis.com/token"
	defaultGoogleUserInfoURL = "https://openidconnect.googleapis.com/v1/userinfo"
)

// DefaultGoogleOAuthScopes requests OpenID profile identity alongside Google
// Cloud (Vertex AI) and Generative Language read/retrieve access for a single
// connected Google account.
var DefaultGoogleOAuthScopes = []string{
	"openid",
	"email",
	"profile",
	"https://www.googleapis.com/auth/cloud-platform",
	"https://www.googleapis.com/auth/generative-language",
}

// GoogleOAuthClient holds OAuth 2.0 client credentials and optional Vertex AI
// project routing metadata for Google Flow.
type GoogleOAuthClient struct {
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
	GCPProjectID string `json:"gcpProjectId,omitempty"`
	GCPLocation  string `json:"gcpLocation,omitempty"`
}

// String redacts OAuth client credentials so they never leak in logs or errors.
func (c GoogleOAuthClient) String() string { return "[REDACTED]" }

// GoString redacts OAuth client credentials for %#v formatting.
func (c GoogleOAuthClient) GoString() string { return "[REDACTED]" }

// GoogleOAuthToken holds OAuth 2.0 tokens and profile metadata for a single
// connected Google account.
type GoogleOAuthToken struct {
	AccessToken  string    `json:"accessToken"`
	RefreshToken string    `json:"refreshToken,omitempty"`
	TokenType    string    `json:"tokenType,omitempty"`
	Scope        string    `json:"scope,omitempty"`
	Email        string    `json:"email,omitempty"`
	DisplayName  string    `json:"displayName,omitempty"`
	ExpiresAt    time.Time `json:"expiresAt,omitzero"`
}

// String redacts OAuth token fields so they never leak in logs or errors.
func (t GoogleOAuthToken) String() string { return "[REDACTED]" }

// GoString redacts OAuth token fields for %#v formatting.
func (t GoogleOAuthToken) GoString() string { return "[REDACTED]" }

// GoogleOAuthEndpoints allows overriding Google OAuth 2.0 endpoints (e.g. in
// unit tests with httptest.Server). Empty fields fall back to Google's
// production endpoints.
type GoogleOAuthEndpoints struct {
	AuthURL     string
	TokenURL    string
	UserInfoURL string
}

func resolveGoogleOAuthEndpoints(overrides ...GoogleOAuthEndpoints) GoogleOAuthEndpoints {
	ep := GoogleOAuthEndpoints{
		AuthURL:     defaultGoogleAuthURL,
		TokenURL:    defaultGoogleTokenURL,
		UserInfoURL: defaultGoogleUserInfoURL,
	}
	for _, ov := range overrides {
		if s := strings.TrimSpace(ov.AuthURL); s != "" {
			ep.AuthURL = s
		}
		if s := strings.TrimSpace(ov.TokenURL); s != "" {
			ep.TokenURL = s
		}
		if s := strings.TrimSpace(ov.UserInfoURL); s != "" {
			ep.UserInfoURL = s
		}
	}
	return ep
}

func googleOAuthEndpointsFromOptions(o providerOptions) GoogleOAuthEndpoints {
	if o.googleOAuthEndpoints != nil {
		return resolveGoogleOAuthEndpoints(*o.googleOAuthEndpoints)
	}
	return resolveGoogleOAuthEndpoints()
}

// GeneratePKCE creates a cryptographically random 32-byte PKCE verifier and
// its corresponding S256 code challenge (both unpadded base64url).
func GeneratePKCE() (verifier, challenge string, err error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", "", fmt.Errorf("generate pkce verifier: %w", err)
	}
	verifier = base64.RawURLEncoding.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

// BuildGoogleAuthURL builds a Google OAuth 2.0 authorization URL with PKCE
// (S256), offline access, and forced consent so a refresh token is issued.
func BuildGoogleAuthURL(clientID, redirectURI, state, codeChallenge string, scopes []string, endpoints ...GoogleOAuthEndpoints) string {
	ep := resolveGoogleOAuthEndpoints(endpoints...)
	if len(scopes) == 0 {
		scopes = DefaultGoogleOAuthScopes
	}
	u, err := url.Parse(ep.AuthURL)
	if err != nil {
		u = &url.URL{Scheme: "https", Host: "accounts.google.com", Path: "/o/oauth2/v2/auth"}
	}
	q := u.Query()
	q.Set("client_id", strings.TrimSpace(clientID))
	q.Set("redirect_uri", strings.TrimSpace(redirectURI))
	q.Set("response_type", "code")
	q.Set("scope", strings.Join(scopes, " "))
	q.Set("state", state)
	q.Set("access_type", "offline")
	q.Set("prompt", "consent")
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()
	return u.String()
}

// ExchangeGoogleCode exchanges an authorization code and PKCE verifier for
// Google OAuth 2.0 tokens. All secrets are redacted on errors.
func ExchangeGoogleCode(ctx context.Context, client GoogleOAuthClient, code, redirectURI, codeVerifier string, opts ...Option) (GoogleOAuthToken, error) {
	if strings.TrimSpace(client.ClientID) == "" {
		return GoogleOAuthToken{}, fmt.Errorf("%w: google oauth client id missing", ErrNotConfigured)
	}
	if strings.TrimSpace(code) == "" {
		return GoogleOAuthToken{}, newProviderError(googleOAuthProviderID, 0, "authorization code is required", ErrInvalidResponse)
	}
	if strings.TrimSpace(redirectURI) == "" {
		return GoogleOAuthToken{}, newProviderError(googleOAuthProviderID, 0, "redirect URI is required", ErrInvalidResponse)
	}

	o := applyOptions(opts)
	ep := googleOAuthEndpointsFromOptions(o)
	httpClient := newGuardedClient(googleOAuthTimeout, false, o.httpClient)

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("client_id", strings.TrimSpace(client.ClientID))
	if client.ClientSecret != "" {
		form.Set("client_secret", client.ClientSecret)
	}
	form.Set("code", strings.TrimSpace(code))
	form.Set("redirect_uri", strings.TrimSpace(redirectURI))
	if codeVerifier != "" {
		form.Set("code_verifier", codeVerifier)
	}

	secrets := []string{client.ClientSecret, strings.TrimSpace(code), codeVerifier}
	return postGoogleTokenForm(ctx, httpClient, ep.TokenURL, form, secrets...)
}

// RefreshGoogleToken exchanges a refresh token for a new access token. If
// Google omits refresh_token in the response, the supplied refreshToken is
// preserved on the returned GoogleOAuthToken.
func RefreshGoogleToken(ctx context.Context, client GoogleOAuthClient, refreshToken string, opts ...Option) (GoogleOAuthToken, error) {
	if strings.TrimSpace(client.ClientID) == "" {
		return GoogleOAuthToken{}, fmt.Errorf("%w: google oauth client id missing", ErrNotConfigured)
	}
	trimmedRefresh := strings.TrimSpace(refreshToken)
	if trimmedRefresh == "" {
		return GoogleOAuthToken{}, fmt.Errorf("%w: google oauth refresh token missing", ErrNotConfigured)
	}

	o := applyOptions(opts)
	ep := googleOAuthEndpointsFromOptions(o)
	httpClient := newGuardedClient(googleOAuthTimeout, false, o.httpClient)

	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("client_id", strings.TrimSpace(client.ClientID))
	if client.ClientSecret != "" {
		form.Set("client_secret", client.ClientSecret)
	}
	form.Set("refresh_token", trimmedRefresh)

	secrets := []string{client.ClientSecret, trimmedRefresh}
	tok, err := postGoogleTokenForm(ctx, httpClient, ep.TokenURL, form, secrets...)
	if err != nil {
		return GoogleOAuthToken{}, err
	}
	if tok.RefreshToken == "" {
		tok.RefreshToken = trimmedRefresh
	}
	return tok, nil
}

// FetchGoogleUserInfo retrieves the authenticated user's email and display name
// from Google's OpenID Connect userinfo endpoint.
func FetchGoogleUserInfo(ctx context.Context, accessToken string, opts ...Option) (email, displayName string, err error) {
	tok := strings.TrimSpace(accessToken)
	if tok == "" {
		return "", "", fmt.Errorf("%w: google oauth access token missing", ErrNotConfigured)
	}

	o := applyOptions(opts)
	ep := googleOAuthEndpointsFromOptions(o)
	endpoint, err := validateBaseURL(ep.UserInfoURL)
	if err != nil {
		return "", "", err
	}
	httpClient := newGuardedClient(googleOAuthTimeout, false, o.httpClient)
	headers := map[string]string{
		"Authorization": "Bearer " + tok,
	}
	body, _, err := doJSONRequest(ctx, httpClient, googleOAuthProviderID, http.MethodGet, endpoint, headers, nil, googleOAuthMaxBytes, tok)
	if err != nil {
		return "", "", err
	}
	var resp struct {
		Email string `json:"email"`
		Name  string `json:"name"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", "", newProviderError(googleOAuthProviderID, 0, "invalid Google userinfo JSON", ErrInvalidResponse, tok)
	}
	return strings.TrimSpace(resp.Email), strings.TrimSpace(resp.Name), nil
}

func postGoogleTokenForm(ctx context.Context, client *http.Client, rawURL string, form url.Values, secrets ...string) (GoogleOAuthToken, error) {
	endpoint, err := validateBaseURL(rawURL)
	if err != nil {
		return GoogleOAuthToken{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return GoogleOAuthToken{}, newProviderError(googleOAuthProviderID, 0, err.Error(), err, secrets...)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := doWithRetry(ctx, client, req, false)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return GoogleOAuthToken{}, ctxErr
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return GoogleOAuthToken{}, err
		}
		return GoogleOAuthToken{}, newProviderError(googleOAuthProviderID, 0, err.Error(), err, secrets...)
	}
	defer resp.Body.Close()

	body, readErr := readCapped(resp.Body, googleOAuthMaxBytes)
	if readErr != nil {
		return GoogleOAuthToken{}, newProviderError(googleOAuthProviderID, resp.StatusCode, readErr.Error(), readErr, secrets...)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := extractGoogleOAuthError(body)
		var base error
		if resp.StatusCode == http.StatusTooManyRequests {
			base = ErrRateLimited
		}
		return GoogleOAuthToken{}, newProviderError(googleOAuthProviderID, resp.StatusCode, msg, base, secrets...)
	}

	var parsed struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		TokenType    string `json:"token_type"`
		Scope        string `json:"scope"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return GoogleOAuthToken{}, newProviderError(googleOAuthProviderID, resp.StatusCode, "invalid Google OAuth token JSON", ErrInvalidResponse, secrets...)
	}
	if strings.TrimSpace(parsed.AccessToken) == "" {
		return GoogleOAuthToken{}, newProviderError(googleOAuthProviderID, resp.StatusCode, "Google OAuth response missing access_token", ErrInvalidResponse, append(secrets, parsed.RefreshToken)...)
	}
	tok := GoogleOAuthToken{
		AccessToken:  parsed.AccessToken,
		RefreshToken: parsed.RefreshToken,
		TokenType:    parsed.TokenType,
		Scope:        parsed.Scope,
	}
	if parsed.ExpiresIn > 0 {
		const maxOAuthExpirySeconds = int64(math.MaxInt64 / int64(time.Second))
		secs := parsed.ExpiresIn
		if secs > maxOAuthExpirySeconds {
			secs = maxOAuthExpirySeconds
		}
		tok.ExpiresAt = time.Now().UTC().Add(time.Duration(secs) * time.Second)
	}
	return tok, nil
}

func extractGoogleOAuthError(body []byte) string {
	var envelope struct {
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if json.Unmarshal(body, &envelope) == nil {
		if envelope.ErrorDescription != "" && envelope.Error != "" {
			return envelope.Error + ": " + envelope.ErrorDescription
		}
		if envelope.ErrorDescription != "" {
			return envelope.ErrorDescription
		}
		if envelope.Error != "" {
			return envelope.Error
		}
	}
	return extractErrorMessage(body)
}
