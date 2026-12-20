package main

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// Compile-time checks that real production types satisfy the narrow bridge interfaces.
var (
	_ antigravityQueue           = (*jobs.Queue)(nil)
	_ antigravityStateReader     = (*store.Store)(nil)
	_ provider.AntigravityRunner = (*workerAntigravityRunner)(nil)
)

type fakeAntigravityQueue struct {
	alive       bool
	aliveErr    error
	sendErr     error
	reply       jobs.Reply
	replyErr    error
	sentCmds    []jobs.Command
	waitedIDs   []string
	waitedTimes []time.Duration
}

func (f *fakeAntigravityQueue) WorkerAlive(context.Context) (bool, error) {
	return f.alive, f.aliveErr
}

func (f *fakeAntigravityQueue) SendCommand(_ context.Context, cmd jobs.Command) error {
	f.sentCmds = append(f.sentCmds, cmd)
	return f.sendErr
}

func (f *fakeAntigravityQueue) WaitReply(_ context.Context, commandID string, timeout time.Duration) (jobs.Reply, error) {
	f.waitedIDs = append(f.waitedIDs, commandID)
	f.waitedTimes = append(f.waitedTimes, timeout)
	return f.reply, f.replyErr
}

type fakeAntigravityStateReader struct {
	state *domain.AdapterState
	err   error
	seen  string
}

func (f *fakeAntigravityStateReader) GetAdapterState(_ context.Context, adapter string) (*domain.AdapterState, error) {
	f.seen = adapter
	return f.state, f.err
}

type fakeLocalAntigravityRunner struct {
	status      provider.AntigravityStatus
	probeResult provider.AntigravityProbeResult
	probeErr    error
	imageResult provider.AntigravityImageResult
	imageErr    error
	statusCalls int
	probeCalls  int
	imageCalls  int
	lastReq     provider.AntigravityImageRequest
}

func (f *fakeLocalAntigravityRunner) Status(context.Context) provider.AntigravityStatus {
	f.statusCalls++
	return f.status
}

func (f *fakeLocalAntigravityRunner) Probe(context.Context) (provider.AntigravityProbeResult, error) {
	f.probeCalls++
	return f.probeResult, f.probeErr
}

func (f *fakeLocalAntigravityRunner) GenerateImage(_ context.Context, req provider.AntigravityImageRequest) (provider.AntigravityImageResult, error) {
	f.imageCalls++
	f.lastReq = req
	return f.imageResult, f.imageErr
}

func TestWorkerAntigravityRunnerStatus(t *testing.T) {
	ctx := context.Background()
	localInstalled := provider.AntigravityStatus{
		Installed:     true,
		Authenticated: true,
		Version:       "1.2.3-local",
		Message:       "lokal bereit",
	}

	cases := []struct {
		name      string
		state     *domain.AdapterState
		stateErr  error
		local     provider.AntigravityStatus
		want      provider.AntigravityStatus
		wantLocal int
	}{
		{
			name:  "db UP",
			state: &domain.AdapterState{Adapter: "antigravity", Health: domain.HealthUp, InstalledVersion: "2.0.1"},
			want: provider.AntigravityStatus{
				Installed:     true,
				Authenticated: true,
				Version:       "2.0.1",
				Message:       "Antigravity CLI (agy) auf Worker bereit",
			},
		},
		{
			name:  "db PAUSED",
			state: &domain.AdapterState{Adapter: "antigravity", Health: domain.HealthPaused, InstalledVersion: "2.0.1"},
			want: provider.AntigravityStatus{
				Installed:     true,
				Authenticated: true,
				Version:       "2.0.1",
				Message:       "Antigravity CLI pausiert (Limit)",
			},
		},
		{
			name:  "db NOT_LOGGED_IN",
			state: &domain.AdapterState{Adapter: "antigravity", Health: domain.HealthNotLoggedIn, InstalledVersion: "2.0.0"},
			want: provider.AntigravityStatus{
				Installed:     true,
				Authenticated: false,
				Version:       "2.0.0",
				Message:       "Antigravity CLI (agy) ist installiert, aber nicht angemeldet (/llm).",
			},
		},
		{
			name:      "db NOT_INSTALLED without local",
			state:     &domain.AdapterState{Adapter: "antigravity", Health: domain.HealthNotInstalled},
			local:     provider.AntigravityStatus{Installed: false, Message: "missing"},
			wantLocal: 1,
			want: provider.AntigravityStatus{
				Installed:     false,
				Authenticated: false,
				Message:       "Antigravity CLI (agy) ist nicht installiert (/llm).",
			},
		},
		{
			name:      "db NOT_INSTALLED with local installed falls back",
			state:     &domain.AdapterState{Adapter: "antigravity", Health: domain.HealthNotInstalled},
			local:     localInstalled,
			wantLocal: 1,
			want:      localInstalled,
		},
		{
			name:      "db UNREACHABLE without local returns probe message",
			state:     &domain.AdapterState{Adapter: "antigravity", Health: domain.HealthUnreachable, InstalledVersion: "1.9.0", LastProbeMessage: "timeout"},
			local:     provider.AntigravityStatus{Installed: false},
			wantLocal: 1,
			want: provider.AntigravityStatus{
				Installed:     true,
				Authenticated: false,
				Version:       "1.9.0",
				Message:       "timeout",
			},
		},
		{
			name:      "db UNREACHABLE with local installed falls back",
			state:     &domain.AdapterState{Adapter: "antigravity", Health: domain.HealthUnreachable},
			local:     localInstalled,
			wantLocal: 1,
			want:      localInstalled,
		},
		{
			name:      "db error falls back to local",
			stateErr:  errors.New("db down"),
			local:     localInstalled,
			wantLocal: 1,
			want:      localInstalled,
		},
		{
			name:      "nil state falls back to local",
			local:     provider.AntigravityStatus{Installed: false, Message: "local missing"},
			wantLocal: 1,
			want:      provider.AntigravityStatus{Installed: false, Message: "local missing"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sr := &fakeAntigravityStateReader{state: tc.state, err: tc.stateErr}
			local := &fakeLocalAntigravityRunner{status: tc.local}
			r := &workerAntigravityRunner{
				states: sr,
				local:  local,
			}

			got := r.Status(ctx)
			if sr.seen != "antigravity" {
				t.Fatalf("queried adapter %q, want %q", sr.seen, "antigravity")
			}
			if got != tc.want {
				t.Fatalf("Status() = %+v, want %+v", got, tc.want)
			}
			if local.statusCalls != tc.wantLocal {
				t.Fatalf("local.Status calls = %d, want %d", local.statusCalls, tc.wantLocal)
			}
		})
	}
}

func TestWorkerAntigravityRunnerProbe(t *testing.T) {
	ctx := context.Background()

	t.Run("worker alive UP", func(t *testing.T) {
		q := &fakeAntigravityQueue{
			alive: true,
			reply: jobs.Reply{
				OK: true,
				State: &jobs.AdapterStateUpdate{
					Adapter: "antigravity",
					Health:  domain.HealthUp,
					Version: "3.1.4",
				},
			},
		}
		local := &fakeLocalAntigravityRunner{}
		r := &workerAntigravityRunner{
			queue: q,
			envFunc: func(_ context.Context, adapterID string) (map[string]string, error) {
				if adapterID != "antigravity" {
					t.Fatalf("envFunc adapter = %q, want antigravity", adapterID)
				}
				return map[string]string{"AGY_TOKEN": "secret"}, nil
			},
			local: local,
		}

		res, err := r.Probe(ctx)
		if err != nil {
			t.Fatalf("Probe() unexpected error: %v", err)
		}
		if local.probeCalls != 0 {
			t.Fatalf("expected no local probe call, got %d", local.probeCalls)
		}
		if len(q.sentCmds) != 1 {
			t.Fatalf("sent commands = %d, want 1", len(q.sentCmds))
		}
		cmd := q.sentCmds[0]
		if cmd.Type != jobs.CmdProbe || cmd.Adapter != "antigravity" || cmd.ID == "" {
			t.Fatalf("unexpected probe command: %+v", cmd)
		}
		if cmd.Env["AGY_TOKEN"] != "secret" {
			t.Fatalf("unexpected probe env: %+v", cmd.Env)
		}
		if len(q.waitedIDs) != 1 || q.waitedIDs[0] != cmd.ID || q.waitedTimes[0] != 25*time.Second {
			t.Fatalf("unexpected WaitReply args: ids=%v timeouts=%v", q.waitedIDs, q.waitedTimes)
		}
		if !res.OK || res.AuthMode != "cli" || res.Version != "3.1.4" || res.Message != "Antigravity CLI (agy) bereit" {
			t.Fatalf("unexpected probe result: %+v", res)
		}
		if !slices.Equal(res.Models, provider.AntigravityModels) {
			t.Fatalf("models = %v, want %v", res.Models, provider.AntigravityModels)
		}
	})

	t.Run("worker alive NOT_LOGGED_IN wraps ErrNotConfigured", func(t *testing.T) {
		q := &fakeAntigravityQueue{
			alive: true,
			reply: jobs.Reply{
				OK: true,
				State: &jobs.AdapterStateUpdate{
					Adapter: "antigravity",
					Health:  domain.HealthNotLoggedIn,
					Message: "login required",
				},
			},
		}
		r := &workerAntigravityRunner{queue: q, local: &fakeLocalAntigravityRunner{}}

		res, err := r.Probe(ctx)
		if !errors.Is(err, provider.ErrNotConfigured) {
			t.Fatalf("Probe() err = %v, want ErrNotConfigured", err)
		}
		if res.OK || res.AuthMode != "cli" || res.Message != "login required" {
			t.Fatalf("unexpected probe result: %+v", res)
		}
	})

	t.Run("worker alive PAUSED wraps ErrRateLimited", func(t *testing.T) {
		q := &fakeAntigravityQueue{
			alive: true,
			reply: jobs.Reply{
				OK: true,
				State: &jobs.AdapterStateUpdate{
					Adapter: "antigravity",
					Health:  domain.HealthPaused,
					Reason:  "quota exceeded",
				},
			},
		}
		r := &workerAntigravityRunner{queue: q, local: &fakeLocalAntigravityRunner{}}

		res, err := r.Probe(ctx)
		if !errors.Is(err, provider.ErrRateLimited) {
			t.Fatalf("Probe() err = %v, want ErrRateLimited", err)
		}
		if res.OK || res.Message != "quota exceeded" {
			t.Fatalf("unexpected probe result: %+v", res)
		}
	})

	t.Run("worker not alive falls back to local", func(t *testing.T) {
		q := &fakeAntigravityQueue{alive: false}
		want := provider.AntigravityProbeResult{OK: true, AuthMode: "cli", Version: "1.0.0", Message: "local"}
		local := &fakeLocalAntigravityRunner{probeResult: want}
		r := &workerAntigravityRunner{queue: q, local: local}

		got, err := r.Probe(ctx)
		if err != nil {
			t.Fatalf("Probe() unexpected error: %v", err)
		}
		if local.probeCalls != 1 || len(q.sentCmds) != 0 {
			t.Fatalf("localCalls=%d sentCmds=%d, want 1 and 0", local.probeCalls, len(q.sentCmds))
		}
		if got.Version != want.Version || got.Message != want.Message || !got.OK {
			t.Fatalf("Probe() = %+v, want %+v", got, want)
		}
	})

	t.Run("WorkerAlive error falls back to local", func(t *testing.T) {
		q := &fakeAntigravityQueue{aliveErr: errors.New("redis unavailable")}
		local := &fakeLocalAntigravityRunner{probeErr: provider.ErrNotConfigured}
		r := &workerAntigravityRunner{queue: q, local: local}

		_, err := r.Probe(ctx)
		if !errors.Is(err, provider.ErrNotConfigured) {
			t.Fatalf("Probe() err = %v, want ErrNotConfigured", err)
		}
		if local.probeCalls != 1 || len(q.sentCmds) != 0 {
			t.Fatalf("localCalls=%d sentCmds=%d, want 1 and 0", local.probeCalls, len(q.sentCmds))
		}
	})
}

func TestWorkerAntigravityRunnerGenerateImage(t *testing.T) {
	ctx := context.Background()
	sampleReq := provider.AntigravityImageRequest{
		Prompt:         "a minimal studio desk",
		NegativePrompt: "blurry",
		Model:          "gemini-4-hydrogen-medium",
		AspectRatio:    "16:9",
		Width:          1280,
		Height:         720,
		SourceImage:    []byte{0x89, 0x50, 0x4e, 0x47},
		SourceMIME:     "image/png",
		Timeout:        45 * time.Second,
	}

	t.Run("worker alive success", func(t *testing.T) {
		outBytes := []byte("fake-png-bytes")
		q := &fakeAntigravityQueue{
			alive: true,
			reply: jobs.Reply{
				OK: true,
				MediaImage: &jobs.MediaImageReply{
					Data:     outBytes,
					MIMEType: "image/png",
					Width:    1280,
					Height:   720,
					Model:    "gemini-4-hydrogen-medium",
					CostHint: "cli-included",
				},
			},
		}
		local := &fakeLocalAntigravityRunner{}
		r := &workerAntigravityRunner{
			queue: q,
			envFunc: func(_ context.Context, adapterID string) (map[string]string, error) {
				if adapterID != "antigravity" {
					t.Fatalf("envFunc adapter = %q, want antigravity", adapterID)
				}
				return map[string]string{"AGY_TOKEN": "tok"}, nil
			},
			local: local,
		}

		res, err := r.GenerateImage(ctx, sampleReq)
		if err != nil {
			t.Fatalf("GenerateImage() unexpected error: %v", err)
		}
		if local.imageCalls != 0 {
			t.Fatalf("expected no local call, got %d", local.imageCalls)
		}
		if len(q.sentCmds) != 1 {
			t.Fatalf("sent commands = %d, want 1", len(q.sentCmds))
		}
		cmd := q.sentCmds[0]
		if cmd.Type != jobs.CmdMediaImage || cmd.Adapter != "antigravity" || cmd.ID == "" {
			t.Fatalf("unexpected command: %+v", cmd)
		}
		if cmd.Env["AGY_TOKEN"] != "tok" {
			t.Fatalf("unexpected env: %+v", cmd.Env)
		}
		if cmd.MediaImage == nil {
			t.Fatalf("expected MediaImage payload")
		}
		if cmd.MediaImage.Prompt != sampleReq.Prompt ||
			cmd.MediaImage.NegativePrompt != sampleReq.NegativePrompt ||
			cmd.MediaImage.Model != sampleReq.Model ||
			cmd.MediaImage.AspectRatio != sampleReq.AspectRatio ||
			cmd.MediaImage.Width != sampleReq.Width ||
			cmd.MediaImage.Height != sampleReq.Height ||
			!bytes.Equal(cmd.MediaImage.SourceImage, sampleReq.SourceImage) ||
			cmd.MediaImage.SourceMIME != sampleReq.SourceMIME ||
			cmd.MediaImage.TimeoutSeconds != 45 {
			t.Fatalf("unexpected MediaImage command payload: %+v", cmd.MediaImage)
		}
		if len(q.waitedIDs) != 1 || q.waitedIDs[0] != cmd.ID || q.waitedTimes[0] != 60*time.Second {
			t.Fatalf("unexpected WaitReply args: ids=%v timeouts=%v", q.waitedIDs, q.waitedTimes)
		}
		if !bytes.Equal(res.Data, outBytes) || res.MIMEType != "image/png" || res.Width != 1280 || res.Height != 720 || res.Model != "gemini-4-hydrogen-medium" || res.CostHint != "cli-included" {
			t.Fatalf("unexpected image result: %+v", res)
		}
	})

	t.Run("default timeout when zero", func(t *testing.T) {
		q := &fakeAntigravityQueue{
			alive: true,
			reply: jobs.Reply{OK: true, MediaImage: &jobs.MediaImageReply{Data: []byte("ok"), MIMEType: "image/png"}},
		}
		r := &workerAntigravityRunner{queue: q, local: &fakeLocalAntigravityRunner{}}

		if _, err := r.GenerateImage(ctx, provider.AntigravityImageRequest{Prompt: "hello"}); err != nil {
			t.Fatalf("GenerateImage() unexpected error: %v", err)
		}
		wantWait := provider.DefaultAntigravityTimeout + 15*time.Second
		if q.waitedTimes[0] != wantWait {
			t.Fatalf("wait timeout = %v, want %v", q.waitedTimes[0], wantWait)
		}
		if q.sentCmds[0].MediaImage.TimeoutSeconds != int(provider.DefaultAntigravityTimeout/time.Second) {
			t.Fatalf("TimeoutSeconds = %d, want %d", q.sentCmds[0].MediaImage.TimeoutSeconds, int(provider.DefaultAntigravityTimeout/time.Second))
		}
	})

	errCases := []struct {
		name    string
		reply   jobs.Reply
		wantErr error
	}{
		{
			name:    "rate_limited",
			reply:   jobs.Reply{OK: false, Error: "429", MediaImage: &jobs.MediaImageReply{ErrorKind: "rate_limited"}},
			wantErr: provider.ErrRateLimited,
		},
		{
			name:    "too_large",
			reply:   jobs.Reply{OK: false, Error: "big", MediaImage: &jobs.MediaImageReply{ErrorKind: "too_large"}},
			wantErr: provider.ErrMediaTooLarge,
		},
		{
			name:    "not_installed",
			reply:   jobs.Reply{OK: false, Error: "no agy", MediaImage: &jobs.MediaImageReply{ErrorKind: "not_installed"}},
			wantErr: provider.ErrNotConfigured,
		},
		{
			name:    "not_logged_in",
			reply:   jobs.Reply{OK: false, Error: "auth", MediaImage: &jobs.MediaImageReply{ErrorKind: "not_logged_in"}},
			wantErr: provider.ErrNotConfigured,
		},
		{
			name:    "invalid_response",
			reply:   jobs.Reply{OK: false, Error: "bad json", MediaImage: &jobs.MediaImageReply{ErrorKind: "invalid_response"}},
			wantErr: provider.ErrInvalidResponse,
		},
		{
			name:    "ok true with nil MediaImage",
			reply:   jobs.Reply{OK: true, MediaImage: nil},
			wantErr: provider.ErrInvalidResponse,
		},
	}

	for _, tc := range errCases {
		t.Run("error kind "+tc.name, func(t *testing.T) {
			q := &fakeAntigravityQueue{alive: true, reply: tc.reply}
			r := &workerAntigravityRunner{queue: q, local: &fakeLocalAntigravityRunner{}}

			_, err := r.GenerateImage(ctx, sampleReq)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("GenerateImage() err = %v, want %v", err, tc.wantErr)
			}
		})
	}

	t.Run("worker alive unknown error kind returns error", func(t *testing.T) {
		q := &fakeAntigravityQueue{
			alive: true,
			reply: jobs.Reply{OK: false, Error: "boom", MediaImage: &jobs.MediaImageReply{ErrorKind: "unknown"}},
		}
		r := &workerAntigravityRunner{queue: q, local: &fakeLocalAntigravityRunner{}}

		_, err := r.GenerateImage(ctx, sampleReq)
		if err == nil {
			t.Fatalf("expected error, got nil")
		}
	})

	t.Run("worker not alive falls back to local", func(t *testing.T) {
		want := provider.AntigravityImageResult{Data: []byte("local-img"), MIMEType: "image/png", Model: "auto"}
		q := &fakeAntigravityQueue{alive: false}
		local := &fakeLocalAntigravityRunner{imageResult: want}
		r := &workerAntigravityRunner{queue: q, local: local}

		got, err := r.GenerateImage(ctx, sampleReq)
		if err != nil {
			t.Fatalf("GenerateImage() unexpected error: %v", err)
		}
		if local.imageCalls != 1 || len(q.sentCmds) != 0 {
			t.Fatalf("localCalls=%d sentCmds=%d, want 1 and 0", local.imageCalls, len(q.sentCmds))
		}
		if !bytes.Equal(got.Data, want.Data) || got.MIMEType != want.MIMEType {
			t.Fatalf("GenerateImage() = %+v, want %+v", got, want)
		}
		if local.lastReq.Prompt != sampleReq.Prompt {
			t.Fatalf("local req prompt = %q, want %q", local.lastReq.Prompt, sampleReq.Prompt)
		}
	})
}
