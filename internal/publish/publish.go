// Package publish defines the connector abstraction ZenitCast uses to post to
// social platforms and read engagement metrics back. Platform implementations
// live in sub-packages (discord, mastodon, …) and register in a Registry under
// the platform identifiers from package domain.
//
// Connectors never decrypt or store anything: the caller hands them an Account
// whose credentials are already decrypted, and persists whatever they return.
package publish

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// AuthKind says how an account of a platform is connected.
type AuthKind string

const (
	// AuthWebhook accounts are created from a secret URL entered in the UI.
	AuthWebhook AuthKind = "webhook"
	// AuthOAuth accounts are connected through an OAuth authorization flow.
	AuthOAuth AuthKind = "oauth"
	// AuthAppPassword accounts are connected with an identifier (handle)
	// and an app password that the server verifies by logging in (see
	// AppPasswordConnector), e.g. Bluesky.
	AuthAppPassword AuthKind = "app-password"
)

// Capabilities describes what a platform supports. It is static per connector
// and is shown in the UI (GET /api/platforms).
type Capabilities struct {
	// DisplayName is the human-readable platform name.
	DisplayName string `json:"displayName"`
	// MaxLength is the maximum post length in characters (0 = unlimited).
	MaxLength int `json:"maxLength"`
	// LinkLength is the fixed length every URL counts as, regardless of its
	// real length (Mastodon: 23). 0 means URLs count with their real length.
	LinkLength int `json:"linkLength"`
	// Media reports whether images/media can be attached; MaxMedia how many.
	Media    bool `json:"media"`
	MaxMedia int  `json:"maxMedia"`
	// Metrics reports whether FetchMetrics returns data.
	Metrics bool `json:"metrics"`
	// OAuth reports whether accounts are connected via OAuth (see OAuthConnector).
	OAuth bool `json:"oauth"`
	// Auth is the account connection kind.
	Auth AuthKind `json:"auth"`
	// Delete reports whether published posts can be deleted by the connector.
	Delete bool `json:"delete"`
}

// MediaCapabilities describes the media constraints of a connector.
type MediaCapabilities struct {
	MaxItems      int
	Kinds         []string
	MaxImageBytes int64
	MaxVideoBytes int64
	MaxAudioBytes int64
}

// Issue is a validation finding shown before approval. It is the same shape
// as domain.Warning so it can be stored on a draft directly.
type Issue = domain.Warning

// Issue codes produced by this package and its connectors.
const (
	IssueTooLong          = "too-long"
	IssueEmpty            = "empty"
	IssueLink             = "invalid-link"
	IssueMediaUnsupported = "media-unsupported"
	IssueTooManyMedia     = "too-many-media"
	IssueMediaInvalid     = "invalid-media"
)

// ValidateMedia checks media attachments against caps without performing I/O.
func ValidateMedia(media []MediaAttachment, caps MediaCapabilities) []Issue {
	if len(media) == 0 {
		return nil
	}
	var issues []Issue
	if caps.MaxItems <= 0 {
		return []Issue{{Code: IssueMediaUnsupported, Message: "Diese Plattform unterstützt keine Medienanhänge."}}
	}
	if len(media) > caps.MaxItems {
		issues = append(issues, Issue{
			Code:    IssueTooManyMedia,
			Message: fmt.Sprintf("Es sind höchstens %d Medienanhänge erlaubt (%d angegeben).", caps.MaxItems, len(media)),
		})
	}
	allowed := make(map[string]bool, len(caps.Kinds))
	for _, k := range caps.Kinds {
		allowed[k] = true
	}
	for i, m := range media {
		kind := m.Kind
		if kind == "" {
			issues = append(issues, Issue{Code: IssueMediaInvalid, Message: fmt.Sprintf("Medienanhang %d hat keinen gültigen Typ.", i+1)})
			continue
		}
		if len(allowed) > 0 && !allowed[kind] {
			issues = append(issues, Issue{
				Code:    IssueMediaUnsupported,
				Message: fmt.Sprintf("Der Medientyp „%s“ wird von dieser Plattform nicht unterstützt.", kind),
			})
			continue
		}
		var maxBytes int64
		switch kind {
		case "image":
			maxBytes = caps.MaxImageBytes
		case "video":
			maxBytes = caps.MaxVideoBytes
		case "audio":
			maxBytes = caps.MaxAudioBytes
		}
		if maxBytes > 0 && len(m.Data) > 0 && int64(len(m.Data)) > maxBytes {
			issues = append(issues, Issue{
				Code:    IssueMediaInvalid,
				Message: fmt.Sprintf("Medienanhang %d überschreitet die maximale Dateigröße von %d Bytes.", i+1, maxBytes),
			})
		}
	}
	return issues
}

// Account is a connected platform account as connectors see it. Credentials
// hold the decrypted secret JSON blob (token, webhook URL, …); Settings the
// non-secret JSON settings (instance URL, visibility, …). The concrete shapes
// are defined by each connector package.
type Account struct {
	ID          uuid.UUID       `json:"id"`
	Platform    string          `json:"platform"`
	DisplayName string          `json:"displayName"`
	Settings    json.RawMessage `json:"settings,omitempty"`
	Credentials json.RawMessage `json:"-"`
}

// DecodeSettings unmarshals the account settings into v. Empty settings leave
// v untouched.
func (a Account) DecodeSettings(v any) error {
	trimmed := bytes.TrimSpace(a.Settings)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if err := json.Unmarshal(trimmed, v); err != nil {
		return Permanent(CodeInvalidAccount, "Kontoeinstellungen sind ungültig.", err)
	}
	return nil
}

// DecodeCredentials unmarshals the decrypted credentials into v. Missing
// credentials are a permanent error.
func (a Account) DecodeCredentials(v any) error {
	trimmed := bytes.TrimSpace(a.Credentials)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return Permanent(CodeInvalidAccount, "Für das Konto sind keine Zugangsdaten hinterlegt.", nil)
	}
	if err := json.Unmarshal(trimmed, v); err != nil {
		// Never include the raw blob or the decoder message, which may quote it.
		return Permanent(CodeInvalidAccount, "Zugangsdaten des Kontos sind ungültig.", nil)
	}
	return nil
}

// PublishResult identifies a published post on the platform.
type PublishResult struct {
	ExternalID string `json:"externalId"`
	URL        string `json:"url,omitempty"`
}

// Metrics is one snapshot of engagement numbers. Nil fields are not provided
// by the platform. Raw holds the platform values the numbers were taken from.
type Metrics struct {
	Impressions *int64          `json:"impressions,omitempty"`
	Reach       *int64          `json:"reach,omitempty"`
	Likes       *int64          `json:"likes,omitempty"`
	Shares      *int64          `json:"shares,omitempty"`
	Comments    *int64          `json:"comments,omitempty"`
	Clicks      *int64          `json:"clicks,omitempty"`
	Raw         json.RawMessage `json:"raw,omitempty"`
}

// Snapshot converts the metrics into a domain.MetricSnapshot for storage. ID
// is left zero for the store to fill.
func (m Metrics) Snapshot(publicationID uuid.UUID, fetchedAt time.Time) domain.MetricSnapshot {
	return domain.MetricSnapshot{
		PublicationID: publicationID,
		FetchedAt:     fetchedAt,
		Impressions:   m.Impressions,
		Reach:         m.Reach,
		Likes:         m.Likes,
		Shares:        m.Shares,
		Comments:      m.Comments,
		Clicks:        m.Clicks,
		Raw:           m.Raw,
	}
}

// Connector is implemented once per platform. Implementations must be safe
// for concurrent use.
type Connector interface {
	// Platform returns the platform identifier (domain.Platform*).
	Platform() string
	// Capabilities returns the static capabilities of the platform.
	Capabilities() Capabilities
	// Validate checks content before approval. It never performs I/O.
	Validate(c PostContent) []Issue
	// Publish posts the content. idempotencyKey is stable across retries of
	// the same publication; platforms that support it use it to suppress
	// duplicates. Errors are *Error values (see IsTransient).
	Publish(ctx context.Context, acc Account, c PostContent, idempotencyKey string) (PublishResult, error)
	// FetchMetrics returns current metrics of a published post, or (nil, nil)
	// when the platform provides none.
	FetchMetrics(ctx context.Context, acc Account, externalID string) (*Metrics, error)
}

// ConnectionTester is implemented by connectors that can check an account's
// credentials without posting (POST /api/accounts/{id}/test). The returned
// message is German UI copy, e.g. "Verbunden als @name@host".
type ConnectionTester interface {
	TestConnection(ctx context.Context, acc Account) (message string, err error)
}

// Renderer is implemented by connectors whose final post text differs from
// PostContent.Render. Use Render to get the text a connector will post.
type Renderer interface {
	Render(c PostContent) string
}

// Render returns the exact text conn would post for c.
func Render(conn Connector, c PostContent) string {
	if r, ok := conn.(Renderer); ok {
		return r.Render(c)
	}
	return c.Render()
}

// AccountValidator is implemented by connectors whose limits depend on the
// account, e.g. the character limit of a Mastodon instance. It extends the
// static Connector.Validate/Capabilities without changing the Connector
// interface: callers that know the target account should use the package
// functions ValidateFor and CapabilitiesFor, which fall back to the static
// methods for connectors that do not implement this interface.
//
// Unlike Validate, implementations may perform (cached) network I/O. They
// must not fail: when the account-specific limits cannot be determined they
// return the static result.
type AccountValidator interface {
	// CapabilitiesFor returns the capabilities for the given account.
	CapabilitiesFor(ctx context.Context, acc Account) Capabilities
	// ValidateFor checks content against the account's limits.
	ValidateFor(ctx context.Context, acc Account, c PostContent) []Issue
}

// ValidateFor validates c for acc when conn implements AccountValidator and
// acc is non-nil, otherwise it returns conn.Validate(c).
func ValidateFor(ctx context.Context, conn Connector, acc *Account, c PostContent) []Issue {
	if av, ok := conn.(AccountValidator); ok && acc != nil {
		return av.ValidateFor(ctx, *acc, c)
	}
	return conn.Validate(c)
}

// CapabilitiesFor returns the capabilities of conn for acc when conn
// implements AccountValidator and acc is non-nil, otherwise
// conn.Capabilities().
func CapabilitiesFor(ctx context.Context, conn Connector, acc *Account) Capabilities {
	if av, ok := conn.(AccountValidator); ok && acc != nil {
		return av.CapabilitiesFor(ctx, *acc)
	}
	return conn.Capabilities()
}

// OAuthBegin is the result of starting an OAuth connection.
type OAuthBegin struct {
	// AuthorizeURL is where the browser must be redirected.
	AuthorizeURL string `json:"authorizeUrl"`
	// Settings are the normalized non-secret settings (e.g. instance URL)
	// to keep with the pending state and pass to CompleteOAuth.
	Settings json.RawMessage `json:"settings,omitempty"`
	// Pending is secret data (e.g. a per-instance client secret) that the
	// caller must store encrypted with the state and pass to CompleteOAuth.
	Pending json.RawMessage `json:"-"`
}

// OAuthResult is the outcome of a completed OAuth connection.
type OAuthResult struct {
	// Credentials is the secret blob to encrypt and store on the account.
	Credentials json.RawMessage `json:"-"`
	// Settings are the non-secret account settings to store.
	Settings json.RawMessage `json:"settings,omitempty"`
	// DisplayName is a suggested account name, e.g. "@name@host".
	DisplayName string `json:"displayName"`
	// ExpiresAt is when the access token expires (nil = does not expire).
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
}

// OAuthConnector is implemented by connectors whose accounts are connected
// via OAuth. The caller owns the state value (random, single use, checked on
// callback) and the redirect URI (${ZENITCAST_PUBLIC_URL}/api/oauth/{platform}/callback).
type OAuthConnector interface {
	Connector
	BeginOAuth(ctx context.Context, settings json.RawMessage, redirectURI, state string) (OAuthBegin, error)
	CompleteOAuth(ctx context.Context, settings, pending json.RawMessage, redirectURI, code string) (OAuthResult, error)
}

// AppPasswordConnector is implemented by connectors whose accounts are
// connected with an identifier and an app password (AuthAppPassword).
// Connect logs in once to verify the input and returns the credentials and
// settings to store on the new account; the shape of the result matches
// OAuthResult so account creation can treat both alike.
type AppPasswordConnector interface {
	Connector
	Connect(ctx context.Context, settings json.RawMessage, identifier, appPassword string) (OAuthResult, error)
}

// ValidateLength reports IssueEmpty and IssueTooLong findings for the rendered
// text according to caps. Connectors call it from Validate.
func ValidateLength(rendered string, caps Capabilities) []Issue {
	var issues []Issue
	n := CountLength(rendered, caps.LinkLength)
	if n == 0 {
		issues = append(issues, Issue{Code: IssueEmpty, Message: "Der Beitrag ist leer."})
	}
	if caps.MaxLength > 0 && n > caps.MaxLength {
		issues = append(issues, Issue{
			Code: IssueTooLong,
			Message: fmt.Sprintf("Der Beitrag ist %d Zeichen lang, %s erlaubt höchstens %d. Kürze ihn um %d Zeichen.",
				n, caps.DisplayName, caps.MaxLength, n-caps.MaxLength),
		})
	}
	return issues
}
