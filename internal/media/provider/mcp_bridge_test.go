package provider

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type fakeMCPCaller struct {
	lastServer string
	lastTool   string
	lastArgs   map[string]any
	result     MCPCallResult
	err        error
}

func (f *fakeMCPCaller) CallTool(ctx context.Context, serverID, toolName string, args map[string]any) (MCPCallResult, error) {
	f.lastServer = serverID
	f.lastTool = toolName
	f.lastArgs = args
	return f.result, f.err
}

func TestMCPBridgeImageVideoAudioI2V(t *testing.T) {
	// Image
	caller := &fakeMCPCaller{
		result: MCPCallResult{Media: []MCPMediaItem{{Kind: KindImage, MIMEType: "image/png", Data: testPNG}}},
	}
	imgBridge := NewMCPBridge(caller, MCPBridgeConfig{
		ServerID: "openart-mcp",
		ToolName: "generate_image",
		Mapping: MCPToolMapping{
			Kind:           KindImage,
			PromptArg:      "prompt",
			ModelArg:       "model",
			AspectRatioArg: "aspect_ratio",
			ExtraArgs:      map[string]any{"quality": "hd"},
		},
	})
	if imgBridge.ID() != "mcp:openart-mcp:generate_image" {
		t.Fatalf("unexpected ID: %s", imgBridge.ID())
	}
	out, err := imgBridge.GenerateImage(context.Background(), ImageRequest{Prompt: "forest", Model: "flux", AspectRatio: "4:5"})
	if err != nil || out.MIMEType != "image/png" || out.Provider != imgBridge.ID() {
		t.Fatalf("image failed: %+v err=%v", out, err)
	}
	if caller.lastArgs["quality"] != "hd" || caller.lastArgs["aspect_ratio"] != "4:5" || caller.lastArgs["model"] != "flux" {
		t.Fatalf("unexpected mapped args: %#v", caller.lastArgs)
	}

	// Video + I2V
	caller = &fakeMCPCaller{
		result: MCPCallResult{Media: []MCPMediaItem{{Kind: KindVideo, MIMEType: "video/mp4", Data: testMP4}}},
	}
	vidBridge := NewMCPBridge(caller, MCPBridgeConfig{
		ServerID: "vid-mcp",
		ToolName: "i2v",
		Mapping: MCPToolMapping{
			Kind:        KindVideo,
			PromptArg:   "prompt",
			ImageArg:    "image_url",
			DurationArg: "duration",
		},
	})
	vOut, err := vidBridge.GenerateVideo(context.Background(), VideoRequest{Prompt: "pan", SourceImage: testPNG, DurationSeconds: 5})
	if err != nil || vOut.MIMEType != "video/mp4" || vOut.DurationMS != 5000 {
		t.Fatalf("video I2V failed: %+v err=%v", vOut, err)
	}
	if imgArg, _ := caller.lastArgs["image_url"].(string); !strings.HasPrefix(imgArg, "data:image/png;base64,") {
		t.Fatalf("expected data URI in image_url arg, got: %#v", caller.lastArgs["image_url"])
	}

	// Audio
	caller = &fakeMCPCaller{
		result: MCPCallResult{Text: "spoken", Media: []MCPMediaItem{{Kind: KindAudio, MIMEType: "audio/wav", Data: testWAV}}},
	}
	audBridge := NewMCPBridge(caller, MCPBridgeConfig{
		ServerID: "aud-mcp",
		ToolName: "tts",
		Mapping:  MCPToolMapping{Kind: KindAudio, PromptArg: "text", VoiceArg: "voice_id"},
	})
	aOut, err := audBridge.GenerateAudio(context.Background(), AudioRequest{Text: "hello", VoiceID: "anna"})
	if err != nil || aOut.MIMEType != "audio/wav" || caller.lastArgs["voice_id"] != "anna" {
		t.Fatalf("audio failed: %+v err=%v", aOut, err)
	}

	// Kind mismatch
	_, err = imgBridge.GenerateVideo(context.Background(), VideoRequest{Prompt: "nope"})
	if !errors.Is(err, ErrNotSupported) {
		t.Fatalf("expected ErrNotSupported on kind mismatch, got %v", err)
	}

	// Bad magic bytes rejected even if server claims image/png
	caller = &fakeMCPCaller{
		result: MCPCallResult{Media: []MCPMediaItem{{Kind: KindImage, MIMEType: "image/png", Data: []byte("<html>nope</html>")}}},
	}
	badBridge := NewMCPBridge(caller, MCPBridgeConfig{ServerID: "s", ToolName: "t", Mapping: MCPToolMapping{Kind: KindImage}})
	_, err = badBridge.GenerateImage(context.Background(), ImageRequest{Prompt: "bad"})
	if !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse for bad MCP bytes, got %v", err)
	}

	// IsError flag
	caller = &fakeMCPCaller{result: MCPCallResult{IsError: true, Text: "boom"}}
	errBridge := NewMCPBridge(caller, MCPBridgeConfig{ServerID: "s", ToolName: "t", Mapping: MCPToolMapping{Kind: KindImage}})
	_, err = errBridge.GenerateImage(context.Background(), ImageRequest{Prompt: "err"})
	if !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse for IsError, got %v", err)
	}
}
