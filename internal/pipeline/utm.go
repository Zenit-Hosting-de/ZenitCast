package pipeline

import (
	"errors"
	"fmt"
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
// parameters keep their order and encoding (only characters that are not
// allowed in a query are escaped); existing utm_* parameters (also
// utm_content, utm_term, utm_id, …, which belong to another campaign) are
// removed. The fragment is kept. An empty rawURL yields "".
func (b UTMBuilder) Build(rawURL, platform, campaignSlug string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", nil
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "", ErrInvalidURL
	}
	medium := strings.TrimSpace(b.Medium)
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
			if strings.HasPrefix(strings.ToLower(key), "utm_") {
				continue
			}
			parts = append(parts, escapeQueryPart(p))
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
	return keepHost(u), nil
}

// keepHost returns u.String() with an internationalized host (e.g.
// "müller.de") written as is instead of percent-encoded
// ("m%C3%BCller.de"), which platforms would show literally and not link.
func keepHost(u *url.URL) string {
	s := u.String()
	esc := strings.TrimPrefix((&url.URL{Host: u.Host}).String(), "//")
	if esc == u.Host {
		return s
	}
	i := strings.Index(s, "//")
	if i < 0 {
		return s
	}
	start := i + 2
	end := len(s)
	if j := strings.IndexAny(s[start:], "/?#"); j >= 0 {
		end = start + j
	}
	if k := strings.LastIndexByte(s[start:end], '@'); k >= 0 {
		start += k + 1
	}
	if s[start:end] != esc {
		return s
	}
	return s[:start] + u.Host + s[end:]
}

// escapeQueryPart percent-encodes the ASCII characters that may not appear
// unescaped in a query (spaces, controls, quotes, <>, …), so that a target
// URL like "?q=v server" stays one link when published. Everything else,
// including existing escapes, is kept as is.
func escapeQueryPart(p string) string {
	const unsafe = " \"<>\\^`{|}"
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c < 0x20 || c == 0x7f || strings.IndexByte(unsafe, c) >= 0 {
			fmt.Fprintf(&b, "%%%02X", c)
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// BuildUTM is UTMBuilder{}.Build.
func BuildUTM(rawURL, platform, campaignSlug string) (string, error) {
	return UTMBuilder{}.Build(rawURL, platform, campaignSlug)
}
