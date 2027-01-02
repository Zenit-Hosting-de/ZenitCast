package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/analytics"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/autopilot"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/brand"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/brandstyle"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/community"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/crypto"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/env"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/events"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcp"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/card"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/pipeline"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/bluesky"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/connectors"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/discord"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/linkedin"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/meta"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/reddit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/publish/x"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/review"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/schedule"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/sessions"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/source"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/web"
)

// DefaultRegistry returns every built-in connector; OAuth client ids and
// secrets are read from the vault on each use, renewed tokens are stored
// back encrypted.
func DefaultRegistry(v *web.Vault, cfg *env.Config) *publish.Registry {
	return defaultRegistry(v, cfg, nil)
}

func defaultRegistry(v *web.Vault, cfg *env.Config, defaultCommunityOpts func(ctx context.Context) discord.PostOptions) *publish.Registry {
	client := func(ctx context.Context, platform string) (string, string, error) {
		c, err := v.OAuthClient(ctx, platform)
		return c.ClientID, c.ClientSecret, err
	}
	return connectors.NewRegistry(connectors.Options{
		ClientName: "ZenitCast",
		Website:    cfg.PublicURL,
		Discord: discord.Options{
			GlobalBotToken:          v.GlobalBotToken,
			DefaultCommunityOptions: defaultCommunityOpts,
		},
		Bluesky: bluesky.Options{OnSessionUpdate: v.OnSessionUpdate},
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
		Meta: meta.Options{Client: func(ctx context.Context) (meta.ClientConfig, error) {
			id, sec, err := client(ctx, domain.PlatformMeta)
			return meta.ClientConfig{ClientID: id, ClientSecret: sec}, err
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

	communitySvc := community.NewService(community.Options{
		Store:    st,
		Settings: cfgSvc,
		BotConfig: func(ctx context.Context) (token, reviewChannelID, embedColor string, err error) {
			bc, err := vault.LoadDiscordBot(ctx)
			if err != nil {
				return "", "", "", err
			}
			return bc.BotToken, bc.ReviewChannelID, bc.DefaultEmbedColor, nil
		},
		BackendAPIKey:     vault.LoadCommunityBackendKey,
		UpsertUTMCampaign: st.UpsertCampaignBySlug,
		Logger:            log,
	})

	var registry *publish.Registry
	if o.Registry != nil {
		registry = o.Registry(vault, cfg)
	} else {
		registry = defaultRegistry(vault, cfg, communitySvc.DefaultDiscordPostOptions)
	}

	mediaPublicURLReady := false
	if kr != nil {
		if u, uerr := url.Parse(strings.TrimSpace(cfg.PublicURL)); uerr == nil && strings.EqualFold(u.Scheme, "https") && u.Host != "" {
			mediaPublicURLReady = true
		}
	}
	var pipe *pipeline.Service
	rv := review.New(st, review.Options{
		Validate: func(ctx context.Context, d *domain.PlatformDraft) []domain.Warning {
			return pipe.ValidateWithOptions(ctx, d, pipeline.ValidateOptions{
				MediaPublicURLReady: mediaPublicURLReady,
			})
		},
		ValidateLocal: func(ctx context.Context, d *domain.PlatformDraft) []domain.Warning {
			return pipe.ValidateWithOptions(ctx, d, pipeline.ValidateOptions{
				LocalOnly:           true,
				SkipStore:           true,
				MediaPublicURLReady: mediaPublicURLReady,
			})
		},
	})
	discordBotSvc := web.NewDiscordBotService(web.DiscordBotServiceDeps{
		Store:       st,
		Vault:       vault,
		Settings:    cfgSvc,
		Review:      rv,
		Audit:       auditLog,
		QueueLister: &reviewQueueAdapter{st: st},
		Community:   communitySvc,
		Logger:      log,
		PublicURL:   cfg.PublicURL,
		AllowAny:    o.AllowAnyWebhookHost,
	})
	draftNotifier := newDiscordDraftNotifier(st, vault, discordBotSvc, cfg.PublicURL, log)
	pipe, err = pipeline.New(pipeline.Options{
		Store:            st,
		Jobs:             jobsClient,
		Config:           cfgSvc,
		Review:           rv,
		Registry:         registry,
		Logger:           log,
		OnDraftSubmitted: draftNotifier.enqueue,
		DefaultDiscordOptions: func(ctx context.Context) json.RawMessage {
			opts := communitySvc.DefaultDiscordPostOptions(ctx)
			if !opts.AutoThread && len(opts.AutoReactions) == 0 && opts.VoucherSlug == "" && !opts.ShowHelpButton && !opts.ShowFeedbackButton {
				return nil
			}
			raw, merr := json.Marshal(map[string]any{"discord": opts})
			if merr != nil {
				return nil
			}
			return raw
		},
	})
	if err != nil {
		return parts, err
	}
	pipe.Register(consumer)

	sources := source.NewDefaultRegistry(source.RegistryOptions{GitHubToken: cfg.GitHubToken,
		HTTP: source.HTTPOptions{HTTPClient: source.NewClient(source.ClientOptions{BlockPrivate: cfg.SourcesBlockPrivate})}})
	poller, err := source.NewPoller(source.PollerOptions{Store: st, Redis: rdb, Prefix: cfg.RedisPrefix, Ideas: pipe,
		AccessKeys: vault, Logger: log, Tick: o.PollerTick, Registry: sources})
	if err != nil {
		return parts, err
	}
	mediaStorage, err := media.NewLocalStorage(cfg.DataDir)
	if err != nil {
		return parts, fmt.Errorf("media storage: %w", err)
	}
	mcpPool := mcp.NewPool(mcp.PoolOptions{SecretFunc: vault.MCPSecret, Logger: log})
	parts.mcpPool = mcpPool
	googleOAuth := web.NewRefreshableGoogleOAuth(vault)
	browserAdapter := &browserCaptureAdapter{
		cdpURL:    cfg.ChromeCDPURL,
		chromeBin: cfg.ChromeBin,
		cfg:       cfgSvc,
		vault:     vault,
	}
	mediaSvc := media.NewService(media.ServiceOptions{
		Store:             st,
		Storage:           mediaStorage,
		Config:            func() media.Config { return mediaConfigFromSettings(cfgSvc.Media()) },
		Secrets:           vault,
		StorageSecrets:    vault,
		GoogleOAuth:       googleOAuth,
		AntigravityRunner: newWorkerAntigravityRunner(queue, st, vault.AdapterEnv(cfgSvc.LLM), cfg.DataDir),
		BrowserCapture:    browserAdapter.Runner,
		DataDir:           cfg.DataDir,
		Prompts:           pipeline.NewMediaPromptSuggester(pipe),
		MCP:               mcpPool,
		Logger:            log,
	})
	parts.mediaSvc = mediaSvc
	if reg != nil {
		if err := mediaSvc.RegisterMetrics(reg); err != nil {
			log.Warn("register media metrics", "err", err)
		}
	}
	if n, err := mediaSvc.RecoverStuckJobs(ctx, mediaStuckJobAge); err != nil && ctx.Err() == nil {
		log.Warn("recover stuck media jobs", "err", err)
	} else if n > 0 {
		log.Info("recovered stuck media jobs", "count", n)
	}

	sched, err := schedule.New(schedule.Config{Store: st, Redis: rdb, Registry: registry, Accounts: vault, Review: rv,
		Prefix: cfg.RedisPrefix, Logger: log, Tick: o.SchedulerTick, MaxLateness: cfg.PublishMaxLateness,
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
		},
		MediaLoader: func(ctx context.Context, draftID uuid.UUID) ([]publish.MediaAttachment, error) {
			items, err := mediaSvc.LoadPublishMedia(ctx, draftID)
			if err != nil {
				return nil, err
			}
			now := time.Now()
			out := make([]publish.MediaAttachment, 0, len(items))
			for _, it := range items {
				var publicMediaURL string
				if it.AssetID != uuid.Nil {
					publicMediaURL = buildSignedMediaPublicURL(cfg.PublicURL, kr, it.AssetID.String(), it.MIMEType, now)
				}
				out = append(out, publish.MediaAttachment{
					Kind:       string(it.Kind),
					MIMEType:   it.MIMEType,
					AltText:    it.AltText,
					Transcript: it.Transcript,
					Data:       it.Data,
					PublicURL:  publicMediaURL,
					Width:      it.Width,
					Height:     it.Height,
					DurationMS: it.DurationMS,
				})
			}
			return out, nil
		}})
	if err != nil {
		return parts, err
	}
	var analyticsMetrics *analytics.AnalyticsMetrics
	if reg != nil {
		analyticsMetrics = analytics.NewMetrics(reg)
	}
	collector, err := analytics.New(analytics.Config{Store: st, Registry: registry, Accounts: vault, Logger: log, Metrics: analyticsMetrics})
	if err != nil {
		return parts, err
	}
	insightsSvc := analytics.NewInsightsService(st, time.Now)
	insightsSvc.SetPillarProvider(func() []brand.ContentPillar {
		return append([]brand.ContentPillar(nil), cfgSvc.Brand().ContentPillars...)
	})
	styleSvc := brandstyle.NewService(brandstyle.Options{
		Accounts: &styleAccountResolver{st: st, vault: vault},
		Vision:   brandstyle.NewVisionAnalyzer(visionConfigResolver(cfgSvc, vault, googleOAuth)),
	})
	eventsSvc := events.New(events.Options{
		Contexts:  st,
		Items:     st,
		Campaigns: communitySvc,
		Timezone: func() string {
			return cfgSvc.General().Timezone
		},
		Logger: log,
	})
	pipe.SetEventContext(func(evCtx context.Context) string {
		now := time.Now().UTC()
		tz := cfgSvc.General().Timezone
		return events.FormatPromptContext(eventsSvc.ActiveNow(evCtx, now), now, tz)
	})
	autopilotSvc := autopilot.New(autopilot.Options{
		Config: func() autopilot.Config {
			ac := autopilotConfigFromSettings(cfgSvc.Media().Autopilot, cfgSvc.General().Timezone)
			ac.Pillars = append([]brand.ContentPillar(nil), cfgSvc.Brand().ContentPillars...)
			return ac
		},
		Store:       st,
		Insights:    insightsSvc,
		LiveContext: &autopilotLiveContext{st: st, community: communitySvc, cfg: cfgSvc, events: eventsSvc},
		Planner:     &autopilotPlanner{st: st, pipe: pipe, cfg: cfgSvc, community: communitySvc, events: eventsSvc},
		Media:       &autopilotMedia{st: st, media: mediaSvc, pipe: pipe, cfg: cfgSvc, registry: registry, events: eventsSvc, publicURL: cfg.PublicURL, log: log},
		Scheduler:   &autopilotScheduler{st: st, pipe: pipe, rv: rv, sched: sched, mediaPublicURLReady: mediaPublicURLReady},
		Logger:      log,
	})

	server, err := web.New(web.Options{
		Store: st, Redis: rdb, Prefix: cfg.RedisPrefix, Auth: authSvc, Settings: cfgSvc, Keyring: kr, KeyVersions: knownKeyVersions(cfg), Audit: auditLog,
		Review: rv, Pipeline: pipe, Schedule: sched, Poller: poller, Sources: sources, Jobs: jobsClient, Queue: queue, Sessions: hub,
		Presets: presets, Registry: registry, Media: mediaSvc, MediaStorage: mediaSvc, BrowserCapture: browserAdapter, GoogleFlow: mediaSvc, Insights: insightsSvc, InsightsSyncer: collector, Autopilot: autopilotSvc, Events: eventsSvc,
		BrandStyle: styleSvc, Community: communitySvc, DiscordBot: discordBotSvc, DataDir: cfg.DataDir, Vault: vault, PublicURL: cfg.PublicURL,
		AllowAnyWebhookHost: o.AllowAnyWebhookHost, AllowAnyDiscordHost: o.AllowAnyWebhookHost, Metrics: reg, SeparateMetrics: cfg.MetricsAddr != "", Logger: log,
	})
	if err != nil {
		return parts, err
	}
	parts.server = server

	g.go_("results", func() error { return ignoreCanceled(consumer.Run(ctx)) })
	g.go_("poller", func() error { return ignoreCanceled(poller.Run(ctx)) })
	g.go_("scheduler", func() error { return ignoreCanceled(sched.Run(ctx)) })
	g.go_("metrics", func() error { return ignoreCanceled(collector.Run(ctx)) })
	g.go_("autopilot", func() error { return ignoreCanceled(autopilotSvc.Run(ctx)) })
	g.go_("discord-notify", func() error { draftNotifier.run(ctx); return nil })
	g.go_("community-backend-sync", func() error { return ignoreCanceled(communitySvc.RunBackendSync(ctx)) })
	g.go_("oauth-refresh", func() error {
		return ignoreCanceled(runOAuthRefreshLoop(ctx, st, vault, registry, rdb, cfg.RedisPrefix, log))
	})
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
		housekeeping(ctx, st, authSvc, cfgSvc, mediaSvc, o.HousekeepingInt, log)
		return nil
	})
	return parts, nil
}

// mediaConfigFromSettings converts settings.MediaConfig into the cross-platform
// media.Config struct used by internal/media.
func mediaConfigFromSettings(sc settings.MediaConfig) media.Config {
	providers := make(map[string]media.ProviderConfig, len(sc.Providers))
	for id, p := range sc.Providers {
		providers[id] = media.ProviderConfig{
			Enabled:           p.Enabled,
			BaseURL:           p.BaseURL,
			DefaultImageModel: p.DefaultImageModel,
			DefaultVideoModel: p.DefaultVideoModel,
			DefaultAudioModel: p.DefaultAudioModel,
			DefaultVoiceID:    p.DefaultVoiceID,
			TimeoutSeconds:    p.TimeoutSeconds,
			AllowPrivate:      p.AllowPrivate,
			GCPProjectID:      p.GCPProjectID,
			GCPLocation:       p.GCPLocation,
		}
	}
	servers := make([]mcp.ServerConfig, 0, len(sc.MCPServers))
	for _, s := range sc.MCPServers {
		mappings := make(map[string]mcp.ToolMapping, len(s.ToolMappings))
		for tool, m := range s.ToolMappings {
			mappings[tool] = mcp.ToolMapping{
				Kind:           m.Kind,
				PromptArg:      m.PromptArg,
				ImageArg:       m.ImageArg,
				ModelArg:       m.ModelArg,
				AspectRatioArg: m.AspectRatioArg,
				DurationArg:    m.DurationArg,
				VoiceArg:       m.VoiceArg,
				ExtraArgs:      m.ExtraArgs,
			}
		}
		timeout := time.Duration(s.TimeoutSeconds) * time.Second
		servers = append(servers, mcp.ServerConfig{
			ID:           s.ID,
			Name:         s.Name,
			Enabled:      s.Enabled,
			Transport:    mcp.TransportKind(s.Transport),
			URL:          s.URL,
			Command:      s.Command,
			Args:         s.Args,
			AllowedTools: s.AllowedTools,
			ToolMappings: mappings,
			Timeout:      timeout,
			AllowPrivate: s.AllowPrivate,
		})
	}
	return media.Config{
		Providers:  providers,
		MCPServers: servers,
		Routing: provider.RoutingConfig{
			Image:        sc.Routing.Image,
			Video:        sc.Routing.Video,
			ImageToVideo: sc.Routing.ImageToVideo,
			AudioTTS:     sc.Routing.AudioTTS,
			AudioSFX:     sc.Routing.AudioSFX,
			AudioMusic:   sc.Routing.AudioMusic,
		},
		Defaults: media.DefaultsConfig{
			AspectRatios:          sc.Defaults.AspectRatios,
			AudioEnabledByDefault: sc.Defaults.AudioEnabledByDefault,
			AutoMuxAudioWithVideo: sc.Defaults.AutoMuxAudioWithVideo,
			ReelAudioMode:         sc.Defaults.ReelAudioMode,
			DefaultVoiceID:        sc.Defaults.DefaultVoiceID,
			MaxImageMB:            sc.Defaults.MaxImageMB,
			MaxVideoMB:            sc.Defaults.MaxVideoMB,
			MaxAudioMB:            sc.Defaults.MaxAudioMB,
			MaxAssetsPerDraft:     sc.Defaults.MaxAssetsPerDraft,
			RetentionDays:         sc.Defaults.RetentionDays,
			BrandVisualStyle:      sc.Defaults.BrandVisualStyle,
		},
		Storage: media.StorageConfig{
			Backend:       sc.Storage.Backend,
			RetentionDays: sc.Storage.RetentionDays,
			S3: media.S3StorageSettings{
				Endpoint:       sc.Storage.S3.Endpoint,
				Region:         sc.Storage.S3.Region,
				Bucket:         sc.Storage.S3.Bucket,
				Prefix:         sc.Storage.S3.Prefix,
				PathStyle:      sc.Storage.S3.PathStyle,
				AllowPrivate:   sc.Storage.S3.AllowPrivate,
				TimeoutSeconds: sc.Storage.S3.TimeoutSeconds,
				LocalMirror:    sc.Storage.S3.LocalMirror,
			},
		},
	}
}

func autopilotConfigFromSettings(ac settings.MediaAutopilotConfig, timezone string) autopilot.Config {
	return autopilot.Config{
		Enabled:            ac.Enabled,
		DailyTime:          ac.DailyTime,
		Timezone:           timezone,
		LookbackDays:       ac.LookbackDays,
		MaxPostsPerDay:     ac.MaxPostsPerDay,
		TargetPlatforms:    append([]string(nil), ac.TargetPlatforms...),
		PreferredMediaKind: ac.PreferredMediaKind,
		IncludeAudio:       ac.IncludeAudio,
		AutoApprove:        ac.AutoApprove,
		AutoSchedule:       ac.AutoSchedule,
	}
}

type styleAccountResolver struct {
	st    *store.Store
	vault *web.Vault
}

func (r *styleAccountResolver) ListAccounts(ctx context.Context) ([]brandstyle.AccountRecord, error) {
	list, err := r.st.ListPlatformAccounts(ctx, "")
	if err != nil {
		return nil, err
	}
	out := make([]brandstyle.AccountRecord, 0, len(list))
	for _, acc := range list {
		out = append(out, brandstyle.AccountRecord{
			ID:          acc.ID,
			Platform:    acc.Platform,
			DisplayName: acc.DisplayName,
			Status:      acc.Status,
			Settings:    acc.Settings,
		})
	}
	return out, nil
}

func (r *styleAccountResolver) ResolveAccount(ctx context.Context, id uuid.UUID) (brandstyle.AccountRecord, error) {
	acc, err := r.st.GetPlatformAccount(ctx, id)
	if err != nil {
		return brandstyle.AccountRecord{}, err
	}
	creds, err := r.vault.Credentials(acc)
	if err != nil {
		return brandstyle.AccountRecord{}, err
	}
	return brandstyle.AccountRecord{
		ID:          acc.ID,
		Platform:    acc.Platform,
		DisplayName: acc.DisplayName,
		Status:      acc.Status,
		Settings:    acc.Settings,
		Credentials: creds,
	}, nil
}

func visionConfigResolver(cfgSvc *settings.Service, vault *web.Vault, googleOAuth *web.RefreshableGoogleOAuth) brandstyle.VisionConfigResolver {
	return func(ctx context.Context) (brandstyle.VisionConfig, error) {
		if cfgSvc == nil || vault == nil {
			return brandstyle.VisionConfig{}, nil
		}
		mc := cfgSvc.Media()

		// Priority 1: Gemini (Google OAuth token or API key), only when enabled.
		gemCfg := mc.Providers["gemini"]
		if gemCfg.Enabled {
			gemKey, _ := vault.MediaProviderKey(ctx, "gemini")
			gemKey = strings.TrimSpace(gemKey)
			var bearer string
			if googleOAuth != nil && (strings.TrimSpace(gemCfg.GCPProjectID) != "" || gemKey == "") {
				if has, _ := googleOAuth.HasGoogleOAuthToken(ctx); has {
					if tok, err := googleOAuth.GoogleOAuthToken(ctx); err == nil {
						bearer = strings.TrimSpace(tok.AccessToken)
					}
				}
			}
			if bearer != "" || gemKey != "" {
				return brandstyle.VisionConfig{
					Provider:     "gemini",
					BearerToken:  bearer,
					APIKey:       gemKey,
					BaseURL:      gemCfg.BaseURL,
					GCPProjectID: gemCfg.GCPProjectID,
					GCPLocation:  gemCfg.GCPLocation,
					Model:        strings.TrimSpace(gemCfg.DefaultVisionModel),
					AllowPrivate: gemCfg.AllowPrivate,
				}, nil
			}
		}

		// Priority 2: OpenAI (API key), only when enabled.
		oaCfg := mc.Providers["openai"]
		if oaCfg.Enabled {
			oaKey, _ := vault.MediaProviderKey(ctx, "openai")
			oaKey = strings.TrimSpace(oaKey)
			if oaKey != "" {
				return brandstyle.VisionConfig{
					Provider:     "openai",
					APIKey:       oaKey,
					BaseURL:      oaCfg.BaseURL,
					Model:        strings.TrimSpace(oaCfg.DefaultVisionModel),
					AllowPrivate: oaCfg.AllowPrivate,
				}, nil
			}
		}

		return brandstyle.VisionConfig{}, nil
	}
}

type autopilotPlanner struct {
	st        *store.Store
	pipe      *pipeline.Service
	cfg       *settings.Service
	community *community.Service
	events    *events.Service
}

func (p *autopilotPlanner) PlanDailyPost(ctx context.Context, req autopilot.PlanRequest) (autopilot.PlanResult, error) {
	now := time.Now().UTC()
	tz := events.DefaultTimezone
	if p.cfg != nil {
		if t := strings.TrimSpace(p.cfg.General().Timezone); t != "" {
			tz = t
		}
	}
	var targetedEvent *events.Event
	if req.EventID != "" && p.events != nil {
		ev, ok := p.events.FindByID(ctx, now, req.EventID)
		if !ok {
			return autopilot.PlanResult{}, fmt.Errorf("autopilot: event %q not found", req.EventID)
		}
		targetedEvent = ev
	}

	title := strings.TrimSpace(req.TopicHint)
	if title == "" && targetedEvent != nil {
		title = strings.TrimSpace(targetedEvent.SuggestedTopicHint)
		if title == "" {
			title = targetedEvent.Title
		}
	}
	if title == "" {
		if req.Pillar != nil && strings.TrimSpace(req.Pillar.Name) != "" {
			title = strings.TrimSpace(req.Pillar.Name) + " " + now.In(events.LoadLocation(tz)).Format("2006-01-02")
		} else {
			title = "Tagesimpuls " + now.In(events.LoadLocation(tz)).Format("2006-01-02")
		}
	}
	angle := strings.TrimSpace(strings.Join(req.Insights.Recommendations, " "))
	notes := "Automatisch erstellt vom Tages-Autopilot."
	if targetedEvent != nil {
		notes += " Fokus-Event: " + events.FormatPromptContext([]events.Event{*targetedEvent}, now, tz) + "."
		if targetedEvent.VoiceoverMood != "" {
			notes += " Stimmung für Voiceover/Tonality: " + targetedEvent.VoiceoverMood + "."
		}
		if len(targetedEvent.SuggestedHashtags) > 0 {
			notes += " Event-Hashtags: #" + strings.Join(targetedEvent.SuggestedHashtags, " #") + "."
		}
		if !targetedEvent.HasPromo {
			notes += " STRIKT: Keine erfundenen Rabatte, Codes oder Bonusaktionen nennen."
		}
	} else if p.events != nil {
		if evCtx := events.FormatPromptContext(p.events.ActiveNow(ctx, now), now, tz); evCtx != "" {
			notes += " " + evCtx
		}
	}
	if req.Pillar != nil {
		notes += " Inhaltssäule: " + strings.TrimSpace(req.Pillar.Name) + "."
		if d := strings.TrimSpace(req.Pillar.Description); d != "" {
			notes += " Schwerpunkt: " + d
		}
	}
	if len(req.Insights.TopHashtags) > 0 {
		limit := len(req.Insights.TopHashtags)
		if limit > 5 {
			limit = 5
		}
		tags := make([]string, 0, limit)
		for _, h := range req.Insights.TopHashtags[:limit] {
			tags = append(tags, h.Tag)
		}
		notes += " Starke Hashtags: " + strings.Join(tags, ", ")
	}
	if p.cfg != nil {
		mediaCfg := p.cfg.Media()
		if mediaCfg.Autopilot.UseImportedStyle && mediaCfg.BrandStyle != nil {
			bs := mediaCfg.BrandStyle
			if v := strings.TrimSpace(bs.Tone); v != "" {
				notes += " Marken-Tonalität: " + v + "."
			}
			if v := strings.TrimSpace(bs.WritingStyle); v != "" {
				notes += " Schreibstil: " + v + "."
			}
			if len(bs.SignatureHashtags) > 0 {
				notes += " Marken-Hashtags: " + strings.Join(bs.SignatureHashtags, ", ") + "."
			}
			if len(bs.DoRules) > 0 {
				notes += " Stil-Regeln (Do): " + strings.Join(bs.DoRules, "; ") + "."
			}
			if v := strings.TrimSpace(bs.LayoutPattern); v != "" {
				notes += " Bildaufbau: " + v + "."
			}
			if v := strings.TrimSpace(bs.GraphicStyle); v != "" {
				notes += " Grafikstil: " + v + "."
			}
			if v := strings.TrimSpace(bs.VideoStyle); v != "" {
				notes += " Video-Stil: " + v + "."
			}
			if len(bs.DontRules) > 0 {
				notes += " Vermeiden (Don't): " + strings.Join(bs.DontRules, "; ") + "."
			}
		}
	}
	var matchedCampaignID *uuid.UUID
	if p.community != nil {
		if activeVouchers, verr := p.community.ListVouchers(ctx, true); verr == nil {
			now := time.Now().UTC()
			var campLines []string
			for _, v := range activeVouchers {
				if !v.IsAvailableAt(now) {
					continue
				}
				line := v.Title
				if d := strings.TrimSpace(v.DiscountLabel); d != "" {
					line += " (" + d + ")"
				}
				if pf := strings.TrimSpace(v.ProductFocus); pf != "" {
					line += " – Fokus: " + pf
				}
				if len(v.KeyPoints) > 0 {
					line += " – Eckdaten: " + strings.Join(v.KeyPoints, ", ")
				}
				campLines = append(campLines, line+" [slug: "+v.Slug+"]")
				if matchedCampaignID == nil && p.st != nil {
					utmSlug := strings.TrimSpace(v.UTMCampaign)
					if utmSlug == "" {
						utmSlug = v.Slug
					}
					if camp, cerr := p.st.GetCampaignBySlug(ctx, utmSlug); cerr == nil {
						id := camp.ID
						matchedCampaignID = &id
					}
				}
			}
			if len(campLines) > 0 {
				notes += " Aktive Backend-Kampagnen: " + strings.Join(campLines, " | ") +
					". Verwende ausschließlich diese vom Backend freigegebenen Aktions-Eckdaten – erfinde keine eigenen Rabatte oder Gutscheincodes."
			}
		}
	}
	if p.st != nil {
		if contexts, cerr := p.st.ListSourceContexts(ctx, true); cerr == nil && len(contexts) > 0 {
			now := time.Now().UTC()
			tagNeedle := ""
			isPromo := false
			if req.Pillar != nil {
				tagNeedle = strings.ToLower(strings.TrimSpace(req.Pillar.RequireLiveContextTag))
				isPromo = tagNeedle == "promo" || tagNeedle == "promotion" || tagNeedle == "rabatt" || tagNeedle == "discount"
			}
			var ctxParts []string
			for _, sc := range contexts {
				for _, e := range sc.Entries {
					if !e.Active(now) {
						continue
					}
					if tagNeedle != "" && !matchesStructuredContextTag(e, tagNeedle, isPromo) {
						continue
					}
					entryText := sanitizeContextForAutopilot(strings.TrimSpace(e.Text))
					if entryText == "" {
						continue
					}
					piece := sanitizeContextForAutopilot(strings.TrimSpace(e.Title)) + ": " + entryText
					if u := sanitizeContextURLForAutopilot(strings.TrimSpace(e.URL)); u != "" {
						piece += " (" + u + ")"
					}
					ctxParts = append(ctxParts, piece)
				}
			}
			if len(ctxParts) > 0 {
				joined := strings.Join(ctxParts, " | ")
				if r := []rune(joined); len(r) > 1500 {
					joined = string(r[:1500])
				}
				notes += " Aktuelle Live-Fakten aus dem Kontext-Feed: " + joined + "."
			}
		}
		var recentDrafts []store.DraftWithContext
		if recent, rerr := p.st.ListDrafts(ctx, store.DraftFilter{Limit: 12}); rerr == nil && len(recent) > 0 {
			recentDrafts = recent
		}
		if srcFacts := formatRecentSourceItemsForAutopilot(ctx, p.st, now, recentDrafts, 15); srcFacts != "" {
			notes += " " + srcFacts
		}
		if len(recentDrafts) > 0 {
			var prevTopics []string
			seen := map[string]bool{}
			for _, dwc := range recentDrafts {
				if len(req.Platforms) > 0 && !slices.Contains(req.Platforms, dwc.Platform) {
					continue
				}
				snippet := strings.TrimSpace(dwc.Text)
				if idx := strings.IndexAny(snippet, "\n.!?"); idx > 0 {
					snippet = strings.TrimSpace(snippet[:idx])
				}
				if r := []rune(snippet); len(r) > 85 {
					snippet = string(r[:85])
				}
				if snippet != "" && !seen[snippet] {
					seen[snippet] = true
					prevTopics = append(prevTopics, snippet)
				}
				if len(prevTopics) >= 8 {
					break
				}
			}
			if len(prevTopics) > 0 {
				notes += " Bereits kürzlich behandelte Themen (NICHT wiederholen, wähle einen neuen, abwechslungsreichen Aspekt aus den Live-Fakten): " + strings.Join(prevTopics, " | ") + "."
			}
		}
	}
	idea := &domain.Idea{
		Title:      title,
		Angle:      angle,
		Notes:      notes,
		CampaignID: matchedCampaignID,
		Status:     domain.IdeaNew,
		Origin:     domain.OriginManual,
		CreatedBy:  req.Actor,
	}
	if err := p.st.CreateIdea(ctx, idea); err != nil {
		return autopilot.PlanResult{}, err
	}
	accepted, err := p.pipe.AcceptIdea(ctx, idea.ID, req.Platforms, false, req.Actor)
	if err != nil {
		return autopilot.PlanResult{}, err
	}
	draftIDs := waitForAutopilotDrafts(ctx, p.st, accepted.PostID, accepted.JobIDs, 500*time.Millisecond, 2*time.Minute, 5*time.Second)
	if len(draftIDs) == 0 {
		return autopilot.PlanResult{
			IdeaID:  idea.ID,
			PostID:  accepted.PostID,
			Summary: title,
		}, fmt.Errorf("autopilot: keine Entwürfe erzeugt (LLM-Jobs fehlgeschlagen oder Zeitüberschreitung)")
	}
	return autopilot.PlanResult{
		IdeaID:   idea.ID,
		PostID:   accepted.PostID,
		DraftIDs: draftIDs,
		Summary:  title,
	}, nil
}

type draftWaitStore interface {
	ListDraftsByPost(ctx context.Context, postID uuid.UUID) ([]domain.PlatformDraft, error)
	GetLLMJob(ctx context.Context, id uuid.UUID) (*domain.LLMJob, error)
}

func waitForAutopilotDrafts(ctx context.Context, st draftWaitStore, postID uuid.UUID, jobIDs []uuid.UUID, pollInterval, maxWait, graceAfterDone time.Duration) []uuid.UUID {
	readDraftIDs := func(c context.Context) []uuid.UUID {
		drafts, err := st.ListDraftsByPost(c, postID)
		if err != nil || len(drafts) == 0 {
			return nil
		}
		ids := make([]uuid.UUID, 0, len(drafts))
		for _, d := range drafts {
			ids = append(ids, d.ID)
		}
		return ids
	}

	if len(jobIDs) == 0 {
		return readDraftIDs(ctx)
	}
	if pollInterval <= 0 {
		pollInterval = 250 * time.Millisecond
	}
	if maxWait <= 0 {
		maxWait = 2 * time.Minute
	}

	waitCtx, cancel := context.WithTimeout(ctx, maxWait)
	defer cancel()

	var terminalAt time.Time
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		draftIDs := readDraftIDs(waitCtx)
		pending, done := 0, 0
		for _, id := range jobIDs {
			job, err := st.GetLLMJob(waitCtx, id)
			if err != nil {
				continue
			}
			switch job.Status {
			case domain.JobQueued, domain.JobRunning:
				pending++
			case domain.JobDone:
				done++
			}
		}
		if pending == 0 {
			if done == 0 || len(draftIDs) >= done {
				return draftIDs
			}
			if terminalAt.IsZero() {
				terminalAt = time.Now()
			} else if time.Since(terminalAt) >= graceAfterDone {
				return draftIDs
			}
		} else {
			terminalAt = time.Time{}
		}

		select {
		case <-waitCtx.Done():
			return draftIDs
		case <-ticker.C:
		}
	}
}

type autopilotLiveContext struct {
	st        *store.Store
	community *community.Service
	cfg       *settings.Service
	events    *events.Service
}

func matchesStructuredContextTag(e domain.ContextEntry, needle string, isPromo bool) bool {
	id := strings.ToLower(strings.TrimSpace(e.ID))
	title := strings.ToLower(strings.TrimSpace(e.Title))
	if isPromo {
		if id == "promo" || id == "auto-promotionen" || id == "auto-promo" ||
			strings.HasPrefix(id, "auto-promo-") || strings.HasPrefix(id, "promo-") ||
			strings.HasPrefix(id, "voucher-") {
			return true
		}
		return strings.Contains(title, "[promo]")
	}
	if id == needle || strings.HasPrefix(id, needle+"-") || strings.HasPrefix(id, "auto-"+needle) {
		return true
	}
	return strings.Contains(title, "["+needle+"]")
}

func (l *autopilotLiveContext) HasLiveContext(ctx context.Context, tag string) (bool, error) {
	needle := strings.ToLower(strings.TrimSpace(tag))
	if needle == "" {
		return true, nil
	}
	now := time.Now().UTC()
	if needle == "event" || needle == "events" || needle == "seasonal" || needle == "holiday" {
		if l.events != nil && l.events.HasActiveEvent(ctx, now) {
			return true, nil
		}
	}
	isPromo := needle == "promo" || needle == "promotion" || needle == "rabatt" || needle == "discount"
	if isPromo && l.community != nil {
		requireBackend := false
		if l.cfg != nil {
			bc := l.cfg.Community().Backend
			requireBackend = bc.Enabled && !bc.AllowLocalVouchers
		}
		vouchers, err := l.community.ListVouchers(ctx, true)
		if err != nil {
			return false, err
		}
		for _, v := range vouchers {
			if requireBackend && strings.TrimSpace(v.ExternalSource) == "" {
				continue
			}
			if v.IsAvailableAt(now) {
				return true, nil
			}
		}
	}
	if l.st != nil {
		contexts, err := l.st.ListSourceContexts(ctx, true)
		if err != nil {
			return false, err
		}
		for _, sc := range contexts {
			for _, e := range sc.Entries {
				if !e.Active(now) {
					continue
				}
				if matchesStructuredContextTag(e, needle, isPromo) {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

func extractBrandDomain(bc brand.Config, publicURL string) string {
	for _, prod := range bc.Products {
		raw := strings.TrimSpace(prod.URL)
		if raw == "" {
			continue
		}
		if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
			return strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
		}
	}
	if raw := strings.TrimSpace(publicURL); raw != "" {
		if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
			return strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
		}
	}
	return ""
}

func sanitizeContextForAutopilot(s string) string {
	repl := strings.NewReplacer(
		"Standort: Nürnberg (DE, nbg)", "Standort: Deutschland",
		"Standorte: Nürnberg (DE, nbg)", "Standort: Deutschland",
		"Nürnberg (DE, nbg)", "Deutschland",
		"Standort Nürnberg", "Standort Deutschland",
		"Nürnberg", "Deutschland",
	)
	return repl.Replace(s)
}

func sanitizeContextURLForAutopilot(raw string) string {
	low := strings.ToLower(strings.TrimRight(raw, "/"))
	switch low {
	case "https://zenit-hosting.de/hosting", "https://zenit-hosting.de/spiele", "https://zenit-hosting.de/domains":
		return ""
	default:
		return raw
	}
}

func isAutopilotFactSourceType(typ string) bool {
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case source.TypeRSS, source.TypeChangelog, source.TypeSitemap, source.TypeOffers:
		return true
	default:
		return false
	}
}

func formatRecentSourceItemsForAutopilot(ctx context.Context, st *store.Store, now time.Time, recentDrafts []store.DraftWithContext, maxItems int) string {
	if st == nil || maxItems <= 0 {
		return ""
	}
	sources, err := st.ListSources(ctx)
	if err != nil || len(sources) == 0 {
		return ""
	}
	cutoff := now.AddDate(0, 0, -30)
	draftTexts := make([]string, 0, len(recentDrafts))
	for _, d := range recentDrafts {
		if t := strings.ToLower(strings.TrimSpace(d.Text)); t != "" {
			draftTexts = append(draftTexts, t)
		}
	}
	isDupDraft := func(title, rawURL string) bool {
		normURL := strings.ToLower(strings.TrimRight(strings.TrimSpace(rawURL), "/"))
		normTitle := strings.ToLower(strings.TrimSpace(title))
		for _, dt := range draftTexts {
			if normURL != "" && strings.Contains(dt, normURL) {
				return true
			}
			if len([]rune(normTitle)) >= 18 && strings.Contains(dt, normTitle) {
				return true
			}
		}
		return false
	}

	type candidate struct {
		srcName string
		item    domain.SourceItem
		at      time.Time
	}
	var candidates []candidate
	seenURL := map[string]bool{}
	seenTitle := map[string]bool{}
	for _, src := range sources {
		if !src.Enabled || !isAutopilotFactSourceType(src.Type) {
			continue
		}
		items, ierr := st.ListSourceItems(ctx, src.ID, maxItems)
		if ierr != nil {
			continue
		}
		for _, it := range items {
			at := it.CreatedAt
			if it.PublishedAt != nil && !it.PublishedAt.IsZero() {
				at = *it.PublishedAt
			}
			if at.Before(cutoff) {
				continue
			}
			title := strings.TrimSpace(it.Title)
			itemURL := strings.TrimSpace(it.URL)
			if title == "" && itemURL == "" {
				continue
			}
			if isDupDraft(title, itemURL) {
				continue
			}
			uk := strings.ToLower(strings.TrimRight(itemURL, "/"))
			tk := strings.ToLower(title)
			if (uk != "" && seenURL[uk]) || (tk != "" && seenTitle[tk]) {
				continue
			}
			if uk != "" {
				seenURL[uk] = true
			}
			if tk != "" {
				seenTitle[tk] = true
			}
			candidates = append(candidates, candidate{srcName: strings.TrimSpace(src.Name), item: it, at: at})
		}
	}
	if len(candidates) == 0 {
		return ""
	}
	slices.SortStableFunc(candidates, func(a, b candidate) int {
		if a.at.After(b.at) {
			return -1
		}
		if b.at.After(a.at) {
			return 1
		}
		return 0
	})
	if len(candidates) > maxItems {
		candidates = candidates[:maxItems]
	}

	var parts []string
	for _, c := range candidates {
		piece := sanitizeContextForAutopilot(strings.TrimSpace(c.item.Title))
		if sum := sanitizeContextForAutopilot(strings.TrimSpace(c.item.Summary)); sum != "" {
			if r := []rune(sum); len(r) > 140 {
				sum = strings.TrimSpace(string(r[:139])) + "…"
			}
			if piece != "" {
				piece += ": " + sum
			} else {
				piece = sum
			}
		}
		if u := sanitizeContextURLForAutopilot(strings.TrimSpace(c.item.URL)); u != "" {
			piece += " (" + u + ")"
		}
		if piece != "" {
			parts = append(parts, piece)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	joined := strings.Join(parts, " | ")
	if r := []rune(joined); len(r) > 1800 {
		joined = strings.TrimSpace(string(r[:1799])) + "…"
	}
	return "Aktuelle verifizierte Meldungen aus aktiven Quellen (letzte 30 Tage): " + joined + "."
}

type autopilotMedia struct {
	st        *store.Store
	media     *media.Service
	pipe      *pipeline.Service
	cfg       *settings.Service
	registry  *publish.Registry
	events    *events.Service
	publicURL string
	log       *slog.Logger
}

func (m *autopilotMedia) warnLog(msg string, args ...any) {
	if m != nil && m.log != nil {
		m.log.Warn(msg, args...)
	}
}

func shouldAttachReelVoiceover(includeAudio bool, reelAudioMode string) bool {
	switch strings.ToLower(strings.TrimSpace(reelAudioMode)) {
	case settings.ReelAudioModeSilence, settings.ReelAudioModeAmbient:
		return false
	case settings.ReelAudioModeVoiceover, settings.ReelAudioModeVoiceoverBed:
		return true
	default:
		return includeAudio
	}
}

type mediaAssetGetter interface {
	GetMediaAsset(ctx context.Context, id uuid.UUID) (*domain.MediaAsset, error)
}

func (m *autopilotMedia) waitForAudioAsset(ctx context.Context, _ uuid.UUID, assetID uuid.UUID, timeout time.Duration) (*domain.MediaAsset, error) {
	if m.st == nil {
		return nil, nil
	}
	return waitForAudioAssetStatus(ctx, m.st, assetID, 250*time.Millisecond, timeout)
}

func waitForAudioAssetStatus(ctx context.Context, st mediaAssetGetter, assetID uuid.UUID, pollInterval, timeout time.Duration) (*domain.MediaAsset, error) {
	if st == nil {
		return nil, nil
	}
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	if pollInterval <= 0 {
		pollInterval = 250 * time.Millisecond
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		asset, err := st.GetMediaAsset(waitCtx, assetID)
		if err != nil {
			return nil, err
		}
		switch asset.Status {
		case domain.MediaStatusReady, domain.MediaStatusFailed:
			return asset, nil
		}
		select {
		case <-waitCtx.Done():
			return asset, waitCtx.Err()
		case <-ticker.C:
		}
	}
}

func (m *autopilotMedia) AttachDailyMedia(ctx context.Context, draftID uuid.UUID, kind domain.MediaKind, includeAudio bool, actor string) ([]uuid.UUID, error) {
	return m.AttachDailyMediaWithOptions(ctx, autopilot.MediaAttachRequest{
		DraftID:      draftID,
		Kind:         kind,
		IncludeAudio: includeAudio,
		Actor:        actor,
	})
}

func mediaWaitTimeout(kind domain.MediaKind) time.Duration {
	if kind == domain.MediaKindVideo {
		return 210 * time.Second
	}
	return 90 * time.Second
}

func formatMediaWaitFailure(asset *domain.MediaAsset, waitErr error) string {
	if asset != nil && strings.TrimSpace(asset.Error) != "" {
		return asset.Error
	}
	if waitErr != nil {
		if asset != nil && asset.Status != "" {
			return fmt.Sprintf("status=%s: %v", asset.Status, waitErr)
		}
		return waitErr.Error()
	}
	if asset != nil && asset.Status != "" {
		return fmt.Sprintf("status=%s (nicht bereit)", asset.Status)
	}
	return "unbekannter Fehler"
}

type mediaAssetWaitStore interface {
	GetMediaAsset(ctx context.Context, id uuid.UUID) (*domain.MediaAsset, error)
	GetDraft(ctx context.Context, id uuid.UUID) (*domain.PlatformDraft, error)
}

func waitForMediaAssetStatus(ctx context.Context, st mediaAssetWaitStore, draftID, assetID uuid.UUID, pollEvery, timeout time.Duration) (*domain.MediaAsset, error) {
	if st == nil {
		return nil, nil
	}
	if pollEvery <= 0 {
		pollEvery = 500 * time.Millisecond
	}
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()

	for {
		asset, err := st.GetMediaAsset(waitCtx, assetID)
		if err != nil {
			return nil, err
		}
		switch asset.Status {
		case domain.MediaStatusReady:
			d, derr := st.GetDraft(waitCtx, draftID)
			if derr != nil {
				if errors.Is(derr, store.ErrNotFound) {
					return asset, derr
				}
			} else if len(d.Media) > 0 {
				return asset, nil
			}
		case domain.MediaStatusFailed:
			return asset, nil
		}
		select {
		case <-waitCtx.Done():
			return asset, waitCtx.Err()
		case <-ticker.C:
		}
	}
}

func (m *autopilotMedia) waitForMediaAsset(ctx context.Context, draftID, assetID uuid.UUID, timeout time.Duration) (*domain.MediaAsset, error) {
	if m.st == nil {
		return nil, nil
	}
	return waitForMediaAssetStatus(ctx, m.st, draftID, assetID, 500*time.Millisecond, timeout)
}

func (m *autopilotMedia) socialCardAspectRatio(platform string) string {
	if m.cfg != nil {
		mc := m.cfg.Media()
		if mc.Defaults.AspectRatios != nil {
			if ar := strings.TrimSpace(mc.Defaults.AspectRatios[platform]); ar != "" {
				return ar
			}
		}
	}
	if platform == domain.PlatformMeta || platform == "instagram" {
		return "4:5"
	}
	return "16:9"
}

func (m *autopilotMedia) AttachDailyMediaWithOptions(ctx context.Context, req autopilot.MediaAttachRequest) ([]uuid.UUID, error) {
	if !req.Kind.Valid() {
		return nil, nil
	}

	var draft *domain.PlatformDraft
	if m.st != nil {
		if d, err := m.st.GetDraft(ctx, req.DraftID); err == nil {
			draft = d
		}
	}
	if draft != nil && m.registry != nil {
		if conn, ok := m.registry.Get(draft.Platform); ok && !conn.Capabilities().Media {
			return nil, nil
		}
	}

	params := map[string]any{}
	if tpl := strings.TrimSpace(req.PreferredCardTemplate); tpl != "" {
		params["cardTemplate"] = tpl
	}
	if req.EventID != "" && m.events != nil {
		if ev, ok := m.events.FindByID(ctx, time.Now().UTC(), req.EventID); ok {
			if ev.HasPromo {
				params["cardTemplate"] = card.TemplateDiscount
			} else if _, hasTpl := params["cardTemplate"]; !hasTpl {
				params["cardTemplate"] = card.TemplateEvent
			}
			if ev.Theme != "" {
				params["seasonalTheme"] = ev.Theme
			}
			if ev.DateLabel != "" {
				params["eventDateLabel"] = ev.DateLabel
			}
			if ev.VisualAccent != "" {
				params["eventAccent"] = ev.VisualAccent
			}
		}
	}
	reelAudioMode := ""
	if m.cfg != nil {
		mc := m.cfg.Media()
		reelAudioMode = mc.Defaults.ReelAudioMode
		if mc.Autopilot.UseImportedStyle && mc.BrandStyle != nil {
			params["brandStyle"] = mc.BrandStyle
		}
		bc := m.cfg.Brand()
		if name := strings.TrimSpace(bc.Name); name != "" {
			params["brandName"] = name
		}
		if dom := extractBrandDomain(bc, m.publicURL); dom != "" {
			params["brandDomain"] = dom
		}
	}

	prefProvider := strings.ToLower(strings.TrimSpace(req.PreferredProvider))
	draftPrompt := ""
	aspect := "4:5"
	if draft != nil {
		draftPrompt = strings.TrimSpace(draft.Text)
		aspect = m.socialCardAspectRatio(draft.Platform)
	}

	var (
		genIn media.GenerateInput
		sugg  domain.MediaPromptSuggestion
	)
	isSocialCardKind := req.Kind == domain.MediaKindImage || req.Kind == domain.MediaKindVideo
	if req.Kind == domain.MediaKindVideo {
		aspect = "9:16"
	}
	wantVoiceover := req.Kind == domain.MediaKindVideo && shouldAttachReelVoiceover(req.IncludeAudio, reelAudioMode)

	var resolvedCardSpec *card.Spec
	ensureCardSpec := func(specAspect string) *card.Spec {
		if resolvedCardSpec != nil {
			return resolvedCardSpec
		}
		if existing, ok := params["cardSpec"].(card.Spec); ok {
			cp := existing
			resolvedCardSpec = &cp
			return resolvedCardSpec
		}
		if m.pipe != nil && draft != nil {
			if spec, serr := m.pipe.SuggestCardSpec(ctx, *draft, req.PreferredCardTemplate, specAspect); serr == nil && spec != nil {
				resolvedCardSpec = spec
				params["cardSpec"] = *spec
				return resolvedCardSpec
			}
		}
		return nil
	}

	explicitSocialCardVideo := req.Kind == domain.MediaKindVideo &&
		(strings.EqualFold(strings.TrimSpace(req.VideoModel), "zenit-browser-reel-v1") ||
			strings.EqualFold(strings.TrimSpace(req.VideoModel), "zenit-reel-v1"))
	useSocialCardDirectly := isSocialCardKind &&
		(prefProvider == brand.PillarMediaSocialCard ||
			(explicitSocialCardVideo && (prefProvider == "" || prefProvider == brand.PillarMediaAuto)))

	if useSocialCardDirectly && draftPrompt != "" {
		ensureCardSpec(aspect)
		cardModel := m.resolveSocialCardModel(ctx, req, params)
		genIn = media.GenerateInput{
			Kind:        req.Kind,
			Provider:    brand.PillarMediaSocialCard,
			Model:       cardModel,
			Prompt:      draftPrompt,
			AspectRatio: aspect,
			Params:      params,
		}
	} else {
		var err error
		sugg, err = m.media.SuggestPrompt(ctx, req.DraftID, media.PromptSuggestInput{
			Kind:             req.Kind,
			IncludeVoiceover: req.IncludeAudio && !wantVoiceover,
		})
		if err != nil {
			if isSocialCardKind && draftPrompt != "" {
				fbAspect := aspect
				if req.Kind == domain.MediaKindVideo {
					fbAspect = "9:16"
				}
				ensureCardSpec(fbAspect)
				genIn = media.GenerateInput{
					Kind:        req.Kind,
					Provider:    brand.PillarMediaSocialCard,
					Model:       m.resolveSocialCardModel(ctx, req, params),
					Prompt:      draftPrompt,
					AspectRatio: fbAspect,
					Params:      params,
				}
			} else {
				return nil, err
			}
		} else {
			genIn = media.GenerateInput{
				Kind:            req.Kind,
				Prompt:          sugg.Prompt,
				NegativePrompt:  sugg.NegativePrompt,
				AltText:         sugg.AltText,
				AspectRatio:     sugg.AspectRatio,
				DurationSeconds: sugg.DurationSeconds,
				Params:          params,
			}
			if useSocialCardDirectly {
				ensureCardSpec(aspect)
				genIn.Provider = brand.PillarMediaSocialCard
				genIn.Model = m.resolveSocialCardModel(ctx, req, params)
				if req.Kind == domain.MediaKindVideo {
					genIn.AspectRatio = "9:16"
				}
				if draftPrompt != "" {
					genIn.Prompt = draftPrompt
					genIn.AspectRatio = aspect
				}
			}
		}
	}

	var audioAssetID *uuid.UUID
	usedInlineVoiceFirst := false
	if wantVoiceover {
		var (
			voScript string
			voAlt    string
			voDur    = 12
		)
		if m.pipe != nil && draft != nil {
			voScript, voAlt, voDur = m.pipe.SuggestVoiceoverForCard(ctx, *draft, resolvedCardSpec, 12)
		} else {
			voScript = fallbackVoiceoverText(resolvedCardSpec, draftPrompt, sugg.VoiceoverScript)
			voAlt = voScript
		}
		effectiveMode := strings.ToLower(strings.TrimSpace(reelAudioMode))
		if effectiveMode == "" {
			effectiveMode = settings.ReelAudioModeVoiceoverBed
		}
		isSocialVideo := strings.EqualFold(strings.TrimSpace(genIn.Provider), brand.PillarMediaSocialCard) || useSocialCardDirectly
		if strings.TrimSpace(voScript) != "" && isSocialVideo && m.media.FFmpegAvailable() {
			// Voice-first path: media.Service synthesizes TTS before rendering,
			// sizes the Reel to the speaker, burns synced captions, and applies
			// StudioPolish + optional sidechain-ducked ambient bed.
			genIn.VoiceoverScript = voScript
			genIn.ReelAudioMode = effectiveMode
			usedInlineVoiceFirst = true
		} else if strings.TrimSpace(voScript) != "" {
			audioRes, aerr := m.media.Generate(ctx, req.DraftID, media.GenerateInput{
				Kind:            domain.MediaKindAudio,
				Prompt:          voScript,
				AltText:         voAlt,
				DurationSeconds: voDur,
				AudioMode:       domain.AudioModeTTS,
			}, req.Actor)
			if aerr != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				m.warnLog("autopilot reel voiceover generation failed; continuing with silent reel",
					"draftId", req.DraftID, "err", aerr)
			} else {
				audioAsset, awerr := m.waitForAudioAsset(ctx, req.DraftID, audioRes.Asset.ID, 60*time.Second)
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if awerr != nil || audioAsset == nil || audioAsset.Status != domain.MediaStatusReady {
					status := domain.MediaStatus("")
					errMsg := ""
					if audioAsset != nil {
						status = audioAsset.Status
						errMsg = audioAsset.Error
					}
					m.warnLog("autopilot reel voiceover not ready; continuing with silent reel",
						"draftId", req.DraftID, "audioAssetId", audioRes.Asset.ID, "status", status, "assetErr", errMsg, "err", awerr)
				} else {
					selectedFalse := false
					if _, perr := m.media.PatchAsset(ctx, audioAsset.ID, media.AssetPatch{Selected: &selectedFalse}); perr != nil {
						m.warnLog("autopilot failed to deselect intermediate voiceover asset",
							"draftId", req.DraftID, "audioAssetId", audioAsset.ID, "err", perr)
					}
					id := audioAsset.ID
					audioAssetID = &id
				}
			}
		}
		if !usedInlineVoiceFirst && audioAssetID != nil {
			genIn.AttachAudioAssetID = audioAssetID
			genIn.MuxWithVideo = true
		}
	}

	runCardFallback := func() (media.GenerateJobResult, error) {
		ensureCardSpec(aspect)
		fb := m.buildSocialCardFallbackInput(ctx, req, draftPrompt, aspect, genIn, params)
		return m.media.Generate(ctx, req.DraftID, fb, req.Actor)
	}

	res, err := m.media.Generate(ctx, req.DraftID, genIn, req.Actor)
	if err != nil && shouldRunSocialCardFallback(req.Kind, prefProvider, genIn.Provider) {
		res, err = runCardFallback()
	}
	if err != nil {
		return nil, err
	}

	primaryAsset, werr := m.waitForMediaAsset(ctx, req.DraftID, res.Asset.ID, mediaWaitTimeout(req.Kind))
	if werr != nil && ctx.Err() != nil {
		return nil, werr
	}
	if werr != nil || primaryAsset == nil || primaryAsset.Status != domain.MediaStatusReady {
		if shouldRunSocialCardFallback(req.Kind, prefProvider, genIn.Provider) {
			fbRes, fbErr := runCardFallback()
			if fbErr != nil {
				return nil, fbErr
			}
			fbKind := req.Kind
			if fbKind != domain.MediaKindVideo {
				fbKind = domain.MediaKindImage
			}
			fbAsset, fbWaitErr := m.waitForMediaAsset(ctx, req.DraftID, fbRes.Asset.ID, mediaWaitTimeout(fbKind))
			if fbWaitErr != nil && ctx.Err() != nil {
				return nil, fbWaitErr
			}
			if fbWaitErr != nil || fbAsset == nil || fbAsset.Status != domain.MediaStatusReady {
				return nil, fmt.Errorf("social-card fallback fehlgeschlagen: %s", formatMediaWaitFailure(fbAsset, fbWaitErr))
			}
			res = fbRes
		} else {
			return nil, fmt.Errorf("mediengenerierung fehlgeschlagen: %s", formatMediaWaitFailure(primaryAsset, werr))
		}
	}

	return []uuid.UUID{res.Asset.ID}, nil
}

func fallbackVoiceoverText(spec *card.Spec, draftPrompt, suggestedVO string) string {
	if spec != nil {
		var facts []string
		for _, item := range spec.Specs {
			if v := strings.TrimSpace(item.Value); v != "" {
				if l := strings.TrimSpace(item.Label); l != "" {
					facts = append(facts, l+": "+v)
				} else {
					facts = append(facts, v)
				}
			}
		}
		facts = append(facts, spec.Highlights...)
		for _, e := range spec.Entries {
			if t := strings.TrimSpace(e.Text); t != "" {
				facts = append(facts, t)
			}
		}
		summary := strings.TrimSpace(spec.Subline)
		if summary == "" {
			summary = strings.TrimSpace(spec.QuoteText)
		}
		if s := provider.BuildFallbackVoiceoverScript(spec.Headline, spec.HeadlineAccent, summary, facts, spec.CTA); s != "" {
			return s
		}
	}
	src := strings.TrimSpace(suggestedVO)
	if src == "" {
		src = strings.TrimSpace(draftPrompt)
	}
	return provider.BuildFallbackVoiceoverScript("", "", src, nil, "")
}

func (m *autopilotMedia) resolveSocialCardModel(ctx context.Context, req autopilot.MediaAttachRequest, params map[string]any) string {
	switch req.Kind {
	case domain.MediaKindImage:
		return "zenit-card-v1"
	case domain.MediaKindVideo:
		rawModel := strings.TrimSpace(req.VideoModel)
		hasExplicitRoutes := false
		for _, r := range req.BrowserRoutes {
			if strings.TrimSpace(r) != "" {
				hasExplicitRoutes = true
				break
			}
		}
		wantBrowser := strings.EqualFold(rawModel, "zenit-browser-reel-v1") ||
			((rawModel == "" || strings.EqualFold(rawModel, "auto")) && hasExplicitRoutes)
		if wantBrowser {
			bAuth := m.resolveAutopilotBrowserAuthMode(ctx, req)
			bRoutes := m.resolveAutopilotBrowserRoutes(ctx, req, bAuth)
			if len(bRoutes) > 0 {
				if params != nil {
					params["allowFallbackToCardReel"] = true
					params["browserUrls"] = bRoutes
					params["browserAuthMode"] = bAuth
				}
				return "zenit-browser-reel-v1"
			}
		}
		if params != nil {
			delete(params, "browserUrls")
			delete(params, "browserAuthMode")
		}
		return "zenit-reel-v1"
	default:
		return ""
	}
}

func shouldRunSocialCardFallback(kind domain.MediaKind, prefProvider, genProvider string) bool {
	if kind != domain.MediaKindImage && kind != domain.MediaKindVideo {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(genProvider), brand.PillarMediaSocialCard) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(prefProvider)) {
	case "", brand.PillarMediaAuto, brand.PillarMediaAI:
		return true
	default:
		return false
	}
}

func (m *autopilotMedia) buildSocialCardFallbackInput(
	ctx context.Context,
	req autopilot.MediaAttachRequest,
	draftPrompt, aspect string,
	genIn media.GenerateInput,
	params map[string]any,
) media.GenerateInput {
	fbKind := req.Kind
	if fbKind != domain.MediaKindVideo {
		fbKind = domain.MediaKindImage
	}
	fbAspect := aspect
	if fbKind == domain.MediaKindVideo {
		fbAspect = "9:16"
	}
	fbReq := req
	fbReq.Kind = fbKind
	fbModel := m.resolveSocialCardModel(ctx, fbReq, params)
	fb := media.GenerateInput{
		Kind:        fbKind,
		Provider:    brand.PillarMediaSocialCard,
		Model:       fbModel,
		Prompt:      draftPrompt,
		AltText:     genIn.AltText,
		AspectRatio: fbAspect,
		Params:      params,
	}
	if fbKind == domain.MediaKindVideo {
		if genIn.AttachAudioAssetID != nil {
			id := *genIn.AttachAudioAssetID
			fb.AttachAudioAssetID = &id
			fb.MuxWithVideo = true
		}
		if strings.TrimSpace(genIn.VoiceoverScript) != "" {
			fb.VoiceoverScript = genIn.VoiceoverScript
		}
		if strings.TrimSpace(genIn.ReelAudioMode) != "" {
			fb.ReelAudioMode = genIn.ReelAudioMode
		}
	}
	if fb.Prompt == "" {
		fb.Prompt = genIn.Prompt
	}
	return fb
}

func (m *autopilotMedia) resolveAutopilotBrowserAuthMode(ctx context.Context, req autopilot.MediaAttachRequest) string {
	mode := strings.ToLower(strings.TrimSpace(req.BrowserAuthMode))
	switch mode {
	case "anonymous", "none":
		return "anonymous"
	case "authenticated", "synthetic_session", "login_api", "login_form", "cookie":
		return "authenticated"
	case "both":
		// Alternate between anonymous and authenticated based on recent runs so
		// both public website walkthroughs and logged-in panel reels appear.
		if m.st != nil {
			if runs, err := m.st.ListAutopilotRuns(ctx, 10); err == nil {
				completed := 0
				for _, r := range runs {
					if r.Status == domain.AutopilotRunCompleted {
						completed++
					}
				}
				if completed%2 == 1 {
					return "authenticated"
				}
			}
		}
		return "anonymous"
	default:
		return "auto"
	}
}

func (m *autopilotMedia) resolveAutopilotBrowserRoutes(ctx context.Context, req autopilot.MediaAttachRequest, authMode string) []string {
	var routes []string
	for _, r := range req.BrowserRoutes {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		lower := strings.ToLower(r)
		isProtected := strings.HasPrefix(lower, "/user") || strings.Contains(lower, "/user/") ||
			strings.HasPrefix(lower, "/dashboard") || strings.HasPrefix(lower, "/panel")
		if authMode == "anonymous" && isProtected {
			continue
		}
		if authMode == "authenticated" && !isProtected && len(req.BrowserRoutes) > 1 {
			continue
		}
		routes = append(routes, r)
	}
	if len(routes) == 0 {
		for _, r := range req.BrowserRoutes {
			if r = strings.TrimSpace(r); r != "" {
				routes = append(routes, r)
			}
		}
	}
	if len(routes) == 0 {
		switch {
		case authMode == "authenticated":
			routes = []string{"/user/dashboard", "/user/game-servers"}
		case strings.EqualFold(req.PillarID, "changelog") || strings.EqualFold(req.PreferredCardTemplate, "changelog"):
			routes = []string{"/changelog"}
		case strings.EqualFold(req.PillarID, "tarife") || strings.EqualFold(req.PreferredCardTemplate, "pricing"):
			routes = []string{"/flex", "/preise"}
		case strings.EqualFold(req.PillarID, "hardware") || strings.EqualFold(req.PreferredCardTemplate, "hardware"):
			routes = []string{"/hardware"}
		default:
			routes = []string{"/gameserver", "/flex"}
		}
	}
	// Enrich changelog pillar with the newest public changelog URL if available.
	if authMode != "authenticated" && m.st != nil &&
		(strings.EqualFold(req.PillarID, "changelog") || strings.EqualFold(req.PreferredCardTemplate, "changelog")) {
		if contexts, err := m.st.ListSourceContexts(ctx, true); err == nil {
			for _, sc := range contexts {
				for _, e := range sc.Entries {
					u := strings.TrimSpace(e.URL)
					if strings.Contains(strings.ToLower(u), "/changelog/") && strings.HasPrefix(strings.ToLower(u), "https://") {
						routes = []string{u}
						break
					}
				}
			}
		}
	}
	if len(routes) > 2 {
		routes = routes[:2]
	}
	return routes
}

type autopilotScheduler struct {
	st                  *store.Store
	pipe                *pipeline.Service
	rv                  *review.Service
	sched               *schedule.Service
	mediaPublicURLReady bool
}

func isBlockingStyleWarning(code string) bool {
	switch code {
	case brand.WarningStyleEmoji,
		brand.WarningStyleEmDash,
		brand.WarningStyleAllCapsLabel,
		brand.WarningStyleNumberFormat,
		brand.WarningForbiddenPhrase:
		return true
	default:
		return false
	}
}

func (s *autopilotScheduler) ApproveAndSchedule(ctx context.Context, draftID uuid.UUID, autoApprove, autoSchedule bool, actor string) error {
	if !autoApprove && !autoSchedule {
		return nil
	}
	if autoApprove {
		if s.st != nil && s.pipe != nil {
			d, err := s.st.GetDraft(ctx, draftID)
			if err != nil {
				return err
			}
			warnings := s.pipe.ValidateWithOptions(ctx, d, pipeline.ValidateOptions{
				MediaPublicURLReady: s.mediaPublicURLReady,
			})
			var blocked []string
			for _, w := range warnings {
				if isBlockingStyleWarning(w.Code) {
					blocked = append(blocked, w.Code)
				}
			}
			if len(blocked) > 0 {
				return fmt.Errorf("automatische Freigabe blockiert (Stilregel-Warnungen: %s)", strings.Join(blocked, ", "))
			}
		}
		if _, err := s.rv.Approve(ctx, draftID, actor, "Automatisch freigegeben vom Tages-Autopilot."); err != nil {
			return err
		}
	}
	if autoSchedule {
		if _, err := s.sched.Schedule(ctx, draftID, schedule.Request{UseNextSlot: true}, actor); err != nil {
			return err
		}
	}
	return nil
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

const (
	antigravityAdapterID    = "antigravity"
	antigravityProbeTimeout = 25 * time.Second
	antigravityReplyGrace   = 15 * time.Second
)

type antigravityQueue interface {
	WorkerAlive(ctx context.Context) (bool, error)
	SendCommand(ctx context.Context, cmd jobs.Command) error
	WaitReply(ctx context.Context, commandID string, timeout time.Duration) (jobs.Reply, error)
}

type antigravityStateReader interface {
	GetAdapterState(ctx context.Context, adapter string) (*domain.AdapterState, error)
}

// workerAntigravityRunner bridges Antigravity CLI image operations from the
// app role to the worker over Redis when a worker is alive, falling back to a
// local agy CLI runner otherwise.
type workerAntigravityRunner struct {
	queue   antigravityQueue
	states  antigravityStateReader
	envFunc func(ctx context.Context, adapterID string) (map[string]string, error)
	local   provider.AntigravityRunner
}

func newWorkerAntigravityRunner(
	queue antigravityQueue,
	states antigravityStateReader,
	envFunc func(ctx context.Context, adapterID string) (map[string]string, error),
	dataDir string,
) *workerAntigravityRunner {
	return &workerAntigravityRunner{
		queue:   queue,
		states:  states,
		envFunc: envFunc,
		local:   provider.NewLocalAntigravityRunner(dataDir),
	}
}

func (r *workerAntigravityRunner) workerAlive(ctx context.Context) bool {
	if r.queue == nil {
		return false
	}
	alive, err := r.queue.WorkerAlive(ctx)
	return err == nil && alive
}

func (r *workerAntigravityRunner) loadEnv(ctx context.Context) map[string]string {
	if r.envFunc == nil {
		return nil
	}
	env, err := r.envFunc(ctx, antigravityAdapterID)
	if err != nil || len(env) == 0 {
		return nil
	}
	return env
}

func (r *workerAntigravityRunner) localStatus(ctx context.Context) provider.AntigravityStatus {
	if r.local == nil {
		return provider.AntigravityStatus{Message: "Antigravity CLI (agy) ist nicht verfügbar."}
	}
	return r.local.Status(ctx)
}

func (r *workerAntigravityRunner) Status(ctx context.Context) provider.AntigravityStatus {
	if r.states != nil {
		if st, err := r.states.GetAdapterState(ctx, antigravityAdapterID); err == nil && st != nil {
			switch st.Health {
			case domain.HealthUp:
				return provider.AntigravityStatus{
					Installed:     true,
					Authenticated: true,
					Version:       st.InstalledVersion,
					Message:       "Antigravity CLI (agy) auf Worker bereit",
				}
			case domain.HealthPaused:
				return provider.AntigravityStatus{
					Installed:     true,
					Authenticated: true,
					Version:       st.InstalledVersion,
					Message:       "Antigravity CLI pausiert (Limit)",
				}
			case domain.HealthNotLoggedIn:
				return provider.AntigravityStatus{
					Installed:     true,
					Authenticated: false,
					Version:       st.InstalledVersion,
					Message:       "Antigravity CLI (agy) ist installiert, aber nicht angemeldet (/llm).",
				}
			case domain.HealthNotInstalled:
				if r.local != nil {
					if ls := r.local.Status(ctx); ls.Installed {
						return ls
					}
				}
				return provider.AntigravityStatus{
					Installed:     false,
					Authenticated: false,
					Message:       "Antigravity CLI (agy) ist nicht installiert (/llm).",
				}
			default:
				if r.local != nil {
					if ls := r.local.Status(ctx); ls.Installed {
						return ls
					}
				}
				msg := strings.TrimSpace(st.LastProbeMessage)
				if msg == "" {
					msg = fmt.Sprintf("Antigravity CLI (agy) ist nicht bereit (%s).", st.Health)
				}
				return provider.AntigravityStatus{
					Installed:     st.InstalledVersion != "",
					Authenticated: false,
					Version:       st.InstalledVersion,
					Message:       msg,
				}
			}
		}
	}
	return r.localStatus(ctx)
}

func (r *workerAntigravityRunner) Probe(ctx context.Context) (provider.AntigravityProbeResult, error) {
	if !r.workerAlive(ctx) {
		if r.local == nil {
			return provider.AntigravityProbeResult{
				OK:       false,
				AuthMode: "cli",
				Message:  "Antigravity CLI (agy) ist nicht verfügbar.",
			}, provider.ErrNotConfigured
		}
		return r.local.Probe(ctx)
	}

	cmdID := uuid.NewString()
	cmd := jobs.Command{
		ID:      cmdID,
		Type:    jobs.CmdProbe,
		Adapter: antigravityAdapterID,
		Env:     r.loadEnv(ctx),
		SentAt:  time.Now().UTC(),
	}
	if err := r.queue.SendCommand(ctx, cmd); err != nil {
		return provider.AntigravityProbeResult{
			OK:       false,
			AuthMode: "cli",
			Message:  err.Error(),
		}, fmt.Errorf("antigravity probe command: %w", err)
	}
	reply, err := r.queue.WaitReply(ctx, cmdID, antigravityProbeTimeout)
	if err != nil {
		return provider.AntigravityProbeResult{
			OK:       false,
			AuthMode: "cli",
			Message:  err.Error(),
		}, fmt.Errorf("antigravity probe reply: %w", err)
	}
	if reply.State != nil && reply.State.Health == domain.HealthUp {
		return provider.AntigravityProbeResult{
			OK:       true,
			AuthMode: "cli",
			Version:  reply.State.Version,
			Models:   slices.Clone(provider.AntigravityModels),
			Message:  "Antigravity CLI (agy) bereit",
		}, nil
	}

	sentinel := provider.ErrNotConfigured
	version := ""
	msg := ""
	if reply.State != nil {
		version = reply.State.Version
		if reply.State.Health == domain.HealthPaused {
			sentinel = provider.ErrRateLimited
		}
		msg = strings.TrimSpace(reply.State.Message)
		if msg == "" {
			msg = strings.TrimSpace(reply.State.Reason)
		}
	}
	if msg == "" {
		msg = strings.TrimSpace(reply.Error)
	}
	if msg == "" {
		msg = "Antigravity CLI (agy) auf Worker nicht bereit."
	}
	return provider.AntigravityProbeResult{
		OK:       false,
		AuthMode: "cli",
		Version:  version,
		Message:  msg,
	}, fmt.Errorf("%w: %s", sentinel, msg)
}

func (r *workerAntigravityRunner) GenerateImage(ctx context.Context, req provider.AntigravityImageRequest) (provider.AntigravityImageResult, error) {
	if !r.workerAlive(ctx) {
		if r.local == nil {
			return provider.AntigravityImageResult{}, provider.ErrNotConfigured
		}
		return r.local.GenerateImage(ctx, req)
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = provider.DefaultAntigravityTimeout
	}
	timeoutSecs := int(timeout / time.Second)
	if timeout%time.Second != 0 {
		timeoutSecs++
	}
	cmdID := uuid.NewString()
	cmd := jobs.Command{
		ID:      cmdID,
		Type:    jobs.CmdMediaImage,
		Adapter: antigravityAdapterID,
		Env:     r.loadEnv(ctx),
		SentAt:  time.Now().UTC(),
		MediaImage: &jobs.MediaImageCommand{
			Prompt:         req.Prompt,
			NegativePrompt: req.NegativePrompt,
			Model:          req.Model,
			AspectRatio:    req.AspectRatio,
			Width:          req.Width,
			Height:         req.Height,
			SourceImage:    req.SourceImage,
			SourceMIME:     req.SourceMIME,
			TimeoutSeconds: timeoutSecs,
		},
	}
	if err := r.queue.SendCommand(ctx, cmd); err != nil {
		return provider.AntigravityImageResult{}, fmt.Errorf("antigravity image command: %w", err)
	}
	reply, err := r.queue.WaitReply(ctx, cmdID, timeout+antigravityReplyGrace)
	if err != nil {
		return provider.AntigravityImageResult{}, fmt.Errorf("antigravity image reply: %w", err)
	}
	if !reply.OK {
		kind := ""
		if reply.MediaImage != nil {
			kind = reply.MediaImage.ErrorKind
		}
		return provider.AntigravityImageResult{}, antigravityErrorForKind(kind, reply.Error)
	}
	if reply.MediaImage == nil {
		return provider.AntigravityImageResult{}, fmt.Errorf("%w: worker returned empty media image reply", provider.ErrInvalidResponse)
	}
	m := reply.MediaImage
	return provider.AntigravityImageResult{
		Data:     m.Data,
		MIMEType: m.MIMEType,
		Width:    m.Width,
		Height:   m.Height,
		Model:    m.Model,
		CostHint: m.CostHint,
	}, nil
}

func antigravityErrorForKind(kind, msg string) error {
	msg = strings.TrimSpace(msg)
	if msg == "" {
		msg = "antigravity worker image generation failed"
	}
	switch strings.TrimSpace(kind) {
	case "rate_limited":
		return fmt.Errorf("%w: %s", provider.ErrRateLimited, msg)
	case "too_large":
		return fmt.Errorf("%w: %s", provider.ErrMediaTooLarge, msg)
	case "not_installed", "not_logged_in":
		return fmt.Errorf("%w: %s", provider.ErrNotConfigured, msg)
	case "invalid_response":
		return fmt.Errorf("%w: %s", provider.ErrInvalidResponse, msg)
	default:
		return fmt.Errorf("antigravity: %s", msg)
	}
}

const mediaPublicURLTTL = 15 * time.Minute

// buildSignedMediaPublicURL returns a short-lived signed HTTPS URL for the
// public media endpoint (/api/media/public/{id}). It returns "" when the
// keyring is nil, the asset ID is empty or not a valid non-nil UUID, the base
// URL is not a valid https:// URL, or the MIME type is not image/* or video/*.
func buildSignedMediaPublicURL(publicBase string, kr *crypto.Keyring, assetID, mimeType string, now time.Time) string {
	base := strings.TrimRight(strings.TrimSpace(publicBase), "/")
	if kr == nil || base == "" || !strings.HasPrefix(strings.ToLower(base), "https://") {
		return ""
	}
	u, err := url.Parse(base)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		return ""
	}
	id, err := uuid.Parse(strings.TrimSpace(assetID))
	if err != nil || id == uuid.Nil {
		return ""
	}
	mime := strings.ToLower(strings.TrimSpace(mimeType))
	if semi := strings.IndexByte(mime, ';'); semi >= 0 {
		mime = strings.TrimSpace(mime[:semi])
	}
	if !strings.HasPrefix(mime, "image/") && !strings.HasPrefix(mime, "video/") {
		return ""
	}
	format := "orig"
	if mime == "image/png" || mime == "image/gif" || mime == "image/webp" {
		format = "jpeg"
	}
	canonicalID := id.String()
	exp := now.Add(mediaPublicURLTTL)
	sig := kr.SignMediaToken(canonicalID, format, exp)
	if sig == "" {
		return ""
	}
	return fmt.Sprintf("%s/api/media/public/%s?exp=%d&sig=%s&fmt=%s",
		base, url.PathEscape(canonicalID), exp.Unix(), url.QueryEscape(sig), url.QueryEscape(format))
}

const mediaStuckJobAge = 15 * time.Minute

// housekeeping removes expired sessions, LLM call logs and audit entries older
// than their configured retention, recovers stuck media jobs and cleans up
// expired media assets, once at start and then every interval (1h).
func housekeeping(ctx context.Context, st *store.Store, a *auth.Service, cfg *settings.Service, mediaSvc *media.Service, every time.Duration, log interface {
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
		if mediaSvc != nil {
			recoverCtx, recoverCancel := context.WithTimeout(ctx, 30*time.Second)
			if n, err := mediaSvc.RecoverStuckJobs(recoverCtx, mediaStuckJobAge); err != nil && ctx.Err() == nil {
				log.Warn("recover stuck media jobs", "err", err)
			} else if n > 0 {
				log.Info("recovered stuck media jobs", "count", n)
			}
			recoverCancel()
			if n, err := mediaSvc.CleanupExpired(ctx, time.Now()); err != nil && ctx.Err() == nil {
				log.Warn("cleanup expired media", "err", err)
			} else if n > 0 {
				log.Info("expired media removed", "count", n)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
