package media

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcpclient"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
)

// ServerConfig describes one configured MCP media server (non-secret fields).
type ServerConfig struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Preset         string            `json:"preset,omitempty"`
	Enabled        bool              `json:"enabled"`
	Transport      string            `json:"transport"`
	Endpoint       string            `json:"endpoint,omitempty"`
	Command        string            `json:"command,omitempty"`
	Args           []string          `json:"args,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	Capabilities   []Capability      `json:"capabilities"`
	TimeoutSeconds int               `json:"timeoutSeconds,omitempty"`
	SecretHeader   string            `json:"secretHeader,omitempty"`
	SecretPrefix   string            `json:"secretPrefix,omitempty"`
	SecretEnvVar   string            `json:"secretEnvVar,omitempty"`
	ToolMapping    map[string]string `json:"toolMapping,omitempty"`
}

// SecretResolver fetches the decrypted API key for a server ID ("" if none).
type SecretResolver func(ctx context.Context, serverID string) (string, error)

// ClientDialer creates an MCP client from a ServerConfig (overrideable in tests).
type ClientDialer func(ctx context.Context, cfg mcpclient.ServerConfig) (*mcpclient.Client, error)

// MCPProviderOptions configures an MCPProvider instance.
type MCPProviderOptions struct {
	Config         ServerConfig
	Presets        *PresetRegistry
	Store          AssetStore
	ResolveSecret  SecretResolver
	Dial           ClientDialer
	DownloadClient *http.Client
	AllowLocalhost bool
	BlockPrivate   bool
	MaxDownload    int64
}

// MCPProvider implements Provider on top of an MCP server via internal/mcpclient.
type MCPProvider struct {
	cfg            ServerConfig
	presets        *PresetRegistry
	store          AssetStore
	resolveSecret  SecretResolver
	dial           ClientDialer
	downloadClient *http.Client
	allowLocalhost bool
	blockPrivate   bool
	maxDownload    int64
}

// NewMCPProvider constructs an MCPProvider.
func NewMCPProvider(opts MCPProviderOptions) *MCPProvider {
	presets := opts.Presets
	if presets == nil {
		presets = DefaultPresetRegistry()
	}
	dial := opts.Dial
	if dial == nil {
		dial = mcpclient.Dial
	}
	maxDownload := opts.MaxDownload
	if maxDownload <= 0 {
		maxDownload = DefaultMaxAssetBytes
	}
	dlClient := opts.DownloadClient
	if dlClient == nil {
		dlClient = mcpclient.NewGuardedHTTPClient(opts.AllowLocalhost, opts.BlockPrivate)
	}
	return &MCPProvider{
		cfg:            opts.Config,
		presets:        presets,
		store:          opts.Store,
		resolveSecret:  opts.ResolveSecret,
		dial:           dial,
		downloadClient: dlClient,
		allowLocalhost: opts.AllowLocalhost,
		blockPrivate:   opts.BlockPrivate,
		maxDownload:    maxDownload,
	}
}

func (p *MCPProvider) ID() string     { return p.cfg.ID }
func (p *MCPProvider) Name() string   { return p.cfg.Name }
func (p *MCPProvider) Preset() string { return p.cfg.Preset }

func (p *MCPProvider) Capabilities() []Capability {
	out := make([]Capability, len(p.cfg.Capabilities))
	copy(out, p.cfg.Capabilities)
	return out
}

func (p *MCPProvider) Supports(cap Capability) bool {
	for _, c := range p.cfg.Capabilities {
		if c == cap {
			return true
		}
	}
	return false
}

// TimeoutFor returns the configured per-call timeout of this MCP server when set.
func (p *MCPProvider) TimeoutFor(Capability) time.Duration {
	if p.cfg.TimeoutSeconds > 0 {
		return time.Duration(p.cfg.TimeoutSeconds) * time.Second
	}
	return 0
}

// BuildClientConfig translates a media ServerConfig + decrypted API key into an
// mcpclient.ServerConfig with secret injection and redaction configured.
func BuildClientConfig(cfg ServerConfig, apiKey string, presets *PresetRegistry, allowLocalhost, blockPrivate bool) mcpclient.ServerConfig {
	if presets == nil {
		presets = DefaultPresetRegistry()
	}
	var preset Preset
	hasPreset := false
	if cfg.Preset != "" {
		preset, hasPreset = presets.Get(cfg.Preset)
	}

	transport := strings.ToLower(strings.TrimSpace(cfg.Transport))
	if transport == "" && hasPreset {
		transport = preset.DefaultTransport
	}
	if transport == "" {
		transport = mcpclient.TransportHTTP
	}

	headers := make(map[string]string, len(cfg.Headers)+1)
	for k, v := range cfg.Headers {
		headers[k] = v
	}
	env := make(map[string]string, len(cfg.Env)+1)
	for k, v := range cfg.Env {
		env[k] = v
	}

	secretHeader := strings.TrimSpace(cfg.SecretHeader)
	secretPrefix := cfg.SecretPrefix
	secretEnvVar := strings.TrimSpace(cfg.SecretEnvVar)
	if hasPreset {
		if secretHeader == "" {
			secretHeader = preset.DefaultSecretHeader
			if cfg.SecretHeader == "" && secretPrefix == "" {
				secretPrefix = preset.DefaultSecretPrefix
			}
		}
		if secretEnvVar == "" {
			secretEnvVar = preset.DefaultSecretEnvVar
		}
	}

	var secrets []string
	if apiKey != "" {
		secrets = append(secrets, apiKey)
		if transport == mcpclient.TransportStdio {
			if secretEnvVar == "" {
				secretEnvVar = "MCP_API_KEY"
			}
			env[secretEnvVar] = apiKey
		} else {
			if secretHeader == "" {
				secretHeader = "Authorization"
				if secretPrefix == "" {
					secretPrefix = "Bearer "
				}
			}
			val := secretPrefix + apiKey
			headers[secretHeader] = val
			secrets = append(secrets, val)
		}
	}

	handshakeTimeout := mcpclient.DefaultHandshakeTimeout
	callTimeout := mcpclient.DefaultCallTimeout
	if cfg.TimeoutSeconds > 0 {
		d := time.Duration(cfg.TimeoutSeconds) * time.Second
		callTimeout = d
		if d < handshakeTimeout {
			handshakeTimeout = d
		}
	}

	return mcpclient.ServerConfig{
		Transport:        transport,
		Endpoint:         cfg.Endpoint,
		Command:          cfg.Command,
		Args:             append([]string(nil), cfg.Args...),
		Headers:          headers,
		Env:              env,
		Secrets:          secrets,
		HandshakeTimeout: handshakeTimeout,
		CallTimeout:      callTimeout,
		AllowLocalhost:   allowLocalhost,
		BlockPrivate:     blockPrivate,
	}
}

// TestConnection connects to the MCP server, runs initialize + tools/list, and
// returns a ProbeResult with secret-redacted errors.
func (p *MCPProvider) TestConnection(ctx context.Context) mcpclient.ProbeResult {
	apiKey := ""
	if p.resolveSecret != nil {
		k, err := p.resolveSecret(ctx, p.cfg.ID)
		if err != nil {
			return mcpclient.ProbeResult{
				OK:    false,
				Tools: []mcpclient.Tool{},
				Error: "API-Schlüssel konnte nicht entschlüsselt werden.",
			}
		}
		apiKey = k
	}
	clientCfg := BuildClientConfig(p.cfg, apiKey, p.presets, p.allowLocalhost, p.blockPrivate)
	start := time.Now()
	client, err := p.dial(ctx, clientCfg)
	if err != nil {
		return mcpclient.ProbeResult{
			OK:        false,
			LatencyMs: time.Since(start).Milliseconds(),
			Tools:     []mcpclient.Tool{},
			Error:     mcpclient.RedactSecrets(err.Error(), clientCfg.Secrets...),
		}
	}
	defer client.Close()
	res := client.Probe(ctx)
	res.LatencyMs = time.Since(start).Milliseconds()
	return res
}

// Generate calls the mapped MCP tool for req.Capability and saves all returned
// media assets (inline base64, resource blobs or netguard-checked URLs) in Store.
func (p *MCPProvider) Generate(ctx context.Context, req GenerateRequest) (*GenerateResult, error) {
	if !ValidCapability(req.Capability) || !p.Supports(req.Capability) {
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedCapability, req.Capability)
	}
	toolName := strings.TrimSpace(req.ToolName)
	if toolName == "" && p.cfg.ToolMapping != nil {
		toolName = strings.TrimSpace(p.cfg.ToolMapping[string(req.Capability)])
	}
	if toolName == "" {
		return nil, fmt.Errorf("%w: %s", ErrToolNotMapped, req.Capability)
	}

	apiKey := ""
	if p.resolveSecret != nil {
		k, err := p.resolveSecret(ctx, p.cfg.ID)
		if err != nil {
			return nil, fmt.Errorf("media: API-Schlüssel laden: %w", err)
		}
		apiKey = k
	}

	clientCfg := BuildClientConfig(p.cfg, apiKey, p.presets, p.allowLocalhost, p.blockPrivate)
	client, err := p.dial(ctx, clientCfg)
	if err != nil {
		return nil, err
	}
	defer client.Close()

	if _, err := client.Initialize(ctx); err != nil {
		return nil, err
	}

	args := map[string]any{}
	for k, v := range req.Params {
		args[k] = v
	}
	if req.Prompt != "" {
		if _, exists := args["prompt"]; !exists {
			if req.Capability == CapabilityAudio {
				if _, hasText := args["text"]; !hasText {
					args["text"] = req.Prompt
				}
			} else {
				args["prompt"] = req.Prompt
			}
		}
	}

	callRes, err := client.CallTool(ctx, toolName, args)
	if err != nil {
		return nil, err
	}
	if callRes.IsError {
		msg := collectText(callRes.Content)
		if msg == "" {
			msg = "MCP-Tool meldete einen Fehler"
		}
		return nil, fmt.Errorf("media: %s", client.Redactor().Redact(msg))
	}

	out := &GenerateResult{
		ProviderID: p.cfg.ID,
		ToolName:   toolName,
		Assets:     []Asset{},
		Text:       collectText(callRes.Content),
	}

	seenURLs := map[string]struct{}{}
	for _, block := range callRes.Content {
		switch block.Type {
		case "image", "audio", "video":
			if block.Data != "" {
				asset, err := p.saveBase64(ctx, req.Capability, firstNonEmpty(block.MimeType, req.MimeType), block.Data)
				if err != nil {
					return nil, err
				}
				out.Assets = append(out.Assets, asset)
			}
		case "resource":
			if block.Resource != nil && block.Resource.Blob != "" {
				asset, err := p.saveBase64(ctx, req.Capability, firstNonEmpty(block.Resource.MimeType, req.MimeType), block.Resource.Blob)
				if err != nil {
					return nil, err
				}
				out.Assets = append(out.Assets, asset)
			} else if block.Resource != nil && isHTTPURL(block.Resource.URI) {
				seenURLs[block.Resource.URI] = struct{}{}
			}
		case "text":
			for _, u := range extractMediaURLs(block.Text) {
				seenURLs[u] = struct{}{}
			}
		}
	}

	if len(callRes.StructuredContent) > 0 {
		for _, u := range extractMediaURLs(string(callRes.StructuredContent)) {
			seenURLs[u] = struct{}{}
		}
	}

	for rawURL := range seenURLs {
		asset, err := p.downloadAndSave(ctx, req.Capability, req.MimeType, rawURL)
		if err != nil {
			return nil, client.Redactor().RedactError(err)
		}
		out.Assets = append(out.Assets, asset)
	}

	return out, nil
}

func (p *MCPProvider) saveBase64(ctx context.Context, cap Capability, mimeType, encoded string) (Asset, error) {
	if p.store == nil {
		return Asset{}, errors.New("media: kein AssetStore konfiguriert")
	}
	clean := encoded
	if strings.HasPrefix(clean, "data:") {
		if idx := strings.Index(clean, ","); idx > 0 {
			meta := clean[5:idx]
			if semi := strings.Index(meta, ";"); semi > 0 && mimeType == "" {
				mimeType = meta[:semi]
			}
			clean = clean[idx+1:]
		}
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(clean))
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(strings.TrimSpace(clean))
		if err != nil {
			return Asset{}, fmt.Errorf("media: Base64-Dekodierung fehlgeschlagen: %w", err)
		}
	}
	return p.store.Save(ctx, SaveAssetInput{
		ProviderID: p.cfg.ID,
		Kind:       cap,
		MimeType:   mimeType,
		Data:       bytes.NewReader(raw),
	})
}

func (p *MCPProvider) downloadAndSave(ctx context.Context, cap Capability, fallbackMime, rawURL string) (Asset, error) {
	if p.store == nil {
		return Asset{}, errors.New("media: kein AssetStore konfiguriert")
	}
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Asset{}, fmt.Errorf("media: ungültige Download-URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return Asset{}, err
	}
	resp, err := p.downloadClient.Do(req)
	if err != nil {
		if errors.Is(err, netguard.ErrBlocked) {
			return Asset{}, fmt.Errorf("media: Download-URL blockiert (SSRF-Schutz): %w", err)
		}
		return Asset{}, fmt.Errorf("media: Asset-Download fehlgeschlagen: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Asset{}, fmt.Errorf("media: Asset-Download HTTP %d", resp.StatusCode)
	}
	mimeType := normalizeMimeType(resp.Header.Get("Content-Type"))
	if mimeType == "" || mimeType == "application/octet-stream" {
		mimeType = fallbackMime
	}
	return p.store.Save(ctx, SaveAssetInput{
		ProviderID: p.cfg.ID,
		Kind:       cap,
		MimeType:   mimeType,
		Data:       io.LimitReader(resp.Body, p.maxDownload+1),
	})
}

func collectText(blocks []mcpclient.ContentBlock) string {
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			parts = append(parts, strings.TrimSpace(b.Text))
		}
	}
	return strings.Join(parts, "\n")
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func isHTTPURL(s string) bool {
	u, err := url.Parse(strings.TrimSpace(s))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

var urlExtractRe = regexp.MustCompile(`https?://[^\s"'<>\]\)]+`)

func extractMediaURLs(text string) []string {
	var urls []string
	seen := map[string]struct{}{}
	add := func(raw string) {
		raw = strings.TrimRight(raw, ".,;:")
		if !isHTTPURL(raw) {
			return
		}
		if _, ok := seen[raw]; ok {
			return
		}
		seen[raw] = struct{}{}
		urls = append(urls, raw)
	}

	// Prefer structured JSON fields ("url", "imageUrl", "videoUrl", "audioUrl") if text is JSON.
	var obj map[string]any
	if json.Unmarshal([]byte(strings.TrimSpace(text)), &obj) == nil && obj != nil {
		for _, k := range []string{"url", "imageUrl", "image_url", "videoUrl", "video_url", "audioUrl", "audio_url"} {
			if s, ok := obj[k].(string); ok {
				add(s)
			}
		}
		if len(urls) > 0 {
			return urls
		}
	}
	for _, match := range urlExtractRe.FindAllString(text, 8) {
		add(match)
	}
	return urls
}
