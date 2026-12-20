package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// CLIOptions configure a CLIAdapter.
type CLIOptions struct {
	DataDir     string            // default DefaultDataDir ("/data")
	SandboxRoot string            // parent of per-call sandboxes, default os.TempDir()
	Model       string            // default model ("" = CLI default)
	Timeout     time.Duration     // default per-call timeout, default DefaultTimeout
	MaxStdout   int               // default DefaultMaxStdout
	MaxStderr   int               // default DefaultMaxStderr
	KillGrace   time.Duration     // default DefaultKillGrace (5s)
	Env         map[string]string // injected into every call (e.g. an auth token)
}

// CLIAdapter is the generic adapter that runs an agent CLI described by a
// (resolved) preset.
type CLIAdapter struct {
	preset   Preset
	opts     CLIOptions
	parser   OutputParser
	detector *Detector
	now      func() time.Time
}

var _ Adapter = (*CLIAdapter)(nil)

// NewCLIAdapter builds an adapter from a resolved preset (see
// PresetRegistry.Resolve). The adapter id is preset.ID.
func NewCLIAdapter(p Preset, opts CLIOptions) (*CLIAdapter, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	parser, err := NewParser(p.Invoke.Parser, p.Invoke.ParserOptions)
	if err != nil {
		return nil, err
	}
	det, err := NewDetector(p)
	if err != nil {
		return nil, err
	}
	if opts.DataDir == "" {
		opts.DataDir = DefaultDataDir
	}
	if opts.SandboxRoot == "" {
		opts.SandboxRoot = os.TempDir()
	}
	if opts.Timeout <= 0 {
		opts.Timeout = DefaultTimeout
	}
	return &CLIAdapter{preset: p, opts: opts, parser: parser, detector: det, now: time.Now}, nil
}

// NewCLIAdapterFromConfig resolves adapter id of cfg against reg and builds
// the adapter; model and timeout come from the adapter config.
func NewCLIAdapterFromConfig(reg *PresetRegistry, id string, ac AdapterConfig, ro ResolveOptions, opts CLIOptions) (*CLIAdapter, error) {
	p, err := reg.Resolve(id, ac, ro)
	if err != nil {
		return nil, err
	}
	if ac.Model != "" {
		opts.Model = ac.Model
	}
	opts.Timeout = ac.Timeout()
	return NewCLIAdapter(p, opts)
}

func (a *CLIAdapter) ID() string { return a.preset.ID }

// Preset returns the resolved preset.
func (a *CLIAdapter) Preset() Preset { return clonePreset(a.preset) }

// Detector returns the adapter's limit/auth detector.
func (a *CLIAdapter) Detector() *Detector { return a.detector }

// BuildArgs returns argv (without the command) for a prompt and model.
func (a *CLIAdapter) BuildArgs(prompt, model string) ([]string, error) {
	args, _, err := a.buildArgs(prompt, model)
	return args, err
}

// buildArgs also returns the indices (into args) of arguments that carry the
// prompt. Those are data and exempt from the dangerous-flag check, which is
// applied to the templates before substitution instead.
func (a *CLIAdapter) buildArgs(prompt, model string) ([]string, []int, error) {
	inv := a.preset.Invoke
	if err := CheckCommand(append([]string{inv.Command, model}, inv.Args...)); err != nil {
		return nil, nil, err
	}
	if strings.HasPrefix(model, "-") {
		return nil, nil, fmt.Errorf("llm: invalid model %q: must not start with '-'", model)
	}
	args := make([]string, 0, len(inv.Args)+3)
	var dataIdx []int
	replaced := false
	for _, arg := range inv.Args {
		if inv.PromptVia == PromptViaArg && strings.Contains(arg, PromptPlaceholder) {
			if arg == PromptPlaceholder && strings.HasPrefix(prompt, "-") {
				return nil, nil, errors.New("llm: prompt must not start with '-' when passed via placeholder")
			}
			arg = strings.ReplaceAll(arg, PromptPlaceholder, prompt)
			replaced = true
			dataIdx = append(dataIdx, len(args))
		}
		args = append(args, arg)
	}
	appendModel := func() {
		if model != "" && inv.ModelArg != "" {
			if strings.Contains(inv.ModelArg, "{model}") {
				args = append(args, strings.ReplaceAll(inv.ModelArg, "{model}", model))
			} else {
				args = append(args, inv.ModelArg, model)
			}
		}
	}
	if inv.PromptVia == PromptViaArg && !replaced {
		appendModel()
		if !slices.Contains(args, "--") {
			args = append(args, "--")
		}
		dataIdx = append(dataIdx, len(args))
		args = append(args, prompt)
	} else {
		appendModel()
	}
	// Check assembled non-data argv so combinations such as
	// ModelArg="--permission-mode" with model="bypassPermissions" are rejected
	// even when BuildArgs is called without RunProcess.
	if err := CheckCommand(maskArgs(append([]string{inv.Command}, args...), shift(dataIdx, 1))); err != nil {
		return nil, nil, err
	}
	return args, dataIdx, nil
}

// Generate performs one CLI invocation: sandbox, process, parsing, limit/auth
// detection, JSON extraction and schema validation.
func (a *CLIAdapter) Generate(ctx context.Context, req Request) Result {
	start := a.now()
	res := Result{ExitCode: -1}
	finish := func() Result {
		res.Duration = time.Since(start)
		return res
	}
	model := req.Model
	if model == "" {
		model = a.opts.Model
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = a.opts.Timeout
	}
	args, dataIdx, err := a.buildArgs(req.Prompt, model)
	if err != nil {
		res.Status, res.Err = StatusFailed, err
		return finish()
	}

	if err := os.MkdirAll(CLIHomeDir(a.opts.DataDir), 0o700); err != nil {
		res.Status, res.Err = StatusFailed, fmt.Errorf("llm: cli home: %w", err)
		return finish()
	}
	if err := os.MkdirAll(a.opts.SandboxRoot, 0o700); err != nil {
		res.Status, res.Err = StatusFailed, fmt.Errorf("llm: sandbox root: %w", err)
		return finish()
	}
	sandbox, err := os.MkdirTemp(a.opts.SandboxRoot, "zc-call-")
	if err != nil {
		res.Status, res.Err = StatusFailed, fmt.Errorf("llm: sandbox: %w", err)
		return finish()
	}
	defer os.RemoveAll(sandbox)
	if err := os.Chmod(sandbox, 0o700); err != nil {
		res.Status, res.Err = StatusFailed, fmt.Errorf("llm: sandbox: %w", err)
		return finish()
	}

	var stdin io.Reader
	if a.preset.Invoke.PromptVia == PromptViaStdin {
		stdin = strings.NewReader(req.Prompt)
	}
	pr := RunProcess(ctx, ProcessSpec{
		Argv:      append([]string{a.preset.Invoke.Command}, args...),
		DataArgs:  shift(dataIdx, 1),
		Dir:       sandbox,
		Env:       BuildEnv(a.opts.DataDir, a.preset.Invoke.Env, a.opts.Env, req.Env),
		Stdin:     stdin,
		Timeout:   timeout,
		KillGrace: a.opts.KillGrace,
		MaxStdout: a.opts.MaxStdout,
		MaxStderr: a.opts.MaxStderr,
	})
	res.Raw = pr.Stdout
	res.StderrTail = pr.StderrTail
	res.ExitCode = pr.ExitCode
	res.Truncated = pr.StdoutTruncated
	a.classify(ctx, req, pr, &res)
	return finish()
}

func (a *CLIAdapter) classify(ctx context.Context, req Request, pr ProcessResult, res *Result) {
	switch {
	case pr.Err != nil:
		res.Status, res.Err = StatusFailed, pr.Err
		return
	case pr.TimedOut:
		res.Status, res.Err = StatusTimeout, fmt.Errorf("llm: %s timed out", a.ID())
		return
	case pr.Canceled:
		res.Status, res.Err = StatusFailed, ctx.Err()
		if res.Err == nil {
			res.Err = context.Canceled
		}
		return
	}

	parsed, perr := a.parser.Parse(pr.Stdout)
	res.Text = parsed.Text
	errText := parsed.ErrorText
	if perr != nil {
		errText = strings.TrimSpace(errText + " " + perr.Error())
	}

	// Structured output (Claude's JSON result, a JSON event stream) marks
	// errors itself and carries usage numbers and the model's own text, so
	// only its error texts (never the raw output) are matched against the
	// limit and login patterns, and an answer it does not flag as an error
	// is the model's own text. For an event stream that means only the
	// error events (and error results) collected in errText.
	structured := perr == nil && (parsed.Format == "claude-json" || parsed.Format == "events")
	if pr.ExitCode != 0 || parsed.IsError || perr != nil {
		texts := []string{pr.StderrTail, errText}
		if structured && parsed.Format == "claude-json" {
			texts = append(texts, parsed.Text)
		} else if !structured && len(pr.Stdout) <= 4096 {
			texts = append(texts, string(pr.Stdout))
		}
		switch {
		case a.detector.IsLimit(pr.ExitCode, texts...):
			res.Status = StatusLimitReached
			res.PausedUntil = a.detector.PausedUntil(a.now(), texts...)
			res.Err = fmt.Errorf("llm: %s usage limit reached", a.ID())
			return
		case a.detector.IsAuth(texts...):
			res.Status, res.Err = StatusAuthError, fmt.Errorf("llm: %s is not logged in", a.ID())
			return
		case pr.ExitCode != 0 || parsed.IsError:
			msg := errText
			if msg == "" {
				msg = lastLine(pr.StderrTail)
			}
			res.Status, res.Err = StatusFailed, fmt.Errorf("llm: %s failed (exit %d): %s", a.ID(), pr.ExitCode, msg)
			return
		default:
			res.Status, res.Err = StatusInvalidOutput, perr
			return
		}
	}

	needJSON := req.Schema != nil || req.ExpectJSON
	if pr.StdoutTruncated && needJSON {
		res.Status, res.Err = StatusInvalidOutput, ErrOutputTruncated
		return
	}
	js, err := ExtractJSON(parsed.Text)
	if err != nil {
		if !needJSON {
			res.Status = StatusSuccess
			return
		}
		// A short non-JSON answer may be a limit or login message printed
		// with exit code 0.
		if !structured && len(parsed.Text) <= 1000 {
			if a.detector.IsLimit(0, parsed.Text) {
				res.Status = StatusLimitReached
				res.PausedUntil = a.detector.PausedUntil(a.now(), parsed.Text)
				res.Err = fmt.Errorf("llm: %s usage limit reached", a.ID())
				return
			}
			if a.detector.IsAuth(parsed.Text) {
				res.Status, res.Err = StatusAuthError, fmt.Errorf("llm: %s is not logged in", a.ID())
				return
			}
		}
		res.Status, res.Err = StatusInvalidOutput, err
		return
	}
	res.JSON = js
	if req.Schema != nil {
		if err := ValidateJSON(req.Schema, js); err != nil {
			res.Status, res.Err = StatusInvalidOutput, err
			return
		}
	}
	res.Status = StatusSuccess
}

func shift(idx []int, by int) []int {
	out := make([]int, len(idx))
	for i, v := range idx {
		out[i] = v + by
	}
	return out
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[i+1:])
	}
	return s
}

// Version runs install.versionCommand and returns the first non-empty
// stdout line. ErrNotInstalled if the command is missing.
func (a *CLIAdapter) Version(ctx context.Context) (string, error) {
	argv := a.preset.Install.VersionCommand
	if len(argv) == 0 {
		argv = []string{a.preset.Invoke.Command, "--version"}
	}
	if err := os.MkdirAll(CLIHomeDir(a.opts.DataDir), 0o700); err != nil {
		return "", fmt.Errorf("llm: cli home: %w", err)
	}
	if err := os.MkdirAll(a.opts.SandboxRoot, 0o700); err != nil {
		return "", fmt.Errorf("llm: sandbox root: %w", err)
	}
	sandbox, err := os.MkdirTemp(a.opts.SandboxRoot, "zc-version-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(sandbox)
	pr := RunProcess(ctx, ProcessSpec{
		Argv:      argv,
		Dir:       sandbox,
		Env:       BuildEnv(a.opts.DataDir, a.preset.Invoke.Env, a.opts.Env),
		Timeout:   30 * time.Second,
		KillGrace: a.opts.KillGrace,
		MaxStdout: 64 << 10,
		MaxStderr: 16 << 10,
	})
	if pr.Err != nil {
		return "", pr.Err
	}
	if pr.Canceled {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return "", context.Canceled
	}
	if pr.TimedOut {
		return "", errors.New("llm: version command timed out")
	}
	if pr.ExitCode != 0 {
		return "", fmt.Errorf("llm: version command failed (exit %d): %s", pr.ExitCode, lastLine(pr.StderrTail))
	}
	for _, l := range strings.Split(string(pr.Stdout), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l, nil
		}
	}
	return "", nil
}

// Health checks the version command and, if a probe prompt is configured,
// sends it: Success → UP, AuthError → NOT_LOGGED_IN, LimitReached → PAUSED,
// missing binary → NOT_INSTALLED, anything else → UNREACHABLE.
func (a *CLIAdapter) Health(ctx context.Context) Health {
	h := Health{CheckedAt: a.now()}
	v, err := a.Version(ctx)
	if err != nil {
		if errors.Is(err, ErrNotInstalled) {
			h.Status, h.Message = domain.HealthNotInstalled, err.Error()
		} else {
			h.Status, h.Message = domain.HealthUnreachable, err.Error()
		}
		return h
	}
	h.Version = v
	prompt := a.preset.HealthProbe.Prompt
	if prompt == "" {
		h.Status = domain.HealthUp
		return h
	}
	timeout := a.opts.Timeout
	if timeout > 2*time.Minute {
		timeout = 2 * time.Minute
	}
	r := a.Generate(ctx, Request{Task: domain.TaskHealthProbe, Prompt: prompt, Timeout: timeout, Attempt: 1})
	switch r.Status {
	case StatusSuccess:
		h.Status = domain.HealthUp
	case StatusAuthError:
		h.Status = domain.HealthNotLoggedIn
	case StatusLimitReached:
		h.Status, h.PausedUntil = domain.HealthPaused, r.PausedUntil
	default:
		h.Status = domain.HealthUnreachable
	}
	if r.Err != nil {
		h.Message = r.Err.Error()
	}
	return h
}
