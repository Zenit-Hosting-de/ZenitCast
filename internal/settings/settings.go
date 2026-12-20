// Package settings manages the configuration documents (llm, brand,
// platforms, prompts, media, community, general) stored in PostgreSQL: JSON schema
// validation with field paths, optimistic versioning, history, restore,
// export/import, seeding of the shipped defaults, change notification via
// Redis pub/sub and an in-process cache with typed accessors.
//
// A Service with a store is the writer (role app). A Service without a
// store (role worker, which has no database access) is read-only: it loads
// the documents from the Redis mirror the writer maintains and follows the
// change notifications.
package settings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"reflect"
	"sort"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/defaults"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Document keys (same values as domain.Config*).
const (
	KeyLLM       = domain.ConfigLLM
	KeyBrand     = domain.ConfigBrand
	KeyPlatforms = domain.ConfigPlatforms
	KeyPrompts   = domain.ConfigPrompts
	KeyGeneral   = domain.ConfigGeneral
)

// Keys returns all document keys in a stable order.
func Keys() []string {
	return []string{KeyBrand, KeyCommunity, KeyGeneral, KeyLLM, KeyMedia, KeyPlatforms, KeyPrompts}
}

// IsKey reports whether key is a known document key.
func IsKey(key string) bool {
	for _, k := range Keys() {
		if k == key {
			return true
		}
	}
	return false
}

var (
	// ErrUnknownKey means the document key is not one of Keys().
	ErrUnknownKey = errors.New("settings: unknown configuration document")
	// ErrNotFound means the document or history version does not exist.
	ErrNotFound = store.ErrNotFound
	// ErrVersionConflict means the document was changed in the meantime
	// (HTTP 409).
	ErrVersionConflict = store.ErrVersionConflict
	// ErrReadOnly is returned by write methods of a Service without store.
	ErrReadOnly = errors.New("settings: read-only (no database)")
)

// SeedActor is the author recorded for seeded defaults.
const SeedActor = "system"

// Default channel and key suffixes (appended to Options.RedisPrefix).
const (
	ChannelSuffix   = "config:changed"
	MirrorKeyPrefix = "config:doc:"
)

// DefaultRefreshInterval is how often Run reloads all documents as a
// safety net for missed notifications.
const DefaultRefreshInterval = time.Minute

const (
	resubscribeInitialBackoff = 250 * time.Millisecond
	resubscribeMaxBackoff     = 10 * time.Second
)

// Options configure a Service.
type Options struct {
	// Store is the database. nil makes the Service read-only (worker).
	Store *store.Store
	// Redis is optional for the writer (no notifications without it) and
	// required for a read-only Service.
	Redis redis.UniversalClient
	// RedisPrefix, e.g. "zc:" (ZENITCAST_REDIS_PREFIX). Channel =
	// prefix+"config:changed", mirror keys = prefix+"config:doc:<key>".
	RedisPrefix string
	Logger      *slog.Logger
	Audit       *audit.Logger
	// AllowCustomCommands (ZENITCAST_ALLOW_CUSTOM_COMMANDS) permits llm
	// adapters without preset and changed commands.
	AllowCustomCommands bool
	// Presets, when set, is used to check that every llm adapter resolves.
	Presets *llm.PresetRegistry
	// RefreshInterval for Run (0 = DefaultRefreshInterval, < 0 disables).
	RefreshInterval time.Duration
	// FS holds schemas/config and config/ (default defaults.FS).
	FS fs.FS
}

// Change describes a saved document version.
type Change struct {
	Key     string `json:"key"`
	Version int    `json:"version"`
}

// notification is the pub/sub payload.
type notification struct {
	Key      string                 `json:"key"`
	Version  int                    `json:"version"`
	Document *domain.ConfigDocument `json:"document,omitempty"`
}

// Export is the shape of GET /api/config/export and POST /api/config/import.
type Export struct {
	Documents map[string]json.RawMessage `json:"documents"`
}

type snapshot struct {
	docs      map[string]domain.ConfigDocument
	llm       llm.Config
	brand     brand.Config
	platforms Platforms
	general   General
	prompts   Prompts
	media     MediaConfig
	community CommunityConfig
}

// Service is safe for concurrent use.
type Service struct {
	opts     Options
	log      *slog.Logger
	schemas  *schemaSet
	defaults map[string]json.RawMessage

	mu   sync.RWMutex
	snap snapshot

	lmu       sync.Mutex
	listeners map[int]func(Change)
	nextID    int
}

// New compiles the schemas and parses the shipped defaults. The cache
// starts with the shipped defaults; call Seed and Load (writer) or Load
// (read-only) before use, then Run in a goroutine.
func New(opts Options) (*Service, error) {
	if opts.FS == nil {
		opts.FS = defaults.FS
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.RefreshInterval == 0 {
		opts.RefreshInterval = DefaultRefreshInterval
	}
	if opts.Store == nil && opts.Redis == nil {
		return nil, errors.New("settings: a store or a redis client is required")
	}
	ss, err := loadSchemas(opts.FS)
	if err != nil {
		return nil, err
	}
	s := &Service{
		opts:      opts,
		log:       opts.Logger.With("component", "settings"),
		schemas:   ss,
		defaults:  map[string]json.RawMessage{},
		listeners: map[int]func(Change){},
	}
	s.snap.docs = map[string]domain.ConfigDocument{}
	for _, key := range Keys() {
		b, err := fs.ReadFile(opts.FS, "config/"+key+".json")
		if err != nil {
			return nil, fmt.Errorf("settings: default %s: %w", key, err)
		}
		// Shipped defaults are checked against the schema only: the
		// llm presets may not be loaded in every process.
		verr := &ValidationError{Key: key}
		ss.validate(key, b, verr)
		if err := verr.orNil(); err != nil {
			return nil, fmt.Errorf("settings: shipped default: %w", err)
		}
		compact, err := compactJSON(b)
		if err != nil {
			return nil, err
		}
		s.defaults[key] = compact
		if err := s.snap.set(domain.ConfigDocument{Key: key, Data: compact}); err != nil {
			return nil, fmt.Errorf("settings: shipped default %s: %w", key, err)
		}
	}
	return s, nil
}

// ReadOnly reports whether the Service has no store.
func (s *Service) ReadOnly() bool { return s.opts.Store == nil }

// Schema returns the JSON schema of a document.
func (s *Service) Schema(key string) (json.RawMessage, error) {
	if !IsKey(key) {
		return nil, ErrUnknownKey
	}
	return s.schemas.raw[key], nil
}

// Default returns the shipped default of a document (compact JSON).
func (s *Service) Default(key string) (json.RawMessage, error) {
	if !IsKey(key) {
		return nil, ErrUnknownKey
	}
	return s.defaults[key], nil
}

// Validate checks a document against its schema and the semantic rules
// (llm routes, presets, custom commands, time zone). It returns
// ErrUnknownKey or a *ValidationError.
func (s *Service) Validate(key string, data []byte) error {
	if !IsKey(key) {
		return ErrUnknownKey
	}
	verr := &ValidationError{Key: key}
	if s.schemas.validate(key, data, verr) && len(verr.Fields) == 0 {
		validateSemantic(key, data, semanticOptions{allowCustom: s.opts.AllowCustomCommands, presets: s.opts.Presets}, verr)
	}
	return verr.orNil()
}

// Seed stores the shipped default of every document that does not exist
// yet and returns the keys it created. Call it on every start of the
// writer, before Load.
func (s *Service) Seed(ctx context.Context) ([]string, error) {
	if s.ReadOnly() {
		return nil, ErrReadOnly
	}
	created := []string{}
	for _, key := range Keys() {
		ok, err := s.opts.Store.EnsureConfig(ctx, key, s.defaults[key], SeedActor)
		if err != nil {
			return created, fmt.Errorf("settings: seed %s: %w", key, err)
		}
		if ok {
			created = append(created, key)
			s.log.Info("seeded configuration document", "key", key)
		}
	}
	return created, nil
}

// Load (re)loads all documents into the cache: from the database for the
// writer (which then refreshes the Redis mirror), from the Redis mirror for
// a read-only Service. Documents that are missing or fail to parse keep
// their previous cached value (initially the shipped default).
func (s *Service) Load(ctx context.Context) error {
	var docs []domain.ConfigDocument
	if s.ReadOnly() {
		for _, key := range Keys() {
			raw, err := s.opts.Redis.Get(ctx, s.mirrorKey(key)).Bytes()
			if errors.Is(err, redis.Nil) {
				continue
			}
			if err != nil {
				return fmt.Errorf("settings: load %s from redis: %w", key, err)
			}
			var d domain.ConfigDocument
			if err := json.Unmarshal(raw, &d); err != nil {
				s.log.Warn("ignoring malformed mirrored document", "key", key, "err", err)
				continue
			}
			docs = append(docs, d)
		}
	} else {
		var err error
		if docs, err = s.opts.Store.ListConfigs(ctx); err != nil {
			return fmt.Errorf("settings: load: %w", err)
		}
	}
	for _, d := range docs {
		if !IsKey(d.Key) {
			continue
		}
		s.applyLoaded(ctx, d)
		if !s.ReadOnly() {
			s.mirrorLoaded(ctx, d)
		}
	}
	return nil
}

// Run follows change notifications and periodically reloads all
// documents until ctx is cancelled. It returns ctx.Err().
func (s *Service) Run(ctx context.Context) error {
	var (
		ps      *redis.PubSub
		msgs    <-chan *redis.Message
		retry   *time.Timer
		retryCh <-chan time.Time
		backoff = resubscribeInitialBackoff
	)
	defer func() {
		if retry != nil {
			retry.Stop()
		}
		if ps != nil {
			_ = ps.Close()
		}
	}()
	subscribe := func() {
		if ps != nil {
			_ = ps.Close()
		}
		ps = s.opts.Redis.Subscribe(ctx, s.channel())
		msgs = ps.Channel()
	}
	if s.opts.Redis != nil {
		subscribe()
	}
	var tick <-chan time.Time
	if s.opts.RefreshInterval > 0 {
		t := time.NewTicker(s.opts.RefreshInterval)
		defer t.Stop()
		tick = t.C
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick:
			if err := s.Load(ctx); err != nil && ctx.Err() == nil {
				s.log.Warn("periodic reload failed", "err", err)
			}
		case m, ok := <-msgs:
			if !ok {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				s.log.Warn("config pubsub channel closed; resubscribing", "backoff", backoff)
				if ps != nil {
					_ = ps.Close()
					ps = nil
				}
				msgs = nil
				if retry != nil {
					retry.Stop()
				}
				retry = time.NewTimer(backoff)
				retryCh = retry.C
				backoff = min(backoff*2, resubscribeMaxBackoff)
				continue
			}
			backoff = resubscribeInitialBackoff
			s.handleNotification(ctx, m.Payload)
		case <-retryCh:
			retryCh = nil
			if ctx.Err() != nil {
				return ctx.Err()
			}
			subscribe()
			if err := s.Load(ctx); err != nil && ctx.Err() == nil {
				s.log.Warn("reload after resubscribe failed", "err", err)
			}
		}
	}
}

func (s *Service) handleNotification(ctx context.Context, payload string) {
	var n notification
	if err := json.Unmarshal([]byte(payload), &n); err != nil || !IsKey(n.Key) {
		s.log.Warn("ignoring malformed config notification", "err", err)
		return
	}
	if n.Version <= s.Version(n.Key) {
		return
	}
	if n.Document != nil && n.Document.Key == n.Key && n.Document.Version == n.Version && n.Document.Version > 0 {
		s.apply(*n.Document, true)
		return
	}
	if s.ReadOnly() {
		return
	}
	d, err := s.opts.Store.GetConfig(ctx, n.Key)
	if err != nil {
		s.log.Warn("reload after notification failed", "key", n.Key, "err", err)
		return
	}
	s.apply(*d, true)
}

// Get returns the current stored document (from the database, or from the
// cache when read-only).
func (s *Service) Get(ctx context.Context, key string) (*domain.ConfigDocument, error) {
	if !IsKey(key) {
		return nil, ErrUnknownKey
	}
	if s.ReadOnly() {
		d, ok := s.Document(key)
		if !ok {
			return nil, ErrNotFound
		}
		return &d, nil
	}
	return s.opts.Store.GetConfig(ctx, key)
}

// List returns all stored documents ordered by key.
func (s *Service) List(ctx context.Context) ([]domain.ConfigDocument, error) {
	if s.ReadOnly() {
		out := []domain.ConfigDocument{}
		for _, k := range Keys() {
			if d, ok := s.Document(k); ok {
				out = append(out, d)
			}
		}
		return out, nil
	}
	docs, err := s.opts.Store.ListConfigs(ctx)
	if err != nil {
		return nil, err
	}
	out := docs[:0]
	for _, d := range docs {
		if IsKey(d.Key) {
			out = append(out, d)
		}
	}
	return out, nil
}

// Document returns the cached document. ok is false when it was never
// loaded from storage (the typed accessors then use the shipped default).
func (s *Service) Document(key string) (domain.ConfigDocument, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.snap.docs[key]
	if !ok || d.Version == 0 {
		return domain.ConfigDocument{}, false
	}
	return d, true
}

// Version returns the cached version of a document (0 = not loaded).
func (s *Service) Version(key string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snap.docs[key].Version
}

// Save validates and stores a new version. expectedVersion is the version
// the caller edited (0 = create). It returns ErrUnknownKey, a
// *ValidationError (HTTP 422), ErrVersionConflict (HTTP 409) or
// ErrReadOnly. On success the cache is updated, other instances are
// notified and an audit entry is written.
func (s *Service) Save(ctx context.Context, key string, data json.RawMessage, expectedVersion int, by, comment string) (*domain.ConfigDocument, error) {
	d, err := s.save(ctx, key, data, expectedVersion, by, comment)
	if err != nil {
		return nil, err
	}
	_ = s.opts.Audit.Log(ctx, by, audit.ActionConfigUpdate, audit.TargetConfig, key,
		map[string]any{"version": d.Version, "comment": comment})
	return d, nil
}

func (s *Service) save(ctx context.Context, key string, data json.RawMessage, expectedVersion int, by, comment string) (*domain.ConfigDocument, error) {
	if s.ReadOnly() {
		return nil, ErrReadOnly
	}
	if err := s.Validate(key, data); err != nil {
		return nil, err
	}
	compact, err := compactJSON(data)
	if err != nil {
		return nil, err
	}
	d, err := s.opts.Store.SaveConfig(ctx, key, compact, expectedVersion, by, comment)
	if err != nil {
		return nil, err
	}
	s.committed(ctx, *d)
	return d, nil
}

// committed updates cache, mirror and other instances after a write.
func (s *Service) committed(ctx context.Context, d domain.ConfigDocument) {
	updated := s.apply(d, false)
	s.mirror(ctx, d)
	s.publish(ctx, d)
	if updated {
		s.notify(Change{Key: d.Key, Version: d.Version})
	}
}

// History returns the versions of a document, newest first, without data.
func (s *Service) History(ctx context.Context, key string) ([]store.ConfigHistoryEntry, error) {
	if !IsKey(key) {
		return nil, ErrUnknownKey
	}
	if s.ReadOnly() {
		return nil, ErrReadOnly
	}
	return s.opts.Store.ListConfigHistory(ctx, key)
}

// HistoryVersion returns one version including its data.
func (s *Service) HistoryVersion(ctx context.Context, key string, version int) (*store.ConfigHistoryEntry, error) {
	if !IsKey(key) {
		return nil, ErrUnknownKey
	}
	if s.ReadOnly() {
		return nil, ErrReadOnly
	}
	return s.opts.Store.GetConfigVersion(ctx, key, version)
}

// Restore stores the data of an older version as a new version. The old
// data must still be valid (otherwise *ValidationError). ErrNotFound when
// the version does not exist.
func (s *Service) Restore(ctx context.Context, key string, version int, by string) (*domain.ConfigDocument, error) {
	if !IsKey(key) {
		return nil, ErrUnknownKey
	}
	if s.ReadOnly() {
		return nil, ErrReadOnly
	}
	h, err := s.opts.Store.GetConfigVersion(ctx, key, version)
	if err != nil {
		return nil, err
	}
	cur, err := s.opts.Store.GetConfig(ctx, key)
	if err != nil {
		return nil, err
	}
	d, err := s.save(ctx, key, h.Data, cur.Version, by, fmt.Sprintf("Wiederhergestellt aus Version %d", version))
	if err != nil {
		return nil, err
	}
	_ = s.opts.Audit.Log(ctx, by, audit.ActionConfigRestore, audit.TargetConfig, key,
		map[string]any{"version": d.Version, "restoredFrom": version})
	return d, nil
}

// Export returns the data of all stored documents.
func (s *Service) Export(ctx context.Context) (Export, error) {
	docs, err := s.List(ctx)
	if err != nil {
		return Export{}, err
	}
	out := Export{Documents: map[string]json.RawMessage{}}
	for _, d := range docs {
		out.Documents[d.Key] = d.Data
	}
	return out, nil
}

// Import validates all given documents and stores them atomically, each as
// a new version (documents whose data equals the current data are
// skipped). Field paths of a *ValidationError are prefixed with
// "documents.<key>". Keys not in the export are left unchanged. It returns
// the keys that changed.
func (s *Service) Import(ctx context.Context, exp Export, by string) ([]string, error) {
	if s.ReadOnly() {
		return nil, ErrReadOnly
	}
	verr := &ValidationError{Key: "import"}
	if len(exp.Documents) == 0 {
		verr.add("documents", "Keine Dokumente enthalten.")
	}
	keys := make([]string, 0, len(exp.Documents))
	for key, data := range exp.Documents {
		p := "documents." + key
		if !IsKey(key) {
			verr.add(p, fmt.Sprintf("Unbekanntes Dokument „%s“.", key))
			continue
		}
		keys = append(keys, key)
		if err := s.Validate(key, data); err != nil {
			var ve *ValidationError
			if !errors.As(err, &ve) {
				return nil, err
			}
			for _, f := range ve.Fields {
				verr.add(joinPath(p, f.Path), f.Message)
			}
		}
	}
	if err := verr.orNil(); err != nil {
		return nil, err
	}
	sort.Strings(keys)

	var saved []domain.ConfigDocument
	err := s.opts.Store.WithTx(ctx, func(q *store.Store) error {
		saved = saved[:0]
		for _, key := range keys {
			compact, err := compactJSON(exp.Documents[key])
			if err != nil {
				return err
			}
			version := 0
			cur, err := q.GetConfig(ctx, key)
			switch {
			case err == nil:
				version = cur.Version
				if jsonEqual(cur.Data, compact) {
					continue
				}
			case !errors.Is(err, store.ErrNotFound):
				return err
			}
			d, err := q.SaveConfig(ctx, key, compact, version, by, "Import")
			if err != nil {
				return err
			}
			saved = append(saved, *d)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	changed := make([]string, 0, len(saved))
	for _, d := range saved {
		s.committed(ctx, d)
		changed = append(changed, d.Key)
	}
	_ = s.opts.Audit.Log(ctx, by, audit.ActionConfigImport, audit.TargetConfig, "",
		map[string]any{"changed": changed})
	return changed, nil
}

// Subscribe registers fn to be called (synchronously, after the cache was
// updated) for every new document version, local or from another instance.
// It returns a function that removes the subscription.
func (s *Service) Subscribe(fn func(Change)) (unsubscribe func()) {
	s.lmu.Lock()
	defer s.lmu.Unlock()
	id := s.nextID
	s.nextID++
	s.listeners[id] = fn
	return func() {
		s.lmu.Lock()
		defer s.lmu.Unlock()
		delete(s.listeners, id)
	}
}

func (s *Service) notify(c Change) {
	s.lmu.Lock()
	fns := make([]func(Change), 0, len(s.listeners))
	for _, fn := range s.listeners {
		fns = append(fns, fn)
	}
	s.lmu.Unlock()
	for _, fn := range fns {
		fn(c)
	}
}

// typed accessors ------------------------------------------------------------

// LLM returns the cached "llm" document with defaults applied. Treat the
// maps and slices as read-only.
func (s *Service) LLM() llm.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snap.llm
}

// Brand returns the cached "brand" document.
func (s *Service) Brand() brand.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snap.brand
}

// Platforms returns the cached "platforms" document.
func (s *Service) Platforms() Platforms {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snap.platforms
}

// General returns the cached "general" document with defaults applied.
func (s *Service) General() General {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snap.general
}

// Prompts returns the cached "prompts" document.
func (s *Service) Prompts() Prompts {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snap.prompts
}

// Media returns the cached "media" document with defaults applied. Treat the
// maps and slices as read-only.
func (s *Service) Media() MediaConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snap.media
}

// Community returns the cached "community" document with defaults applied.
// Treat slices as read-only.
func (s *Service) Community() CommunityConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snap.community
}

// internals ------------------------------------------------------------------

// apply stores d in the cache and reports whether the cache was updated.
// With fromRemote, listeners are notified when the version is new; local
// writes notify in committed. Older or equal versions are ignored.
func (s *Service) apply(d domain.ConfigDocument, fromRemote bool) bool {
	return s.store(d, fromRemote, func(cur int) bool { return cur < d.Version || cur == 0 })
}

// applyLoaded applies a document Load read. A version below the cached one
// means the source went backwards (a database restore, which the writer
// then also writes to the mirror): after re-reading the source to rule out
// a Load that merely raced with a newer save, the stored document replaces
// the cached one, or later saves would be ignored until their versions pass
// the cached version.
func (s *Service) applyLoaded(ctx context.Context, d domain.ConfigDocument) {
	cached := s.Version(d.Key)
	if d.Version >= cached {
		s.apply(d, true)
		return
	}
	var fresh domain.ConfigDocument
	if s.ReadOnly() {
		raw, err := s.opts.Redis.Get(ctx, s.mirrorKey(d.Key)).Bytes()
		if err != nil || json.Unmarshal(raw, &fresh) != nil || fresh.Key != d.Key {
			return
		}
	} else {
		cur, err := s.opts.Store.GetConfig(ctx, d.Key)
		if err != nil {
			return
		}
		fresh = *cur
	}
	// Replace only the version the source went back from: a save that
	// raised the cache in the meantime stays.
	s.store(fresh, true, func(cur int) bool {
		return cur < fresh.Version || (cur == cached && cur != fresh.Version)
	})
}

// store stores d in the cache if accept(cached version) holds and reports
// whether the cache was updated.
func (s *Service) store(d domain.ConfigDocument, fromRemote bool, accept func(cur int) bool) bool {
	s.mu.Lock()
	if cur, ok := s.snap.docs[d.Key]; ok && !accept(cur.Version) {
		s.mu.Unlock()
		return false
	}
	next := s.snap
	next.docs = make(map[string]domain.ConfigDocument, len(s.snap.docs))
	for k, v := range s.snap.docs {
		next.docs[k] = v
	}
	if err := next.set(d); err != nil {
		s.mu.Unlock()
		s.log.Error("stored configuration document does not parse; keeping previous value",
			"key", d.Key, "version", d.Version, "err", err)
		return false
	}
	s.snap = next
	s.mu.Unlock()
	if fromRemote {
		s.notify(Change{Key: d.Key, Version: d.Version})
	}
	return true
}

// set parses d into the typed field of the snapshot.
func (sn *snapshot) set(d domain.ConfigDocument) error {
	switch d.Key {
	case KeyLLM:
		c, err := llm.ParseConfig(d.Data)
		if err != nil {
			return err
		}
		sn.llm = c
	case KeyBrand:
		var b brand.Config
		if err := json.Unmarshal(d.Data, &b); err != nil {
			return err
		}
		sn.brand = b
	case KeyPlatforms:
		var p Platforms
		if err := json.Unmarshal(d.Data, &p); err != nil {
			return err
		}
		if p.Platforms == nil {
			p.Platforms = map[string]PlatformRules{}
		}
		sn.platforms = p
	case KeyGeneral:
		var g General
		if err := json.Unmarshal(d.Data, &g); err != nil {
			return err
		}
		g.applyDefaults()
		sn.general = g
	case KeyPrompts:
		var p Prompts
		if err := json.Unmarshal(d.Data, &p); err != nil {
			return err
		}
		if p.Templates == nil {
			p.Templates = map[string]string{}
		}
		sn.prompts = p
	case KeyMedia:
		var m MediaConfig
		if err := json.Unmarshal(d.Data, &m); err != nil {
			return err
		}
		m.applyDefaults()
		sn.media = m
	case KeyCommunity:
		var c CommunityConfig
		if err := json.Unmarshal(d.Data, &c); err != nil {
			return err
		}
		c.applyDefaults()
		sn.community = c
	default:
		return ErrUnknownKey
	}
	sn.docs[d.Key] = d
	return nil
}

func (s *Service) channel() string           { return s.opts.RedisPrefix + ChannelSuffix }
func (s *Service) mirrorKey(k string) string { return s.opts.RedisPrefix + MirrorKeyPrefix + k }

// mirrorScript stores ARGV[1] (a document of version ARGV[2]) under KEYS[1]
// unless the stored document has a higher version. It returns 0 when it
// stored the document, else the higher stored version.
var mirrorScript = redis.NewScript(`
local cur = redis.call('GET', KEYS[1])
if cur then
  local ok, doc = pcall(cjson.decode, cur)
  if ok and type(doc) == 'table' then
    local v = tonumber(doc['version'])
    if v and v > tonumber(ARGV[2]) then return v end
  end
end
redis.call('SET', KEYS[1], ARGV[1])
return 0`)

// mirror stores d in the Redis mirror unless the mirror already holds a
// newer version (a slower writer must not roll it back). It returns the
// newer mirrored version when it skipped d, else 0.
func (s *Service) mirror(ctx context.Context, d domain.ConfigDocument) int {
	if s.opts.Redis == nil {
		return 0
	}
	b, err := json.Marshal(d)
	var newer int
	if err == nil {
		newer, err = mirrorScript.Run(ctx, s.opts.Redis, []string{s.mirrorKey(d.Key)}, b, d.Version).Int()
	}
	if err != nil {
		s.log.Warn("mirroring configuration document to redis failed", "key", d.Key, "err", err)
		return 0
	}
	return newer
}

// mirrorCASScript replaces KEYS[1] with ARGV[1] only if the stored JSON
// document's version equals ARGV[2].
var mirrorCASScript = redis.NewScript(`
local cur = redis.call('GET', KEYS[1])
if not cur then return 0 end
local ok, doc = pcall(cjson.decode, cur)
if ok and type(doc) == 'table' and tonumber(doc['version']) == tonumber(ARGV[2]) then
  redis.call('SET', KEYS[1], ARGV[1])
  return 1
end
return 0`)

// mirrorLoaded mirrors a document Load read from the database. If the
// mirror holds a newer version that the database does not have (for
// example after a database restore), the database version replaces it.
func (s *Service) mirrorLoaded(ctx context.Context, d domain.ConfigDocument) {
	newer := s.mirror(ctx, d)
	if newer == 0 {
		return
	}
	cur, err := s.opts.Store.GetConfig(ctx, d.Key)
	if err != nil || cur.Version >= newer {
		return
	}
	b, err := json.Marshal(cur)
	if err == nil {
		err = mirrorCASScript.Run(ctx, s.opts.Redis, []string{s.mirrorKey(cur.Key)}, b, newer).Err()
	}
	if err != nil {
		s.log.Warn("mirroring configuration document to redis failed", "key", cur.Key, "err", err)
	}
}

func (s *Service) publish(ctx context.Context, d domain.ConfigDocument) {
	if s.opts.Redis == nil {
		return
	}
	b, err := json.Marshal(notification{Key: d.Key, Version: d.Version, Document: &d})
	if err == nil {
		err = s.opts.Redis.Publish(ctx, s.channel(), b).Err()
	}
	if err != nil {
		s.log.Warn("publishing configuration change failed", "key", d.Key, "err", err)
	}
}

func compactJSON(b []byte) (json.RawMessage, error) {
	var buf bytes.Buffer
	if err := json.Compact(&buf, b); err != nil {
		return nil, fmt.Errorf("settings: %w", err)
	}
	return json.RawMessage(buf.Bytes()), nil
}

func jsonEqual(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}
