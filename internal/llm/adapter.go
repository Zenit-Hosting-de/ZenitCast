// Package llm implements the generic CLI adapter system of ZenitCast: the
// "llm" configuration document, adapter presets, the CLIAdapter that runs an
// agent CLI as a sandboxed subprocess, output parsers, JSON extraction,
// limit/auth detection, schema validation with one correction request, and
// health checks. It has no Redis or database dependencies; routing lives in
// package llm/router and persistence in the worker/app.
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// Status is the outcome of one adapter call.
type Status string

const (
	StatusSuccess       Status = "SUCCESS"
	StatusLimitReached  Status = "LIMIT_REACHED"
	StatusTimeout       Status = "TIMEOUT"
	StatusInvalidOutput Status = "INVALID_OUTPUT"
	StatusAuthError     Status = "AUTH_ERROR"
	StatusFailed        Status = "FAILED"
)

// CallStatus maps a Status to the persisted llm_call status.
func (s Status) CallStatus() domain.LLMCallStatus {
	switch s {
	case StatusSuccess:
		return domain.CallSuccess
	case StatusLimitReached:
		return domain.CallLimit
	case StatusTimeout:
		return domain.CallTimeout
	case StatusInvalidOutput:
		return domain.CallInvalidJSON
	case StatusAuthError:
		return domain.CallAuth
	default:
		return domain.CallError
	}
}

// Transient reports whether the status is worth a retry on the same adapter
// (timeouts and plain failures). Limits, auth errors and invalid output move
// on to the next candidate instead.
func (s Status) Transient() bool {
	return s == StatusTimeout || s == StatusFailed
}

// Sentinel errors carried in Result.Err (use errors.Is).
var (
	ErrNotInstalled     = errors.New("llm: cli command not found")
	ErrDangerousFlag    = errors.New("llm: --dangerously-skip-permissions is not allowed")
	ErrCustomCommand    = errors.New("llm: custom commands are disabled (set ZENITCAST_ALLOW_CUSTOM_COMMANDS=true)")
	ErrUnknownPreset    = errors.New("llm: unknown preset")
	ErrNoJSON           = errors.New("llm: no JSON object found in answer")
	ErrSchemaValidation = errors.New("llm: answer does not match schema")
	ErrOutputTruncated  = errors.New("llm: stdout exceeded size limit")
)

// Adapter is one LLM backend. Generate performs exactly one invocation; the
// correction request is the Runner's job.
type Adapter interface {
	ID() string
	Generate(ctx context.Context, req Request) Result
	Health(ctx context.Context) Health
}

// Request is one generation request.
type Request struct {
	Task   string // "ideas", "drafts", … (domain.Task*)
	Prompt string
	// Schema, if set, is the expected answer structure. The answer must then
	// contain a JSON value that validates against it.
	Schema *jsonschema.Schema
	// ExpectJSON requires a JSON object in the answer even without Schema.
	ExpectJSON bool
	Model      string        // overrides the adapter's configured model
	Timeout    time.Duration // overrides the adapter's configured timeout
	// Env holds explicitly injected environment variables for the CLI
	// process, e.g. an auth token. PATH and HOME cannot be overridden.
	Env map[string]string
	// Attempt is the retry attempt number (1-based) assigned by the caller;
	// it is copied into call records.
	Attempt int
}

// Result is the outcome of one invocation.
type Result struct {
	Status      Status
	Text        string          // extracted answer text
	JSON        json.RawMessage // validated answer JSON (when found)
	Raw         []byte          // stdout (size-limited)
	StderrTail  string          // tail of stderr; for logs and error detection only
	ExitCode    int             // -1 if the process did not exit normally
	Truncated   bool            // stdout exceeded the limit
	PausedUntil time.Time       // set when Status == StatusLimitReached
	Duration    time.Duration
	Err         error
}

// Health is the result of a health check.
type Health struct {
	Status      domain.AdapterHealth
	Version     string
	PausedUntil time.Time
	Message     string
	CheckedAt   time.Time
}
