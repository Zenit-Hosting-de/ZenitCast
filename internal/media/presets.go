package media

import "github.com/Zenit-Hosting-de/ZenitCast/internal/mcpclient"

// Built-in preset identifiers.
const (
	PresetOpenArt    = "openart"
	PresetElevenLabs = "elevenlabs"
	PresetCustom     = "custom"
)

// Preset describes a preconfigured MCP media provider template.
type Preset struct {
	ID                  string       `json:"id"`
	Name                string       `json:"name"`
	Description         string       `json:"description"`
	Capabilities        []Capability `json:"capabilities"`
	DefaultTransport    string       `json:"defaultTransport"`
	DefaultEndpoint     string       `json:"defaultEndpoint,omitempty"`
	DefaultCommand      string       `json:"defaultCommand,omitempty"`
	DefaultArgs         []string     `json:"defaultArgs,omitempty"`
	DefaultSecretHeader string       `json:"defaultSecretHeader"`
	DefaultSecretPrefix string       `json:"defaultSecretPrefix"`
	DefaultSecretEnvVar string       `json:"defaultSecretEnvVar"`
	RequiresAPIKey      bool         `json:"requiresApiKey"`
	DocsURL             string       `json:"docsUrl,omitempty"`
}

// DefaultPresets returns the built-in media provider presets in stable order.
func DefaultPresets() []Preset {
	return []Preset{
		{
			ID:                  PresetOpenArt,
			Name:                "OpenArt",
			Description:         "KI-gestützte Bild- und Videogenerierung über den OpenArt MCP-Server.",
			Capabilities:        []Capability{CapabilityImage, CapabilityVideo},
			DefaultTransport:    mcpclient.TransportHTTP,
			DefaultEndpoint:     "https://mcp.openart.ai/mcp",
			DefaultSecretHeader: "Authorization",
			DefaultSecretPrefix: "Bearer ",
			DefaultSecretEnvVar: "OPENART_API_KEY",
			RequiresAPIKey:      true,
			DocsURL:             "https://openart.ai",
		},
		{
			ID:                  PresetElevenLabs,
			Name:                "ElevenLabs",
			Description:         "Voiceover, Text-to-Speech und Soundeffekte über den ElevenLabs MCP-Server.",
			Capabilities:        []Capability{CapabilityAudio},
			DefaultTransport:    mcpclient.TransportHTTP,
			DefaultEndpoint:     "https://mcp.elevenlabs.io/mcp",
			DefaultCommand:      "uvx",
			DefaultArgs:         []string{"elevenlabs-mcp"},
			DefaultSecretHeader: "xi-api-key",
			DefaultSecretPrefix: "",
			DefaultSecretEnvVar: "ELEVENLABS_API_KEY",
			RequiresAPIKey:      true,
			DocsURL:             "https://elevenlabs.io",
		},
		{
			ID:                  PresetCustom,
			Name:                "Custom MCP-Server",
			Description:         "Beliebiger MCP-Server (HTTP/SSE oder Stdio) für Bild-, Video- oder Audio-Generierung.",
			Capabilities:        []Capability{CapabilityImage, CapabilityVideo, CapabilityAudio},
			DefaultTransport:    mcpclient.TransportHTTP,
			DefaultSecretHeader: "Authorization",
			DefaultSecretPrefix: "Bearer ",
			DefaultSecretEnvVar: "MCP_API_KEY",
			RequiresAPIKey:      false,
		},
	}
}

// PresetRegistry provides read-only lookup over available media presets.
type PresetRegistry struct {
	order []string
	byID  map[string]Preset
}

// NewPresetRegistry creates a PresetRegistry from the given presets.
func NewPresetRegistry(presets ...Preset) *PresetRegistry {
	reg := &PresetRegistry{
		order: make([]string, 0, len(presets)),
		byID:  make(map[string]Preset, len(presets)),
	}
	for _, p := range presets {
		if p.ID == "" {
			continue
		}
		if _, exists := reg.byID[p.ID]; !exists {
			reg.order = append(reg.order, p.ID)
		}
		reg.byID[p.ID] = clonePreset(p)
	}
	return reg
}

// DefaultPresetRegistry returns a PresetRegistry containing OpenArt, ElevenLabs and Custom.
func DefaultPresetRegistry() *PresetRegistry {
	return NewPresetRegistry(DefaultPresets()...)
}

// Get returns the preset for id.
func (r *PresetRegistry) Get(id string) (Preset, bool) {
	if r == nil {
		return Preset{}, false
	}
	p, ok := r.byID[id]
	if !ok {
		return Preset{}, false
	}
	return clonePreset(p), true
}

// List returns all presets in registration order.
func (r *PresetRegistry) List() []Preset {
	if r == nil {
		return []Preset{}
	}
	out := make([]Preset, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, clonePreset(r.byID[id]))
	}
	return out
}

func clonePreset(p Preset) Preset {
	cp := p
	if p.Capabilities != nil {
		cp.Capabilities = append([]Capability(nil), p.Capabilities...)
	}
	if p.DefaultArgs != nil {
		cp.DefaultArgs = append([]string(nil), p.DefaultArgs...)
	}
	return cp
}
