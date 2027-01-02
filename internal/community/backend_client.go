package community

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

const (
	maxBackendResponseBytes = 2 << 20 // 2 MiB
	defaultBackendTimeout   = 10 * time.Second
	maxBackendRedirects     = 10
)

// ExternalCampaign represents campaign metadata/Eckdaten returned by the
// authoritative Zenit-Hosting backend (GET <baseUrl>/campaigns).
type ExternalCampaign struct {
	Slug          string     `json:"slug"`
	Title         string     `json:"title"`
	Description   string     `json:"description,omitempty"`
	DiscountLabel string     `json:"discountLabel,omitempty"`
	RedeemURL     string     `json:"redeemUrl,omitempty"`
	StartsAt      *time.Time `json:"startsAt,omitempty"`
	EndsAt        *time.Time `json:"endsAt,omitempty"`
	Active        bool       `json:"active"`
	ProductFocus  string     `json:"productFocus,omitempty"`
	KeyPoints     []string   `json:"keyPoints,omitempty"`
	UTMCampaign   string     `json:"utmCampaign,omitempty"`
}

// ExternalIssueRequest asks the authoritative Zenit-Hosting backend to issue a
// real discount voucher code for a user (POST <baseUrl>/vouchers/issue).
type ExternalIssueRequest struct {
	CampaignSlug   string `json:"campaignSlug"`
	Platform       string `json:"platform"`
	ExternalUserID string `json:"externalUserId"`
	Username       string `json:"username,omitempty"`
}

// ExternalIssueResponse contains the voucher code issued by the backend.
type ExternalIssueResponse struct {
	Code          string     `json:"code"`
	Title         string     `json:"title,omitempty"`
	DiscountLabel string     `json:"discountLabel,omitempty"`
	RedeemURL     string     `json:"redeemUrl,omitempty"`
	ExpiresAt     *time.Time `json:"expiresAt,omitempty"`
}

func sameBackendOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

func stripBackendAuthOnCrossOriginRedirect(next func(*http.Request, []*http.Request) error) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if next != nil {
			if err := next(req, via); err != nil {
				return err
			}
		}
		if len(via) >= maxBackendRedirects {
			return fmt.Errorf("stopped after %d redirects", maxBackendRedirects)
		}
		if len(via) > 0 && (!sameBackendOrigin(via[0].URL, req.URL) || !sameBackendOrigin(via[len(via)-1].URL, req.URL)) {
			req.Header.Del("Authorization")
			req.Header.Del("Proxy-Authorization")
			req.Header.Del("Cookie")
			req.Header.Del("X-ZenitCast-Key")
		}
		return nil
	}
}

func withBackendRedirectGuard(client *http.Client) *http.Client {
	if client == nil {
		return defaultBackendHTTPClient(defaultBackendTimeout, false)
	}
	cp := *client
	cp.CheckRedirect = stripBackendAuthOnCrossOriginRedirect(client.CheckRedirect)
	return &cp
}

func defaultBackendHTTPClient(timeout time.Duration, allowPrivate bool) *http.Client {
	if timeout <= 0 {
		timeout = defaultBackendTimeout
	}
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return &http.Client{
			Timeout:       timeout,
			CheckRedirect: stripBackendAuthOnCrossOriginRedirect(nil),
		}
	}
	tr := netguard.CloneTransport(base)
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	netguard.Guard(tr, dialer, func(ap netip.AddrPort) error {
		return netguard.Check(ap, !allowPrivate)
	})
	return &http.Client{
		Transport:     tr,
		Timeout:       timeout,
		CheckRedirect: stripBackendAuthOnCrossOriginRedirect(nil),
	}
}

func setBackendAuthHeaders(req *http.Request, apiKey string) {
	req.Header.Set("Accept", "application/json")
	if k := strings.TrimSpace(apiKey); k != "" {
		req.Header.Set("Authorization", "Bearer "+k)
		req.Header.Set("X-ZenitCast-Key", k)
	}
}

// FetchBackendCampaigns fetches campaign metadata from GET <baseUrl>/campaigns.
// Accepts {"campaigns":[...]}, {"items":[...]}, or a bare JSON array [...].
func FetchBackendCampaigns(ctx context.Context, client *http.Client, baseURL, apiKey string) ([]ExternalCampaign, error) {
	cleanBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if cleanBase == "" {
		return nil, errors.New("backend baseUrl ist nicht konfiguriert")
	}
	if !isValidHTTPURL(cleanBase) {
		return nil, errors.New("backend baseUrl ist keine gültige http/https-URL")
	}
	client = withBackendRedirectGuard(client)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cleanBase+"/campaigns", nil)
	if err != nil {
		return nil, fmt.Errorf("backend campaigns request: %w", err)
	}
	setBackendAuthHeaders(req, apiKey)

	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New(redactSecrets(fmt.Sprintf("backend campaigns unreachable: %v", err), apiKey))
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBackendResponseBytes))
	if err != nil {
		return nil, errors.New(redactSecrets(fmt.Sprintf("backend campaigns read failed: %v", err), apiKey))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := fmt.Sprintf("backend campaigns HTTP %d", resp.StatusCode)
		if snippet := extractBackendErrorMessage(body); snippet != "" {
			msg += ": " + snippet
		}
		return nil, errors.New(redactSecrets(msg, apiKey))
	}

	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return []ExternalCampaign{}, nil
	}
	if trimmed[0] == '[' {
		var list []ExternalCampaign
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, fmt.Errorf("backend campaigns JSON invalid: %w", err)
		}
		return list, nil
	}

	var envelope struct {
		Campaigns *[]ExternalCampaign `json:"campaigns"`
		Items     *[]ExternalCampaign `json:"items"`
	}
	if err := json.Unmarshal(trimmed, &envelope); err != nil {
		return nil, fmt.Errorf("backend campaigns JSON invalid: %w", err)
	}
	if envelope.Campaigns != nil {
		return *envelope.Campaigns, nil
	}
	if envelope.Items != nil {
		return *envelope.Items, nil
	}
	return []ExternalCampaign{}, nil
}

// IssueBackendVoucher requests a live voucher code from POST <baseUrl>/vouchers/issue.
// Errors never include the plaintext API key or issued voucher code.
func IssueBackendVoucher(ctx context.Context, client *http.Client, baseURL, apiKey string, in ExternalIssueRequest) (ExternalIssueResponse, error) {
	cleanBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if cleanBase == "" {
		return ExternalIssueResponse{}, errors.New("backend baseUrl ist nicht konfiguriert")
	}
	if !isValidHTTPURL(cleanBase) {
		return ExternalIssueResponse{}, errors.New("backend baseUrl ist keine gültige http/https-URL")
	}
	client = withBackendRedirectGuard(client)

	rawReq, err := json.Marshal(in)
	if err != nil {
		return ExternalIssueResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cleanBase+"/vouchers/issue", bytes.NewReader(rawReq))
	if err != nil {
		return ExternalIssueResponse{}, fmt.Errorf("backend issue request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	setBackendAuthHeaders(req, apiKey)

	resp, err := client.Do(req)
	if err != nil {
		return ExternalIssueResponse{}, errors.New(redactSecrets(fmt.Sprintf("backend issue unreachable: %v", err), apiKey))
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBackendResponseBytes))
	if err != nil {
		return ExternalIssueResponse{}, errors.New(redactSecrets(fmt.Sprintf("backend issue read failed: %v", err), apiKey))
	}

	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated:
		var out ExternalIssueResponse
		if err := json.Unmarshal(body, &out); err != nil {
			return ExternalIssueResponse{}, errors.New("backend issue returned invalid JSON")
		}
		out.Code = strings.TrimSpace(out.Code)
		if out.Code == "" {
			return ExternalIssueResponse{}, errors.New("backend issue returned empty voucher code")
		}
		return out, nil
	case http.StatusConflict:
		return ExternalIssueResponse{}, store.ErrVoucherUserLimit
	case http.StatusGone:
		lower := strings.ToLower(string(body))
		if strings.Contains(lower, "expired") || strings.Contains(lower, "inactive") {
			return ExternalIssueResponse{}, store.ErrVoucherInactive
		}
		return ExternalIssueResponse{}, store.ErrVoucherExhausted
	case http.StatusTooManyRequests:
		return ExternalIssueResponse{}, store.ErrVoucherCooldown
	case http.StatusNotFound:
		return ExternalIssueResponse{}, store.ErrNotFound
	default:
		msg := fmt.Sprintf("backend issue HTTP %d", resp.StatusCode)
		if snippet := extractBackendErrorMessage(body); snippet != "" {
			msg += ": " + snippet
		}
		return ExternalIssueResponse{}, errors.New(redactSecrets(msg, apiKey))
	}
}

func extractBackendErrorMessage(body []byte) string {
	var payload struct {
		Error   string `json:"error"`
		Message string `json:"message"`
		Code    string `json:"code"`
	}
	if json.Unmarshal(body, &payload) == nil {
		for _, candidate := range []string{payload.Message, payload.Error, payload.Code} {
			if s := strings.TrimSpace(candidate); s != "" {
				return truncateRunes(s, 180)
			}
		}
	}
	return ""
}
