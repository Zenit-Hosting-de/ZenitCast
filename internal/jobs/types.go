// Package jobs is the Redis transport between app and worker: the LLM job
// queue (stream <prefix>llm:jobs, consumer group "worker", results stream
// <prefix>llm:results, delayed ZSET <prefix>llm:delayed), the worker control
// stream for install/uninstall/login sessions, credential imports and health
// probes, plus the app-side Client (enqueue, retry) and ResultConsumer
// (persists results, call records and adapter states, then dispatches to
// per-task handlers).
//
// The worker never needs database credentials: everything it needs for a
// job travels inside the Job message.
package jobs

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

// Job is one LLM job as it travels through Redis. It is self-contained.
type Job struct {
	ID     uuid.UUID `json:"id"`
	Task   string    `json:"task"`
	Prompt string    `json:"prompt"`
	// Schema is the JSON schema of the expected answer (may be empty).
	Schema json.RawMessage `json:"schema,omitempty"`
	// ExpectJSON requires a JSON object even without Schema.
	ExpectJSON bool         `json:"expectJson,omitempty"`
	Strategy   llm.Strategy `json:"strategy"`
	// Adapters lists the candidates in route order.
	Adapters []JobAdapter    `json:"adapters"`
	Retry    llm.RetryConfig `json:"retry"`
	// Timeout caps the whole job (0 = no overall cap; every call still has
	// its adapter timeout).
	Timeout time.Duration `json:"timeoutNs,omitempty"`
	// Env holds injected secrets per adapter id (e.g. a CLI token) for
	// adapters whose secret lookup succeeded. An adapter present with an
	// empty map means its secret was intentionally cleared (revoked); an
	// omitted adapter means no lookup succeeded and workers keep their
	// cached secrets. It is never persisted in the database and the stream
	// entry is deleted after the job was processed.
	Env map[string]map[string]string `json:"env,omitempty"`
	// EnvAt records when the app read each adapter's secret state in Env.
	// Workers ignore updates older than the last applied timestamp for an
	// adapter so delayed or retried jobs cannot overwrite rotated secrets.
	EnvAt map[string]time.Time `json:"envAt,omitempty"`
	// Delivery is incremented whenever the job is re-queued (deferral,
	// reclaim); informational.
	Delivery   int       `json:"delivery,omitempty"`
	EnqueuedAt time.Time `json:"enqueuedAt"`
}

// JobAdapter is one routed adapter with its configuration entry.
type JobAdapter struct {
	ID     string            `json:"id"`
	Config llm.AdapterConfig `json:"config"`
	// Preset is the preset resolved by the app (merge patch applied), if
	// the app could resolve it. The worker re-resolves Config with its own
	// registry and policy whenever it has one; Preset is the fallback.
	Preset *llm.Preset `json:"preset,omitempty"`
}

// Variant is one successful answer of a fan-out job.
type Variant struct {
	Adapter string          `json:"adapter"`
	Text    string          `json:"text"`
	JSON    json.RawMessage `json:"json,omitempty"`
}

// Result is the outcome of a job, published by the worker.
type Result struct {
	JobID  uuid.UUID           `json:"jobId"`
	Task   string              `json:"task"`
	Status domain.LLMJobStatus `json:"status"` // DONE or FAILED
	// Adapter that produced the answer (primary-fallback, round-robin).
	Adapter string          `json:"adapter,omitempty"`
	Text    string          `json:"text,omitempty"`
	JSON    json.RawMessage `json:"json,omitempty"`
	// Variants holds every successful answer (fan-out: one per adapter;
	// other strategies: exactly the winning answer).
	Variants []Variant `json:"variants,omitempty"`
	Error    string    `json:"error,omitempty"`
	// Calls is every adapter invocation in order.
	Calls      []llm.CallRecord `json:"calls,omitempty"`
	FinishedAt time.Time        `json:"finishedAt"`
}

// StoredResult is what the app stores in llm_job.result (Result without
// the call records, which go to llm_call).
type StoredResult struct {
	Adapter  string          `json:"adapter,omitempty"`
	Text     string          `json:"text,omitempty"`
	JSON     json.RawMessage `json:"json,omitempty"`
	Variants []Variant       `json:"variants,omitempty"`
	Error    string          `json:"error,omitempty"`
}

// AdapterStateUpdate is a change of an adapter's visible state, published
// by the worker (probes, pauses, auth errors, installs) and persisted by the
// app into llm_adapter_state.
type AdapterStateUpdate struct {
	Adapter string               `json:"adapter"`
	Health  domain.AdapterHealth `json:"health"`
	// Version, when non-empty, updates installed_version.
	Version string `json:"version,omitempty"`
	// ClearVersion resets installed_version (after an uninstall).
	ClearVersion bool       `json:"clearVersion,omitempty"`
	PausedUntil  *time.Time `json:"pausedUntil,omitempty"`
	Reason       string     `json:"reason,omitempty"`
	ProbedAt     *time.Time `json:"probedAt,omitempty"`
	Message      string     `json:"message,omitempty"`
}

// MessageKind discriminates messages on the results stream.
type MessageKind string

const (
	// KindStarted: the worker picked up the job (QUEUED -> RUNNING).
	KindStarted MessageKind = "started"
	// KindDeferred: the job was put back into the delayed set because
	// every candidate is paused (RUNNING -> QUEUED).
	KindDeferred MessageKind = "deferred"
	// KindResult: final result (-> DONE/FAILED).
	KindResult MessageKind = "result"
	// KindState: adapter state change.
	KindState MessageKind = "state"
)

// Message is one entry of the results stream.
type Message struct {
	Kind   MessageKind          `json:"kind"`
	JobID  uuid.UUID            `json:"jobId,omitzero"`
	Task   string               `json:"task,omitempty"`
	Until  time.Time            `json:"until,omitzero"` // KindDeferred
	Result *Result              `json:"result,omitempty"`
	States []AdapterStateUpdate `json:"states,omitempty"`
	// Calls holds the invocations of a deferred attempt (KindDeferred);
	// a final result carries its calls in Result.
	Calls []llm.CallRecord `json:"calls,omitempty"`
}

// SessionKind is the kind of an interactive worker session.
type SessionKind string

const (
	SessionInstall   SessionKind = "install"
	SessionUninstall SessionKind = "uninstall"
	SessionLogin     SessionKind = "login"
)

// Valid reports whether k is a known session kind.
func (k SessionKind) Valid() bool {
	return k == SessionInstall || k == SessionUninstall || k == SessionLogin
}

// CommandType is the type of a worker control command.
type CommandType string

const (
	CmdSession    CommandType = "session"     // start install/uninstall/login
	CmdInput      CommandType = "input"       // one input line for a session
	CmdCancel     CommandType = "cancel"      // stop a session
	CmdProbe      CommandType = "probe"       // health probe now (reply)
	CmdImport     CommandType = "import"      // credential archive import (reply)
	CmdMediaImage CommandType = "media_image" // generate image via CLI adapter on worker (reply)
)

// MediaImageCommand carries an image generation request executed by a CLI
// adapter (such as agy) on the worker pod.
type MediaImageCommand struct {
	Prompt         string `json:"prompt"`
	NegativePrompt string `json:"negativePrompt,omitempty"`
	Model          string `json:"model,omitempty"`
	AspectRatio    string `json:"aspectRatio,omitempty"`
	Width          int    `json:"width,omitempty"`
	Height         int    `json:"height,omitempty"`
	SourceImage    []byte `json:"sourceImage,omitempty"`
	SourceMIME     string `json:"sourceMime,omitempty"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
}

// MediaImageReply carries the generated image bytes and metadata returned
// by CmdMediaImage.
type MediaImageReply struct {
	Data      []byte `json:"data,omitempty"`
	MIMEType  string `json:"mimeType,omitempty"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
	Model     string `json:"model,omitempty"`
	CostHint  string `json:"costHint,omitempty"`
	ErrorKind string `json:"errorKind,omitempty"` // "", "not_installed", "not_logged_in", "rate_limited", "too_large", "invalid_response"
}

// Command is one entry of the worker control stream.
type Command struct {
	ID        string      `json:"id"`
	Type      CommandType `json:"type"`
	Adapter   string      `json:"adapter,omitempty"`
	SessionID string      `json:"sessionId,omitempty"`
	Kind      SessionKind `json:"kind,omitempty"`
	Actor     string      `json:"actor,omitempty"`
	Text      string      `json:"text,omitempty"`
	// Data carries the credential archive (CmdImport).
	Data []byte `json:"data,omitempty"`
	// Env carries injected secrets for the adapter (CmdProbe).
	Env map[string]string `json:"env,omitempty"`
	// MediaImage carries the image generation request (CmdMediaImage).
	MediaImage *MediaImageCommand `json:"mediaImage,omitempty"`
	SentAt     time.Time          `json:"sentAt"`
}

// Reply answers a CmdProbe, CmdImport, or CmdMediaImage command.
type Reply struct {
	OK         bool                `json:"ok"`
	Error      string              `json:"error,omitempty"`
	State      *AdapterStateUpdate `json:"state,omitempty"`
	MediaImage *MediaImageReply    `json:"mediaImage,omitempty"`
}

// SessionEvent types.
const (
	EventOutput = "output"
	EventExit   = "exit"
)

// SessionEvent is one entry of a session output stream. The JSON shape is
// the WebSocket message of /api/ws/sessions/{id}.
type SessionEvent struct {
	Type string `json:"type"` // "output" | "exit"
	Text string `json:"text,omitempty"`
	Code int    `json:"code"`
}

// SessionMeta is stored when a session is started.
type SessionMeta struct {
	ID        string      `json:"id"`
	Adapter   string      `json:"adapter"`
	Kind      SessionKind `json:"kind"`
	Actor     string      `json:"actor"`
	StartedAt time.Time   `json:"startedAt"`
}
