package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// Defaults for process execution.
const (
	DefaultKillGrace = 5 * time.Second
	DefaultMaxStdout = 4 << 20  // 4 MiB
	DefaultMaxStderr = 64 << 10 // 64 KiB (tail)
	DefaultDataDir   = "/data"
)

// ToolsBinDir is where installed CLIs (or links to them) live.
func ToolsBinDir(dataDir string) string { return filepath.Join(dataDir, "tools", "bin") }

// CLIHomeDir is HOME for every CLI process (login data lives here).
func CLIHomeDir(dataDir string) string { return filepath.Join(dataDir, "cli-home") }

// SearchPath is the PATH given to CLI processes.
func SearchPath(dataDir string) string {
	return strings.Join([]string{
		ToolsBinDir(dataDir),
		filepath.Join(CLIHomeDir(dataDir), ".local", "bin"),
		"/usr/local/bin", "/usr/bin", "/bin",
	}, string(os.PathListSeparator))
}

// BuildEnv returns the whitelisted environment for a CLI process: PATH
// (including <dataDir>/tools/bin), HOME=<dataDir>/cli-home, LANG and TZ
// (from the worker's environment, defaults C.UTF-8 / UTC) plus the given
// explicit variables, applied in order. Explicit variables cannot override
// PATH or HOME; invalid names are skipped. The result is sorted.
func BuildEnv(dataDir string, extra ...map[string]string) []string {
	env := map[string]string{
		"PATH": SearchPath(dataDir),
		"HOME": CLIHomeDir(dataDir),
		"LANG": "C.UTF-8",
		"TZ":   "UTC",
	}
	// On Windows environment variable names are case-insensitive; track the
	// canonical spelling so later entries replace earlier ones with different
	// casing and PATH/HOME cannot be shadowed.
	canon := make(map[string]string, len(env))
	keyID := func(k string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(k)
		}
		return k
	}
	for k := range env {
		canon[keyID(k)] = k
	}
	set := func(k, v string) {
		id := keyID(k)
		if prev, ok := canon[id]; ok && prev != k {
			delete(env, prev)
		}
		canon[id] = k
		env[k] = v
	}
	if v := os.Getenv("LANG"); v != "" {
		env["LANG"] = v
	}
	if v := os.Getenv("TZ"); v != "" {
		env["TZ"] = v
	}
	for _, m := range extra {
		for k, v := range m {
			if k == "" || envKeyEqual(k, "PATH") || envKeyEqual(k, "HOME") || strings.ContainsAny(k, "=\x00") || strings.ContainsRune(v, 0) {
				continue
			}
			set(k, v)
		}
	}
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// LookPath resolves name against pathList (not the worker's PATH). Names
// containing a path separator are returned if executable.
func LookPath(name, pathList string) (string, error) {
	if name == "" {
		return "", ErrNotInstalled
	}
	if isPathLike(name) {
		if p, ok := lookPathDirect(name); ok {
			return p, nil
		}
		return "", fmt.Errorf("%w: %s", ErrNotInstalled, name)
	}
	for _, dir := range filepath.SplitList(pathList) {
		if dir == "" {
			continue
		}
		if p, ok := lookPathInDir(dir, name); ok {
			return p, nil
		}
	}
	return "", fmt.Errorf("%w: %s", ErrNotInstalled, name)
}

func envKeyEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func envValue(env []string, key string) string {
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok && envKeyEqual(k, key) {
			return v
		}
	}
	return ""
}

// ProcessSpec describes one subprocess run.
type ProcessSpec struct {
	Argv []string
	// DataArgs are indices into Argv of arguments that carry user data (the
	// prompt) and are exempt from the dangerous-flag check.
	DataArgs  []int
	Dir       string
	Env       []string // complete environment; PATH from here is used for lookup
	Stdin     io.Reader
	Timeout   time.Duration // 0 = only ctx
	KillGrace time.Duration // SIGTERM→SIGKILL delay, default 5s
	MaxStdout int           // head kept, default DefaultMaxStdout
	MaxStderr int           // tail kept, default DefaultMaxStderr
}

// ProcessResult is the outcome of RunProcess.
type ProcessResult struct {
	Stdout          []byte
	StdoutTruncated bool
	StderrTail      string
	ExitCode        int // -1 if killed by a signal or not started
	TimedOut        bool
	Canceled        bool
	Duration        time.Duration
	Err             error // start error (ErrNotInstalled, ErrDangerousFlag, …)
}

// RunProcess runs argv in its own process group with the given environment.
// stdout and stderr are read separately and size-limited. On timeout or
// context cancellation the whole group receives SIGTERM and, after
// KillGrace, SIGKILL. After the main process exits, remaining group members
// are killed. --dangerously-skip-permissions is always rejected.
func RunProcess(ctx context.Context, spec ProcessSpec) ProcessResult {
	start := time.Now()
	res := ProcessResult{ExitCode: -1}
	if len(spec.Argv) == 0 {
		res.Err = errors.New("llm: empty command")
		return res
	}
	if err := CheckCommand(maskArgs(spec.Argv, spec.DataArgs)); err != nil {
		res.Err = err
		return res
	}
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			res.TimedOut = true
		} else {
			res.Canceled = true
		}
		res.Duration = time.Since(start)
		return res
	}
	bin, err := LookPath(spec.Argv[0], envValue(spec.Env, "PATH"))
	if err != nil {
		res.Err = err
		return res
	}
	if spec.KillGrace <= 0 {
		spec.KillGrace = DefaultKillGrace
	}
	if spec.MaxStdout <= 0 {
		spec.MaxStdout = DefaultMaxStdout
	}
	if spec.MaxStderr <= 0 {
		spec.MaxStderr = DefaultMaxStderr
	}

	outR, outW, err := os.Pipe()
	if err != nil {
		res.Err = err
		return res
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		res.Err = err
		return res
	}

	cmd := &exec.Cmd{
		Path:   bin,
		Args:   spec.Argv,
		Dir:    spec.Dir,
		Env:    spec.Env,
		Stdin:  spec.Stdin,
		Stdout: outW,
		Stderr: errW,
	}
	configureProcessGroup(cmd)
	if cmd.Env == nil {
		cmd.Env = []string{}
	}
	if err := cmd.Start(); err != nil {
		outR.Close()
		outW.Close()
		errR.Close()
		errW.Close()
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
			err = fmt.Errorf("%w: %v", ErrNotInstalled, err)
		}
		res.Err = err
		return res
	}
	outW.Close()
	errW.Close()
	proc := cmd.Process

	stdout := &headBuffer{max: spec.MaxStdout}
	stderr := &tailBuffer{max: spec.MaxStderr}
	var readers sync.WaitGroup
	readers.Add(2)
	go func() { defer readers.Done(); _, _ = io.Copy(stdout, outR) }()
	go func() { defer readers.Done(); _, _ = io.Copy(stderr, errR) }()

	var timeoutC <-chan time.Time
	if spec.Timeout > 0 {
		t := time.NewTimer(spec.Timeout)
		defer t.Stop()
		timeoutC = t.C
	}
	done := make(chan struct{})
	watchDone := make(chan struct{})
	var mu sync.Mutex
	var killMu sync.Mutex
	reaped := false
	signalTerm := func() {
		killMu.Lock()
		defer killMu.Unlock()
		if !reaped {
			terminateProcess(proc)
		}
	}
	signalKill := func() {
		killMu.Lock()
		defer killMu.Unlock()
		if !reaped {
			killProcessGroup(proc)
		}
	}
	go func() {
		defer close(watchDone)
		select {
		case <-done:
			return
		case <-timeoutC:
			mu.Lock()
			res.TimedOut = true
			mu.Unlock()
		case <-ctx.Done():
			mu.Lock()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				res.TimedOut = true
			} else {
				res.Canceled = true
			}
			mu.Unlock()
		}
		signalTerm()
		graceTimer := time.NewTimer(spec.KillGrace)
		defer graceTimer.Stop()
		select {
		case <-done:
		case <-graceTimer.C:
			signalKill()
		}
	}()

	_ = cmd.Wait()
	killMu.Lock()
	reaped = true
	killMu.Unlock()
	close(done)
	// Wait for the watcher before returning so it cannot outlive RunProcess
	// and signal a recycled process group id.
	<-watchDone

	readersDone := make(chan struct{})
	go func() { readers.Wait(); close(readersDone) }()
	readerTimer := time.NewTimer(2 * time.Second)
	defer readerTimer.Stop()
	select {
	case <-readersDone:
	case <-readerTimer.C:
		// A process outside the group still holds the pipes.
		outR.Close()
		errR.Close()
		// Bound wait in case a synchronous pipe read (e.g. Windows) does not
		// unblock promptly on Close.
		drainTimer := time.NewTimer(500 * time.Millisecond)
		defer drainTimer.Stop()
		select {
		case <-readersDone:
		case <-drainTimer.C:
		}
	}
	outR.Close()
	errR.Close()

	mu.Lock()
	defer mu.Unlock()
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	res.Stdout, res.StdoutTruncated = stdout.snapshot()
	res.StderrTail = stderr.String()
	res.Duration = time.Since(start)
	return res
}

func maskArgs(argv []string, data []int) []string {
	if len(data) == 0 {
		return argv
	}
	out := append([]string(nil), argv...)
	for _, i := range data {
		if i > 0 && i < len(out) {
			out[i] = ""
		}
	}
	return out
}

// headBuffer keeps the first max bytes and discards (but consumes) the rest.
type headBuffer struct {
	mu        sync.Mutex
	buf       []byte
	max       int
	truncated bool
}

func (b *headBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := b.max - len(b.buf); room > 0 {
		if len(p) > room {
			b.buf = append(b.buf, p[:room]...)
			b.truncated = true
		} else {
			b.buf = append(b.buf, p...)
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

func (b *headBuffer) snapshot() ([]byte, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf...), b.truncated
}

// tailBuffer keeps the last max bytes.
type tailBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > 2*b.max {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-b.max:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.buf) > b.max {
		return string(b.buf[len(b.buf)-b.max:])
	}
	return string(b.buf)
}

// InstallEnv returns the environment for a preset's install/uninstall
// commands: BuildEnv plus install.env (or the given extra vars) and
// ZENITCAST_TOOLS_BIN=<dataDir>/tools/bin, where the command should place
// (or link) the CLI binary.
func InstallEnv(dataDir string, extra ...map[string]string) []string {
	vars := append([]map[string]string{}, extra...)
	vars = append(vars, map[string]string{"ZENITCAST_TOOLS_BIN": ToolsBinDir(dataDir)})
	return BuildEnv(dataDir, vars...)
}
