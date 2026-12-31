package provider

import (
	"context"
	"errors"
	"testing"
)

type fakePiperAudioProvider struct{}

func (fakePiperAudioProvider) ID() string          { return "piper" }
func (fakePiperAudioProvider) DisplayName() string { return "Piper TTS" }
func (fakePiperAudioProvider) Capabilities() Capabilities {
	return Capabilities{
		ID:             "piper",
		DisplayName:    "Piper TTS",
		Kinds:          []string{KindAudio},
		SupportsVoices: true,
	}
}
func (fakePiperAudioProvider) GenerateAudio(context.Context, AudioRequest) (Output, error) {
	return Output{Kind: KindAudio, MIMEType: "audio/wav", Provider: "piper"}, nil
}

func TestRegistryFallsBackToPiperForTTS(t *testing.T) {
	reg := NewRegistry()
	reg.SetRouting(RoutingConfig{
		AudioTTS: []string{"elevenlabs", "openai"},
	})
	reg.Register(fakePiperAudioProvider{})

	// Without explicit provider, missing TTS routes fall back to local Piper.
	got, err := reg.Resolve(KindAudio, "", AudioTTS, false)
	if err != nil {
		t.Fatalf("Resolve TTS fallback error: %v", err)
	}
	if len(got) != 1 || got[0].ID() != "piper" {
		t.Fatalf("Resolve TTS fallback = %v, want [piper]", got)
	}

	// Empty audioMode defaults to TTS and also falls back to Piper.
	gotEmpty, err := reg.Resolve(KindAudio, "", "", false)
	if err != nil || len(gotEmpty) != 1 || gotEmpty[0].ID() != "piper" {
		t.Fatalf("Resolve empty audioMode = %v err=%v, want [piper]", gotEmpty, err)
	}

	// SFX must NOT fall back to Piper TTS.
	if _, err := reg.Resolve(KindAudio, "", AudioSFX, false); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("Resolve SFX = %v, want ErrNotConfigured", err)
	}

	// Explicit missing provider must still return ErrNotConfigured.
	if _, err := reg.Resolve(KindAudio, "elevenlabs", AudioTTS, false); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("Resolve explicit missing = %v, want ErrNotConfigured", err)
	}
}
