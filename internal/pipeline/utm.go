package pipeline

import (
	"errors"
	"net/url"
	"strings"
)

// UTM parameter names.
const (
	UTMSource   = "utm_source"
	UTMMedium   = "utm_medium"
	UTMCampaign = "utm_campaign"
	// DefaultUTMMedium is the utm_medium of every social post.
	DefaultUTMMedium = "social"
)

// ErrInvalidURL means a target URL is not an absolute http(s) URL.
var ErrInvalidURL = errors.New("pipeline: target URL must be an absolute http or https URL")

// UTMBuilder adds UTM parameters to target URLs. The LLM never writes links;
// it only places the {{link}} placeholder, which is filled with the result of
// Build.
type UTMBuilder struct {
	// Medium is utm_medium (default "social").
	Medium string
}

// Build returns rawURL with utm_source=<platform>, utm_medium=<Medium> and,
// when campaignSlug is set, utm_campaign=<campaignSlug>. Existing query
// parameters keep their order and encoding; existing utm_source, utm_medium
// and utm_campaign values are replaced. The fragment is kept. An empty
// rawURL yields "".
func (b UTMBuilder) Build(rawURL, platform, campaignSlug string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", nil
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", ErrInvalidURL
	}
	medium := b.Medium
	if medium == "" {
		medium = DefaultUTMMedium
	}
	var parts []string
	if u.RawQuery != "" {
		for _, p := range strings.Split(u.RawQuery, "&") {
			if p == "" {
				continue
			}
			key := p
			if i := strings.IndexByte(p, '='); i >= 0 {
				key = p[:i]
			}
			if k, err := url.QueryUnescape(key); err == nil {
				key = k
			}
			switch strings.ToLower(key) {
			case UTMSource, UTMMedium, UTMCampaign:
				continue
			}
			parts = append(parts, p)
		}
	}
	add := func(k, v string) {
		if v = strings.TrimSpace(v); v != "" {
			parts = append(parts, k+"="+url.QueryEscape(v))
		}
	}
	add(UTMSource, platform)
	add(UTMMedium, medium)
	add(UTMCampaign, campaignSlug)
	u.RawQuery = strings.Join(parts, "&")
	u.ForceQuery = false
	return u.String(), nil
}

// BuildUTM is UTMBuilder{}.Build.
func BuildUTM(rawURL, platform, campaignSlug string) (string, error) {
	return UTMBuilder{}.Build(rawURL, platform, campaignSlug)
}
