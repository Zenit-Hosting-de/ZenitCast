package main

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/analytics"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/content"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/env"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/inbox"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/pipeline"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/bluesky"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/connectors"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/linkedin"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/meta"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/reddit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/tiktok"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/x"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/youtube"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/sessions"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/source"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/web"
)

// resolveMediaDir returns the confined local media directory under cfg.DataDir,
// defaulting to env.DefaultDataDir/media so local media access always fails closed.
func resolveMediaDir(cfg *env.Config) string {
	dataDir := env.DefaultDataDir
	if cfg != nil && strings.TrimSpace(cfg.DataDir) != "" {
		dataDir = strings.TrimSpace(cfg.DataDir)
	}
	return filepath.Join(dataDir, "media")
}

// DefaultRegistry returns every built-in connector; OAuth client ids and
// secrets are read from the vault on each use, renewed tokens are stored
// back encrypted.
func DefaultRegistry(v *web.Vault, cfg *env.Config) *publish.Registry {
	client := func(ctx context.Context, platform string) (string, string, error) {
		c, err := v.OAuthClient(ctx, platform)
		return c.ClientID, c.ClientSecret, err
	}
	mediaDir := resolveMediaDir(cfg)
	return connectors.NewRegistry(connectors.Options{
		ClientName: "ZenitCast",
		Website:    cfg.PublicURL,
		Bluesky:    bluesky.Options{OnSessionUpdate: v.OnSessionUpdate},
		LinkedIn: linkedin.Options{OnRefresh: v.OnRefresh, Client: func(ctx context.Context) (linkedin.ClientConfig, error) {
			id, sec, err := client(ctx, domain.PlatformLinkedIn)
			return linkedin.ClientConfig{ClientID: id, ClientSecret: sec}, err
		}},
		X: x.Options{OnRefresh: v.OnRefresh, Client: func(ctx context.Context) (x.ClientConfig, error) {
			id, sec, err := client(ctx, domain.PlatformX)
			return x.ClientConfig{ClientID: id, ClientSecret: sec}, err
		}, Reload: func(ctx context.Context, acc publish.Account) (publish.Account, error) {
			return v.ResolveAccount(ctx, acc.Platform, &acc.ID)
		}},
		// Accounts without their own User-Agent use
		// "web:<host of ZENITCAST_PUBLIC_URL>:zenitcast:<version>".
		Reddit: reddit.Options{UserAgent: reddit.DefaultUserAgent(cfg.PublicURL, version), OnRefresh: v.OnRefresh, Client: func(ctx context.Context) (reddit.ClientConfig, error) {
			id, sec, err := client(ctx, domain.PlatformReddit)
			return reddit.ClientConfig{ClientID: id, ClientSecret: sec}, err
		}},
		Meta: meta.Options{OnRefresh: v.OnRefresh, Client: func(ctx context.Context) (meta.ClientConfig, error) {
			id, sec, err := client(ctx, domain.PlatformMeta)
			return meta.ClientConfig{ClientID: id, ClientSecret: sec}, err
		}},
		TikTok: tiktok.Options{OnRefresh: v.OnRefresh, Client: func(ctx context.Context) (tiktok.ClientConfig, error) {
			id, sec, err := client(ctx, domain.PlatformTikTok)
			return tiktok.ClientConfig{ClientID: id, ClientSecret: sec}, err
		}},
		YouTube: youtube.Options{OnRefresh: v.OnRefresh, AllowedMediaDir: mediaDir, Client: func(ctx context.Context) (youtube.ClientConfig, error) {
			id, sec, err := client(ctx, domain.PlatformYouTube)
			return youtube.ClientConfig{ClientID: id, ClientSecret: sec}, err
		}, Reload: func(ctx context.Context, acc publish.Account) (publish.Account, error) {
			return v.ResolveAccount(ctx, acc.Platform, &acc.ID)
		}},
	})
}

// startApp wires the app role: store (auto-migrate) → crypto → settings
// (seed defaults) → auth → jobs client + result consumer → sessions hub →
// pipeline + source poller → review → schedule (scheduler, metric
// collector) → web server. Background loops are started in g.
func startApp(ctx context.Context, g *group, o Options, rdb redis.UniversalClient, queue *jobs.Queue,
	presets *llm.PresetRegistry, reg *prometheus.Registry) (*appParts, error) {
	cfg, log := o.Config, o.Logger
	parts := &appParts{}

	st, err := openStore(ctx, cfg.DatabaseURL, log)
	if err != nil {
		return parts, err
	}
	parts.st = st
	if err := st.Migrate(ctx); err != nil {
		return parts, fmt.Errorf("migrate: %w", err)
	}

	kr, err := crypto.NewKeyring(cfg.EncryptionKey, cfg.EncryptionKeyOld)
	if err != nil {
		return parts, fmt.Errorf("encryption key: %w", err)
	}
	auditLog := audit.New(st, log)

	cfgSvc, err := settings.New(settings.Options{Store: st, Redis: rdb, RedisPrefix: cfg.RedisPrefix, Logger: log,
		Audit: auditLog, AllowCustomCommands: cfg.AllowCustomCommands, Presets: presets})
	if err != nil {
		return parts, err
	}
	created, err := cfgSvc.Seed(ctx)
	if err != nil {
		return parts, fmt.Errorf("seed configuration: %w", err)
	}
	if len(created) > 0 {
		log.Info("seeded default configuration", "documents", created)
	}
	if err := cfgSvc.Load(ctx); err != nil {
		return parts, err
	}
	parts.settings = cfgSvc
	g.go_("settings", func() error { return ignoreCanceled(cfgSvc.Run(ctx)) })

	authSvc, err := auth.New(auth.Options{Store: st, Audit: auditLog, Logger: log, SetupKey: cfg.SetupKey,
		SecureCookies: cfg.SecureCookies(), TrustedProxies: cfg.TrustedProxies})
	if err != nil {
		return parts, err
	}
	if _, err := authSvc.EnsureSetupKey(ctx); err != nil {
		return parts, fmt.Errorf("setup key: %w", err)
	}

	vault := web.NewVault(st, kr)
	if cfg.EncryptionKeyOld != nil {
		rotateKeys(ctx, vault, log)
	}
	if kc, err := checkStoredKeys(ctx, st, cfg); err != nil {
		log.Warn("encryption key check failed", "err", err)
	} else if kc.Unknown > 0 {
		log.Error("stored secrets use an encryption key that is not configured; /readyz reports encryption_key=mismatch "+
			"(restore the matching ZENITCAST_ENCRYPTION_KEY, see "+keyMismatchDoc+")",
			"current_key_version", kc.Current, "old_key_version", kc.Old, "values_by_key_version", kc.InUse,
			"unreadable_values", kc.Unknown)
	}
	jobsClient, err := jobs.NewClient(jobs.ClientOptions{Queue: queue, Store: st, Config: cfgSvc.LLM, Presets: presets,
		AllowCustomCommands: cfg.AllowCustomCommands, Secrets: vault.AdapterEnv(cfgSvc.LLM), Logger: log})
	if err != nil {
		return parts, err
	}
	consumer := jobs.NewResultConsumer(queue, st, log)
	hub := sessions.New(sessions.Options{Queue: queue, Logger: log})

	newRegistry := o.Registry
	if newRegistry == nil {
		newRegistry = DefaultRegistry
	}
	registry := newRegistry(vault, cfg)

	mediaCfg := cfgSvc.Media()
	mediaReg := media.NewRegistry()
	mediaStorageDir := strings.TrimSpace(mediaCfg.AssetStorage.Dir)
	if mediaStorageDir == "" {
		mediaStorageDir = filepath.Join(cfg.DataDir, "media")
	}
	var mediaStore media.AssetStore
	var budgetStore media.BudgetStore
	if mediaStorageDir != "" {
		if as, merr := media.NewLocalAssetStore(media.LocalAssetStoreOptions{
			Dir:           mediaStorageDir,
			MaxAssetBytes: mediaCfg.AssetStorage.MaxAssetBytes,
		}); merr == nil {
			mediaStore = as
		} else {
			log.Warn("media asset store unavailable", "dir", mediaStorageDir, "err", merr)
		}
		if fbs, berr := media.NewFileBudgetStore(filepath.Join(mediaStorageDir, "budget-usage.json")); berr == nil {
			budgetStore = fbs
		} else {
			log.Warn("media budget store unavailable, using in-memory tracker", "dir", mediaStorageDir, "err", berr)
		}
	}
	mediaBudget := media.NewBudgetGuard(media.BudgetGuardOptions{
		Store:    budgetStore,
		Policies: mediaCfg.Budgets,
		Logger:   log,
	})
	mediaRouter := media.NewRouter(media.RouterOptions{
		Registry: mediaReg,
		Budget:   mediaBudget,
		Routing:  mediaCfg.Routing,
		Logger:   log,
	})
	mediaGen := pipeline.NewMediaOrchestrator(pipeline.MediaOrchestratorOptions{
		Registry: mediaReg,
		Router:   mediaRouter,
		Store:    mediaStore,
		Logger:   log,
	})

	feedback := analytics.NewFeedbackAnalyzer(analytics.FeedbackConfig{
		Source:   st,
		Location: func() *time.Location { return cfgSvc.General().Location() },
	})

	var pipe *pipeline.Service
	rv := review.New(st, review.Options{Validate: func(ctx context.Context, d *domain.PlatformDraft) []domain.Warning {
		return pipe.Validate(ctx, d)
	}})
	pipe, err = pipeline.New(pipeline.Options{Store: st, Jobs: jobsClient, Config: cfgSvc, Review: rv,
		Registry: registry, Media: mediaGen, Feedback: feedback, Logger: log})
	if err != nil {
		return parts, err
	}
	pipe.Register(consumer)

	srcClient := o.SourceHTTPClient
	if srcClient == nil {
		srcClient = source.NewClient(source.ClientOptions{BlockPrivate: cfg.SourcesBlockPrivate})
	}
	sources := source.NewDefaultRegistry(source.RegistryOptions{GitHubToken: cfg.GitHubToken,
		HTTP: source.HTTPOptions{HTTPClient: srcClient}})
	poller, err := source.NewPoller(source.PollerOptions{Store: st, Redis: rdb, Prefix: cfg.RedisPrefix, Ideas: pipe,
		AccessKeys: vault, Logger: log, Tick: o.PollerTick, Registry: sources})
	if err != nil {
		return parts, err
	}
	sched, err := schedule.New(schedule.Config{Store: st, Redis: rdb, Registry: registry, Accounts: vault, Review: rv,
		TokenRefresher: vault.TokenRefresher(registry),
		OnRefresh:      vault.OnRefresh,
		Retry:          schedule.RetryPolicy{JitterFraction: schedule.DefaultJitterFraction},
		Prefix:         cfg.RedisPrefix, Logger: log, Tick: o.SchedulerTick, MaxLateness: cfg.PublishMaxLateness,
		Location: func() *time.Location { return cfgSvc.General().Location() },
		DefaultSlots: func(platform string) []domain.TimeSlot {
			rules, _ := cfgSvc.Platforms().Rules(platform)
			out := make([]domain.TimeSlot, 0, len(rules.DefaultSlots))
			for _, d := range rules.DefaultSlots {
				out = append(out, domain.TimeSlot{Platform: platform, Weekday: d.Weekday, LocalTime: d.Time, Active: true})
			}
			return out
		},
		PlatformEnabled: func(platform string) bool {
			rules, ok := cfgSvc.Platforms().Rules(platform)
			return !ok || rules.Enabled
		}})
	if err != nil {
		return parts, err
	}
	pipe.SetAutoScheduler(sched)
	collector, err := analytics.New(analytics.Config{Store: st, Registry: registry, Accounts: vault, Logger: log})
	if err != nil {
		return parts, err
	}

	flowStudio := content.NewFlowStudio(content.Options{Store: st, Brand: cfgSvc.Brand})
	mediaInboxStorageDir := filepath.Join(cfg.DataDir, "media-inbox")
	voClient := inbox.NewElevenLabsClient(inbox.ElevenLabsOptions{
		Credential:     cfg.ElevenLabsAPIKey,
		DefaultVoiceID: cfg.ElevenLabsVoiceID,
		StorageDir:     mediaInboxStorageDir,
	})
	mediaInbox, err := inbox.New(inbox.Options{
		Store:        st,
		Review:       rv,
		Captions:     pipe,
		Voiceover:    voClient,
		Brand:        cfgSvc.Brand,
		Platforms:    cfgSvc.Platforms,
		Registry:     registry,
		StorageDir:   mediaInboxStorageDir,
		WatchDir:     cfg.MediaInboxDir,
		MaxBytes:     cfg.MediaInboxMaxBytes,
		PollInterval: cfg.MediaInboxPollInterval,
		SettleDelay:  2 * time.Second,
		Logger:       log,
	})
	if err != nil {
		return parts, err
	}

	mediaDir := resolveMediaDir(cfg)
	server, err := web.New(web.Options{
		Store: st, Redis: rdb, Prefix: cfg.RedisPrefix, Auth: authSvc, Settings: cfgSvc, Keyring: kr, KeyVersions: knownKeyVersions(cfg), Audit: auditLog,
		Review: rv, Pipeline: pipe, Schedule: sched, Poller: poller, Sources: sources, Jobs: jobsClient, Queue: queue, Sessions: hub,
		Presets: presets, Registry: registry, Vault: vault, FlowStudio: flowStudio, MediaInbox: mediaInbox,
		MediaDir: mediaDir, Feedback: feedback, PublicURL: cfg.PublicURL,
		AllowAnyWebhookHost: o.AllowAnyWebhookHost, AllowCustomCommands: cfg.AllowCustomCommands,
		BlockPrivateMedia: cfg.SourcesBlockPrivate,
		MediaStorageDir:   mediaStorageDir, Media: mediaReg, MediaRouter: mediaRouter, MediaBudget: mediaBudget,
		AssetStore: mediaStore, GeminiAPIKey: cfg.GeminiAPIKey,
		Metrics: reg, SeparateMetrics: cfg.MetricsAddr != "", Logger: log,
	})
	if err != nil {
		return parts, err
	}
	parts.server = server

	g.go_("results", func() error { return ignoreCanceled(consumer.Run(ctx)) })
	g.go_("poller", func() error { return ignoreCanceled(poller.Run(ctx)) })
	g.go_("scheduler", func() error { return ignoreCanceled(sched.Run(ctx)) })
	g.go_("metrics", func() error { return ignoreCanceled(collector.Run(ctx)) })
	if cfg.MediaInboxDir != "" {
		g.go_("media-inbox", func() error { return ignoreCanceled(mediaInbox.Run(ctx)) })
	}
	if o.JobRecoveryInterval >= 0 {
		g.go_("job-recovery", func() error {
			jobsClient.RunRecovery(ctx, jobs.RecoveryOptions{Interval: o.JobRecoveryInterval})
			return nil
		})
	}
	if o.TokenProbeTick >= 0 {
		tp := &tokenProber{
			workerID: queue.WorkerID,
			probe: func(ctx context.Context, id string, env map[string]string) error {
				_, err := hub.Probe(ctx, id, env)
				return err
			},
			config: cfgSvc.LLM, secrets: vault.AdapterEnv(cfgSvc.LLM), tick: o.TokenProbeTick, log: log,
		}
		g.go_("token-probe", func() error { tp.run(ctx); return nil })
	}
	g.go_("housekeeping", func() error {
		housekeeping(ctx, st, authSvc, cfgSvc, o.HousekeepingInt, log)
		return nil
	})
	return parts, nil
}

// keyMismatchDoc is where the operator documentation explains how to
// restore a database together with its encryption key.
const keyMismatchDoc = "docs/DEPLOYMENT.md#backup-and-restore"

// knownKeyVersions returns the versions of the configured encryption keys
// (current first, then the old key during a rotation).
func knownKeyVersions(cfg *env.Config) []int {
	out := []int{crypto.KeyVersion(cfg.EncryptionKey)}
	if cfg.EncryptionKeyOld != nil {
		out = append(out, crypto.KeyVersion(cfg.EncryptionKeyOld))
	}
	return out
}

// keyCheck is the result of checkStoredKeys.
type keyCheck struct {
	Current int            // version of ZENITCAST_ENCRYPTION_KEY
	Old     int            // version of ZENITCAST_ENCRYPTION_KEY_OLD, 0 when unset
	InUse   map[string]int // stored values per key version
	Unknown int            // stored values no configured key can open
}

// checkStoredKeys compares the key versions of the stored secrets and
// account credentials with the configured keys.
func checkStoredKeys(ctx context.Context, st *store.Store, cfg *env.Config) (keyCheck, error) {
	known := knownKeyVersions(cfg)
	kc := keyCheck{Current: known[0]}
	if len(known) > 1 {
		kc.Old = known[1]
	}
	inUse, err := st.KeyVersionsInUse(ctx)
	if err != nil {
		return kc, err
	}
	kc.InUse = inUse
	_, kc.Unknown = store.UnknownKeyVersions(inUse, known...)
	return kc, nil
}

// rotateKeys re-encrypts every stored value that is not yet sealed with the
// current key (ZENITCAST_ENCRYPTION_KEY_OLD is set). Failures are logged;
// they do not stop the start, values on the old key stay readable as long
// as the old key is configured.
func rotateKeys(ctx context.Context, v *web.Vault, log *slog.Logger) {
	res, err := v.RotateKeys(ctx)
	attrs := []any{"secrets", res.Secrets, "accounts", res.Accounts, "failed", res.Failed}
	if err != nil {
		log.Warn("encryption key rotation incomplete", append(attrs, "err", err)...)
		return
	}
	log.Info("encryption key rotation done", attrs...)
}

// housekeeping removes expired sessions, and LLM call logs and audit
// entries older than their configured retention, once at start and then every interval (1h).
func housekeeping(ctx context.Context, st *store.Store, a *auth.Service, cfg *settings.Service, every time.Duration, log interface {
	Warn(string, ...any)
	Info(string, ...any)
}) {
	if every <= 0 {
		every = time.Hour
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if n, err := a.CleanupExpiredSessions(ctx); err != nil && ctx.Err() == nil {
			log.Warn("cleanup sessions", "err", err)
		} else if n > 0 {
			log.Info("expired sessions removed", "count", n)
		}
		if ret := cfg.General().LLMLogRetention(); ret > 0 {
			if n, err := st.DeleteLLMCallsBefore(ctx, time.Now().Add(-ret)); err != nil && ctx.Err() == nil {
				log.Warn("cleanup llm calls", "err", err)
			} else if n > 0 {
				log.Info("old llm calls removed", "count", n)
			}
			if n, err := st.DeleteLLMJobsBefore(ctx, time.Now().Add(-ret)); err != nil && ctx.Err() == nil {
				log.Warn("cleanup llm jobs", "err", err)
			} else if n > 0 {
				log.Info("old llm jobs removed", "count", n)
			}
		}
		if ret := cfg.General().AuditLogRetention(); ret > 0 {
			if n, err := st.DeleteAuditBefore(ctx, time.Now().Add(-ret)); err != nil && ctx.Err() == nil {
				log.Warn("cleanup audit log", "err", err)
			} else if n > 0 {
				log.Info("old audit entries removed", "count", n)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
