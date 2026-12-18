package worker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
)

// ErrMediaNotConfigured is returned by the worker media boundary when no
// stateless media executor has been attached.
var ErrMediaNotConfigured = errors.New("worker: media executor not configured")

// MediaExecutor executes a single media job payload in a stateless worker
// context. Implementations must NOT access the application database or hold
// persisted provider credentials — any ephemeral credentials are scoped to the
// single invocation by the caller.
type MediaExecutor interface {
	ExecuteMediaJob(ctx context.Context, payload jobs.MediaJobPayload) (jobs.MediaJobStatus, error)
}

// MediaTaskHandler validates and delegates a media job payload to exec while
// preserving the worker's Zero-DB-Secret boundary. It never logs raw prompts
// or secret values and always returns a sanitized MediaJobStatus.
type MediaTaskHandler struct {
	exec MediaExecutor
}

// NewMediaTaskHandler wraps an optional MediaExecutor for worker dispatch.
// Passing nil produces a handler that reports ErrMediaNotConfigured cleanly.
func NewMediaTaskHandler(exec MediaExecutor) *MediaTaskHandler {
	return &MediaTaskHandler{exec: exec}
}

// Handle validates payload and delegates execution to the configured executor.
func (h *MediaTaskHandler) Handle(ctx context.Context, jobID string, payload jobs.MediaJobPayload) jobs.MediaJobStatus {
	now := time.Now().UTC()
	status := jobs.MediaJobStatus{
		JobID:     jobID,
		AssetID:   payload.AssetID,
		Status:    domain.MediaStatusFailed,
		UpdatedAt: now,
	}
	if !payload.Kind.Valid() {
		status.Error = fmt.Sprintf("invalid media kind %q", payload.Kind)
		return status
	}
	if h == nil || h.exec == nil {
		status.Error = ErrMediaNotConfigured.Error()
		return status
	}
	res, err := h.exec.ExecuteMediaJob(ctx, payload)
	if err != nil {
		status.Error = err.Error()
		status.UpdatedAt = time.Now().UTC()
		return status
	}
	if res.JobID == "" {
		res.JobID = jobID
	}
	if res.AssetID == uuidZero {
		res.AssetID = payload.AssetID
	}
	if res.UpdatedAt.IsZero() {
		res.UpdatedAt = time.Now().UTC()
	}
	return res
}

var uuidZero [16]byte
