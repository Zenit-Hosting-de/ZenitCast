package mastodon

import (
	"container/list"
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

// maxLimitsEntries bounds the in-memory instance limits cache.
const maxLimitsEntries = 500

type limitsEntry struct {
	key     string
	limits  Limits
	expires time.Time
}

type limitsCache struct {
	mu      sync.Mutex
	entries map[string]*list.Element
	order   *list.List // front = most recently used
}

func (lc *limitsCache) get(key string, now time.Time) (Limits, bool) {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	el, ok := lc.entries[key]
	if !ok {
		return Limits{}, false
	}
	e := el.Value.(*limitsEntry)
	if !now.Before(e.expires) {
		lc.order.Remove(el)
		delete(lc.entries, key)
		return Limits{}, false
	}
	lc.order.MoveToFront(el)
	return e.limits, true
}

func (lc *limitsCache) put(key string, l Limits, expires, now time.Time) {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	if lc.entries == nil {
		lc.entries = map[string]*list.Element{}
	}
	if lc.order == nil {
		lc.order = list.New()
	}
	if el, ok := lc.entries[key]; ok {
		e := el.Value.(*limitsEntry)
		e.limits = l
		e.expires = expires
		lc.order.MoveToFront(el)
		return
	}
	if len(lc.entries) >= maxLimitsEntries {
		for el := lc.order.Back(); el != nil; {
			prev := el.Prev()
			e := el.Value.(*limitsEntry)
			if !now.Before(e.expires) {
				lc.order.Remove(el)
				delete(lc.entries, e.key)
			}
			el = prev
		}
		for len(lc.entries) >= maxLimitsEntries && lc.order.Len() > 0 {
			oldest := lc.order.Back()
			lc.order.Remove(oldest)
			delete(lc.entries, oldest.Value.(*limitsEntry).key)
		}
	}
	lc.entries[key] = lc.order.PushFront(&limitsEntry{key: key, limits: l, expires: expires})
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
		l, ok, rateLimited := c.fetchLimits(ctx, base+path)
		if ok {
			now := c.now()
			c.limits.put(base, l, now.Add(c.instanceTTL), now)
			return l, nil
		}
		if rateLimited {
			// Avoid hitting the fallback endpoint on an already rate-limited instance.
			break
		}
	}
	if ctx.Err() != nil {
		return DefaultLimits(), nil
	}
	l := DefaultLimits()
	now := c.now()
	c.limits.put(base, l, now.Add(c.instanceFailureTTL), now)
	return l, nil
}

func (c *Connector) fetchLimits(ctx context.Context, endpoint string) (Limits, bool, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Limits{}, false, false
	}
	req.Header.Set("Accept", "application/json")
	var doc instanceDoc
	if _, err := c.http.Do(req, &doc); err != nil {
		return Limits{}, false, publish.ErrorCode(err) == publish.CodeRateLimit
	}
	l, ok := doc.limits()
	return l, ok, false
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
