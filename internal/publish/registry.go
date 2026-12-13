package publish

import (
	"context"
	"fmt"
	"sort"
	"sync"
)

// Registry maps platform identifiers to connectors. Safe for concurrent use.
type Registry struct {
	mu         sync.RWMutex
	connectors map[string]Connector
}

// NewRegistry returns a registry holding the given connectors. It panics on
// duplicate platforms, which is a programming error.
func NewRegistry(cs ...Connector) *Registry {
	r := &Registry{connectors: map[string]Connector{}}
	for _, c := range cs {
		if err := r.Register(c); err != nil {
			panic(err)
		}
	}
	return r
}

// Register adds c. It fails if the platform is already registered.
func (r *Registry) Register(c Connector) error {
	p := c.Platform()
	if p == "" {
		return fmt.Errorf("publish: connector without platform id")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.connectors[p]; ok {
		return fmt.Errorf("publish: platform %q already registered", p)
	}
	r.connectors[p] = c
	return nil
}

// Get returns the connector for platform.
func (r *Registry) Get(platform string) (Connector, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.connectors[platform]
	return c, ok
}

// MustGet returns the connector for platform or a permanent error suitable
// for a publication's LastError.
func (r *Registry) MustGet(platform string) (Connector, error) {
	if c, ok := r.Get(platform); ok {
		return c, nil
	}
	return nil, Permanent(CodeInvalidAccount, fmt.Sprintf("Für die Plattform „%s“ ist kein Connector verfügbar.", platform), nil)
}

// OAuth returns the connector for platform if it supports OAuth.
func (r *Registry) OAuth(platform string) (OAuthConnector, bool) {
	c, ok := r.Get(platform)
	if !ok {
		return nil, false
	}
	oc, ok := c.(OAuthConnector)
	return oc, ok
}

// AppPassword returns the connector for platform if its accounts are
// connected with an app password.
func (r *Registry) AppPassword(platform string) (AppPasswordConnector, bool) {
	c, ok := r.Get(platform)
	if !ok {
		return nil, false
	}
	ac, ok := c.(AppPasswordConnector)
	return ac, ok
}

// Verifier returns the connector for platform if it implements ConnectionVerifier.
func (r *Registry) Verifier(platform string) (ConnectionVerifier, bool) {
	c, ok := r.Get(platform)
	if !ok {
		return nil, false
	}
	vc, ok := c.(ConnectionVerifier)
	return vc, ok
}

// Refresher returns the connector for platform if it implements TokenRefresher.
func (r *Registry) Refresher(platform string) (TokenRefresher, bool) {
	c, ok := r.Get(platform)
	if !ok {
		return nil, false
	}
	rc, ok := c.(TokenRefresher)
	return rc, ok
}

// VerifyConnection runs VerifyConnection on the registered connector for acc.Platform.
func (r *Registry) VerifyConnection(ctx context.Context, acc Account) (VerifyResult, error) {
	c, err := r.MustGet(acc.Platform)
	if err != nil {
		return VerifyResult{
			OK:          false,
			Status:      StatusError,
			Message:     VerifyErrorMessage(err),
			AccountName: acc.DisplayName,
		}, err
	}
	return VerifyConnection(ctx, c, acc)
}

// RefreshToken runs RefreshToken on the registered connector for acc.Platform.
func (r *Registry) RefreshToken(ctx context.Context, acc Account) (OAuthResult, error) {
	c, err := r.MustGet(acc.Platform)
	if err != nil {
		return OAuthResult{}, err
	}
	return RefreshToken(ctx, c, acc)
}

// SupportsRefresh reports whether the connector for platform supports
// programmatic token refresh.
func (r *Registry) SupportsRefresh(platform string) bool {
	c, ok := r.Get(platform)
	if !ok {
		return false
	}
	return SupportsTokenRefresh(c)
}

// Platforms returns the registered platform ids, sorted.
func (r *Registry) Platforms() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]string, 0, len(r.connectors))
	for id := range r.connectors {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// All returns the registered connectors sorted by platform id.
func (r *Registry) All() []Connector {
	ids := r.Platforms()
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Connector, 0, len(ids))
	for _, id := range ids {
		out = append(out, r.connectors[id])
	}
	return out
}

// PlatformInfo is one entry of GET /api/platforms.
type PlatformInfo struct {
	ID           string       `json:"id"`
	DisplayName  string       `json:"displayName"`
	Capabilities Capabilities `json:"capabilities"`
	Auth         AuthKind     `json:"auth"`
}

// Info lists all registered platforms in the shape of GET /api/platforms.
func (r *Registry) Info() []PlatformInfo { return r.InfoFor(context.Background(), nil) }

// InfoFor is like Info, but the entry of acc's platform carries the
// capabilities for that account (CapabilitiesFor), e.g. the character limit
// of a Mastodon instance. A nil acc yields the static capabilities.
func (r *Registry) InfoFor(ctx context.Context, acc *Account) []PlatformInfo {
	cs := r.All()
	out := make([]PlatformInfo, 0, len(cs))
	for _, c := range cs {
		caps := c.Capabilities()
		if acc != nil && acc.Platform == c.Platform() {
			caps = CapabilitiesFor(ctx, c, acc)
		}
		out = append(out, PlatformInfo{ID: c.Platform(), DisplayName: caps.DisplayName, Capabilities: caps, Auth: caps.Auth})
	}
	return out
}
