package domain

import (
	"time"

	"github.com/google/uuid"
)

// Voucher code allocation modes.
const (
	VoucherModeShared     = "shared"
	VoucherModeUniquePool = "unique_pool"
	VoucherModeExternal   = "external"
)

// CommunityVoucher defines a redeemable voucher campaign exposed to community
// channels (e.g. Discord commands, buttons, and DM fulfillment).
type CommunityVoucher struct {
	ID              uuid.UUID  `json:"id"`
	Slug            string     `json:"slug"`
	Title           string     `json:"title"`
	Description     string     `json:"description,omitempty"`
	CodeMode        string     `json:"codeMode"`
	SharedCode      string     `json:"sharedCode,omitempty"`
	CodePool        []string   `json:"codePool,omitempty"`
	DiscountLabel   string     `json:"discountLabel"`
	RedeemURL       string     `json:"redeemUrl,omitempty"`
	MaxClaims       int        `json:"maxClaims"`
	ClaimedCount    int        `json:"claimedCount"`
	PerUserLimit    int        `json:"perUserLimit"`
	CooldownSeconds int        `json:"cooldownSeconds"`
	StartsAt        *time.Time `json:"startsAt,omitempty"`
	EndsAt          *time.Time `json:"endsAt,omitempty"`
	Active          bool       `json:"active"`
	ExternalSource  string     `json:"externalSource,omitempty"`
	ProductFocus    string     `json:"productFocus,omitempty"`
	KeyPoints       []string   `json:"keyPoints,omitempty"`
	UTMCampaign     string     `json:"utmCampaign,omitempty"`
	CreatedAt       time.Time  `json:"createdAt"`
	UpdatedAt       time.Time  `json:"updatedAt"`
}

// Remaining returns the number of remaining voucher claims.
// For unique_pool mode it returns len(CodePool).
// For external mode or shared mode with MaxClaims <= 0 it returns -1 (unlimited / backend-enforced).
func (v CommunityVoucher) Remaining() int {
	if v.CodeMode == VoucherModeExternal {
		return -1
	}
	if v.CodeMode == VoucherModeUniquePool {
		return len(v.CodePool)
	}
	if v.MaxClaims <= 0 {
		return -1
	}
	r := v.MaxClaims - v.ClaimedCount
	if r < 0 {
		return 0
	}
	return r
}

// IsAvailableAt reports whether the voucher is active, within its validity
// window, and has remaining capacity at now.
func (v CommunityVoucher) IsAvailableAt(now time.Time) bool {
	return v.Active &&
		(v.StartsAt == nil || !now.Before(*v.StartsAt)) &&
		(v.EndsAt == nil || now.Before(*v.EndsAt)) &&
		(v.Remaining() != 0)
}

// CommunityVoucherClaim records a single voucher claim issued to a user.
type CommunityVoucherClaim struct {
	ID             uuid.UUID `json:"id"`
	VoucherID      uuid.UUID `json:"voucherId"`
	VoucherSlug    string    `json:"voucherSlug"`
	Platform       string    `json:"platform"`
	ExternalUserID string    `json:"externalUserId"`
	Username       string    `json:"username"`
	CodeIssued     string    `json:"codeIssued"`
	DMSent         bool      `json:"dmSent"`
	DMFallback     bool      `json:"dmFallback"`
	CreatedAt      time.Time `json:"createdAt"`
}

// CommunityFAQ represents an interactive FAQ entry matched by slash commands,
// buttons, or keyword lookups.
type CommunityFAQ struct {
	ID          uuid.UUID `json:"id"`
	Slug        string    `json:"slug"`
	Topic       string    `json:"topic"`
	Question    string    `json:"question"`
	Answer      string    `json:"answer"`
	Keywords    []string  `json:"keywords"`
	ActionLabel string    `json:"actionLabel"`
	ActionURL   string    `json:"actionUrl"`
	Priority    int       `json:"priority"`
	Active      bool      `json:"active"`
	HitCount    int       `json:"hitCount"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// CommunityInteractionLog records an executed community interaction.
type CommunityInteractionLog struct {
	ID             uuid.UUID `json:"id"`
	Platform       string    `json:"platform"`
	Kind           string    `json:"kind"`
	Action         string    `json:"action"`
	ExternalUserID string    `json:"externalUserId"`
	Username       string    `json:"username"`
	ChannelID      string    `json:"channelId"`
	RefID          string    `json:"refId"`
	Outcome        string    `json:"outcome"`
	Detail         string    `json:"detail"`
	LatencyMs      int       `json:"latencyMs"`
	CreatedAt      time.Time `json:"createdAt"`
}

// CommunityOverview aggregates metrics and recent activity for the community hub.
type CommunityOverview struct {
	VouchersTotal   int                       `json:"vouchersTotal"`
	VouchersActive  int                       `json:"vouchersActive"`
	TotalClaims     int                       `json:"totalClaims"`
	Claims24h       int                       `json:"claims24h"`
	FAQsActive      int                       `json:"faqsActive"`
	Interactions24h int                       `json:"interactions24h"`
	DMSuccessRate   float64                   `json:"dmSuccessRate"`
	RecentActivity  []CommunityInteractionLog `json:"recentActivity"`
}

// CommunityBackendStatus exposes non-secret status information for the
// external Zenit-Hosting backend integration.
type CommunityBackendStatus struct {
	Enabled             bool       `json:"enabled"`
	Configured          bool       `json:"configured"`
	BaseURL             string     `json:"baseUrl"`
	HasAPIKey           bool       `json:"hasApiKey"`
	AllowLocalVouchers  bool       `json:"allowLocalVouchers"`
	SyncIntervalMinutes int        `json:"syncIntervalMinutes"`
	SyncUTMCampaigns    bool       `json:"syncUtmCampaigns"`
	AllowPrivate        bool       `json:"allowPrivate"`
	LastSyncAt          *time.Time `json:"lastSyncAt,omitempty"`
	LastError           string     `json:"lastError,omitempty"`
	CampaignsSynced     int        `json:"campaignsSynced"`
	UTMCampaignsSynced  int        `json:"utmCampaignsSynced"`
}

// CommunityBackendSyncResult describes the outcome of a backend campaign sync.
type CommunityBackendSyncResult struct {
	OK                 bool      `json:"ok"`
	SyncedAt           time.Time `json:"syncedAt"`
	CampaignsSynced    int       `json:"campaignsSynced"`
	UTMCampaignsSynced int       `json:"utmCampaignsSynced"`
	Message            string    `json:"message,omitempty"`
}

// CommunityBackendTestResult describes the outcome of a backend connectivity check.
type CommunityBackendTestResult struct {
	OK             bool   `json:"ok"`
	CampaignsFound int    `json:"campaignsFound"`
	LatencyMs      int    `json:"latencyMs"`
	Message        string `json:"message,omitempty"`
}
