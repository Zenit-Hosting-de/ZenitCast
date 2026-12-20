package worker

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
)

type fakeAntigravityRunner struct {
	res provider.AntigravityImageResult
	err error
	fn  func(ctx context.Context, req provider.AntigravityImageRequest) (provider.AntigravityImageResult, error)

	called bool
	gotReq provider.AntigravityImageRequest
}

func (f *fakeAntigravityRunner) Status(context.Context) provider.AntigravityStatus {
	return provider.AntigravityStatus{}
}

func (f *fakeAntigravityRunner) Probe(context.Context) (provider.AntigravityProbeResult, error) {
	return provider.AntigravityProbeResult{}, nil
}

func (f *fakeAntigravityRunner) GenerateImage(ctx context.Context, req provider.AntigravityImageRequest) (provider.AntigravityImageResult, error) {
	f.called = true
	f.gotReq = req
	if f.fn != nil {
		return f.fn(ctx, req)
	}
	return f.res, f.err
}

func stubAntigravityRunner(t *testing.T, fn func(dataDir string, extraEnv map[string]string) provider.AntigravityRunner) {
	t.Helper()
	prev := newLocalAntigravityRunner
	newLocalAntigravityRunner = fn
	t.Cleanup(func() { newLocalAntigravityRunner = prev })
}

func TestHandleMediaImageSuccessAndEnvTimeout(t *testing.T) {
	w, q := newIdleWorker(t, nil, nil, nil)
	w.setEnv("antigravity", map[string]string{
		"TOKEN": "from-worker",
		"KEEP":  "keep-me",
	})

	imgBytes := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}
	fake := &fakeAntigravityRunner{
		res: provider.AntigravityImageResult{
			Data:     imgBytes,
			MIMEType: "image/png",
			Width:    1024,
			Height:   768,
			Model:    "imagen-test",
			CostHint: "cli-included",
		},
	}

	var gotDataDir string
	var gotEnv map[string]string
	stubAntigravityRunner(t, func(dataDir string, extraEnv map[string]string) provider.AntigravityRunner {
		gotDataDir = dataDir
		gotEnv = extraEnv
		return fake
	})

	ctx := context.Background()
	cmd := jobs.Command{
		ID:   "cmd-media-ok",
		Type: jobs.CmdMediaImage,
		Env: map[string]string{
			"TOKEN": "from-cmd",
			"KEEP":  "",
			"EXTRA": "added",
		},
		MediaImage: &jobs.MediaImageCommand{
			Prompt:         "a crisp minimalist studio desk",
			NegativePrompt: "blurry",
			Model:          "auto",
			AspectRatio:    "4:3",
			Width:          1024,
			Height:         768,
			SourceImage:    []byte("src"),
			SourceMIME:     "image/png",
			TimeoutSeconds: 9999,
		},
	}

	w.dispatch(ctx, cmd)

	r, err := q.WaitReply(ctx, cmd.ID, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !r.OK || r.Error != "" || r.MediaImage == nil {
		t.Fatalf("unexpected reply: %+v", r)
	}
	if !bytes.Equal(r.MediaImage.Data, imgBytes) ||
		r.MediaImage.MIMEType != "image/png" ||
		r.MediaImage.Width != 1024 ||
		r.MediaImage.Height != 768 ||
		r.MediaImage.Model != "imagen-test" ||
		r.MediaImage.CostHint != "cli-included" ||
		r.MediaImage.ErrorKind != "" {
		t.Fatalf("unexpected media reply payload: %+v", r.MediaImage)
	}
	if gotDataDir != w.opts.DataDir {
		t.Fatalf("dataDir = %q, want %q", gotDataDir, w.opts.DataDir)
	}
	if gotEnv["TOKEN"] != "from-cmd" || gotEnv["KEEP"] != "keep-me" || gotEnv["EXTRA"] != "added" {
		t.Fatalf("unexpected merged env: %#v", gotEnv)
	}
	if !fake.called {
		t.Fatal("expected runner to be called")
	}
	if fake.gotReq.Timeout != maxMediaImageTimeout {
		t.Fatalf("timeout = %s, want clamped %s", fake.gotReq.Timeout, maxMediaImageTimeout)
	}
	if fake.gotReq.Prompt != cmd.MediaImage.Prompt ||
		fake.gotReq.NegativePrompt != cmd.MediaImage.NegativePrompt ||
		fake.gotReq.Model != cmd.MediaImage.Model ||
		fake.gotReq.AspectRatio != cmd.MediaImage.AspectRatio ||
		!bytes.Equal(fake.gotReq.SourceImage, cmd.MediaImage.SourceImage) ||
		fake.gotReq.SourceMIME != cmd.MediaImage.SourceMIME {
		t.Fatalf("unexpected forwarded request: %+v", fake.gotReq)
	}
}

func TestHandleMediaImageValidationAndStale(t *testing.T) {
	w, q := newIdleWorker(t, nil, nil, nil)
	fake := &fakeAntigravityRunner{}
	stubAntigravityRunner(t, func(string, map[string]string) provider.AntigravityRunner {
		return fake
	})

	ctx := context.Background()
	tests := []struct {
		name string
		cmd  jobs.Command
		want string
	}{
		{
			name: "missing payload",
			cmd:  jobs.Command{ID: "cmd-nil", Type: jobs.CmdMediaImage},
			want: "prompt is required",
		},
		{
			name: "empty prompt",
			cmd:  jobs.Command{ID: "cmd-empty", Type: jobs.CmdMediaImage, MediaImage: &jobs.MediaImageCommand{Prompt: "   \t\n"}},
			want: "prompt is required",
		},
		{
			name: "stale command",
			cmd: jobs.Command{
				ID:         "cmd-stale",
				Type:       jobs.CmdMediaImage,
				SentAt:     time.Now().Add(-time.Hour),
				MediaImage: &jobs.MediaImageCommand{Prompt: "hello"},
			},
			want: "expired",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fake.called = false
			w.dispatch(ctx, tc.cmd)
			r, err := q.WaitReply(ctx, tc.cmd.ID, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if r.OK || !strings.Contains(r.Error, tc.want) {
				t.Fatalf("reply = %+v, want OK=false with error containing %q", r, tc.want)
			}
			if fake.called {
				t.Fatal("runner must not be called")
			}
		})
	}
}

func TestHandleMediaImageErrorKinds(t *testing.T) {
	w, q := newIdleWorker(t, nil, nil, nil)
	ctx := context.Background()

	tests := []struct {
		name     string
		err      error
		wantKind string
	}{
		{name: "rate_limited", err: fmt.Errorf("quota hit: %w", provider.ErrRateLimited), wantKind: "rate_limited"},
		{name: "too_large", err: fmt.Errorf("payload > cap: %w", provider.ErrMediaTooLarge), wantKind: "too_large"},
		{name: "not_installed_en", err: fmt.Errorf("agy not installed: %w", provider.ErrNotConfigured), wantKind: "not_installed"},
		{name: "not_installed_de", err: fmt.Errorf("CLI nicht installiert: %w", provider.ErrNotConfigured), wantKind: "not_installed"},
		{name: "not_logged_in", err: fmt.Errorf("no active session: %w", provider.ErrNotConfigured), wantKind: "not_logged_in"},
		{name: "invalid_response", err: fmt.Errorf("bad png: %w", provider.ErrInvalidResponse), wantKind: "invalid_response"},
		{name: "unmapped", err: fmt.Errorf("boom"), wantKind: ""},
	}

	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stubAntigravityRunner(t, func(string, map[string]string) provider.AntigravityRunner {
				return &fakeAntigravityRunner{err: tc.err}
			})
			cmd := jobs.Command{
				ID:         fmt.Sprintf("cmd-err-%d", i),
				Type:       jobs.CmdMediaImage,
				MediaImage: &jobs.MediaImageCommand{Prompt: "test prompt"},
			}
			w.dispatch(ctx, cmd)
			r, err := q.WaitReply(ctx, cmd.ID, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if r.OK || r.MediaImage == nil || r.MediaImage.ErrorKind != tc.wantKind {
				t.Fatalf("reply = %+v, want OK=false ErrorKind=%q", r, tc.wantKind)
			}
			if !strings.Contains(r.Error, tc.err.Error()) {
				t.Fatalf("reply error %q does not contain %q", r.Error, tc.err.Error())
			}
		})
	}
}

func TestHandleMediaImageConcurrencyLimit(t *testing.T) {
	w, q := newIdleWorker(t, nil, nil, nil)
	ctx := context.Background()

	release := make(chan struct{})
	started := make(chan struct{}, maxConcurrentMediaImage)
	stubAntigravityRunner(t, func(string, map[string]string) provider.AntigravityRunner {
		return &fakeAntigravityRunner{
			fn: func(ctx context.Context, _ provider.AntigravityImageRequest) (provider.AntigravityImageResult, error) {
				started <- struct{}{}
				<-release
				return provider.AntigravityImageResult{Data: []byte("ok"), MIMEType: "image/png"}, nil
			},
		}
	})

	for i := range maxConcurrentMediaImage {
		cmd := jobs.Command{
			ID:         fmt.Sprintf("cmd-busy-%d", i),
			Type:       jobs.CmdMediaImage,
			MediaImage: &jobs.MediaImageCommand{Prompt: "hold slot"},
		}
		go w.dispatch(ctx, cmd)
	}
	for range maxConcurrentMediaImage {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for in-flight image commands")
		}
	}

	overflow := jobs.Command{
		ID:         "cmd-busy-overflow",
		Type:       jobs.CmdMediaImage,
		MediaImage: &jobs.MediaImageCommand{Prompt: "should be rejected"},
	}
	w.dispatch(ctx, overflow)
	r, err := q.WaitReply(ctx, overflow.ID, time.Second)
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if r.OK || r.MediaImage == nil || r.MediaImage.ErrorKind != "rate_limited" {
		t.Fatalf("overflow reply = %+v, want OK=false ErrorKind=rate_limited", r)
	}

	for i := range maxConcurrentMediaImage {
		okReply, err := q.WaitReply(ctx, fmt.Sprintf("cmd-busy-%d", i), 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if !okReply.OK {
			t.Fatalf("in-flight reply %d = %+v, want OK=true", i, okReply)
		}
	}
}

func TestRejectOverloadedMediaImage(t *testing.T) {
	w, q := newIdleWorker(t, nil, nil, nil)
	ctx := context.Background()
	cmd := jobs.Command{ID: "cmd-overload-media", Type: jobs.CmdMediaImage}
	w.rejectOverloadedCommand(ctx, cmd)
	r, err := q.WaitReply(ctx, cmd.ID, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if r.OK || !strings.Contains(r.Error, "worker busy") {
		t.Fatalf("unexpected overload reply: %+v", r)
	}
}

func TestResolveMediaImageTimeout(t *testing.T) {
	tests := []struct {
		seconds int
		want    time.Duration
	}{
		{seconds: 0, want: defaultMediaImageTimeout},
		{seconds: -10, want: defaultMediaImageTimeout},
		{seconds: 30, want: 30 * time.Second},
		{seconds: 1800, want: maxMediaImageTimeout},
		{seconds: 5000, want: maxMediaImageTimeout},
	}
	for _, tc := range tests {
		if got := resolveMediaImageTimeout(tc.seconds); got != tc.want {
			t.Errorf("resolveMediaImageTimeout(%d) = %s, want %s", tc.seconds, got, tc.want)
		}
	}
}
