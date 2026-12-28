package provider

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
)

// MCPMediaItem is the narrow media payload returned by an MCP tool call.
type MCPMediaItem struct {
	Kind     string
	MIMEType string
	Data     []byte
	Filename string
}

// MCPCallResult is the narrow result returned by MCPCaller.CallTool.
type MCPCallResult struct {
	Text    string
	Media   []MCPMediaItem
	IsError bool
}

// MCPCaller abstracts an MCP client pool without importing internal/mcp.
type MCPCaller interface {
	CallTool(ctx context.Context, serverID, toolName string, args map[string]any) (MCPCallResult, error)
}

// MCPToolMapping maps canonical media request fields onto an MCP tool's input schema.
type MCPToolMapping struct {
	Kind           string
	PromptArg      string
	ImageArg       string
	ModelArg       string
	AspectRatioArg string
	DurationArg    string
	VoiceArg       string
	ExtraArgs      map[string]any
}

// MCPBridgeConfig configures an MCPBridge adapter for a single server tool.
type MCPBridgeConfig struct {
	ServerID     string
	ToolName     string
	DisplayName  string
	Mapping      MCPToolMapping
	AllowPrivate bool
}

// MCPBridge adapts an MCP tool into a standard Provider implementing
// ImageGenerator, VideoGenerator, and AudioGenerator.
type MCPBridge struct {
	caller MCPCaller
	cfg    MCPBridgeConfig
}

// NewMCPBridge creates a universal MCP media provider adapter.
func NewMCPBridge(caller MCPCaller, cfg MCPBridgeConfig) *MCPBridge {
	return &MCPBridge{
		caller: caller,
		cfg:    cfg,
	}
}

func (b *MCPBridge) ID() string {
	return "mcp:" + strings.TrimSpace(b.cfg.ServerID) + ":" + strings.TrimSpace(b.cfg.ToolName)
}

func (b *MCPBridge) DisplayName() string {
	if strings.TrimSpace(b.cfg.DisplayName) != "" {
		return b.cfg.DisplayName
	}
	return fmt.Sprintf("MCP (%s/%s)", b.cfg.ServerID, b.cfg.ToolName)
}

func (b *MCPBridge) Capabilities() Capabilities {
	kind := strings.ToLower(strings.TrimSpace(b.cfg.Mapping.Kind))
	var kinds []string
	if kind != "" {
		kinds = []string{kind}
	}
	return Capabilities{
		ID:                   b.ID(),
		DisplayName:          b.DisplayName(),
		Kinds:                kinds,
		SupportsImageToVideo: kind == KindVideo && strings.TrimSpace(b.cfg.Mapping.ImageArg) != "",
		SupportsVoices:       kind == KindAudio && strings.TrimSpace(b.cfg.Mapping.VoiceArg) != "",
		AllowPrivate:         b.cfg.AllowPrivate,
	}
}

func (b *MCPBridge) ensureKind(expected string) error {
	if b.caller == nil {
		return fmt.Errorf("%w: MCP caller is nil", ErrNotConfigured)
	}
	if strings.TrimSpace(b.cfg.ServerID) == "" || strings.TrimSpace(b.cfg.ToolName) == "" {
		return fmt.Errorf("%w: MCP serverID or toolName missing", ErrNotConfigured)
	}
	mapped := strings.ToLower(strings.TrimSpace(b.cfg.Mapping.Kind))
	if mapped != "" && mapped != expected {
		return fmt.Errorf("%w: MCP tool %s is mapped to %q, not %q", ErrNotSupported, b.ID(), mapped, expected)
	}
	return nil
}

func (b *MCPBridge) baseArgs() map[string]any {
	args := make(map[string]any, len(b.cfg.Mapping.ExtraArgs)+6)
	for k, v := range b.cfg.Mapping.ExtraArgs {
		args[k] = v
	}
	return args
}

func (b *MCPBridge) invoke(ctx context.Context, expectedKind, model, transcript string, args map[string]any, maxBytes int64) (Output, error) {
	res, err := b.caller.CallTool(ctx, b.cfg.ServerID, b.cfg.ToolName, args)
	if err != nil {
		if isContextErr(err) {
			return Output{}, err
		}
		return Output{}, newProviderError(b.ID(), 0, err.Error(), err)
	}
	if res.IsError {
		msg := strings.TrimSpace(res.Text)
		if msg == "" {
			msg = "MCP tool returned error"
		}
		return Output{}, newProviderError(b.ID(), 0, msg, ErrInvalidResponse)
	}
	if len(res.Media) == 0 {
		return Output{}, newProviderError(b.ID(), 0, "MCP tool returned no media items", ErrInvalidResponse)
	}

	var chosen *MCPMediaItem
	for i := range res.Media {
		item := &res.Media[i]
		itemKind := strings.ToLower(strings.TrimSpace(item.Kind))
		if itemKind == expectedKind || itemKind == "" {
			chosen = item
			break
		}
	}
	if chosen == nil {
		return Output{}, newProviderError(b.ID(), 0, fmt.Sprintf("MCP tool returned no %s media", expectedKind), ErrInvalidResponse)
	}
	if int64(len(chosen.Data)) > maxBytes {
		return Output{}, ErrMediaTooLarge
	}
	mime, err := validateMediaBytes(chosen.Data, expectedKind)
	if err != nil {
		return Output{}, newProviderError(b.ID(), 0, err.Error(), err)
	}
	if transcript == "" && expectedKind == KindAudio {
		transcript = strings.TrimSpace(res.Text)
	}
	return Output{
		Kind:       expectedKind,
		Data:       chosen.Data,
		MIMEType:   mime,
		Provider:   b.ID(),
		Model:      model,
		Transcript: transcript,
		Extension:  ExtensionForMIME(mime),
	}, nil
}

// GenerateImage invokes the mapped MCP tool to generate an image.
func (b *MCPBridge) GenerateImage(ctx context.Context, req ImageRequest) (Output, error) {
	if err := b.ensureKind(KindImage); err != nil {
		return Output{}, err
	}
	args := b.baseArgs()
	for k, v := range StripInternalParams(req.Params) {
		args[k] = v
	}
	promptArg := strings.TrimSpace(b.cfg.Mapping.PromptArg)
	if promptArg == "" {
		promptArg = "prompt"
	}
	args[promptArg] = req.Prompt
	if req.Model != "" && strings.TrimSpace(b.cfg.Mapping.ModelArg) != "" {
		args[strings.TrimSpace(b.cfg.Mapping.ModelArg)] = req.Model
	}
	if req.AspectRatio != "" && strings.TrimSpace(b.cfg.Mapping.AspectRatioArg) != "" {
		args[strings.TrimSpace(b.cfg.Mapping.AspectRatioArg)] = req.AspectRatio
	}
	out, err := b.invoke(ctx, KindImage, req.Model, "", args, DefaultMaxImageBytes)
	if err != nil {
		return Output{}, err
	}
	w, h := aspectRatioToDimensions(req.AspectRatio, req.Width, req.Height)
	out.Width = w
	out.Height = h
	return out, nil
}

// GenerateVideo invokes the mapped MCP tool to generate a video (or I2V clip).
func (b *MCPBridge) GenerateVideo(ctx context.Context, req VideoRequest) (Output, error) {
	if err := b.ensureKind(KindVideo); err != nil {
		return Output{}, err
	}
	args := b.baseArgs()
	for k, v := range StripInternalParams(req.Params) {
		args[k] = v
	}
	promptArg := strings.TrimSpace(b.cfg.Mapping.PromptArg)
	if promptArg == "" {
		promptArg = "prompt"
	}
	args[promptArg] = req.Prompt
	if len(req.SourceImage) > 0 {
		imageArg := strings.TrimSpace(b.cfg.Mapping.ImageArg)
		if imageArg == "" {
			return Output{}, fmt.Errorf("%w: MCP tool %s has no imageArg mapping for image-to-video", ErrNotSupported, b.ID())
		}
		srcMIME := req.SourceMIME
		if srcMIME == "" {
			srcMIME = detectMIME(req.SourceImage)
		}
		if srcMIME == "" {
			srcMIME = "image/png"
		}
		args[imageArg] = "data:" + srcMIME + ";base64," + base64.StdEncoding.EncodeToString(req.SourceImage)
	}
	if req.Model != "" && strings.TrimSpace(b.cfg.Mapping.ModelArg) != "" {
		args[strings.TrimSpace(b.cfg.Mapping.ModelArg)] = req.Model
	}
	if req.AspectRatio != "" && strings.TrimSpace(b.cfg.Mapping.AspectRatioArg) != "" {
		args[strings.TrimSpace(b.cfg.Mapping.AspectRatioArg)] = req.AspectRatio
	}
	if req.DurationSeconds > 0 && strings.TrimSpace(b.cfg.Mapping.DurationArg) != "" {
		args[strings.TrimSpace(b.cfg.Mapping.DurationArg)] = req.DurationSeconds
	}
	out, err := b.invoke(ctx, KindVideo, req.Model, "", args, DefaultMaxVideoBytes)
	if err != nil {
		return Output{}, err
	}
	if req.DurationSeconds > 0 {
		out.DurationMS = int64(req.DurationSeconds) * 1000
	}
	return out, nil
}

// GenerateAudio invokes the mapped MCP tool to generate audio (TTS/SFX/music).
func (b *MCPBridge) GenerateAudio(ctx context.Context, req AudioRequest) (Output, error) {
	if err := b.ensureKind(KindAudio); err != nil {
		return Output{}, err
	}
	args := b.baseArgs()
	for k, v := range StripInternalParams(req.Params) {
		args[k] = v
	}
	promptArg := strings.TrimSpace(b.cfg.Mapping.PromptArg)
	if promptArg == "" {
		promptArg = "prompt"
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		text = req.Prompt
	}
	args[promptArg] = text
	if req.Model != "" && strings.TrimSpace(b.cfg.Mapping.ModelArg) != "" {
		args[strings.TrimSpace(b.cfg.Mapping.ModelArg)] = req.Model
	}
	if req.VoiceID != "" && strings.TrimSpace(b.cfg.Mapping.VoiceArg) != "" {
		args[strings.TrimSpace(b.cfg.Mapping.VoiceArg)] = req.VoiceID
	}
	if req.DurationSeconds > 0 && strings.TrimSpace(b.cfg.Mapping.DurationArg) != "" {
		args[strings.TrimSpace(b.cfg.Mapping.DurationArg)] = req.DurationSeconds
	}
	out, err := b.invoke(ctx, KindAudio, req.Model, req.Text, args, DefaultMaxAudioBytes)
	if err != nil {
		return Output{}, err
	}
	if req.DurationSeconds > 0 {
		out.DurationMS = int64(req.DurationSeconds) * 1000
	}
	return out, nil
}
