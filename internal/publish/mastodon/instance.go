package mastodon

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
)

// Default cache durations of the instance limits.
const (
	// DefaultInstanceTTL is how long limits read from an instance are cached.
	DefaultInstanceTTL = 6 * time.Hour
	// DefaultInstanceFailureTTL is how long the fallback limits are cached
	// after an instance could not be queried, so validation does not hit an
	// unreachable instance on every keystroke.
	DefaultInstanceFailureTTL = 2 * time.Minute
)

// Limits are the status limits of one instance.
type Limits struct {
	// MaxCharacters is configuration.statuses.max_characters.
	MaxCharacters int
	// CharactersReservedPerURL is configuration.statuses.characters_reserved_per_url.
	CharactersReservedPerURL int
	// Known is false when the instance could not be queried and the stock
	// defaults (MaxLength, LinkLength) are used instead.
	Known bool
}

// DefaultLimits are the limits of a stock Mastodon instance.
func DefaultLimits() Limits {
	return Limits{MaxCharacters: MaxLength, CharactersReservedPerURL: LinkLength}
}

type limitsEntry struct {
	limits  Limits
	expires time.Time
}

type limitsCache struct {
	mu      sync.Mutex
	entries map[string]limitsEntry
}

func (lc *limitsCache) get(key string, now time.Time) (Limits, bool) {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	e, ok := lc.entries[key]
	if !ok || !now.Before(e.expires) {
		return Limits{}, false
	}
	return e.limits, true
}

func (lc *limitsCache) put(key string, l Limits, expires time.Time) {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	if lc.entries == nil {
		lc.entries = map[string]limitsEntry{}
	}
	lc.entries[key] = limitsEntry{limits: l, expires: expires}
}

// instanceDoc covers the relevant parts of GET /api/v2/instance and
// GET /api/v1/instance. max_toot_chars is the legacy field of Pleroma and
// glitch-soc style v1 responses.
type instanceDoc struct {
	Configuration struct {
		Statuses struct {
			MaxCharacters            int `json:"max_characters"`
			CharactersReservedPerURL int `json:"characters_reserved_per_url"`
		} `json:"statuses"`
	} `json:"configuration"`
	MaxTootChars int `json:"max_toot_chars"`
}

func (d instanceDoc) limits() (Limits, bool) {
	maxChars := d.Configuration.Statuses.MaxCharacters
	if maxChars <= 0 {
		maxChars = d.MaxTootChars
	}
	if maxChars <= 0 {
		return Limits{}, false
	}
	perURL := d.Configuration.Statuses.CharactersReservedPerURL
	if perURL <= 0 {
		perURL = LinkLength
	}
	return Limits{MaxCharacters: maxChars, CharactersReservedPerURL: perURL, Known: true}, true
}

// InstanceLimits returns the status limits of the instance at instanceURL.
// It queries GET /api/v2/instance, falls back to GET /api/v1/instance and
// finally to DefaultLimits (Known=false). Results are cached per normalized
// instance URL (Options.InstanceTTL, failures Options.InstanceFailureTTL).
// Only an invalid instance URL is returned as an error.
func (c *Connector) InstanceLimits(ctx context.Context, instanceURL string) (Limits, error) {
	base, err := NormalizeInstanceURL(instanceURL, c.allowHTTP)
	if err != nil {
		return DefaultLimits(), err
	}
	if l, ok := c.limits.get(base, c.now()); ok {
		return l, nil
	}
	for _, path := range []string{"/api/v2/instance", "/api/v1/instance"} {
		if ctx.Err() != nil {
			// Do not cache a failure caused by the caller giving up.
			return DefaultLimits(), nil
		}
		if l, ok := c.fetchLimits(ctx, base+path); ok {
			c.limits.put(base, l, c.now().Add(c.instanceTTL))
			return l, nil
		}
	}
	if ctx.Err() != nil {
		return DefaultLimits(), nil
	}
	l := DefaultLimits()
	c.limits.put(base, l, c.now().Add(c.instanceFailureTTL))
	return l, nil
}

func (c *Connector) fetchLimits(ctx context.Context, endpoint string) (Limits, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Limits{}, false
	}
	req.Header.Set("Accept", "application/json")
	var doc instanceDoc
	if _, err := c.http.Do(req, &doc); err != nil {
		return Limits{}, false
	}
	return doc.limits()
}

// accountLimits returns the limits of the account's instance, or the
// defaults when the settings carry no usable instance URL.
func (c *Connector) accountLimits(ctx context.Context, acc publish.Account) Limits {
	var st Settings
	if err := acc.DecodeSettings(&st); err != nil || st.InstanceURL == "" {
		return DefaultLimits()
	}
	l, err := c.InstanceLimits(ctx, st.InstanceURL)
	if err != nil {
		return DefaultLimits()
	}
	return l
}

func capsWithLimits(caps publish.Capabilities, l Limits) publish.Capabilities {
	caps.MaxLength = l.MaxCharacters
	caps.LinkLength = l.CharactersReservedPerURL
	return caps
}

// CapabilitiesFor implements publish.AccountValidator: Capabilities with
// MaxLength and LinkLength of the account's instance.
func (c *Connector) CapabilitiesFor(ctx context.Context, acc publish.Account) publish.Capabilities {
	return capsWithLimits(c.Capabilities(), c.accountLimits(ctx, acc))
}

// ValidateFor implements publish.AccountValidator: like Validate, but the
// length is checked against the character limit of the account's instance.
func (c *Connector) ValidateFor(ctx context.Context, acc publish.Account, pc publish.PostContent) []publish.Issue {
	return c.validate(pc, c.CapabilitiesFor(ctx, acc))
}
