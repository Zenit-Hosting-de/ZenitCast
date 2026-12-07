package mastodon

import (
	"context"
	"sync"
)

// AppStore caches the OAuth app registered on an instance, keyed by the
// normalized instance URL and the redirect URI, so connecting another
// account on the same instance reuses the app instead of registering a new
// one (POST /api/v1/apps) every time. Implementations must be safe for
// concurrent use. A persistent implementation should store the client
// secret encrypted.
//
// The connector re-registers when a cached app was registered with other
// scopes (App.Scopes) and deletes the cached app when the instance rejects
// its client credentials during the code exchange.
type AppStore interface {
	// GetApp returns the cached app; ok is false when there is none.
	GetApp(ctx context.Context, instanceURL, redirectURI string) (app App, ok bool, err error)
	// PutApp stores or replaces the app.
	PutApp(ctx context.Context, instanceURL, redirectURI string, app App) error
	// DeleteApp removes the app; deleting a missing app is not an error.
	DeleteApp(ctx context.Context, instanceURL, redirectURI string) error
}

type appKey struct{ instance, redirect string }

// MemoryAppStore is the in-memory default AppStore. Its contents are lost on
// restart, which only costs one extra app registration per instance.
type MemoryAppStore struct {
	mu   sync.Mutex
	apps map[appKey]App
}

// NewMemoryAppStore returns an empty MemoryAppStore.
func NewMemoryAppStore() *MemoryAppStore {
	return &MemoryAppStore{apps: map[appKey]App{}}
}

var _ AppStore = (*MemoryAppStore)(nil)

func (m *MemoryAppStore) GetApp(_ context.Context, instanceURL, redirectURI string) (App, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	app, ok := m.apps[appKey{instanceURL, redirectURI}]
	return app, ok, nil
}

func (m *MemoryAppStore) PutApp(_ context.Context, instanceURL, redirectURI string, app App) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.apps == nil {
		m.apps = map[appKey]App{}
	}
	m.apps[appKey{instanceURL, redirectURI}] = app
	return nil
}

func (m *MemoryAppStore) DeleteApp(_ context.Context, instanceURL, redirectURI string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.apps, appKey{instanceURL, redirectURI})
	return nil
}
