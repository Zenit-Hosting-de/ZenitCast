package web

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcpclient"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
)

// mediaSecretStore abstracts encrypted API key storage for native media
// providers such as Google Gemini (implemented by *Vault).
type mediaSecretStore interface {
	PutMediaAPIKey(ctx context.Context, providerID, apiKey string) error
	MediaAPIKey(ctx context.Context, providerID string) (string, error)
	DeleteMediaAPIKey(ctx context.Context, providerID string) error
	MediaProvidersWithAPIKey(ctx context.Context) (map[string]bool, error)
}

// GeminiProviderView is the secret-free public representation of the official
// Google Gemini media provider (Imagen 4 + Veo 3.1 / Veo 3.1 Fast).
type GeminiProviderView struct {
	ID                   string             `json:"id"`
	Name                 string             `json:"name"`
	Enabled              bool               `json:"enabled"`
	BaseURL              string             `json:"baseUrl"`
	ImageModel           string             `json:"imageModel"`
	VideoModel           string             `json:"videoModel"`
	FastVideoModel       string             `json:"fastVideoModel"`
	UseFastVideo         bool               `json:"useFastVideo"`
	VideoDurationSeconds int                `json:"videoDurationSeconds"`
	VideoResolution      string             `json:"videoResolution"`
	PollIntervalSeconds  int                `json:"pollIntervalSeconds"`
	TimeoutSeconds       int                `json:"timeoutSeconds"`
	HasAPIKey            bool               `json:"hasApiKey"`
	APIKeySource         string             `json:"apiKeySource"` // "vault" | "env" | "none"
	Capabilities         []media.Capability `json:"capabilities"`
	AvailableImageModels []string           `json:"availableImageModels"`
	AvailableVideoModels []string           `json:"availableVideoModels"`
}

// MediaProviderSummary summarizes any configured media provider (native Gemini
// or MCP server) for priority ordering and budget UI screens.
type MediaProviderSummary struct {
	ID           string             `json:"id"`
	Name         string             `json:"name"`
	Kind         string             `json:"kind"` // "gemini" | "mcp"
	Preset       string             `json:"preset,omitempty"`
	Enabled      bool               `json:"enabled"`
	Capabilities []media.Capability `json:"capabilities"`
	HasAPIKey    bool               `json:"hasApiKey"`
	APIKeySource string             `json:"apiKeySource,omitempty"`
}

// MediaSettingsView is returned by GET /api/media/settings.
type MediaSettingsView struct {
	Gemini    GeminiProviderView           `json:"gemini"`
	Routing   settings.MediaRoutingConfig  `json:"routing"`
	Providers []MediaProviderSummary       `json:"providers"`
	Budgets   []media.ProviderBudgetStatus `json:"budgets"`
}

// GeminiProviderPatch is the payload for PATCH /api/media/providers/gemini.
type GeminiProviderPatch struct {
	Enabled              *bool   `json:"enabled"`
	BaseURL              *string `json:"baseUrl"`
	ImageModel           *string `json:"imageModel"`
	VideoModel           *string `json:"videoModel"`
	FastVideoModel       *string `json:"fastVideoModel"`
	UseFastVideo         *bool   `json:"useFastVideo"`
	VideoDurationSeconds *int    `json:"videoDurationSeconds"`
	VideoResolution      *string `json:"videoResolution"`
	PollIntervalSeconds  *int    `json:"pollIntervalSeconds"`
	TimeoutSeconds       *int    `json:"timeoutSeconds"`
	APIKey               *string `json:"apiKey"`
	ClearAPIKey          bool    `json:"clearApiKey"`
	HasAPIKey            *bool   `json:"hasApiKey"` // ignored
}

// GeminiTestInput is the optional payload for POST /api/media/providers/gemini/test.
type GeminiTestInput struct {
	BaseURL        string `json:"baseUrl"`
	ImageModel     string `json:"imageModel"`
	VideoModel     string `json:"videoModel"`
	FastVideoModel string `json:"fastVideoModel"`
	UseFastVideo   *bool  `json:"useFastVideo"`
	APIKey         string `json:"apiKey"`
}

// MediaRoutingInput is the payload for PUT /api/media/routing.
type MediaRoutingInput struct {
	Image           []string `json:"image"`
	Video           []string `json:"video"`
	Audio           []string `json:"audio"`
	FallbackOnError *bool    `json:"fallbackOnError"`
}

func (s *Server) resolveGeminiAPIKey(ctx context.Context) (string, error) {
	if s.mediaSecrets != nil {
		k, err := s.mediaSecrets.MediaAPIKey(ctx, media.ProviderIDGemini)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(k) != "" {
			return strings.TrimSpace(k), nil
		}
	}
	return strings.TrimSpace(s.opts.GeminiAPIKey), nil
}

func (s *Server) geminiAPIKeyState(ctx context.Context) (bool, string, error) {
	if s.mediaSecrets != nil {
		keys, err := s.mediaSecrets.MediaProvidersWithAPIKey(ctx)
		if err != nil {
			return false, "none", err
		}
		if keys[media.ProviderIDGemini] {
			return true, "vault", nil
		}
	}
	if strings.TrimSpace(s.opts.GeminiAPIKey) != "" {
		return true, "env", nil
	}
	return false, "none", nil
}

func toGeminiProviderView(cfg media.GeminiConfig, hasKey bool, source string) GeminiProviderView {
	c := cfg.WithDefaults()
	return GeminiProviderView{
		ID:                   media.ProviderIDGemini,
		Name:                 media.DefaultGeminiName,
		Enabled:              c.Enabled,
		BaseURL:              c.BaseURL,
		ImageModel:           c.ImageModel,
		VideoModel:           c.VideoModel,
		FastVideoModel:       c.FastVideoModel,
		UseFastVideo:         c.UseFastVideo,
		VideoDurationSeconds: c.VideoDurationSeconds,
		VideoResolution:      c.VideoResolution,
		PollIntervalSeconds:  c.PollIntervalSeconds,
		TimeoutSeconds:       c.TimeoutSeconds,
		HasAPIKey:            hasKey,
		APIKeySource:         source,
		Capabilities:         []media.Capability{media.CapabilityImage, media.CapabilityVideo},
		AvailableImageModels: media.AvailableGeminiImageModels(),
		AvailableVideoModels: media.AvailableGeminiVideoModels(),
	}
}

func knownMediaProviderIDs(cfg settings.MediaConfig) []string {
	ids := []string{media.ProviderIDGemini}
	for _, srv := range cfg.Servers {
		ids = append(ids, srv.ID)
	}
	return ids
}

// GET /api/media/settings
func (s *Server) getMediaSettings(w http.ResponseWriter, r *http.Request) {
	cfg, _, err := s.mcpCfg.LoadMedia(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	hasGeminiKey, geminiKeySrc, err := s.geminiAPIKeyState(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	mcpKeys := map[string]bool{}
	if s.mcpSecrets != nil {
		mcpKeys, err = s.mcpSecrets.MCPServersWithAPIKey(r.Context())
		if err != nil {
			s.fail(w, r, err)
			return
		}
	}

	geminiView := toGeminiProviderView(cfg.Gemini, hasGeminiKey, geminiKeySrc)
	providers := make([]MediaProviderSummary, 0, 1+len(cfg.Servers))
	providers = append(providers, MediaProviderSummary{
		ID:           geminiView.ID,
		Name:         geminiView.Name,
		Kind:         "gemini",
		Preset:       media.ProviderIDGemini,
		Enabled:      geminiView.Enabled,
		Capabilities: geminiView.Capabilities,
		HasAPIKey:    hasGeminiKey,
		APIKeySource: geminiKeySrc,
	})
	for _, srv := range cfg.Servers {
		caps := srv.Capabilities
		if caps == nil {
			caps = []media.Capability{}
		}
		keySrc := "none"
		if mcpKeys[srv.ID] {
			keySrc = "vault"
		}
		providers = append(providers, MediaProviderSummary{
			ID:           srv.ID,
			Name:         srv.Name,
			Kind:         "mcp",
			Preset:       srv.Preset,
			Enabled:      srv.Enabled,
			Capabilities: caps,
			HasAPIKey:    mcpKeys[srv.ID],
			APIKeySource: keySrc,
		})
	}

	budgets := []media.ProviderBudgetStatus{}
	if s.budgetGuard != nil {
		budgets, err = s.budgetGuard.AllStatuses(r.Context(), knownMediaProviderIDs(cfg), "")
		if err != nil {
			s.fail(w, r, err)
			return
		}
	}

	writeJSON(w, http.StatusOK, MediaSettingsView{
		Gemini:    geminiView,
		Routing:   cfg.Routing.WithDefaults(),
		Providers: providers,
		Budgets:   budgets,
	})
}

// PATCH /api/media/providers/gemini
func (s *Server) patchGeminiProvider(w http.ResponseWriter, r *http.Request) {
	var in GeminiProviderPatch
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}

	cfg, version, err := s.mcpCfg.LoadMedia(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}

	g := cfg.Gemini.WithDefaults()
	if in.Enabled != nil {
		g.Enabled = *in.Enabled
	}
	if in.BaseURL != nil {
		g.BaseURL = strings.TrimRight(strings.TrimSpace(*in.BaseURL), "/")
		if g.BaseURL == "" {
			g.BaseURL = media.DefaultGeminiBaseURL
		}
	}
	if in.ImageModel != nil {
		g.ImageModel = strings.TrimSpace(*in.ImageModel)
	}
	if in.VideoModel != nil {
		g.VideoModel = strings.TrimSpace(*in.VideoModel)
	}
	if in.FastVideoModel != nil {
		g.FastVideoModel = strings.TrimSpace(*in.FastVideoModel)
	}
	if in.UseFastVideo != nil {
		g.UseFastVideo = *in.UseFastVideo
	}
	if in.VideoDurationSeconds != nil {
		g.VideoDurationSeconds = *in.VideoDurationSeconds
	}
	if in.VideoResolution != nil {
		g.VideoResolution = strings.TrimSpace(*in.VideoResolution)
	}
	if in.PollIntervalSeconds != nil {
		g.PollIntervalSeconds = *in.PollIntervalSeconds
	}
	if in.TimeoutSeconds != nil {
		g.TimeoutSeconds = *in.TimeoutSeconds
	}

	var trimmedKeyPtr *string
	if in.APIKey != nil {
		if *in.APIKey != "" && strings.TrimSpace(*in.APIKey) == "" {
			s.fail(w, r, invalid("apiKey", "Der Gemini API-Schlüssel darf nicht nur aus Leerzeichen bestehen."))
			return
		}
		if k := strings.TrimSpace(*in.APIKey); k != "" {
			trimmedKeyPtr = &k
		}
	}
	if in.ClearAPIKey && trimmedKeyPtr != nil {
		s.fail(w, r, invalid("apiKey", "apiKey und clearApiKey können nicht gleichzeitig gesetzt werden."))
		return
	}
	if err := validateGeminiProviderInput(g, trimmedKeyPtr); err != nil {
		s.fail(w, r, err)
		return
	}

	wantsSecretWrite := in.ClearAPIKey || trimmedKeyPtr != nil
	if wantsSecretWrite && s.mediaSecrets == nil {
		s.fail(w, r, errUnavailable)
		return
	}

	cfg.Gemini = g
	if err := s.mcpCfg.SaveMedia(r.Context(), cfg, version, auth.Actor(r.Context()), "Google Gemini Provider aktualisiert"); err != nil {
		s.fail(w, r, err)
		return
	}
	s.syncMediaRegistry(cfg)

	secretChanged := false
	if wantsSecretWrite {
		if in.ClearAPIKey {
			if err := s.mediaSecrets.DeleteMediaAPIKey(r.Context(), media.ProviderIDGemini); err != nil {
				s.fail(w, r, err)
				return
			}
			secretChanged = true
		} else if trimmedKeyPtr != nil {
			if err := s.mediaSecrets.PutMediaAPIKey(r.Context(), media.ProviderIDGemini, *trimmedKeyPtr); err != nil {
				s.fail(w, r, err)
				return
			}
			secretChanged = true
		}
		s.syncMediaRegistry(cfg)
	}
	hasKey, keySrc, err := s.geminiAPIKeyState(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionMediaProviderUpdate, audit.TargetMediaProvider, media.ProviderIDGemini,
		map[string]any{
			"enabled":       g.Enabled,
			"baseUrl":       g.BaseURL,
			"imageModel":    g.ImageModel,
			"videoModel":    g.VideoModel,
			"useFastVideo":  g.UseFastVideo,
			"secretChanged": secretChanged,
			"apiKeySource":  keySrc,
		})
	writeJSON(w, http.StatusOK, toGeminiProviderView(g, hasKey, keySrc))
}

// POST /api/media/providers/gemini/test
func (s *Server) testGeminiProvider(w http.ResponseWriter, r *http.Request) {
	var in GeminiTestInput
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}

	cfg, _, err := s.mcpCfg.LoadMedia(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	savedBaseURL := cfg.Gemini.WithDefaults().BaseURL
	g := cfg.Gemini.WithDefaults()
	baseURLOverridden := false
	if strings.TrimSpace(in.BaseURL) != "" {
		g.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
		baseURLOverridden = true
	}
	if strings.TrimSpace(in.ImageModel) != "" {
		g.ImageModel = strings.TrimSpace(in.ImageModel)
	}
	if strings.TrimSpace(in.VideoModel) != "" {
		g.VideoModel = strings.TrimSpace(in.VideoModel)
	}
	if strings.TrimSpace(in.FastVideoModel) != "" {
		g.FastVideoModel = strings.TrimSpace(in.FastVideoModel)
	}
	if in.UseFastVideo != nil {
		g.UseFastVideo = *in.UseFastVideo
	}

	if in.APIKey != "" && strings.TrimSpace(in.APIKey) == "" {
		s.fail(w, r, invalid("apiKey", "Der Gemini API-Schlüssel darf nicht nur aus Leerzeichen bestehen."))
		return
	}
	var keyPtr *string
	if strings.TrimSpace(in.APIKey) != "" {
		k := strings.TrimSpace(in.APIKey)
		keyPtr = &k
	}
	if err := validateGeminiProviderInput(g, keyPtr); err != nil {
		s.fail(w, r, err)
		return
	}
	// Never send the stored write-only Vault/Env API key to an unsaved third-party
	// origin: changing the origin for a pre-save connection test requires an
	// explicit apiKey override or saving the baseUrl first.
	if baseURLOverridden && keyPtr == nil && !sameOriginURLStrings(g.BaseURL, savedBaseURL) {
		s.fail(w, r, invalid("baseUrl", "Bei einer geänderten Basis-URL muss für den Verbindungstest ein API-Schlüssel angegeben oder die URL zuerst gespeichert werden."))
		return
	}

	resolver := s.resolveGeminiAPIKey
	if keyPtr != nil {
		override := *keyPtr
		resolver = func(context.Context) (string, error) { return override, nil }
	}

	provider := media.NewGeminiProvider(media.GeminiProviderOptions{
		Config:         g,
		Store:          s.assetStore,
		ResolveAPIKey:  resolver,
		HTTPClient:     s.opts.GeminiHTTPClient,
		AllowLocalhost: s.opts.AllowLocalhostMCP,
		BlockPrivate:   s.opts.BlockPrivateMedia,
		MaxDownload:    cfg.AssetStorage.MaxAssetBytes,
	})
	res := provider.TestConnection(r.Context())
	if res.Tools == nil {
		res.Tools = []mcpclient.Tool{}
	}
	if keyPtr != nil && res.Error != "" {
		res.Error = mcpclient.RedactSecrets(res.Error, *keyPtr)
	}

	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionMediaProviderTest, audit.TargetMediaProvider, media.ProviderIDGemini,
		map[string]any{"ok": res.OK, "latencyMs": res.LatencyMs, "toolCount": len(res.Tools)})
	writeJSON(w, http.StatusOK, res)
}

// PUT /api/media/routing
func (s *Server) putMediaRouting(w http.ResponseWriter, r *http.Request) {
	var in MediaRoutingInput
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	routingFields := []struct {
		name string
		list []string
	}{
		{"image", in.Image},
		{"video", in.Video},
		{"audio", in.Audio},
	}
	for _, rf := range routingFields {
		if len(rf.list) > 64 {
			s.fail(w, r, invalid(rf.name, "Die Prioritätsliste darf höchstens 64 Einträge enthalten."))
			return
		}
		seen := map[string]bool{}
		for i, id := range rf.list {
			id = strings.TrimSpace(id)
			if !mcpIDRe.MatchString(id) {
				s.fail(w, r, invalid(fmt.Sprintf("%s.%d", rf.name, i), "Ungültige Provider-ID in der Prioritätsliste."))
				return
			}
			if seen[id] {
				s.fail(w, r, invalid(fmt.Sprintf("%s.%d", rf.name, i), fmt.Sprintf("Doppelte Provider-ID „%s“ in der Prioritätsliste.", id)))
				return
			}
			seen[id] = true
		}
	}

	cfg, version, err := s.mcpCfg.LoadMedia(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	routing := settings.MediaRoutingConfig{
		Image:           in.Image,
		Video:           in.Video,
		Audio:           in.Audio,
		FallbackOnError: in.FallbackOnError,
	}.WithDefaults()
	cfg.Routing = routing

	if err := s.mcpCfg.SaveMedia(r.Context(), cfg, version, auth.Actor(r.Context()), "Media-Fallback-Prioritäten aktualisiert"); err != nil {
		s.fail(w, r, err)
		return
	}
	s.syncMediaRegistry(cfg)
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionMediaRoutingUpdate, audit.TargetMediaProvider, "routing",
		map[string]any{"image": routing.Image, "video": routing.Video, "audio": routing.Audio, "fallbackOnError": routing.FallbackEnabled()})
	writeJSON(w, http.StatusOK, routing)
}

// GET /api/media/budgets
func (s *Server) listMediaBudgets(w http.ResponseWriter, r *http.Request) {
	if s.budgetGuard == nil {
		writeJSON(w, http.StatusOK, []media.ProviderBudgetStatus{})
		return
	}
	month := strings.TrimSpace(r.URL.Query().Get("month"))
	if month != "" {
		if _, err := time.Parse(media.BudgetMonthLayout, month); err != nil {
			s.fail(w, r, invalid("month", "Gib den Monat im Format YYYY-MM an."))
			return
		}
	}
	cfg, _, err := s.mcpCfg.LoadMedia(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	statuses, err := s.budgetGuard.AllStatuses(r.Context(), knownMediaProviderIDs(cfg), month)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, statuses)
}

// PUT /api/media/budgets/{providerId}
func (s *Server) putMediaBudget(w http.ResponseWriter, r *http.Request) {
	providerID := strings.TrimSpace(r.PathValue("providerId"))
	if !mcpIDRe.MatchString(providerID) {
		s.fail(w, r, invalid("providerId", "Ungültige Provider-ID."))
		return
	}
	var in media.ProviderBudgetConfig
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	if math.IsNaN(in.MonthlyCostLimitUSD) || math.IsInf(in.MonthlyCostLimitUSD, 0) || in.MonthlyCostLimitUSD < 0 || in.MonthlyCostLimitUSD > 1_000_000 {
		s.fail(w, r, invalid("monthlyCostLimitUsd", "Das monatliche Kostenlimit muss zwischen 0 und 1000000 USD liegen."))
		return
	}
	if in.MonthlyAssetLimit < 0 || in.MonthlyAssetLimit > 1_000_000 {
		s.fail(w, r, invalid("monthlyAssetLimit", "Das monatliche Asset-Limit muss zwischen 0 und 1000000 liegen."))
		return
	}
	if in.WarnThresholdPct != 0 && (in.WarnThresholdPct < 1 || in.WarnThresholdPct > 99) {
		s.fail(w, r, invalid("warnThresholdPct", "Die Warnschwelle muss zwischen 1 und 99 Prozent liegen."))
		return
	}
	for k, v := range in.CostPerAssetUSD {
		if !media.ValidCapability(media.Capability(k)) {
			s.fail(w, r, invalid("costPerAssetUsd."+k, "Erlaubte Schlüssel für costPerAssetUsd: image, video, audio."))
			return
		}
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 10_000 {
			s.fail(w, r, invalid("costPerAssetUsd."+k, "Die Kosten pro Asset müssen zwischen 0 und 10000 USD liegen."))
			return
		}
	}

	cfg, version, err := s.mcpCfg.LoadMedia(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if providerID != media.ProviderIDGemini {
		_, isMCP := cfg.Server(providerID)
		_, hasExisting := cfg.Budgets[providerID]
		if !isMCP && !hasExisting {
			s.fail(w, r, errNotFound)
			return
		}
	}
	if cfg.Budgets == nil {
		cfg.Budgets = map[string]settings.ProviderBudgetConfig{}
	}
	if _, exists := cfg.Budgets[providerID]; !exists && len(cfg.Budgets) >= 64 {
		s.fail(w, r, invalid("providerId", "Es dürfen höchstens 64 Provider-Budgets konfiguriert werden."))
		return
	}
	cfg.Budgets[providerID] = in
	if err := s.mcpCfg.SaveMedia(r.Context(), cfg, version, auth.Actor(r.Context()), "Media-Budget aktualisiert: "+providerID); err != nil {
		s.fail(w, r, err)
		return
	}
	s.syncMediaRegistry(cfg)
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionMediaBudgetUpdate, audit.TargetMediaProvider, providerID,
		map[string]any{
			"monthlyCostLimitUsd": in.MonthlyCostLimitUSD,
			"monthlyAssetLimit":   in.MonthlyAssetLimit,
			"warnThresholdPct":    in.EffectiveWarnThreshold(),
			"hardStop":            in.EffectiveHardStop(),
		})

	status := media.ProviderBudgetStatus{ProviderID: providerID, AssetsByKind: map[media.Capability]int{}}
	if s.budgetGuard != nil {
		status, err = s.budgetGuard.Status(r.Context(), providerID, "")
		if err != nil {
			s.fail(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, status)
}

// POST /api/media/budgets/{providerId}/reset
func (s *Server) resetMediaBudget(w http.ResponseWriter, r *http.Request) {
	providerID := strings.TrimSpace(r.PathValue("providerId"))
	if !mcpIDRe.MatchString(providerID) {
		s.fail(w, r, invalid("providerId", "Ungültige Provider-ID."))
		return
	}
	if s.budgetGuard == nil {
		s.fail(w, r, errUnavailable)
		return
	}
	var in struct {
		Month string `json:"month"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	month := strings.TrimSpace(in.Month)
	if month != "" {
		if _, err := time.Parse(media.BudgetMonthLayout, month); err != nil {
			s.fail(w, r, invalid("month", "Gib den Monat im Format YYYY-MM an."))
			return
		}
	}
	status, err := s.budgetGuard.ResetMonth(r.Context(), providerID, month)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionMediaBudgetReset, audit.TargetMediaProvider, providerID,
		map[string]any{"month": status.Month})
	writeJSON(w, http.StatusOK, status)
}

func validateGeminiProviderInput(g media.GeminiConfig, apiKey *string) error {
	if g.BaseURL != "" {
		if len(g.BaseURL) > 2048 {
			return invalid("baseUrl", "Die Basis-URL darf höchstens 2048 Zeichen lang sein.")
		}
		u, err := url.Parse(g.BaseURL)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return invalid("baseUrl", "Gib eine gültige http(s)-Basis-URL für die Gemini API an.")
		}
		if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return invalid("baseUrl", "Die Gemini-Basis-URL darf keine Zugangsdaten, Query-Parameter oder Fragmente enthalten.")
		}
	}
	if g.ImageModel != "" && !media.ValidateGeminiModel(g.ImageModel) {
		return invalid("imageModel", "Ungültiger Gemini Imagen-Modellname.")
	}
	if g.VideoModel != "" && !media.ValidateGeminiModel(g.VideoModel) {
		return invalid("videoModel", "Ungültiger Gemini Veo-Modellname.")
	}
	if g.FastVideoModel != "" && !media.ValidateGeminiModel(g.FastVideoModel) {
		return invalid("fastVideoModel", "Ungültiger Gemini Veo-Fast-Modellname.")
	}
	if g.VideoDurationSeconds != 0 && (g.VideoDurationSeconds < 4 || g.VideoDurationSeconds > 8) {
		return invalid("videoDurationSeconds", "Die Veo-Videodauer muss zwischen 4 und 8 Sekunden liegen.")
	}
	if g.VideoResolution != "" && g.VideoResolution != "720p" && g.VideoResolution != "1080p" {
		return invalid("videoResolution", "Erlaubte Auflösungen sind 720p oder 1080p.")
	}
	if g.PollIntervalSeconds < 0 || g.PollIntervalSeconds > 60 {
		return invalid("pollIntervalSeconds", "Das Polling-Intervall muss zwischen 0 und 60 Sekunden liegen.")
	}
	if g.TimeoutSeconds < 0 || g.TimeoutSeconds > 1800 {
		return invalid("timeoutSeconds", "Das Timeout muss zwischen 0 und 1800 Sekunden liegen.")
	}
	if apiKey != nil && strings.ContainsAny(*apiKey, " \t\r\n\x00") {
		return invalid("apiKey", "Der Gemini API-Schlüssel darf keine Leer- oder Steuerzeichen enthalten.")
	}
	return nil
}

func sameOriginURLStrings(rawA, rawB string) bool {
	a, errA := url.Parse(strings.TrimSpace(rawA))
	b, errB := url.Parse(strings.TrimSpace(rawB))
	if errA != nil || errB != nil || a.Hostname() == "" || b.Hostname() == "" {
		return false
	}
	portOf := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		switch strings.ToLower(u.Scheme) {
		case "https":
			return "443"
		case "http":
			return "80"
		default:
			return ""
		}
	}
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		portOf(a) == portOf(b)
}
