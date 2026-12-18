package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/store"
)

// ErrNoAdapters means the route of a task lists no adapter.
var ErrNoAdapters = errors.New("jobs: no adapter configured for task")

// ClientOptions configure a Client.
type ClientOptions struct {
	Queue *Queue
	Store *store.Store
	// Config returns the current "llm" configuration (e.g.
	// settings.Service.LLM).
	Config func() llm.Config
	// Presets, when set, resolves presets on the app side so the job
	// carries them (the worker re-resolves with its own registry).
	Presets             *llm.PresetRegistry
	AllowCustomCommands bool
	// Secrets, when set, returns injected environment variables for an
	// adapter (e.g. a decrypted CLI token). They travel only in Redis and
	// are never written to llm_job.
	Secrets func(ctx context.Context, adapterID string) (map[string]string, error)
	Logger  *slog.Logger
}

// Client enqueues LLM jobs (app side).
type Client struct {
	opts ClientOptions
	log  *slog.Logger
	rec  recovery
}

// NewClient validates the options.
func NewClient(opts ClientOptions) (*Client, error) {
	if opts.Queue == nil || opts.Store == nil || opts.Config == nil {
		return nil, errors.New("jobs: Queue, Store and Config are required")
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Client{opts: opts, log: opts.Logger.With("component", "jobs")}, nil
}

// Spec describes a job to enqueue.
type Spec struct {
	Task   string
	Prompt string
	// Schema is the JSON schema of the answer (optional).
	Schema json.RawMessage
	// Correlation is stored with the job and handed to the handler, e.g.
	// {"ideaId": "..."}. Any JSON-marshalable value; json.RawMessage and
	// []byte are taken as is.
	Correlation any
	ExpectJSON  bool
	// Route overrides the configured route for this job.
	Route *llm.RouteConfig
	// Delay postpones the job.
	Delay time.Duration
	// Timeout caps the whole job (0 = none).
	Timeout time.Duration
	// BeforePublish, when set, runs after the llm_job row is created (so its
	// ID satisfies foreign keys) and strictly before publishing the job to
	// Redis. On error the job row is marked FAILED and is not published.
	BeforePublish func(ctx context.Context, job *domain.LLMJob) error
}

// storedRequest is persisted in llm_job.request (no secrets, no presets).
type storedRequest struct {
	Prompt     string           `json:"prompt"`
	Schema     json.RawMessage  `json:"schema,omitempty"`
	ExpectJSON bool             `json:"expectJson,omitempty"`
	Adapters   []string         `json:"adapters"`
	Route      *llm.RouteConfig `json:"route,omitempty"`
	TimeoutNs  time.Duration    `json:"timeoutNs,omitempty"`
}

// Enqueue creates and queues a job for task with the configured route.
func (c *Client) Enqueue(ctx context.Context, task, prompt string, schema json.RawMessage, correlation any) (*domain.LLMJob, error) {
	return c.EnqueueSpec(ctx, Spec{Task: task, Prompt: prompt, Schema: schema, Correlation: correlation})
}

// EnqueueSpec creates the llm_job row (QUEUED) and publishes the job. If
// publishing fails, the row is marked FAILED and the error returned.
func (c *Client) EnqueueSpec(ctx context.Context, s Spec) (*domain.LLMJob, error) {
	if s.Task == "" {
		return nil, errors.New("jobs: task is required")
	}
	if len(s.Schema) > 0 {
		if _, err := llm.CompileSchema(s.Schema); err != nil {
			return nil, fmt.Errorf("jobs: schema: %w", err)
		}
	}
	corr, err := marshalAny(s.Correlation)
	if err != nil {
		return nil, fmt.Errorf("jobs: correlation: %w", err)
	}
	cfg := c.opts.Config()
	route := cfg.Route(s.Task)
	if s.Route != nil {
		route = *s.Route
	}
	if len(route.Adapters) == 0 {
		return nil, fmt.Errorf("%w %q", ErrNoAdapters, s.Task)
	}
	req := storedRequest{Prompt: s.Prompt, Schema: s.Schema, ExpectJSON: s.ExpectJSON,
		Adapters: route.Adapters, Route: s.Route, TimeoutNs: s.Timeout}
	reqJSON, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	row := &domain.LLMJob{Task: s.Task, Status: domain.JobQueued, Strategy: string(route.Strategy),
		Request: reqJSON, Correlation: corr}
	if err := c.opts.Store.CreateLLMJob(ctx, row); err != nil {
		return nil, err
	}
	if s.BeforePublish != nil {
		if err := s.BeforePublish(ctx, row); err != nil {
			res, _ := json.Marshal(StoredResult{Error: "Job konnte nicht vorbereitet werden: " + err.Error()})
			if updated, uerr := c.opts.Store.UpdateLLMJobStatus(context.WithoutCancel(ctx), row.ID, domain.JobQueued, domain.JobFailed, res); uerr == nil {
				*row = *updated
			}
			return row, err
		}
	}
	if err := c.publish(ctx, row, req, cfg, route, s.Delay); err != nil {
		return row, err
	}
	return row, nil
}

func (c *Client) publish(ctx context.Context, row *domain.LLMJob, req storedRequest, cfg llm.Config, route llm.RouteConfig, delay time.Duration) error {
	job := c.buildJob(ctx, row.ID, row.Task, req, cfg, route)
	var err error
	if delay > 0 {
		err = c.opts.Queue.PublishDelayed(ctx, job, time.Now().Add(delay))
	} else {
		err = c.opts.Queue.Publish(ctx, job)
	}
	if err == nil {
		return nil
	}
	res, _ := json.Marshal(StoredResult{Error: "Job konnte nicht in die Warteschlange gestellt werden: " + err.Error()})
	if updated, uerr := c.opts.Store.UpdateLLMJobStatus(context.WithoutCancel(ctx), row.ID, domain.JobQueued, domain.JobFailed, res); uerr == nil {
		*row = *updated
	}
	return fmt.Errorf("jobs: publish: %w", err)
}

// buildJob assembles the self-contained job message.
func (c *Client) buildJob(ctx context.Context, id uuid.UUID, task string, req storedRequest, cfg llm.Config, route llm.RouteConfig) Job {
	job := Job{
		ID: id, Task: task, Prompt: req.Prompt, Schema: req.Schema, ExpectJSON: req.ExpectJSON,
		Strategy: route.Strategy, Retry: cfg.Queue.Retry, Timeout: req.TimeoutNs, EnqueuedAt: time.Now().UTC(),
	}
	for _, aid := range route.Adapters {
		ac, ok := cfg.Adapters[aid]
		if !ok {
			// Unknown adapters are kept so the worker reports them.
			job.Adapters = append(job.Adapters, JobAdapter{ID: aid})
			continue
		}
		ja := JobAdapter{ID: aid, Config: ac}
		if c.opts.Presets != nil {
			if p, err := c.opts.Presets.Resolve(aid, ac, llm.ResolveOptions{AllowCustomCommands: c.opts.AllowCustomCommands}); err == nil {
				ja.Preset = &p
			}
		}
		job.Adapters = append(job.Adapters, ja)
		if c.opts.Secrets != nil && ac.Enabled {
			env, err := c.opts.Secrets(ctx, aid)
			if err != nil {
				c.log.Warn("load adapter secrets", "adapter", aid, "err", err)
			} else {
				if job.Env == nil {
					job.Env = map[string]map[string]string{}
				}
				if env == nil {
					env = map[string]string{} // explicitly present = cleared/revoked
				}
				job.Env[aid] = env
				if job.EnvAt == nil {
					job.EnvAt = map[string]time.Time{}
				}
				job.EnvAt[aid] = time.Now().UTC()
			}
		}
	}
	return job
}

// Retry re-queues a FAILED job with the current configuration.
func (c *Client) Retry(ctx context.Context, id uuid.UUID) (*domain.LLMJob, error) {
	row, err := c.opts.Store.GetLLMJob(ctx, id)
	if err != nil {
		return nil, err
	}
	var req storedRequest
	if err := json.Unmarshal(row.Request, &req); err != nil {
		return nil, fmt.Errorf("jobs: stored request of %s: %w", id, err)
	}
	// Check the route before requeueing: a job without adapters would stay
	// QUEUED without being published.
	cfg := c.opts.Config()
	route := cfg.Route(row.Task)
	if req.Route != nil {
		route = *req.Route
	}
	if len(route.Adapters) == 0 {
		return row, fmt.Errorf("%w %q", ErrNoAdapters, row.Task)
	}
	row, err = c.opts.Store.RequeueLLMJob(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := c.publish(ctx, row, req, cfg, route, 0); err != nil {
		return row, err
	}
	return row, nil
}

func marshalAny(v any) (json.RawMessage, error) {
	switch x := v.(type) {
	case nil:
		return nil, nil
	case json.RawMessage:
		if len(x) == 0 {
			return nil, nil
		}
		if !json.Valid(x) {
			return nil, errors.New("invalid JSON")
		}
		return x, nil
	case []byte:
		return marshalAny(json.RawMessage(x))
	default:
		return json.Marshal(v)
	}
}
