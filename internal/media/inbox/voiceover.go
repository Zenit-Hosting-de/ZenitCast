package inbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

var voiceIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func isValidVoiceID(id string) bool {
	return voiceIDRe.MatchString(id)
}

// DefaultElevenLabsBaseURL is the production ElevenLabs REST API base URL.
const DefaultElevenLabsBaseURL = "https://api.elevenlabs.io"

// DefaultElevenLabsVoiceID is the fallback voice ID used when none is configured.
const DefaultElevenLabsVoiceID = "EXAVITQu4vr4xnSDxMaL"

// VoiceoverRequest carries the input for automatic voiceover generation.
type VoiceoverRequest struct {
	ItemID   uuid.UUID
	DraftID  *uuid.UUID
	Text     string
	VoiceID  string
	Language string
}

// VoiceoverResult describes the synthesized voiceover artifact.
type VoiceoverResult struct {
	Status    string // "COMPLETED", "SKIPPED", "FAILED"
	AudioPath string
	MimeType  string
	Message   string
}

// VoiceoverSynthesizer abstracts voiceover synthesis (ElevenLabs or test double).
type VoiceoverSynthesizer interface {
	Configured() bool
	Synthesize(ctx context.Context, req VoiceoverRequest) (VoiceoverResult, error)
}

// ElevenLabsOptions configures ElevenLabsClient.
type ElevenLabsOptions struct {
	Credential     string
	DefaultVoiceID string
	BaseURL        string
	StorageDir     string
	ModelID        string
	HTTPClient     *http.Client
}

// ElevenLabsClient synthesizes voiceover MP3 clips via the ElevenLabs API.
type ElevenLabsClient struct {
	cred       string
	voiceID    string
	baseURL    string
	storageDir string
	modelID    string
	httpClient *http.Client
}

// NewElevenLabsClient builds an ElevenLabs voiceover client. When Credential
// is empty, Configured() returns false and Synthesize returns a SKIPPED result.
func NewElevenLabsClient(opts ElevenLabsOptions) *ElevenLabsClient {
	baseURL := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultElevenLabsBaseURL
	}
	voiceID := strings.TrimSpace(opts.DefaultVoiceID)
	if voiceID == "" {
		voiceID = DefaultElevenLabsVoiceID
	}
	modelID := strings.TrimSpace(opts.ModelID)
	if modelID == "" {
		modelID = "eleven_multilingual_v2"
	}
	hc := opts.HTTPClient
	if hc == nil {
		hc = &http.Client{
			Timeout: 45 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	return &ElevenLabsClient{
		cred:       strings.TrimSpace(opts.Credential),
		voiceID:    voiceID,
		baseURL:    baseURL,
		storageDir: opts.StorageDir,
		modelID:    modelID,
		httpClient: hc,
	}
}

// Configured reports whether an ElevenLabs credential is available.
func (c *ElevenLabsClient) Configured() bool {
	return c != nil && c.cred != ""
}

// Synthesize calls ElevenLabs text-to-speech and persists the resulting MP3
// inside StorageDir. Errors never contain the configured credential.
func (c *ElevenLabsClient) Synthesize(ctx context.Context, req VoiceoverRequest) (VoiceoverResult, error) {
	if !c.Configured() {
		return VoiceoverResult{
			Status:  "SKIPPED",
			Message: "ElevenLabs ist nicht konfiguriert (ZENITCAST_ELEVENLABS_API_KEY fehlt).",
		}, nil
	}
	if req.ItemID == uuid.Nil {
		return VoiceoverResult{
			Status:  "FAILED",
			Message: "Ungültige Media-Inbox-ID für Voiceover.",
		}, errors.New("elevenlabs missing item id")
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return VoiceoverResult{
			Status:  "SKIPPED",
			Message: "Kein Sprechertext für Voiceover vorhanden.",
		}, nil
	}
	voiceID := strings.TrimSpace(req.VoiceID)
	if voiceID == "" {
		voiceID = c.voiceID
	}
	if !isValidVoiceID(voiceID) {
		return VoiceoverResult{
			Status:  "FAILED",
			Message: "Ungültige ElevenLabs-Voice-ID.",
		}, errors.New("elevenlabs invalid voice id")
	}
	endpoint := c.baseURL + "/v1/text-to-speech/" + url.PathEscape(voiceID)
	payload, err := json.Marshal(map[string]any{
		"text":     text,
		"model_id": c.modelID,
		"voice_settings": map[string]any{
			"stability":        0.5,
			"similarity_boost": 0.75,
		},
	})
	if err != nil {
		return VoiceoverResult{Status: "FAILED"}, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return VoiceoverResult{Status: "FAILED"}, c.redactErr(err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "audio/mpeg")
	httpReq.Header.Set("xi-api-key", c.cred)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return VoiceoverResult{Status: "FAILED"}, fmt.Errorf("elevenlabs request failed: %w", c.redactErr(err))
	}
	defer resp.Body.Close()

	// Cap audio response at 20 MiB to stay bounded.
	const maxAudioBytes = 20 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAudioBytes+1))
	if err != nil {
		return VoiceoverResult{Status: "FAILED"}, fmt.Errorf("elevenlabs read response: %w", c.redactErr(err))
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return VoiceoverResult{
			Status:  "FAILED",
			Message: fmt.Sprintf("ElevenLabs antwortete mit HTTP %d.", resp.StatusCode),
		}, fmt.Errorf("elevenlabs http %d", resp.StatusCode)
	}
	if ct := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type"))); ct != "" &&
		!strings.HasPrefix(ct, "audio/") && !strings.HasPrefix(ct, "application/octet-stream") {
		return VoiceoverResult{
			Status:  "FAILED",
			Message: "Unerwarteter Inhaltstyp von ElevenLabs.",
		}, errors.New("elevenlabs unexpected content type")
	}
	if len(body) == 0 || int64(len(body)) > maxAudioBytes {
		return VoiceoverResult{
			Status:  "FAILED",
			Message: "Ungültige Audio-Antwort von ElevenLabs.",
		}, errors.New("elevenlabs invalid audio size")
	}

	if err := os.MkdirAll(c.storageDir, 0o750); err != nil {
		return VoiceoverResult{Status: "FAILED"}, err
	}
	tmp, err := os.CreateTemp(c.storageDir, ".voiceover-*")
	if err != nil {
		return VoiceoverResult{Status: "FAILED"}, err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return VoiceoverResult{Status: "FAILED"}, err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return VoiceoverResult{Status: "FAILED"}, err
	}
	_ = os.Chmod(tmpPath, 0o640)
	outPath := filepath.Join(c.storageDir, "voiceover_"+req.ItemID.String()+".mp3")
	if err := os.Rename(tmpPath, outPath); err != nil {
		_ = os.Remove(tmpPath)
		return VoiceoverResult{Status: "FAILED"}, err
	}
	return VoiceoverResult{
		Status:    "COMPLETED",
		AudioPath: outPath,
		MimeType:  "audio/mpeg",
		Message:   "ElevenLabs-Voiceover erfolgreich erstellt.",
	}, nil
}

func (c *ElevenLabsClient) redactErr(err error) error {
	if err == nil || c.cred == "" {
		return err
	}
	msg := err.Error()
	if !strings.Contains(msg, c.cred) {
		return err
	}
	return errors.New(strings.ReplaceAll(msg, c.cred, "***"))
}
