// Package worker is the worker role of ZenitCast: it consumes LLM jobs from
// Redis (at most queue.maxParallel at a time), routes them over the CLI
// adapters, publishes results, call records and adapter states, and serves
// the control channel for install/uninstall/login sessions, credential
// archive imports and health probes. It never needs database credentials.
package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/jobs"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm/router"
)

// AdapterFactory builds the adapter for one routed job adapter. env holds
// the injected secrets for it.
type AdapterFactory func(ja jobs.JobAdapter, env map[string]string) (llm.Adapter, error)

// Options configure a Worker.
type Options struct {
	Queue *jobs.Queue // required
	// Config returns the current "llm" configuration (read-only settings
	// service fed from Redis). Used for parallelism, probes and sessions.
	Config func() llm.Config // required
	// Presets resolves adapter configurations (embedded presets plus
	// <dataDir>/presets). Required.
	Presets             *llm.PresetRegistry
	AllowCustomCommands bool
	DataDir             string // default llm.DefaultDataDir
	SandboxRoot         string // default os.TempDir()
	Logger              *slog.Logger
	// ConsumerName identifies this worker in the consumer group (default
	// hostname).
	ConsumerName string

	// Heartbeat is the interval of the liveness key and of the touch that
	// keeps running jobs from being reclaimed (default 10s).
	Heartbeat time.Duration
	// ReclaimIdle is how long a delivered job may be idle before another
	// consumer takes it over (default 2m).
	ReclaimIdle time.Duration
	// MaxDeliveries fails a job that was delivered more often (default 3).
	MaxDeliveries int64
	// MaxDefer: a job whose candidates are all paused is deferred until
	// the earliest pause ends, if that is within MaxDefer of its enqueue
	// time (default 12h); otherwise it fails.
	MaxDefer time.Duration
	// CommandMaxAge: older control commands are rejected (default 2m).
	CommandMaxAge time.Duration
	// LoginTimeout kills login sessions (default 10m).
	LoginTimeout time.Duration
	// InstallTimeout kills install/uninstall sessions (default 30m).
	InstallTimeout time.Duration
	// ProbeTick is how often due health probes are checked (default 1m);
	// < 0 disables periodic probes.
	ProbeTick time.Duration
	// ProbeStartDelay postpones the first periodic probe after start
	// (default 45s, < 0 = none). It gives the app time to send the stored
	// adapter tokens with its own probes (the worker keeps them only in
	// memory), so token-based adapters are not reported as NOT_LOGGED_IN
	// after a restart.
	ProbeStartDelay time.Duration
	// ConfigPoll is how often the "llm" configuration (Config) is checked
	// for adapters that were added or enabled; those are probed right away
	// (default 1s, < 0 disables). The app probes them too, with their
	// stored token; whichever probe comes second is rejected or reports
	// the same state, so the UI no longer depends on which side saw the
	// change first.
	ConfigPoll time.Duration
	// ArchiveLimits for credential imports.
	ArchiveLimits ArchiveLimits
	// MaxArchiveBytes bounds the compressed archive (default 16 MiB).
	MaxArchiveBytes int

	// AdapterFactory overrides adapter construction (tests).
	AdapterFactory AdapterFactory
	// Router overrides the router (default: Redis state, default runner).
	Router *router.Router
	// Metrics records Prometheus metrics (optional).
	Metrics *Metrics
}

// Worker is the job and control-channel consumer.
type Worker struct {
	opts  Options
	q     *jobs.Queue
	state *router.RedisState
	rt    *router.Router
	log   *slog.Logger
	lim   *limiter

	envMu sync.RWMutex
	env   map[string]map[string]string // last injected secrets per adapter
	envAt map[string]time.Time         // timestamp of last applied secret state per adapter

	importMu    sync.Mutex
	importLocks map[string]*sync.Mutex // per-adapter serialization for CmdImport

	sessMu   sync.Mutex
	sessions map[string]*session

	probeMu   sync.Mutex
	lastProbe map[string]time.Time
	probing   map[string]bool

	wg sync.WaitGroup
}

// New validates the options and returns a Worker.
func New(opts Options) (*Worker, error) {
	if opts.Queue == nil || opts.Config == nil {
		return nil, errors.New("worker: Queue and Config are required")
	}
	if opts.Presets == nil && opts.AdapterFactory == nil {
		return nil, errors.New("worker: Presets are required")
	}
	if opts.DataDir == "" {
		opts.DataDir = llm.DefaultDataDir
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.ConsumerName == "" {
		h, _ := os.Hostname()
		if h == "" {
			h = "worker"
		}
		opts.ConsumerName = h
	}
	def := func(d *time.Duration, v time.Duration) {
		if *d == 0 {
			*d = v
		}
	}
	def(&opts.Heartbeat, 10*time.Second)
	def(&opts.ReclaimIdle, 2*time.Minute)
	def(&opts.MaxDefer, 12*time.Hour)
	def(&opts.CommandMaxAge, 2*time.Minute)
	def(&opts.LoginTimeout, 10*time.Minute)
	def(&opts.InstallTimeout, 30*time.Minute)
	def(&opts.ProbeTick, time.Minute)
	def(&opts.ProbeStartDelay, 45*time.Second)
	def(&opts.ConfigPoll, time.Second)
	if opts.MaxDeliveries <= 0 {
		opts.MaxDeliveries = 3
	}
	if opts.MaxArchiveBytes <= 0 {
		opts.MaxArchiveBytes = 16 << 20
	}
	w := &Worker{
		opts: opts, q: opts.Queue,
		state:       router.NewRedisState(opts.Queue.Redis(), opts.Queue.Keys().Prefix),
		log:         opts.Logger.With("component", "worker"),
		env:         map[string]map[string]string{},
		envAt:       map[string]time.Time{},
		importLocks: map[string]*sync.Mutex{},
		sessions:    map[string]*session{},
		lastProbe:   map[string]time.Time{},
		probing:     map[string]bool{},
	}
	w.rt = opts.Router
	if w.rt == nil {
		w.rt = router.New(w.state)
		w.rt.Logger = w.log
	}
	w.lim = newLimiter(func() int {
		n := opts.Config().Queue.MaxParallel
		if n < 1 {
			n = 1
		}
		return n
	})
	return w, nil
}

// State returns the Redis adapter state used by the router.
func (w *Worker) State() *router.RedisState { return w.state }

// Run processes jobs and control commands until ctx ends, then waits for
// running jobs and sessions to stop. Jobs interrupted by shutdown are not
// acknowledged and get reclaimed after a restart.
func (w *Worker) Run(ctx context.Context) error {
	if err := w.q.EnsureGroups(ctx); err != nil {
		return err
	}
	for _, d := range []string{llm.ToolsBinDir(w.opts.DataDir), llm.CLIHomeDir(w.opts.DataDir)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			w.log.Warn("create data directory", "dir", d, "err", err)
		}
	}
	w.log.Info("worker started", "consumer", w.opts.ConsumerName, "dataDir", w.opts.DataDir)
	w.endOrphanedSessions(ctx)
	w.goLoop(func() { w.q.RunMover(ctx, time.Second) })
	w.goLoop(func() { w.heartbeatLoop(ctx) })
	w.goLoop(func() { w.reclaimLoop(ctx) })
	w.goLoop(func() { w.controlLoop(ctx) })
	if w.opts.ProbeTick > 0 {
		w.goLoop(func() { w.probeLoop(ctx) })
	}
	if w.opts.ConfigPoll > 0 {
		w.goLoop(func() { w.configLoop(ctx) })
	}
	w.jobLoop(ctx)
	w.wg.Wait()
	w.log.Info("worker stopped")
	return nil
}

func (w *Worker) goLoop(fn func()) {
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		fn()
	}()
}

func (w *Worker) heartbeatLoop(ctx context.Context) {
	// Hostname and pid survive an in-place restart (same pod or container,
	// tini); the start time makes every start a new identity, so the app
	// sends the stored adapter tokens again.
	id := w.opts.ConsumerName + "/" + strconv.Itoa(os.Getpid()) + "/" + strconv.FormatInt(time.Now().UnixNano(), 36)
	t := time.NewTicker(w.opts.Heartbeat)
	defer t.Stop()
	wrote := false
	var warned time.Time
	for {
		// Only one worker is supported (one volume with the CLI logins,
		// sessions and probes kept in its memory). A second worker on the
		// same Redis overwrites this heartbeat between two ticks.
		if wrote {
			if other, err := w.q.WorkerID(ctx); err == nil && other != "" && other != id && time.Since(warned) >= conflictWarnEvery {
				w.log.Error("another worker uses the same Redis; ZenitCast supports exactly one worker, stop the others",
					"self", id, "other", other)
				warned = time.Now()
			}
		}
		if err := w.q.SetWorkerAlive(ctx, id, 3*w.opts.Heartbeat); err != nil {
			if ctx.Err() == nil {
				w.log.Warn("worker heartbeat", "err", err)
			}
		} else {
			wrote = true
		}
		select {
		case <-ctx.Done():
			clearCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_ = w.q.ClearWorkerAlive(clearCtx, id)
			cancel()
			return
		case <-t.C:
		}
	}
}

// conflictWarnEvery limits the log message about a second worker.
const conflictWarnEvery = 5 * time.Minute

func (w *Worker) jobLoop(ctx context.Context) {
	for ctx.Err() == nil {
		if !w.lim.acquire(ctx) {
			return
		}
		ds, err := w.q.Consume(ctx, w.opts.ConsumerName, 1, 2*time.Second)
		if err != nil || len(ds) == 0 {
			w.lim.release()
			if err != nil && ctx.Err() == nil {
				w.log.Warn("read jobs", "err", err)
				sleep(ctx, 2*time.Second)
			}
			continue
		}
		d := ds[0]
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			defer w.lim.release()
			w.handle(ctx, d)
		}()
	}
}

func (w *Worker) reclaimLoop(ctx context.Context) {
	t := time.NewTicker(max(w.opts.ReclaimIdle/2, time.Second))
	defer t.Stop()
	for {
		w.reclaimOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// reclaimOnce takes over stuck jobs and runs them (or fails them after
// MaxDeliveries).
func (w *Worker) reclaimOnce(ctx context.Context) {
	rs, err := w.q.Reclaim(ctx, w.opts.ConsumerName, w.opts.ReclaimIdle, 10)
	if err != nil {
		if ctx.Err() == nil {
			w.log.Warn("reclaim jobs", "err", err)
		}
		return
	}
	for _, r := range rs {
		if r.Deliveries > w.opts.MaxDeliveries {
			w.log.Error("job exceeded max deliveries", "job", r.Job.ID, "deliveries", r.Deliveries)
			if r.Err == nil {
				if err := w.publishFailure(ctx, r.Job, fmt.Sprintf("Job wurde %d-mal abgebrochen und wird nicht erneut versucht", r.Deliveries-1)); err != nil {
					w.log.Warn("leaving job unacked after publishFailure error", "job", r.Job.ID, "err", err)
					continue
				}
			}
			_ = w.q.Ack(ctx, r.StreamID)
			continue
		}
		w.log.Info("reclaimed stuck job", "job", r.Job.ID, "deliveries", r.Deliveries)
		if !w.lim.acquire(ctx) {
			return
		}
		d := r.Delivery
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			defer w.lim.release()
			w.handle(ctx, d)
		}()
	}
}

// handle runs one delivered job and acknowledges it.
func (w *Worker) handle(ctx context.Context, d jobs.Delivery) {
	if d.Err != nil {
		w.log.Error("drop malformed job", "id", d.StreamID, "err", d.Err)
		if d.Job.ID != [16]byte{} {
			if err := w.publishFailure(ctx, d.Job, "Job konnte nicht gelesen werden: "+d.Err.Error()); err != nil {
				w.log.Warn("leaving malformed job unacked after publishFailure error", "job", d.Job.ID, "err", err)
				return
			}
		}
		_ = w.q.Ack(ctx, d.StreamID)
		return
	}
	job := d.Job
	log := w.log.With("job", job.ID, "task", job.Task)
	if err := w.q.PublishMessage(ctx, jobs.Message{Kind: jobs.KindStarted, JobID: job.ID, Task: job.Task}); err != nil {
		log.Warn("publish started", "err", err)
	}

	hbCtx, stopHB := context.WithCancel(ctx)
	hbDone := make(chan struct{})
	go func() {
		defer close(hbDone)
		t := time.NewTicker(w.opts.Heartbeat)
		defer t.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-t.C:
				_ = w.q.Touch(hbCtx, w.opts.ConsumerName, d.StreamID)
			}
		}
	}()
	started := time.Now()
	res, out := w.Execute(ctx, job)
	stopHB()
	<-hbDone
	if ctx.Err() != nil {
		log.Info("job interrupted by shutdown; it will be reclaimed")
		return
	}
	states := changesToStates(out.Changes)
	if res == nil {
		// Every candidate is paused: defer until the earliest pause ends.
		job.Delivery++
		if err := w.q.PublishDelayed(ctx, job, out.ResumeAt); err != nil {
			log.Error("defer job", "err", err)
			return
		}
		// Ack before announcing, so observers never see the job both delayed and still pending.
		if err := w.q.Ack(ctx, d.StreamID); err != nil {
			log.Warn("ack deferred job", "err", err)
		}
		_ = w.q.PublishMessage(ctx, jobs.Message{Kind: jobs.KindDeferred, JobID: job.ID, Task: job.Task, Until: out.ResumeAt, States: states, Calls: out.Calls})
		log.Info("job deferred, all adapters paused", "until", out.ResumeAt)
		return
	}
	if err := w.q.PublishMessage(ctx, jobs.Message{Kind: jobs.KindResult, JobID: job.ID, Task: job.Task, Result: res, States: states}); err != nil {
		log.Error("publish result; job stays pending", "err", err)
		return
	}
	if err := w.q.Ack(ctx, d.StreamID); err != nil {
		log.Warn("ack job", "err", err)
	}
	w.opts.Metrics.observeJob(job.Task, res.Status, time.Since(started))
	log.Info("job finished", "status", res.Status, "adapter", res.Adapter, "calls", len(res.Calls), "duration", time.Since(started).Round(time.Millisecond))
}

// Execute runs a job through the router. It returns a nil Result when the
// job should be deferred until out.ResumeAt.
func (w *Worker) Execute(ctx context.Context, job jobs.Job) (*jobs.Result, router.Outcome) {
	// The app includes every enabled adapter whose secret lookup succeeded;
	// an empty map means the secret was cleared (revoked), while an omitted
	// adapter keeps the cached worker secret. Older timestamps are ignored.
	for _, ja := range job.Adapters {
		if !ja.Config.Enabled {
			continue
		}
		env, ok := job.Env[ja.ID]
		if !ok {
			continue
		}
		w.setEnvAt(ja.ID, env, envTimestamp(job, ja.ID))
	}
	fail := func(msg string) (*jobs.Result, router.Outcome) {
		return &jobs.Result{JobID: job.ID, Task: job.Task, Status: domain.JobFailed, Error: msg, FinishedAt: time.Now().UTC()}, router.Outcome{}
	}
	req := llm.Request{Task: job.Task, Prompt: job.Prompt, ExpectJSON: job.ExpectJSON}
	if len(job.Schema) > 0 && string(job.Schema) != "null" {
		s, err := llm.CompileSchema(job.Schema)
		if err != nil {
			return fail("Ungültiges Antwort-Schema: " + err.Error())
		}
		req.Schema = s
	}
	strategy := job.Strategy
	if !strategy.Valid() {
		strategy = llm.StrategyPrimaryFallback
	}
	plan := router.Plan{Task: job.Task, Strategy: strategy, Retry: job.Retry}
	for _, ja := range job.Adapters {
		c := router.Candidate{ID: ja.ID}
		if !ja.Config.Enabled {
			c.Err = errors.New("deaktiviert")
		} else {
			env, ok := job.Env[ja.ID]
			if !ok {
				env = w.getEnv(ja.ID)
			} else if at := envTimestamp(job, ja.ID); !at.IsZero() && w.isEnvStale(ja.ID, at) {
				env = w.getEnv(ja.ID)
			}
			c.Adapter, c.Err = w.buildAdapter(ja, env)
		}
		plan.Candidates = append(plan.Candidates, c)
	}
	jctx := ctx
	if job.Timeout > 0 {
		var cancel context.CancelFunc
		jctx, cancel = context.WithTimeout(ctx, job.Timeout)
		defer cancel()
	}
	out := w.rt.Execute(jctx, plan, req)
	for _, c := range out.Calls {
		w.opts.Metrics.observeCall(c)
	}
	if out.Status != llm.StatusSuccess && !out.ResumeAt.IsZero() && ctx.Err() == nil {
		enq := job.EnqueuedAt
		if enq.IsZero() {
			enq = time.Now()
		}
		if out.ResumeAt.Before(enq.Add(w.opts.MaxDefer)) {
			return nil, out
		}
	}
	res := &jobs.Result{JobID: job.ID, Task: job.Task, Calls: out.Calls, FinishedAt: time.Now().UTC()}
	if out.Status == llm.StatusSuccess {
		res.Status = domain.JobDone
		res.Adapter = out.Adapter
		res.Text = out.Result.Text
		res.JSON = out.Result.JSON
		for _, a := range out.Answers {
			res.Variants = append(res.Variants, jobs.Variant{Adapter: a.Adapter, Text: a.Result.Text, JSON: a.Result.JSON})
		}
	} else {
		res.Status = domain.JobFailed
		if out.Err != nil {
			res.Error = out.Err.Error()
		} else {
			res.Error = "kein Adapter hat geantwortet"
		}
	}
	return res, out
}

func (w *Worker) publishFailure(ctx context.Context, job jobs.Job, msg string) error {
	res := &jobs.Result{JobID: job.ID, Task: job.Task, Status: domain.JobFailed, Error: msg, FinishedAt: time.Now().UTC()}
	if err := w.q.PublishMessage(ctx, jobs.Message{Kind: jobs.KindResult, JobID: job.ID, Task: job.Task, Result: res}); err != nil {
		w.log.Error("publish failure", "job", job.ID, "err", err)
		return err
	}
	return nil
}

// resolve returns the resolved preset of a configured adapter.
func (w *Worker) resolve(id string, ac llm.AdapterConfig) (llm.Preset, error) {
	if w.opts.Presets == nil {
		return llm.Preset{}, errors.New("worker: no preset registry")
	}
	return w.opts.Presets.Resolve(id, ac, llm.ResolveOptions{AllowCustomCommands: w.opts.AllowCustomCommands})
}

func (w *Worker) buildAdapter(ja jobs.JobAdapter, env map[string]string) (llm.Adapter, error) {
	if w.opts.AdapterFactory != nil {
		return w.opts.AdapterFactory(ja, env)
	}
	return w.newCLIAdapter(ja.ID, ja.Config, env)
}

func (w *Worker) newCLIAdapter(id string, ac llm.AdapterConfig, env map[string]string) (*llm.CLIAdapter, error) {
	p, err := w.resolve(id, ac)
	if err != nil {
		return nil, err
	}
	return llm.NewCLIAdapter(p, llm.CLIOptions{
		DataDir: w.opts.DataDir, SandboxRoot: w.opts.SandboxRoot,
		Model: ac.Model, Timeout: ac.Timeout(), Env: env,
	})
}

func envTimestamp(job jobs.Job, adapterID string) time.Time {
	if at := job.EnvAt[adapterID]; !at.IsZero() {
		return at
	}
	return job.EnqueuedAt
}

func (w *Worker) isEnvStale(id string, at time.Time) bool {
	w.envMu.RLock()
	defer w.envMu.RUnlock()
	prev, ok := w.envAt[id]
	return ok && (at.IsZero() || at.Before(prev))
}

func (w *Worker) setEnv(id string, env map[string]string) {
	w.setEnvAt(id, env, time.Time{})
}

func (w *Worker) setEnvAt(id string, env map[string]string, at time.Time) {
	w.envMu.Lock()
	defer w.envMu.Unlock()
	if prev, ok := w.envAt[id]; ok && (at.IsZero() || at.Before(prev)) {
		return
	}
	if !at.IsZero() {
		w.envAt[id] = at
	}
	if len(env) == 0 {
		delete(w.env, id)
		return
	}
	w.env[id] = env
}

// pruneEnv drops the cached secrets of adapters that cfg no longer has or
// that are disabled: a login session or probe for them must not keep using
// a token the app would not send anymore. Re-enabling an adapter makes the
// app probe it with its stored token, which fills the cache again.
func (w *Worker) pruneEnv(cfg llm.Config) {
	w.envMu.Lock()
	defer w.envMu.Unlock()
	for id := range w.env {
		if ac, ok := cfg.Adapters[id]; !ok || !ac.Enabled {
			delete(w.env, id)
			delete(w.envAt, id)
		}
	}
	for id := range w.envAt {
		if ac, ok := cfg.Adapters[id]; !ok || !ac.Enabled {
			delete(w.envAt, id)
		}
	}
}

func (w *Worker) getEnv(id string) map[string]string {
	w.envMu.RLock()
	defer w.envMu.RUnlock()
	return w.env[id]
}

func (w *Worker) importLock(adapter string) *sync.Mutex {
	w.importMu.Lock()
	defer w.importMu.Unlock()
	mu, ok := w.importLocks[adapter]
	if !ok {
		mu = &sync.Mutex{}
		w.importLocks[adapter] = mu
	}
	return mu
}

func changesToStates(cs []router.StateChange) []jobs.AdapterStateUpdate {
	var out []jobs.AdapterStateUpdate
	for _, c := range cs {
		u := jobs.AdapterStateUpdate{Adapter: c.Adapter, Health: c.Health, Reason: c.Reason}
		if !c.PausedUntil.IsZero() {
			t := c.PausedUntil.UTC()
			u.PausedUntil = &t
		}
		if c.Health == domain.HealthNotInstalled {
			u.ClearVersion = true
		}
		out = append(out, u)
	}
	return out
}

// limiter bounds concurrent jobs to a dynamic maximum.
type limiter struct {
	max     func() int
	mu      sync.Mutex
	running int
	wake    chan struct{}
}

func newLimiter(max func() int) *limiter {
	return &limiter{max: max, wake: make(chan struct{}, 1)}
}

func (l *limiter) acquire(ctx context.Context) bool {
	for {
		l.mu.Lock()
		if l.running < l.max() {
			l.running++
			l.mu.Unlock()
			return true
		}
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			return false
		case <-l.wake:
		case <-time.After(time.Second): // picks up a raised maxParallel
		}
	}
}

func (l *limiter) release() {
	l.mu.Lock()
	l.running--
	l.mu.Unlock()
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// Running returns the number of running jobs.
func (w *Worker) Running() int {
	w.lim.mu.Lock()
	defer w.lim.mu.Unlock()
	return w.lim.running
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
