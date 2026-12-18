package mastodon

import (
	"container/list"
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

// maxMemoryApps bounds the in-memory MemoryAppStore cache.
const maxMemoryApps = 500

type appKey struct{ instance, redirect string }

type memAppEntry struct {
	key appKey
	app App
}

// MemoryAppStore is the in-memory default AppStore. Its contents are lost on
// restart, which only costs one extra app registration per instance.
type MemoryAppStore struct {
	mu    sync.Mutex
	apps  map[appKey]*list.Element
	order *list.List // front = most recently used
}

// NewMemoryAppStore returns an empty MemoryAppStore.
func NewMemoryAppStore() *MemoryAppStore {
	return &MemoryAppStore{apps: map[appKey]*list.Element{}, order: list.New()}
}

var _ AppStore = (*MemoryAppStore)(nil)

func (m *MemoryAppStore) GetApp(_ context.Context, instanceURL, redirectURI string) (App, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	el, ok := m.apps[appKey{instanceURL, redirectURI}]
	if !ok {
		return App{}, false, nil
	}
	m.order.MoveToFront(el)
	return el.Value.(*memAppEntry).app, true, nil
}

func (m *MemoryAppStore) PutApp(_ context.Context, instanceURL, redirectURI string, app App) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.apps == nil {
		m.apps = map[appKey]*list.Element{}
	}
	if m.order == nil {
		m.order = list.New()
	}
	key := appKey{instanceURL, redirectURI}
	if el, ok := m.apps[key]; ok {
		el.Value.(*memAppEntry).app = app
		m.order.MoveToFront(el)
		return nil
	}
	for len(m.apps) >= maxMemoryApps && m.order.Len() > 0 {
		oldest := m.order.Back()
		m.order.Remove(oldest)
		delete(m.apps, oldest.Value.(*memAppEntry).key)
	}
	m.apps[key] = m.order.PushFront(&memAppEntry{key: key, app: app})
	return nil
}

func (m *MemoryAppStore) DeleteApp(_ context.Context, instanceURL, redirectURI string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := appKey{instanceURL, redirectURI}
	if el, ok := m.apps[key]; ok {
		m.order.Remove(el)
		delete(m.apps, key)
	}
	return nil
}
