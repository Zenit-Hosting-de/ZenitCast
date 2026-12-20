package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

func makeMinimalPNG(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.SetRGBA(0, 0, c)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode minimal png: %v", err)
	}
	return buf.Bytes()
}

type fakeAntigravityRunner struct {
	status      AntigravityStatus
	probeResult AntigravityProbeResult
	probeErr    error
	genResult   AntigravityImageResult
	genErr      error
	lastReq     AntigravityImageRequest
	genCalls    int
	probeCalls  int
	statusCalls int
}

func (f *fakeAntigravityRunner) Status(ctx context.Context) AntigravityStatus {
	f.statusCalls++
	return f.status
}

func (f *fakeAntigravityRunner) Probe(ctx context.Context) (AntigravityProbeResult, error) {
	f.probeCalls++
	return f.probeResult, f.probeErr
}

func (f *fakeAntigravityRunner) GenerateImage(ctx context.Context, req AntigravityImageRequest) (AntigravityImageResult, error) {
	f.genCalls++
	f.lastReq = req
	return f.genResult, f.genErr
}

func TestAntigravityCapabilitiesAndEmptyCredentials(t *testing.T) {
	p := NewAntigravity(ProviderConfig{}, WithAntigravityDataDir(t.TempDir()))
	if p == nil {
		t.Fatal("NewAntigravity returned nil")
	}
	if p.ID() != "antigravity" {
		t.Fatalf("ID() = %q, want %q", p.ID(), "antigravity")
	}
	if p.DisplayName() != "Antigravity (agy CLI)" {
		t.Fatalf("DisplayName() = %q, want %q", p.DisplayName(), "Antigravity (agy CLI)")
	}

	caps := p.Capabilities()
	if caps.ID != "antigravity" {
		t.Fatalf("caps.ID = %q, want %q", caps.ID, "antigravity")
	}
	if caps.DisplayName != "Antigravity (agy CLI)" {
		t.Fatalf("caps.DisplayName = %q, want %q", caps.DisplayName, "Antigravity (agy CLI)")
	}
	if !slices.Equal(caps.Kinds, []string{KindImage}) {
		t.Fatalf("caps.Kinds = %v, want [%q]", caps.Kinds, KindImage)
	}
	if !slices.Equal(caps.Models[KindImage], []string{
		AntigravityModelAuto,
		"gemini-4-neon-high",
		"gemini-4-carbon-high",
		"gemini-helium-high",
		"gemini-4-hydrogen-high",
	}) {
		t.Fatalf("caps.Models[%q] = %v, unexpected list", KindImage, caps.Models[KindImage])
	}
	if len(caps.AspectRatios) == 0 || !slices.Contains(caps.AspectRatios, "1:1") || !slices.Contains(caps.AspectRatios, "16:9") {
		t.Fatalf("caps.AspectRatios missing expected entries: %v", caps.AspectRatios)
	}
}

func TestAntigravityGenerateImageMock(t *testing.T) {
	pngBytes := makeMinimalPNG(t, color.RGBA{R: 0x10, G: 0x80, B: 0xf0, A: 0xff})

	t.Run("success", func(t *testing.T) {
		mock := &fakeAntigravityRunner{
			genResult: AntigravityImageResult{
				Data:     pngBytes,
				MIMEType: "image/png",
				Model:    "gemini-4-hydrogen-high",
				CostHint: "antigravity:cli",
			},
		}
		p := NewAntigravity(ProviderConfig{}, WithAntigravityRunner(mock))
		out, err := p.GenerateImage(context.Background(), ImageRequest{
			Prompt:      "a serene alpine lake at dawn",
			AspectRatio: "16:9",
		})
		if err != nil {
			t.Fatalf("GenerateImage() error: %v", err)
		}
		if mock.genCalls != 1 {
			t.Fatalf("expected 1 runner call, got %d", mock.genCalls)
		}
		if mock.lastReq.Model != AntigravityModelAuto {
			t.Fatalf("expected default model %q, got %q", AntigravityModelAuto, mock.lastReq.Model)
		}
		if !strings.Contains(mock.lastReq.Prompt, "35mm") {
			t.Fatalf("expected prompt to be enhanced with realism cues, got %q", mock.lastReq.Prompt)
		}
		if !strings.Contains(mock.lastReq.NegativePrompt, "plastic skin") {
			t.Fatalf("expected anti-artifact negative tokens, got %q", mock.lastReq.NegativePrompt)
		}
		if mock.lastReq.Timeout != DefaultAntigravityTimeout {
			t.Fatalf("expected timeout %s, got %s", DefaultAntigravityTimeout, mock.lastReq.Timeout)
		}
		if out.Kind != KindImage || out.MIMEType != "image/png" || out.Extension != ".png" {
			t.Fatalf("unexpected output metadata: %+v", out)
		}
		if out.Provider != "antigravity" || out.Model != "gemini-4-hydrogen-high" {
			t.Fatalf("unexpected provider/model: provider=%q model=%q", out.Provider, out.Model)
		}
		if out.CostHint != "antigravity:cli" {
			t.Fatalf("CostHint = %q, want %q", out.CostHint, "antigravity:cli")
		}
		if !bytes.Equal(out.Data, pngBytes) {
			t.Fatalf("returned image bytes mismatch")
		}
	})

	t.Run("legacy model upgraded and preset none respected", func(t *testing.T) {
		mock := &fakeAntigravityRunner{
			genResult: AntigravityImageResult{
				Data:     pngBytes,
				MIMEType: "image/png",
			},
		}
		p := NewAntigravity(ProviderConfig{}, WithAntigravityRunner(mock))
		out, err := p.GenerateImage(context.Background(), ImageRequest{
			Prompt:         "raw test prompt",
			NegativePrompt: "custom neg",
			Model:          "gemini-4-hydrogen-medium",
			Params:         map[string]any{"visualPreset": "none"},
		})
		if err != nil {
			t.Fatalf("GenerateImage() error: %v", err)
		}
		if mock.lastReq.Model != "gemini-4-hydrogen-high" {
			t.Fatalf("runner model = %q, want %q", mock.lastReq.Model, "gemini-4-hydrogen-high")
		}
		if out.Model != "gemini-4-hydrogen-high" {
			t.Fatalf("out.Model = %q, want %q", out.Model, "gemini-4-hydrogen-high")
		}
		if mock.lastReq.Prompt != "raw test prompt" || mock.lastReq.NegativePrompt != "custom neg" {
			t.Fatalf("expected preset none to keep prompt/negative unchanged, got %q / %q", mock.lastReq.Prompt, mock.lastReq.NegativePrompt)
		}
	})

	t.Run("empty prompt rejected", func(t *testing.T) {
		mock := &fakeAntigravityRunner{}
		p := NewAntigravity(ProviderConfig{}, WithAntigravityRunner(mock))
		_, err := p.GenerateImage(context.Background(), ImageRequest{Prompt: "   \t  "})
		if !errors.Is(err, ErrInvalidResponse) {
			t.Fatalf("expected ErrInvalidResponse, got %v", err)
		}
		if mock.genCalls != 0 {
			t.Fatalf("runner must not be called for empty prompt, got %d calls", mock.genCalls)
		}
	})

	t.Run("leading dash model rejected", func(t *testing.T) {
		mock := &fakeAntigravityRunner{}
		p := NewAntigravity(ProviderConfig{}, WithAntigravityRunner(mock))
		_, err := p.GenerateImage(context.Background(), ImageRequest{
			Prompt: "valid prompt",
			Model:  "--dangerously-skip-permissions",
		})
		if !errors.Is(err, ErrInvalidResponse) {
			t.Fatalf("expected ErrInvalidResponse, got %v", err)
		}
		if mock.genCalls != 0 {
			t.Fatalf("runner must not be called for leading-dash model, got %d calls", mock.genCalls)
		}
	})

	t.Run("magic bytes reject non-image and svg", func(t *testing.T) {
		badPayloads := []struct {
			name string
			data []byte
		}{
			{"html", []byte("<html><body>not an image</body></html>")},
			{"svg", []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)},
			{"plain-text", []byte("just text")},
			{"empty", nil},
		}
		for _, tc := range badPayloads {
			t.Run(tc.name, func(t *testing.T) {
				mock := &fakeAntigravityRunner{
					genResult: AntigravityImageResult{
						Data:     tc.data,
						MIMEType: "image/png",
					},
				}
				p := NewAntigravity(ProviderConfig{}, WithAntigravityRunner(mock))
				_, err := p.GenerateImage(context.Background(), ImageRequest{Prompt: "test"})
				if !errors.Is(err, ErrInvalidResponse) {
					t.Fatalf("%s: expected ErrInvalidResponse, got %v", tc.name, err)
				}
			})
		}
	})
}

func TestAntigravityTestConnection(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		mock := &fakeAntigravityRunner{
			probeResult: AntigravityProbeResult{
				OK:       true,
				AuthMode: "cli",
				Version:  "1.2.3",
				Models:   []string{AntigravityModelAuto, "gemini-4-hydrogen-high"},
			},
		}
		p := NewAntigravity(ProviderConfig{}, WithAntigravityRunner(mock))
		authMode, models, err := p.TestConnection(context.Background())
		if err != nil {
			t.Fatalf("TestConnection() error: %v", err)
		}
		if authMode != "cli" {
			t.Fatalf("authMode = %q, want %q", authMode, "cli")
		}
		if !slices.Equal(models, []string{AntigravityModelAuto, "gemini-4-hydrogen-high"}) {
			t.Fatalf("models = %v, want %v", models, mock.probeResult.Models)
		}
	})

	t.Run("probe error propagated", func(t *testing.T) {
		wantErr := errors.New("probe boom")
		mock := &fakeAntigravityRunner{probeErr: wantErr}
		p := NewAntigravity(ProviderConfig{}, WithAntigravityRunner(mock))
		_, _, err := p.TestConnection(context.Background())
		if !errors.Is(err, wantErr) {
			t.Fatalf("expected %v, got %v", wantErr, err)
		}
	})

	t.Run("not ok returns ErrNotConfigured", func(t *testing.T) {
		mock := &fakeAntigravityRunner{
			probeResult: AntigravityProbeResult{OK: false, Message: "not logged in"},
		}
		p := NewAntigravity(ProviderConfig{}, WithAntigravityRunner(mock))
		_, _, err := p.TestConnection(context.Background())
		if !errors.Is(err, ErrNotConfigured) {
			t.Fatalf("expected ErrNotConfigured, got %v", err)
		}
	})
}

func TestLoadContainedImageFileHardening(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	pngBytes := makeMinimalPNG(t, color.RGBA{R: 0xff, G: 0x33, B: 0x66, A: 0xff})

	t.Run("valid image inside root", func(t *testing.T) {
		imgPath := filepath.Join(root, "ok.png")
		if err := os.WriteFile(imgPath, pngBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		got, mime, err := loadContainedImageFile(imgPath, []string{root}, 1024)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if mime != "image/png" || !bytes.Equal(got, pngBytes) {
			t.Fatalf("unexpected result: mime=%q len=%d", mime, len(got))
		}
	})

	t.Run("rejects traversal outside allowedRoots", func(t *testing.T) {
		escaped := filepath.Join(outside, "escape.png")
		if err := os.WriteFile(escaped, pngBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		rel, err := filepath.Rel(root, escaped)
		if err != nil {
			t.Fatalf("filepath.Rel failed: %v", err)
		}
		traversal := filepath.Join(root, rel)
		if !strings.Contains(traversal, "..") {
			// On Windows, temp dirs might be on different volumes; use direct absolute path outside root.
			traversal = escaped
		}
		if _, _, err := loadContainedImageFile(traversal, []string{root}, 1024); !errors.Is(err, ErrInvalidResponse) {
			t.Fatalf("expected ErrInvalidResponse for traversal path %q, got %v", traversal, err)
		}
	})

	t.Run("rejects symlink pointing outside allowedRoots", func(t *testing.T) {
		target := filepath.Join(outside, "target.png")
		if err := os.WriteFile(target, pngBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(root, "link.png")
		if err := os.Symlink(target, link); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("skipping symlink test on Windows without symlink privilege: %v", err)
			}
			t.Fatalf("os.Symlink failed: %v", err)
		}
		if _, _, err := loadContainedImageFile(link, []string{root}, 1024); !errors.Is(err, ErrInvalidResponse) {
			t.Fatalf("expected ErrInvalidResponse for symlink escape, got %v", err)
		}
	})

	t.Run("rejects svg and html payloads", func(t *testing.T) {
		cases := []struct {
			name string
			body string
		}{
			{"svg", `<svg xmlns="http://www.w3.org/2000/svg"><rect width="1" height="1"/></svg>`},
			{"html", `<html><body><img src="x"></body></html>`},
		}
		for _, tc := range cases {
			p := filepath.Join(root, tc.name+".png")
			if err := os.WriteFile(p, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, _, err := loadContainedImageFile(p, []string{root}, 4096); !errors.Is(err, ErrInvalidResponse) {
				t.Fatalf("%s: expected ErrInvalidResponse, got %v", tc.name, err)
			}
		}
	})

	t.Run("rejects files larger than maxBytes", func(t *testing.T) {
		bigPath := filepath.Join(root, "big.png")
		if err := os.WriteFile(bigPath, pngBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		maxBytes := int64(len(pngBytes) - 1)
		if _, _, err := loadContainedImageFile(bigPath, []string{root}, maxBytes); !errors.Is(err, ErrMediaTooLarge) {
			t.Fatalf("expected ErrMediaTooLarge, got %v", err)
		}
	})
}

func TestAntigravityHelpers(t *testing.T) {
	t.Run("buildAntigravityImagePrompt", func(t *testing.T) {
		prompt := buildAntigravityImagePrompt(AntigravityImageRequest{
			Prompt:         "cyberpunk street market",
			NegativePrompt: "blurry, watermark",
			AspectRatio:    "16:9",
			Width:          1280,
			Height:         720,
		}, "/tmp/reference.png")
		for _, want := range []string{
			"Nano Banana 3",
			"without synthetic gloss or unwanted text",
			"cyberpunk street market",
			"Avoid: blurry, watermark",
			"Aspect ratio: 16:9",
			"Dimensions: 1280x720",
			"Reference image path: /tmp/reference.png",
		} {
			if !strings.Contains(prompt, want) {
				t.Errorf("prompt missing %q:\n%s", want, prompt)
			}
		}
	})

	t.Run("parseAntigravityStreamOutput", func(t *testing.T) {
		ndjson := strings.Join([]string{
			`{"event":"init","conversation_id":"conv-123"}`,
			`{"event":"step_update","subagent_info":{"subagents":[{"conversation_id":"sub-456"}]}}`,
			`{"event":"result","status":"ok","response":"/data/cli-home/.gemini/antigravity/brain/conv-123/out.png"}`,
		}, "\n")
		sum := parseAntigravityStreamOutput([]byte(ndjson))
		if sum.conversationID != "conv-123" {
			t.Fatalf("conversationID = %q, want conv-123", sum.conversationID)
		}
		if !slices.Equal(sum.subagentConvIDs, []string{"sub-456"}) {
			t.Fatalf("subagentConvIDs = %v, want [sub-456]", sum.subagentConvIDs)
		}
		if sum.status != "ok" || !strings.Contains(sum.response, "out.png") {
			t.Fatalf("unexpected summary: %+v", sum)
		}
	})

	t.Run("extractCandidateImagePaths", func(t *testing.T) {
		text := "Ignore https://example.com/nope.png and read file:///C:/tmp/a.png or /var/data/b.jpg"
		paths := extractCandidateImagePaths(text)
		if !slices.Contains(paths, "C:/tmp/a.png") || !slices.Contains(paths, "/var/data/b.jpg") {
			t.Fatalf("unexpected candidate paths: %v", paths)
		}
		for _, p := range paths {
			if strings.Contains(p, "example.com") {
				t.Fatalf("HTTP URL should not be extracted: %v", paths)
			}
		}
	})

	t.Run("classifyAntigravityError", func(t *testing.T) {
		kind, _ := classifyAntigravityError(1, "", "HTTP 429 quota exceeded", "")
		if kind != "rate_limited" {
			t.Fatalf("kind = %q, want rate_limited", kind)
		}
		kind, _ = classifyAntigravityError(1, "", "authentication required: please log in", "")
		if kind != "not_logged_in" {
			t.Fatalf("kind = %q, want not_logged_in", kind)
		}
	})

	t.Run("findNewestContainedImage honors exclude and notBefore", func(t *testing.T) {
		root := t.TempDir()
		pngBytes := makeMinimalPNG(t, color.RGBA{R: 0x00, G: 0xaa, B: 0x44, A: 0xff})
		refPath := filepath.Join(root, "reference.png")
		oldPath := filepath.Join(root, "old.png")
		newPath := filepath.Join(root, "new.png")
		for _, p := range []string{refPath, oldPath, newPath} {
			if err := os.WriteFile(p, pngBytes, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		base := time.Now().Truncate(time.Second)
		_ = os.Chtimes(oldPath, base.Add(-10*time.Second), base.Add(-10*time.Second))
		_ = os.Chtimes(newPath, base.Add(2*time.Second), base.Add(2*time.Second))
		_ = os.Chtimes(refPath, base.Add(5*time.Second), base.Add(5*time.Second))

		exclude := map[string]struct{}{refPath: {}}
		gotPath, gotData, gotMIME, err := findNewestContainedImage([]string{root}, base, exclude, 4096)
		if err != nil {
			t.Fatalf("findNewestContainedImage() error: %v", err)
		}
		if filepath.Base(gotPath) != "new.png" || gotMIME != "image/png" || !bytes.Equal(gotData, pngBytes) {
			t.Fatalf("unexpected newest image: path=%q mime=%q", gotPath, gotMIME)
		}
	})
}

func setupFakeAgyDataDir(t *testing.T) (dataDir string, binPath string) {
	t.Helper()
	dataDir = t.TempDir()
	binDir := filepath.Join(dataDir, "tools", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatalf("mkdir tools/bin: %v", err)
	}
	name := "agy"
	mode := os.FileMode(0o755)
	if runtime.GOOS == "windows" {
		name = "agy.exe"
		mode = 0o755
	}
	binPath = filepath.Join(binDir, name)
	if err := os.WriteFile(binPath, []byte("fake-agy"), mode); err != nil {
		t.Fatalf("write fake agy binary: %v", err)
	}
	return dataDir, binPath
}

func hasArg(argv []string, target string) bool {
	return slices.Contains(argv, target)
}

func argValue(argv []string, flag string) (string, bool) {
	for i := 0; i < len(argv)-1; i++ {
		if argv[i] == flag {
			return argv[i+1], true
		}
	}
	return "", false
}

func TestLocalAntigravityRunnerGenerateImage(t *testing.T) {
	pngBytes := makeMinimalPNG(t, color.RGBA{R: 0x3b, G: 0x82, B: 0xf6, A: 0xff})
	refBytes := makeMinimalPNG(t, color.RGBA{R: 0xef, G: 0x44, B: 0x44, A: 0xff})

	t.Run("auto model omits --model and never passes --dangerously-skip-permissions", func(t *testing.T) {
		for _, model := range []string{"", AntigravityModelAuto} {
			t.Run("model="+model, func(t *testing.T) {
				dataDir, _ := setupFakeAgyDataDir(t)
				runner := NewLocalAntigravityRunner(dataDir)
				var gotSpec llm.ProcessSpec
				runner.RunFunc = func(ctx context.Context, spec llm.ProcessSpec) (llm.ProcessResult, error) {
					gotSpec = spec
					outPath := filepath.Join(spec.Dir, "generated.png")
					if err := os.WriteFile(outPath, pngBytes, 0o600); err != nil {
						return llm.ProcessResult{}, err
					}
					line, _ := json.Marshal(map[string]any{
						"event":    "result",
						"status":   "ok",
						"response": outPath,
					})
					return llm.ProcessResult{Stdout: line, ExitCode: 0}, nil
				}

				res, err := runner.GenerateImage(context.Background(), AntigravityImageRequest{
					Prompt: "minimalist logo",
					Model:  model,
				})
				if err != nil {
					t.Fatalf("GenerateImage() error: %v", err)
				}
				if hasArg(gotSpec.Argv, "--model") {
					t.Fatalf("auto model must omit --model, got argv: %v", gotSpec.Argv)
				}
				if hasArg(gotSpec.Argv, "--dangerously-skip-permissions") {
					t.Fatalf("must NEVER pass --dangerously-skip-permissions, got argv: %v", gotSpec.Argv)
				}
				if res.MIMEType != "image/png" || !bytes.Equal(res.Data, pngBytes) {
					t.Fatalf("unexpected image result: mime=%q len=%d", res.MIMEType, len(res.Data))
				}
				if res.CostHint == "" {
					t.Fatalf("expected non-empty CostHint")
				}
			})
		}
	})

	t.Run("explicit model passes --model flag", func(t *testing.T) {
		dataDir, _ := setupFakeAgyDataDir(t)
		runner := NewLocalAntigravityRunner(dataDir)
		var gotSpec llm.ProcessSpec
		runner.RunFunc = func(ctx context.Context, spec llm.ProcessSpec) (llm.ProcessResult, error) {
			gotSpec = spec
			outPath := filepath.Join(spec.Dir, "out.png")
			if err := os.WriteFile(outPath, pngBytes, 0o600); err != nil {
				return llm.ProcessResult{}, err
			}
			line, _ := json.Marshal(map[string]any{
				"event":    "result",
				"status":   "ok",
				"response": outPath,
			})
			return llm.ProcessResult{Stdout: line, ExitCode: 0}, nil
		}

		res, err := runner.GenerateImage(context.Background(), AntigravityImageRequest{
			Prompt: "neon skyline",
			Model:  "gemini-4-hydrogen-high",
		})
		if err != nil {
			t.Fatalf("GenerateImage() error: %v", err)
		}
		gotModel, ok := argValue(gotSpec.Argv, "--model")
		if !ok || gotModel != "gemini-4-hydrogen-high" {
			t.Fatalf("expected --model gemini-4-hydrogen-high, got ok=%t val=%q argv=%v", ok, gotModel, gotSpec.Argv)
		}
		if hasArg(gotSpec.Argv, "--dangerously-skip-permissions") {
			t.Fatalf("must NEVER pass --dangerously-skip-permissions")
		}
		if res.Model != "gemini-4-hydrogen-high" {
			t.Fatalf("res.Model = %q, want gemini-4-hydrogen-high", res.Model)
		}
	})

	t.Run("negative prompt and reference image staging excluded from fallback pickup", func(t *testing.T) {
		dataDir, _ := setupFakeAgyDataDir(t)
		runner := NewLocalAntigravityRunner(dataDir)
		var gotPrompt string
		var refExisted bool
		runner.RunFunc = func(ctx context.Context, spec llm.ProcessSpec) (llm.ProcessResult, error) {
			gotPrompt, _ = argValue(spec.Argv, "-p")
			refPath := filepath.Join(spec.Dir, "reference.png")
			if data, err := os.ReadFile(refPath); err == nil && bytes.Equal(data, refBytes) {
				refExisted = true
			}
			// Do not produce a new image; reference.png must NOT be picked up by fallback.
			line, _ := json.Marshal(map[string]any{
				"event":    "result",
				"status":   "ok",
				"response": "done without saving a file",
			})
			return llm.ProcessResult{Stdout: line, ExitCode: 0}, nil
		}

		_, err := runner.GenerateImage(context.Background(), AntigravityImageRequest{
			Prompt:         "studio portrait",
			NegativePrompt: "blurry, extra fingers",
			SourceImage:    refBytes,
			SourceMIME:     "image/png",
		})
		if !refExisted {
			t.Fatalf("expected reference.png to be staged inside spec.Dir")
		}
		if !strings.Contains(gotPrompt, "Avoid: blurry, extra fingers") {
			t.Fatalf("expected negative prompt in CLI prompt, got: %q", gotPrompt)
		}
		if !strings.Contains(gotPrompt, "reference.png") {
			t.Fatalf("expected reference.png path in CLI prompt, got: %q", gotPrompt)
		}
		if !errors.Is(err, ErrInvalidResponse) {
			t.Fatalf("expected ErrInvalidResponse when only reference.png exists, got: %v", err)
		}
	})

	t.Run("NDJSON brain image returned and cleaned up", func(t *testing.T) {
		dataDir, _ := setupFakeAgyDataDir(t)
		runner := NewLocalAntigravityRunner(dataDir)
		convID := "11111111-2222-3333-4444-555555555555"
		brainDir := filepath.Join(dataDir, "cli-home", ".gemini", "antigravity", "brain", convID)
		brainImg := filepath.Join(brainDir, "generated_hero.png")

		runner.RunFunc = func(ctx context.Context, spec llm.ProcessSpec) (llm.ProcessResult, error) {
			if err := os.MkdirAll(brainDir, 0o700); err != nil {
				return llm.ProcessResult{}, err
			}
			if err := os.WriteFile(brainImg, pngBytes, 0o600); err != nil {
				return llm.ProcessResult{}, err
			}
			initLine, _ := json.Marshal(map[string]any{
				"event":           "init",
				"conversation_id": convID,
			})
			resLine, _ := json.Marshal(map[string]any{
				"event":    "result",
				"status":   "ok",
				"response": brainImg,
			})
			stdout := append(append(initLine, '\n'), resLine...)
			return llm.ProcessResult{Stdout: stdout, ExitCode: 0}, nil
		}

		res, err := runner.GenerateImage(context.Background(), AntigravityImageRequest{
			Prompt: "hero banner",
		})
		if err != nil {
			t.Fatalf("GenerateImage() error: %v", err)
		}
		if !bytes.Equal(res.Data, pngBytes) || res.MIMEType != "image/png" {
			t.Fatalf("unexpected image result: mime=%q len=%d", res.MIMEType, len(res.Data))
		}
		if _, err := os.Stat(brainImg); !os.IsNotExist(err) {
			t.Fatalf("expected brain image %q to be cleaned up, stat err=%v", brainImg, err)
		}
	})

	t.Run("fallback to findNewestContainedImage when response omits path", func(t *testing.T) {
		dataDir, _ := setupFakeAgyDataDir(t)
		runner := NewLocalAntigravityRunner(dataDir)
		convID := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
		brainDir := filepath.Join(dataDir, "cli-home", ".gemini", "antigravity-cli", "brain", convID)
		brainImg := filepath.Join(brainDir, "fallback_art.png")

		runner.RunFunc = func(ctx context.Context, spec llm.ProcessSpec) (llm.ProcessResult, error) {
			if err := os.MkdirAll(brainDir, 0o700); err != nil {
				return llm.ProcessResult{}, err
			}
			if err := os.WriteFile(brainImg, pngBytes, 0o600); err != nil {
				return llm.ProcessResult{}, err
			}
			initLine, _ := json.Marshal(map[string]any{
				"event":           "init",
				"conversation_id": convID,
			})
			resLine, _ := json.Marshal(map[string]any{
				"event":    "result",
				"status":   "ok",
				"response": "Image created successfully.",
			})
			stdout := append(append(initLine, '\n'), resLine...)
			return llm.ProcessResult{Stdout: stdout, ExitCode: 0}, nil
		}

		res, err := runner.GenerateImage(context.Background(), AntigravityImageRequest{
			Prompt: "abstract waves",
		})
		if err != nil {
			t.Fatalf("GenerateImage() error: %v", err)
		}
		if !bytes.Equal(res.Data, pngBytes) || res.MIMEType != "image/png" {
			t.Fatalf("unexpected fallback result: mime=%q len=%d", res.MIMEType, len(res.Data))
		}
		if _, err := os.Stat(brainImg); !os.IsNotExist(err) {
			t.Fatalf("expected fallback brain image %q to be cleaned up, stat err=%v", brainImg, err)
		}
	})

	t.Run("error classification and temp dir redaction", func(t *testing.T) {
		cases := []struct {
			name    string
			stderr  string
			wantErr error
		}{
			{"rate limit 429", "HTTP 429 Too Many Requests at ", ErrRateLimited},
			{"quota exceeded", "quota exceeded for project while reading ", ErrRateLimited},
			{"auth required", "authentication required in sandbox ", ErrNotConfigured},
			{"not logged in", "not logged in; config missing under ", ErrNotConfigured},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dataDir, _ := setupFakeAgyDataDir(t)
				runner := NewLocalAntigravityRunner(dataDir)
				var leakedTempDir string
				runner.RunFunc = func(ctx context.Context, spec llm.ProcessSpec) (llm.ProcessResult, error) {
					leakedTempDir = spec.Dir
					return llm.ProcessResult{
						ExitCode:   1,
						StderrTail: tc.stderr + spec.Dir,
					}, nil
				}

				_, err := runner.GenerateImage(context.Background(), AntigravityImageRequest{Prompt: "test"})
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("expected errors.Is(err, %v), got %v", tc.wantErr, err)
				}
				if leakedTempDir != "" && strings.Contains(err.Error(), leakedTempDir) {
					t.Fatalf("error message leaked temp dir %q: %v", leakedTempDir, err)
				}
			})
		}
	})
}

func TestLocalAntigravityRunnerProbe(t *testing.T) {
	dataDir, _ := setupFakeAgyDataDir(t)
	runner := NewLocalAntigravityRunner(dataDir)
	var gotSpec llm.ProcessSpec
	runner.RunFunc = func(ctx context.Context, spec llm.ProcessSpec) (llm.ProcessResult, error) {
		gotSpec = spec
		return llm.ProcessResult{
			Stdout:   []byte("agy 1.2.3\n"),
			ExitCode: 0,
		}, nil
	}

	res, err := runner.Probe(context.Background())
	if err != nil {
		t.Fatalf("Probe() error: %v", err)
	}
	if !res.OK || res.AuthMode != "cli" {
		t.Fatalf("unexpected probe result: %+v", res)
	}
	if res.Version != "agy 1.2.3" {
		t.Fatalf("res.Version = %q, want %q", res.Version, "agy 1.2.3")
	}
	if !hasArg(gotSpec.Argv, "--version") {
		t.Fatalf("expected --version arg, got %v", gotSpec.Argv)
	}
	if len(res.Models) == 0 || !slices.Contains(res.Models, AntigravityModelAuto) {
		t.Fatalf("expected models containing %q, got %v", AntigravityModelAuto, res.Models)
	}
}
