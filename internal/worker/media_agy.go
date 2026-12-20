package worker

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/media/provider"
)

const (
	maxConcurrentMediaImage  = 2
	defaultMediaImageTimeout = 240 * time.Second
	maxMediaImageTimeout     = 1800 * time.Second
)

// newLocalAntigravityRunner constructs the runner used by CmdMediaImage.
// Package-level variable so unit tests can substitute a fake without spawning agy.
var newLocalAntigravityRunner = func(dataDir string, extraEnv map[string]string) provider.AntigravityRunner {
	r := provider.NewLocalAntigravityRunner(dataDir)
	r.ExtraEnv = extraEnv
	return r
}

var mediaImageSems sync.Map // map[*Worker]chan struct{}

func (w *Worker) mediaImageSem() chan struct{} {
	if v, ok := mediaImageSems.Load(w); ok {
		return v.(chan struct{})
	}
	ch := make(chan struct{}, maxConcurrentMediaImage)
	actual, _ := mediaImageSems.LoadOrStore(w, ch)
	return actual.(chan struct{})
}

func (w *Worker) handleMediaImage(ctx context.Context, cmd jobs.Command) {
	if w.isStaleCommand(cmd) {
		w.replyMediaImage(ctx, cmd.ID, jobs.Reply{
			OK:    false,
			Error: "command expired before worker could accept it",
		})
		return
	}
	if cmd.MediaImage == nil || strings.TrimSpace(cmd.MediaImage.Prompt) == "" {
		w.replyMediaImage(ctx, cmd.ID, jobs.Reply{
			OK:    false,
			Error: "image prompt is required",
		})
		return
	}

	sem := w.mediaImageSem()
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	default:
		w.replyMediaImage(ctx, cmd.ID, jobs.Reply{
			OK:         false,
			Error:      "worker busy: media image limit reached",
			MediaImage: &jobs.MediaImageReply{ErrorKind: "rate_limited"},
		})
		return
	}

	timeout := resolveMediaImageTimeout(cmd.MediaImage.TimeoutSeconds)
	env := mergeMediaImageEnv(w.getEnv("antigravity"), cmd.Env)
	runner := newLocalAntigravityRunner(w.opts.DataDir, env)
	if lr, ok := runner.(*provider.LocalAntigravityRunner); ok && lr != nil && lr.SandboxRoot == "" {
		lr.SandboxRoot = w.opts.SandboxRoot
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req := cmd.MediaImage
	res, err := runner.GenerateImage(runCtx, provider.AntigravityImageRequest{
		Prompt:         req.Prompt,
		NegativePrompt: req.NegativePrompt,
		Model:          req.Model,
		AspectRatio:    req.AspectRatio,
		Width:          req.Width,
		Height:         req.Height,
		SourceImage:    req.SourceImage,
		SourceMIME:     req.SourceMIME,
		Timeout:        timeout,
	})
	if err != nil {
		w.replyMediaImage(ctx, cmd.ID, jobs.Reply{
			OK:         false,
			Error:      err.Error(),
			MediaImage: &jobs.MediaImageReply{ErrorKind: mapMediaImageErrorKind(err)},
		})
		return
	}

	w.replyMediaImage(ctx, cmd.ID, jobs.Reply{
		OK: true,
		MediaImage: &jobs.MediaImageReply{
			Data:     res.Data,
			MIMEType: res.MIMEType,
			Width:    res.Width,
			Height:   res.Height,
			Model:    res.Model,
			CostHint: res.CostHint,
		},
	})
}

func (w *Worker) replyMediaImage(ctx context.Context, cmdID string, r jobs.Reply) {
	if cmdID == "" {
		return
	}
	if err := w.q.Reply(ctx, cmdID, r); err != nil {
		w.log.Warn("reply media image", "cmd", cmdID, "err", err)
	}
}

func resolveMediaImageTimeout(seconds int) time.Duration {
	if seconds <= 0 {
		return defaultMediaImageTimeout
	}
	d := time.Duration(seconds) * time.Second
	if d > maxMediaImageTimeout {
		return maxMediaImageTimeout
	}
	return d
}

func mergeMediaImageEnv(base, override map[string]string) map[string]string {
	if len(base) == 0 && len(override) == 0 {
		return nil
	}
	out := make(map[string]string, len(base)+len(override))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range override {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

func mapMediaImageErrorKind(err error) string {
	switch {
	case errors.Is(err, provider.ErrRateLimited):
		return "rate_limited"
	case errors.Is(err, provider.ErrMediaTooLarge):
		return "too_large"
	case errors.Is(err, provider.ErrNotConfigured):
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "not installed") || strings.Contains(msg, "nicht installiert") {
			return "not_installed"
		}
		return "not_logged_in"
	case errors.Is(err, provider.ErrInvalidResponse):
		return "invalid_response"
	default:
		return ""
	}
}
