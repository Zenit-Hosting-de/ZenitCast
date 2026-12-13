package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/audit"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcpclient"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/settings"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// mcpConfigStore abstracts access to the "media" configuration document.
type mcpConfigStore interface {
	LoadMedia(ctx context.Context) (settings.MediaConfig, int, error)
	SaveMedia(ctx context.Context, cfg settings.MediaConfig, expectedVersion int, by, comment string) error
}

// mcpSecretStore abstracts encrypted MCP API key storage (implemented by *Vault).
type mcpSecretStore interface {
	PutMCPAPIKey(ctx context.Context, serverID, apiKey string) error
	MCPAPIKey(ctx context.Context, serverID string) (string, error)
	DeleteMCPAPIKey(ctx context.Context, serverID string) error
	MCPServersWithAPIKey(ctx context.Context) (map[string]bool, error)
}

type settingsMCPConfig struct {
	svc *settings.Service
}

func normalizeMediaConfig(cfg *settings.MediaConfig) {
	if cfg == nil {
		return
	}
	if cfg.Budgets == nil {
		cfg.Budgets = map[string]settings.ProviderBudgetConfig{}
	}
	if cfg.Servers == nil {
		cfg.Servers = []settings.MCPServerConfig{}
	}
	for i := range cfg.Servers {
		if cfg.Servers[i].Capabilities == nil {
			cfg.Servers[i].Capabilities = []media.Capability{}
		}
	}
}

func (c settingsMCPConfig) LoadMedia(ctx context.Context) (settings.MediaConfig, int, error) {
	doc, err := c.svc.Get(ctx, settings.KeyMedia)
	if errors.Is(err, settings.ErrNotFound) || errors.Is(err, store.ErrNotFound) {
		cfg := c.svc.Media()
		normalizeMediaConfig(&cfg)
		return cfg, 0, nil
	}
	if err != nil {
		return settings.MediaConfig{}, 0, err
	}
	var cfg settings.MediaConfig
	if err := json.Unmarshal(doc.Data, &cfg); err != nil {
		return settings.MediaConfig{}, 0, err
	}
	normalizeMediaConfig(&cfg)
	return cfg, doc.Version, nil
}

func (c settingsMCPConfig) SaveMedia(ctx context.Context, cfg settings.MediaConfig, expectedVersion int, by, comment string) error {
	normalizeMediaConfig(&cfg)
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	_, err = c.svc.Save(ctx, settings.KeyMedia, raw, expectedVersion, by, comment)
	return err
}

// MCPServerView is the public API representation of a configured MCP server.
// Plaintext API keys are never included; only HasAPIKey indicates presence.
type MCPServerView struct {
	ID             string             `json:"id"`
	Name           string             `json:"name"`
	Preset         string             `json:"preset"`
	Enabled        bool               `json:"enabled"`
	Transport      string             `json:"transport"`
	Endpoint       string             `json:"endpoint"`
	Command        string             `json:"command"`
	Args           []string           `json:"args"`
	Headers        map[string]string  `json:"headers"`
	Env            map[string]string  `json:"env"`
	Capabilities   []media.Capability `json:"capabilities"`
	TimeoutSeconds int                `json:"timeoutSeconds"`
	SecretHeader   string             `json:"secretHeader"`
	SecretPrefix   string             `json:"secretPrefix"`
	SecretEnvVar   string             `json:"secretEnvVar"`
	HasAPIKey      bool               `json:"hasApiKey"`
	ToolMapping    map[string]string  `json:"toolMapping"`
}

// MCPServerInput is the payload for POST /api/mcp/servers.
type MCPServerInput struct {
	ID             string             `json:"id"`
	Name           string             `json:"name"`
	Preset         string             `json:"preset"`
	Enabled        *bool              `json:"enabled"`
	Transport      string             `json:"transport"`
	Endpoint       string             `json:"endpoint"`
	Command        string             `json:"command"`
	Args           []string           `json:"args"`
	Headers        map[string]string  `json:"headers"`
	Env            map[string]string  `json:"env"`
	Capabilities   []media.Capability `json:"capabilities"`
	TimeoutSeconds int                `json:"timeoutSeconds"`
	SecretHeader   string             `json:"secretHeader"`
	SecretPrefix   *string            `json:"secretPrefix"`
	SecretEnvVar   string             `json:"secretEnvVar"`
	ToolMapping    map[string]string  `json:"toolMapping"`
	APIKey         string             `json:"apiKey"`
	HasAPIKey      *bool              `json:"hasApiKey"` // ignored
}

// MCPServerPatch is the payload for PATCH /api/mcp/servers/{id}.
type MCPServerPatch struct {
	Name           *string             `json:"name"`
	Preset         *string             `json:"preset"`
	Enabled        *bool               `json:"enabled"`
	Transport      *string             `json:"transport"`
	Endpoint       *string             `json:"endpoint"`
	Command        *string             `json:"command"`
	Args           *[]string           `json:"args"`
	Headers        *map[string]string  `json:"headers"`
	Env            *map[string]string  `json:"env"`
	Capabilities   *[]media.Capability `json:"capabilities"`
	TimeoutSeconds *int                `json:"timeoutSeconds"`
	SecretHeader   *string             `json:"secretHeader"`
	SecretPrefix   *string             `json:"secretPrefix"`
	SecretEnvVar   *string             `json:"secretEnvVar"`
	ToolMapping    *map[string]string  `json:"toolMapping"`
	APIKey         *string             `json:"apiKey"`
	ClearAPIKey    bool                `json:"clearApiKey"`
	HasAPIKey      *bool               `json:"hasApiKey"` // ignored
}

var mcpIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

func toMCPServerView(srv settings.MCPServerConfig, hasKey bool) MCPServerView {
	args := srv.Args
	if args == nil {
		args = []string{}
	}
	headers := srv.Headers
	if headers == nil {
		headers = map[string]string{}
	}
	env := srv.Env
	if env == nil {
		env = map[string]string{}
	}
	caps := srv.Capabilities
	if caps == nil {
		caps = []media.Capability{}
	}
	mapping := srv.ToolMapping
	if mapping == nil {
		mapping = map[string]string{}
	}
	return MCPServerView{
		ID:             srv.ID,
		Name:           srv.Name,
		Preset:         srv.Preset,
		Enabled:        srv.Enabled,
		Transport:      srv.Transport,
		Endpoint:       srv.Endpoint,
		Command:        srv.Command,
		Args:           args,
		Headers:        headers,
		Env:            env,
		Capabilities:   caps,
		TimeoutSeconds: srv.TimeoutSeconds,
		SecretHeader:   srv.SecretHeader,
		SecretPrefix:   srv.SecretPrefix,
		SecretEnvVar:   srv.SecretEnvVar,
		HasAPIKey:      hasKey,
		ToolMapping:    mapping,
	}
}

func (s *Server) syncMediaRegistry(cfg settings.MediaConfig) {
	if s.budgetGuard != nil {
		s.budgetGuard.UpdatePolicies(cfg.Budgets)
	}
	if s.mediaRouter != nil {
		s.mediaRouter.UpdateRouting(cfg.Routing)
	}
	if s.mediaReg == nil {
		return
	}
	providers := make([]media.Provider, 0, len(cfg.Servers)+1)
	if cfg.Gemini.Enabled {
		providers = append(providers, media.NewGeminiProvider(media.GeminiProviderOptions{
			Config:         cfg.Gemini,
			Store:          s.assetStore,
			ResolveAPIKey:  s.resolveGeminiAPIKey,
			HTTPClient:     s.opts.GeminiHTTPClient,
			AllowLocalhost: s.opts.AllowLocalhostMCP,
			BlockPrivate:   s.opts.BlockPrivateMedia,
			MaxDownload:    cfg.AssetStorage.MaxAssetBytes,
		}))
	}
	var resolveMCPSecret media.SecretResolver
	if s.mcpSecrets != nil {
		resolveMCPSecret = s.mcpSecrets.MCPAPIKey
	}
	for _, srv := range cfg.Servers {
		if !srv.Enabled {
			continue
		}
		if srv.Transport == mcpclient.TransportStdio && !s.opts.AllowCustomCommands {
			continue
		}
		providers = append(providers, media.NewMCPProvider(media.MCPProviderOptions{
			Config:         srv,
			Presets:        s.mcpPresets,
			Store:          s.assetStore,
			ResolveSecret:  resolveMCPSecret,
			Dial:           s.mcpDial,
			AllowLocalhost: s.opts.AllowLocalhostMCP,
			BlockPrivate:   s.opts.BlockPrivateMedia,
			MaxDownload:    cfg.AssetStorage.MaxAssetBytes,
		}))
	}
	s.mediaReg.Replace(providers)
}

// GET /api/mcp/presets
func (s *Server) listMCPPresets(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.mcpPresets.List())
}

// GET /api/mcp/servers
func (s *Server) listMCPServers(w http.ResponseWriter, r *http.Request) {
	cfg, _, err := s.mcpCfg.LoadMedia(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	keys, err := s.mcpSecrets.MCPServersWithAPIKey(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]MCPServerView, 0, len(cfg.Servers))
	for _, srv := range cfg.Servers {
		out = append(out, toMCPServerView(srv, keys[srv.ID]))
	}
	writeJSON(w, http.StatusOK, out)
}

// GET /api/mcp/servers/{id}
func (s *Server) getMCPServer(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	cfg, _, err := s.mcpCfg.LoadMedia(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	srv, ok := cfg.Server(id)
	if !ok {
		s.fail(w, r, errNotFound)
		return
	}
	keys, err := s.mcpSecrets.MCPServersWithAPIKey(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toMCPServerView(srv, keys[srv.ID]))
}

// POST /api/mcp/servers
func (s *Server) createMCPServer(w http.ResponseWriter, r *http.Request) {
	var in MCPServerInput
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}

	cfg, version, err := s.mcpCfg.LoadMedia(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}

	srv, err := s.buildNewMCPServer(in, cfg.Servers)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.validateMCPServer(srv); err != nil {
		s.fail(w, r, err)
		return
	}

	cfg.Servers = append(cfg.Servers, srv)
	if err := s.mcpCfg.SaveMedia(r.Context(), cfg, version, auth.Actor(r.Context()), "MCP-Server hinzugefügt: "+srv.ID); err != nil {
		s.fail(w, r, err)
		return
	}

	hasKey := false
	if key := strings.TrimSpace(in.APIKey); key != "" {
		if err := s.mcpSecrets.PutMCPAPIKey(r.Context(), srv.ID, key); err != nil {
			s.fail(w, r, err)
			return
		}
		hasKey = true
	}

	s.syncMediaRegistry(cfg)
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionMCPServerCreate, audit.TargetMCPServer, srv.ID,
		map[string]any{"name": srv.Name, "preset": srv.Preset, "transport": srv.Transport, "enabled": srv.Enabled, "hasApiKey": hasKey})
	writeJSON(w, http.StatusCreated, toMCPServerView(srv, hasKey))
}

// PATCH /api/mcp/servers/{id}
func (s *Server) patchMCPServer(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var in MCPServerPatch
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}

	cfg, version, err := s.mcpCfg.LoadMedia(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	idx := -1
	for i := range cfg.Servers {
		if cfg.Servers[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.fail(w, r, errNotFound)
		return
	}

	srv := cfg.Servers[idx]
	if in.Name != nil {
		srv.Name = strings.TrimSpace(*in.Name)
	}
	if in.Preset != nil {
		srv.Preset = strings.TrimSpace(*in.Preset)
	}
	if in.Enabled != nil {
		srv.Enabled = *in.Enabled
	}
	if in.Transport != nil {
		srv.Transport = strings.ToLower(strings.TrimSpace(*in.Transport))
	}
	if in.Endpoint != nil {
		srv.Endpoint = strings.TrimSpace(*in.Endpoint)
	}
	if in.Command != nil {
		srv.Command = strings.TrimSpace(*in.Command)
	}
	if in.Args != nil {
		srv.Args = append([]string(nil), (*in.Args)...)
	}
	if in.Headers != nil {
		srv.Headers = cloneStringMap(*in.Headers)
	}
	if in.Env != nil {
		srv.Env = cloneStringMap(*in.Env)
	}
	if in.Capabilities != nil {
		srv.Capabilities = dedupeCapabilities(*in.Capabilities)
	}
	if in.TimeoutSeconds != nil {
		srv.TimeoutSeconds = *in.TimeoutSeconds
	}
	if in.SecretHeader != nil {
		srv.SecretHeader = strings.TrimSpace(*in.SecretHeader)
	}
	if in.SecretPrefix != nil {
		srv.SecretPrefix = *in.SecretPrefix
	}
	if in.SecretEnvVar != nil {
		srv.SecretEnvVar = strings.TrimSpace(*in.SecretEnvVar)
	}
	if in.ToolMapping != nil {
		srv.ToolMapping = cloneStringMap(*in.ToolMapping)
	}

	if err := s.validateMCPServer(srv); err != nil {
		s.fail(w, r, err)
		return
	}

	cfg.Servers[idx] = srv
	if err := s.mcpCfg.SaveMedia(r.Context(), cfg, version, auth.Actor(r.Context()), "MCP-Server aktualisiert: "+srv.ID); err != nil {
		s.fail(w, r, err)
		return
	}

	secretChanged := false
	if in.ClearAPIKey {
		if err := s.mcpSecrets.DeleteMCPAPIKey(r.Context(), srv.ID); err != nil {
			s.fail(w, r, err)
			return
		}
		secretChanged = true
	} else if in.APIKey != nil && strings.TrimSpace(*in.APIKey) != "" {
		if err := s.mcpSecrets.PutMCPAPIKey(r.Context(), srv.ID, strings.TrimSpace(*in.APIKey)); err != nil {
			s.fail(w, r, err)
			return
		}
		secretChanged = true
	}

	keys, err := s.mcpSecrets.MCPServersWithAPIKey(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}

	s.syncMediaRegistry(cfg)
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionMCPServerUpdate, audit.TargetMCPServer, srv.ID,
		map[string]any{"name": srv.Name, "transport": srv.Transport, "enabled": srv.Enabled, "secretChanged": secretChanged})
	writeJSON(w, http.StatusOK, toMCPServerView(srv, keys[srv.ID]))
}

// DELETE /api/mcp/servers/{id}
func (s *Server) deleteMCPServer(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	cfg, version, err := s.mcpCfg.LoadMedia(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	idx := -1
	for i := range cfg.Servers {
		if cfg.Servers[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.fail(w, r, errNotFound)
		return
	}

	removed := cfg.Servers[idx]
	cfg.Servers = append(cfg.Servers[:idx], cfg.Servers[idx+1:]...)
	cfg.Routing.Image = removeStringItem(cfg.Routing.Image, id)
	cfg.Routing.Video = removeStringItem(cfg.Routing.Video, id)
	cfg.Routing.Audio = removeStringItem(cfg.Routing.Audio, id)
	delete(cfg.Budgets, id)
	if err := s.mcpCfg.SaveMedia(r.Context(), cfg, version, auth.Actor(r.Context()), "MCP-Server entfernt: "+id); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.mcpSecrets.DeleteMCPAPIKey(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}

	s.syncMediaRegistry(cfg)
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionMCPServerDelete, audit.TargetMCPServer, id,
		map[string]any{"name": removed.Name, "preset": removed.Preset})
	noContent(w)
}

// POST /api/mcp/servers/{id}/test
func (s *Server) testMCPServer(w http.ResponseWriter, r *http.Request) {
	srv, clientCfg, err := s.prepareMCPServerCall(r.Context(), strings.TrimSpace(r.PathValue("id")))
	if err != nil {
		s.fail(w, r, err)
		return
	}

	start := time.Now()
	var res mcpclient.ProbeResult
	client, dialErr := s.mcpDial(r.Context(), clientCfg)
	if dialErr != nil {
		res = mcpclient.ProbeResult{
			OK:        false,
			LatencyMs: time.Since(start).Milliseconds(),
			Tools:     []mcpclient.Tool{},
			Error:     mcpclient.RedactSecrets(dialErr.Error(), clientCfg.Secrets...),
		}
	} else {
		defer client.Close()
		res = client.Probe(r.Context())
		res.LatencyMs = time.Since(start).Milliseconds()
	}
	if res.Tools == nil {
		res.Tools = []mcpclient.Tool{}
	}
	if res.Error != "" {
		res.Error = mcpclient.RedactSecrets(res.Error, clientCfg.Secrets...)
	}

	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), audit.ActionMCPServerTest, audit.TargetMCPServer, srv.ID,
		map[string]any{"ok": res.OK, "latencyMs": res.LatencyMs, "toolCount": len(res.Tools)})
	writeJSON(w, http.StatusOK, res)
}

// GET /api/mcp/servers/{id}/tools
func (s *Server) listMCPServerTools(w http.ResponseWriter, r *http.Request) {
	_, clientCfg, err := s.prepareMCPServerCall(r.Context(), strings.TrimSpace(r.PathValue("id")))
	if err != nil {
		s.fail(w, r, err)
		return
	}

	client, err := s.mcpDial(r.Context(), clientCfg)
	if err != nil {
		s.failMCPUpstream(w, r, err, clientCfg.Secrets)
		return
	}
	defer client.Close()

	if _, err := client.Initialize(r.Context()); err != nil {
		s.failMCPUpstream(w, r, err, clientCfg.Secrets)
		return
	}
	tools, err := client.ListTools(r.Context())
	if err != nil {
		s.failMCPUpstream(w, r, err, clientCfg.Secrets)
		return
	}
	if tools == nil {
		tools = []mcpclient.Tool{}
	}
	writeJSON(w, http.StatusOK, tools)
}

func (s *Server) prepareMCPServerCall(ctx context.Context, id string) (settings.MCPServerConfig, mcpclient.ServerConfig, error) {
	cfg, _, err := s.mcpCfg.LoadMedia(ctx)
	if err != nil {
		return settings.MCPServerConfig{}, mcpclient.ServerConfig{}, err
	}
	srv, ok := cfg.Server(id)
	if !ok {
		return settings.MCPServerConfig{}, mcpclient.ServerConfig{}, errNotFound
	}
	if srv.Transport == mcpclient.TransportStdio && !s.opts.AllowCustomCommands {
		return settings.MCPServerConfig{}, mcpclient.ServerConfig{}, invalid("transport",
			"Stdio-MCP-Server sind nur mit ZENITCAST_ALLOW_CUSTOM_COMMANDS=true erlaubt.")
	}
	apiKey, err := s.mcpSecrets.MCPAPIKey(ctx, srv.ID)
	if err != nil {
		return settings.MCPServerConfig{}, mcpclient.ServerConfig{}, err
	}
	clientCfg := media.BuildClientConfig(srv, apiKey, s.mcpPresets, s.opts.AllowLocalhostMCP, s.opts.BlockPrivateMedia)
	return srv, clientCfg, nil
}

func (s *Server) failMCPUpstream(w http.ResponseWriter, r *http.Request, err error, secrets []string) {
	msg := mcpclient.RedactSecrets(err.Error(), secrets...)
	if errors.Is(err, mcpclient.ErrTimeout) || errors.Is(err, context.DeadlineExceeded) {
		writeErr(w, http.StatusGatewayTimeout, "timeout", msg, nil)
		return
	}
	writeErr(w, http.StatusBadGateway, "upstream_error", msg, nil)
}

func (s *Server) buildNewMCPServer(in MCPServerInput, existing []settings.MCPServerConfig) (settings.MCPServerConfig, error) {
	srv := settings.MCPServerConfig{
		ID:             strings.TrimSpace(in.ID),
		Name:           strings.TrimSpace(in.Name),
		Preset:         strings.TrimSpace(in.Preset),
		Enabled:        true,
		Transport:      strings.ToLower(strings.TrimSpace(in.Transport)),
		Endpoint:       strings.TrimSpace(in.Endpoint),
		Command:        strings.TrimSpace(in.Command),
		Args:           append([]string(nil), in.Args...),
		Headers:        cloneStringMap(in.Headers),
		Env:            cloneStringMap(in.Env),
		Capabilities:   dedupeCapabilities(in.Capabilities),
		TimeoutSeconds: in.TimeoutSeconds,
		SecretHeader:   strings.TrimSpace(in.SecretHeader),
		SecretEnvVar:   strings.TrimSpace(in.SecretEnvVar),
		ToolMapping:    cloneStringMap(in.ToolMapping),
	}
	if in.Enabled != nil {
		srv.Enabled = *in.Enabled
	}
	if in.SecretPrefix != nil {
		srv.SecretPrefix = *in.SecretPrefix
	}

	// Apply preset defaults for omitted fields.
	if srv.Preset != "" {
		preset, ok := s.mcpPresets.Get(srv.Preset)
		if !ok {
			return settings.MCPServerConfig{}, invalid("preset", fmt.Sprintf("Unbekanntes Preset „%s“.", srv.Preset))
		}
		if srv.Name == "" {
			srv.Name = preset.Name
		}
		if srv.Transport == "" {
			srv.Transport = preset.DefaultTransport
		}
		if srv.Endpoint == "" && (srv.Transport == mcpclient.TransportHTTP || srv.Transport == mcpclient.TransportSSE) {
			srv.Endpoint = preset.DefaultEndpoint
		}
		if srv.Command == "" && srv.Transport == mcpclient.TransportStdio {
			srv.Command = preset.DefaultCommand
		}
		if len(srv.Args) == 0 && srv.Transport == mcpclient.TransportStdio && len(preset.DefaultArgs) > 0 {
			srv.Args = append([]string(nil), preset.DefaultArgs...)
		}
		if len(srv.Capabilities) == 0 {
			srv.Capabilities = append([]media.Capability(nil), preset.Capabilities...)
		}
		if srv.SecretHeader == "" {
			srv.SecretHeader = preset.DefaultSecretHeader
		}
		if in.SecretPrefix == nil {
			srv.SecretPrefix = preset.DefaultSecretPrefix
		}
		if srv.SecretEnvVar == "" {
			srv.SecretEnvVar = preset.DefaultSecretEnvVar
		}
	}

	if srv.Transport == "" {
		srv.Transport = mcpclient.TransportHTTP
	}

	used := make(map[string]bool, len(existing)+1)
	used[media.ProviderIDGemini] = true
	for _, ex := range existing {
		used[ex.ID] = true
	}

	if srv.ID == "" {
		base := slugifyMCPID(srv.Name)
		if base == "" {
			base = slugifyMCPID(srv.Preset)
		}
		if base == "" {
			base = "mcp-server"
		}
		srv.ID = uniqueSlug(base, used)
	} else {
		if !mcpIDRe.MatchString(srv.ID) {
			return settings.MCPServerConfig{}, invalid("id", "Die ID besteht aus Kleinbuchstaben, Ziffern, - und _ (höchstens 64 Zeichen).")
		}
		if used[srv.ID] {
			return settings.MCPServerConfig{}, &apiError{
				status:  http.StatusConflict,
				code:    "conflict",
				message: "Einen MCP-Server mit dieser ID gibt es schon.",
				details: []Detail{{Path: "id", Message: "Diese ID ist bereits vergeben."}},
			}
		}
	}

	return srv, nil
}

func (s *Server) validateMCPServer(srv settings.MCPServerConfig) error {
	if !mcpIDRe.MatchString(srv.ID) {
		return invalid("id", "Die ID besteht aus Kleinbuchstaben, Ziffern, - und _ (höchstens 64 Zeichen).")
	}
	if srv.ID == media.ProviderIDGemini {
		return invalid("id", "Die ID „gemini“ ist für den offiziellen Google-Gemini-Provider reserviert.")
	}
	if srv.Name == "" || len([]rune(srv.Name)) > 120 {
		return invalid("name", "Gib einen Namen mit höchstens 120 Zeichen ein.")
	}
	if srv.Preset != "" {
		if _, ok := s.mcpPresets.Get(srv.Preset); !ok {
			return invalid("preset", fmt.Sprintf("Unbekanntes Preset „%s“.", srv.Preset))
		}
	}
	switch srv.Transport {
	case mcpclient.TransportHTTP, mcpclient.TransportSSE:
		u, err := url.Parse(srv.Endpoint)
		if err != nil || srv.Endpoint == "" || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return invalid("endpoint", "Gib eine gültige http(s)-Endpoint-URL an.")
		}
	case mcpclient.TransportStdio:
		if !s.opts.AllowCustomCommands {
			return invalid("transport", "Stdio-MCP-Server sind nur mit ZENITCAST_ALLOW_CUSTOM_COMMANDS=true erlaubt.")
		}
		if strings.TrimSpace(srv.Command) == "" || strings.ContainsAny(srv.Command, "\x00\r\n") {
			return invalid("command", "Gib einen gültigen Befehl für den Stdio-MCP-Server an.")
		}
	default:
		return invalid("transport", "Erlaubte Transporte: http, sse, stdio.")
	}
	if srv.TimeoutSeconds < 0 || srv.TimeoutSeconds > 600 {
		return invalid("timeoutSeconds", "Das Timeout muss zwischen 0 und 600 Sekunden liegen.")
	}
	for i, cap := range srv.Capabilities {
		if !media.ValidCapability(cap) {
			return invalid(fmt.Sprintf("capabilities.%d", i), "Erlaubte Fähigkeiten: image, video, audio.")
		}
	}
	for k, v := range srv.Headers {
		if strings.TrimSpace(k) == "" || strings.ContainsAny(k, "\r\n:\x00") || strings.ContainsAny(v, "\r\n\x00") {
			return invalid("headers."+k, "Ungültiger HTTP-Header.")
		}
	}
	for k, v := range srv.Env {
		if strings.TrimSpace(k) == "" || strings.ContainsAny(k, "=\r\n\x00") || strings.ContainsRune(v, 0) {
			return invalid("env."+k, "Ungültige Umgebungsvariable.")
		}
	}
	for k := range srv.ToolMapping {
		if !media.ValidCapability(media.Capability(k)) {
			return invalid("toolMapping."+k, "Erlaubte Schlüssel für toolMapping: image, video, audio.")
		}
	}
	return nil
}

func slugifyMCPID(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	prevDash := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevDash = false
		case r == '_' || r == '-' || r == ' ' || r == '.':
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
		if b.Len() >= 56 {
			break
		}
	}
	return strings.Trim(b.String(), "-_")
}

func uniqueSlug(base string, used map[string]bool) string {
	if !used[base] {
		return base
	}
	for i := 2; i < 10000; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		if len(cand) > 64 {
			cand = fmt.Sprintf("%s-%d", base[:64-len(fmt.Sprintf("-%d", i))], i)
		}
		if !used[cand] {
			return cand
		}
	}
	return base + "-x"
}

func dedupeCapabilities(in []media.Capability) []media.Capability {
	if len(in) == 0 {
		return []media.Capability{}
	}
	out := make([]media.Capability, 0, len(in))
	seen := map[media.Capability]bool{}
	for _, c := range in {
		c = media.Capability(strings.ToLower(strings.TrimSpace(string(c))))
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return out
}

func cloneStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func removeStringItem(list []string, target string) []string {
	if len(list) == 0 {
		return list
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		if item != target {
			out = append(out, item)
		}
	}
	return out
}
