package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/llm"
)

var (
	antigravityUUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

	windowsBaselineEnvKeys = []string{
		"SystemRoot",
		"USERPROFILE",
		"APPDATA",
		"LOCALAPPDATA",
		"TEMP",
		"TMP",
		"PATHEXT",
		"COMSPEC",
	}
)

// LocalAntigravityRunner executes the locally installed Antigravity CLI (agy)
// inside an isolated per-call temp sandbox directory.
type LocalAntigravityRunner struct {
	DataDir     string
	SandboxRoot string
	Binary      string // default "agy"
	ExtraEnv    map[string]string
	RunFunc     func(ctx context.Context, spec llm.ProcessSpec) (llm.ProcessResult, error) // nil -> llm.RunProcess
}

var _ AntigravityRunner = (*LocalAntigravityRunner)(nil)

// NewLocalAntigravityRunner returns a LocalAntigravityRunner scoped to dataDir.
func NewLocalAntigravityRunner(dataDir string) *LocalAntigravityRunner {
	return &LocalAntigravityRunner{
		DataDir: dataDir,
		Binary:  "agy",
	}
}

func (r *LocalAntigravityRunner) resolveBinary() (string, error) {
	name := strings.TrimSpace(r.Binary)
	if name == "" {
		name = "agy"
	}
	if r.DataDir != "" {
		if p, err := llm.LookPath(name, llm.SearchPath(r.DataDir)); err == nil {
			return p, nil
		}
	}
	if p, err := llm.LookPath(name, os.Getenv("PATH")); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("%w: agy CLI not installed", ErrNotConfigured)
}

func (r *LocalAntigravityRunner) buildEnv() []string {
	var env []string
	if r.DataDir != "" {
		env = llm.BuildEnv(r.DataDir, r.ExtraEnv)
		if runtime.GOOS == "windows" {
			env = appendMissingEnvVars(env, windowsBaselineEnvKeys)
			sort.Strings(env)
		}
		return env
	}

	m := make(map[string]string)
	canon := make(map[string]string)
	keyID := func(k string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(k)
		}
		return k
	}
	set := func(k, v string) {
		id := keyID(k)
		if prev, ok := canon[id]; ok && prev != k {
			delete(m, prev)
		}
		canon[id] = k
		m[k] = v
	}

	baseKeys := []string{"PATH", "HOME", "LANG", "TZ"}
	if runtime.GOOS == "windows" {
		baseKeys = append(baseKeys, windowsBaselineEnvKeys...)
	}
	osEnv := os.Environ()
	for _, key := range baseKeys {
		if k, v, ok := lookupEnvEntry(osEnv, key); ok && v != "" {
			set(k, v)
		}
	}
	if _, ok := canon[keyID("LANG")]; !ok {
		set("LANG", "C.UTF-8")
	}
	if _, ok := canon[keyID("TZ")]; !ok {
		set("TZ", "UTC")
	}

	for k, v := range r.ExtraEnv {
		if k == "" || agyEnvKeyEqual(k, "PATH") || agyEnvKeyEqual(k, "HOME") ||
			strings.ContainsAny(k, "=\x00") || strings.ContainsRune(v, 0) {
			continue
		}
		set(k, v)
	}

	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

func appendMissingEnvVars(env []string, keys []string) []string {
	osEnv := os.Environ()
	for _, want := range keys {
		if _, _, exists := lookupEnvEntry(env, want); exists {
			continue
		}
		if k, v, ok := lookupEnvEntry(osEnv, want); ok && v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func lookupEnvEntry(env []string, target string) (string, string, bool) {
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok && agyEnvKeyEqual(k, target) {
			return k, v, true
		}
	}
	return "", "", false
}

func agyEnvKeyEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func (r *LocalAntigravityRunner) cliHomeDir() string {
	if r.DataDir != "" {
		return llm.CLIHomeDir(r.DataDir)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

func (r *LocalAntigravityRunner) run(ctx context.Context, spec llm.ProcessSpec) (llm.ProcessResult, error) {
	if r.RunFunc != nil {
		return r.RunFunc(ctx, spec)
	}
	res := llm.RunProcess(ctx, spec)
	return res, res.Err
}

// Status reports whether the agy binary can be located.
func (r *LocalAntigravityRunner) Status(ctx context.Context) AntigravityStatus {
	_ = ctx
	if _, err := r.resolveBinary(); err != nil {
		return AntigravityStatus{
			Installed:     false,
			Authenticated: false,
			Message:       "Antigravity CLI (agy) ist nicht installiert.",
		}
	}
	return AntigravityStatus{
		Installed:     true,
		Authenticated: true,
		Message:       "Antigravity CLI (agy) gefunden.",
	}
}

// Probe executes `agy --version` to verify the local CLI is runnable.
func (r *LocalAntigravityRunner) Probe(ctx context.Context) (AntigravityProbeResult, error) {
	binPath, err := r.resolveBinary()
	if err != nil {
		return AntigravityProbeResult{
			OK:       false,
			AuthMode: "cli",
			Message:  "Antigravity CLI (agy) ist nicht installiert.",
		}, fmt.Errorf("%w: agy CLI not installed", ErrNotConfigured)
	}

	res, runErr := r.run(ctx, llm.ProcessSpec{
		Argv:      []string{binPath, "--version"},
		Env:       r.buildEnv(),
		Timeout:   10 * time.Second,
		MaxStdout: 64 << 10,
		MaxStderr: 16 << 10,
	})
	if ctxErr := ctx.Err(); ctxErr != nil {
		return AntigravityProbeResult{OK: false, AuthMode: "cli", Message: ctxErr.Error()}, ctxErr
	}
	if runErr != nil || res.ExitCode != 0 {
		if errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, context.Canceled) {
			return AntigravityProbeResult{OK: false, AuthMode: "cli", Message: runErr.Error()}, runErr
		}
		if res.TimedOut {
			return AntigravityProbeResult{OK: false, AuthMode: "cli", Message: "agy --version timed out"}, context.DeadlineExceeded
		}
		errStr := ""
		if runErr != nil {
			errStr = runErr.Error()
		}
		kind, msg := classifyAntigravityError(res.ExitCode, string(res.Stdout), res.StderrTail, errStr)
		cleanMsg := sanitizeAntigravityMessage(msg, r.DataDir, r.cliHomeDir(), r.SandboxRoot, binPath)
		return AntigravityProbeResult{
			OK:       false,
			AuthMode: "cli",
			Message:  cleanMsg,
		}, newProviderError("antigravity", 0, cleanMsg, antigravityBaseError(kind))
	}

	return AntigravityProbeResult{
		OK:       true,
		AuthMode: "cli",
		Version:  firstLine(res.Stdout),
		Models:   slices.Clone(AntigravityModels),
		Message:  "Antigravity CLI (agy) bereit",
	}, nil
}

// GenerateImage invokes the local agy CLI in an isolated temp sandbox to
// generate (or edit) an image and returns the verified image bytes.
func (r *LocalAntigravityRunner) GenerateImage(ctx context.Context, req AntigravityImageRequest) (AntigravityImageResult, error) {
	promptText := strings.ReplaceAll(strings.TrimSpace(req.Prompt), "\x00", "")
	if promptText == "" {
		return AntigravityImageResult{}, newProviderError("antigravity", 0, "prompt is required", ErrInvalidResponse)
	}
	req.Prompt = promptText

	model := strings.TrimSpace(req.Model)
	if strings.HasPrefix(model, "-") {
		return AntigravityImageResult{}, newProviderError("antigravity", 0, "invalid model name", ErrInvalidResponse)
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = DefaultAntigravityTimeout
	}

	binPath, err := r.resolveBinary()
	if err != nil {
		return AntigravityImageResult{}, newProviderError("antigravity", 0, "agy CLI is not installed", ErrNotConfigured)
	}

	if r.SandboxRoot != "" {
		if err := os.MkdirAll(r.SandboxRoot, 0o700); err != nil {
			return AntigravityImageResult{}, newProviderError("antigravity", 0, "failed to prepare sandbox directory", ErrInvalidResponse)
		}
	}
	tmpDir, err := os.MkdirTemp(r.SandboxRoot, "zc-agy-img-*")
	if err != nil {
		return AntigravityImageResult{}, newProviderError("antigravity", 0, "failed to create sandbox directory", ErrInvalidResponse)
	}
	defer os.RemoveAll(tmpDir)
	if err := os.Chmod(tmpDir, 0o700); err != nil {
		return AntigravityImageResult{}, newProviderError("antigravity", 0, "failed to secure sandbox directory", ErrInvalidResponse)
	}

	cliHome := r.cliHomeDir()
	if r.DataDir != "" && cliHome != "" {
		if err := os.MkdirAll(cliHome, 0o700); err != nil {
			return AntigravityImageResult{}, newProviderError("antigravity", 0, "failed to prepare CLI home directory", ErrInvalidResponse)
		}
	}

	excludePaths := make(map[string]struct{})
	var refPath string
	if len(req.SourceImage) > 0 {
		if int64(len(req.SourceImage)) > DefaultMaxImageBytes {
			return AntigravityImageResult{}, newProviderError("antigravity", 0, fmt.Sprintf("source image exceeds %d bytes", DefaultMaxImageBytes), ErrMediaTooLarge)
		}
		srcMIME, err := validateMediaBytes(req.SourceImage, KindImage)
		if err != nil {
			return AntigravityImageResult{}, newProviderError("antigravity", 0, err.Error(), ErrInvalidResponse)
		}
		refPath = filepath.Join(tmpDir, "reference"+ExtensionForMIME(srcMIME))
		if err := os.WriteFile(refPath, req.SourceImage, 0o600); err != nil {
			return AntigravityImageResult{}, newProviderError("antigravity", 0, "failed to write reference image", ErrInvalidResponse)
		}
		addExcludedPath(excludePaths, refPath)
	}

	fullPrompt := buildAntigravityImagePrompt(req, refPath)
	if strings.HasPrefix(fullPrompt, "-") {
		return AntigravityImageResult{}, newProviderError("antigravity", 0, "invalid prompt prefix", ErrInvalidResponse)
	}

	// Never pass --dangerously-skip-permissions and never pass --model auto.
	timeoutSec := max(1, int(timeout.Seconds()))
	argv := []string{
		binPath,
		"-p", fullPrompt,
		"--output-format", "stream-json",
		"--disable-slash-commands",
		"--print-timeout", fmt.Sprintf("%ds", timeoutSec),
	}
	if model != "" && model != AntigravityModelAuto {
		argv = append(argv, "--model", model)
	}

	startedAt := time.Now()
	res, runErr := r.run(ctx, llm.ProcessSpec{
		Argv:      argv,
		DataArgs:  []int{2}, // fullPrompt argument
		Dir:       tmpDir,
		Env:       r.buildEnv(),
		Timeout:   timeout,
		MaxStdout: llm.DefaultMaxStdout,
		MaxStderr: llm.DefaultMaxStderr,
	})
	if ctxErr := ctx.Err(); ctxErr != nil {
		return AntigravityImageResult{}, ctxErr
	}

	summary := parseAntigravityStreamOutput(res.Stdout)
	if runErr != nil || res.ExitCode != 0 || strings.EqualFold(summary.status, "ERROR") {
		if errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, context.Canceled) {
			return AntigravityImageResult{}, runErr
		}
		if res.TimedOut {
			return AntigravityImageResult{}, context.DeadlineExceeded
		}
		errStr := ""
		if runErr != nil {
			errStr = runErr.Error()
		}
		combinedErr := strings.TrimSpace(summary.errorMsg + " " + errStr)
		kind, msg := classifyAntigravityError(res.ExitCode, summary.response, string(res.StderrTail), combinedErr)
		cleanMsg := sanitizeAntigravityMessage(msg, tmpDir, r.DataDir, cliHome, r.SandboxRoot, binPath)
		return AntigravityImageResult{}, newProviderError("antigravity", 0, cleanMsg, antigravityBaseError(kind))
	}

	allowedRoots := buildAllowedImageRoots(tmpDir, cliHome, summary)

	var (
		data      []byte
		mime      string
		foundPath string
	)
	for _, cand := range extractCandidateImagePaths(summary.response) {
		d, m, err := loadContainedImageFile(cand, allowedRoots, DefaultMaxImageBytes)
		if err != nil {
			if errors.Is(err, ErrMediaTooLarge) {
				return AntigravityImageResult{}, newProviderError("antigravity", 0, "generated image exceeds size limit", ErrMediaTooLarge)
			}
			continue
		}
		data, mime, foundPath = d, m, cand
		break
	}
	if len(data) == 0 {
		p, d, m, err := findNewestContainedImage(allowedRoots, startedAt.Add(-2*time.Second), excludePaths, DefaultMaxImageBytes)
		if err != nil {
			if errors.Is(err, ErrMediaTooLarge) {
				return AntigravityImageResult{}, newProviderError("antigravity", 0, "generated image exceeds size limit", ErrMediaTooLarge)
			}
			return AntigravityImageResult{}, newProviderError("antigravity", 0, "agy did not produce a valid image file", ErrInvalidResponse)
		}
		foundPath, data, mime = p, d, m
	}
	if len(data) == 0 {
		return AntigravityImageResult{}, newProviderError("antigravity", 0, "agy did not produce a valid image file", ErrInvalidResponse)
	}

	if foundPath != "" && !isPathWithinDir(foundPath, tmpDir) && isPathWithinAny(foundPath, allowedRoots) {
		defer removeRegularFileIfPresent(foundPath)
	}

	w, h := extractImageDimensions(data)
	outModel := model
	if outModel == "" || outModel == AntigravityModelAuto {
		outModel = "nano-banana"
	}
	return AntigravityImageResult{
		Data:     data,
		MIMEType: mime,
		Width:    w,
		Height:   h,
		Model:    outModel,
		CostHint: "antigravity:" + outModel,
	}, nil
}

func buildAllowedImageRoots(tmpDir, cliHome string, summary antigravityStreamSummary) []string {
	roots := []string{canonicalDir(tmpDir)}
	seenRoots := map[string]struct{}{roots[0]: {}}
	addRoot := func(dir string) {
		fi, err := os.Stat(dir)
		if err != nil || !fi.IsDir() {
			return
		}
		c := canonicalDir(dir)
		if _, ok := seenRoots[c]; ok {
			return
		}
		seenRoots[c] = struct{}{}
		roots = append(roots, c)
	}

	if cliHome != "" {
		ids := make([]string, 0, 1+len(summary.subagentConvIDs))
		ids = append(ids, summary.conversationID)
		ids = append(ids, summary.subagentConvIDs...)
		seenIDs := make(map[string]struct{}, len(ids))
		for _, raw := range ids {
			id := strings.TrimSpace(raw)
			if !antigravityUUIDRe.MatchString(id) {
				continue
			}
			key := strings.ToLower(id)
			if _, ok := seenIDs[key]; ok {
				continue
			}
			seenIDs[key] = struct{}{}
			addRoot(filepath.Join(cliHome, ".gemini", "antigravity-cli", "brain", id))
			addRoot(filepath.Join(cliHome, ".gemini", "antigravity", "brain", id))
		}
	}
	return roots
}

func canonicalDir(dir string) string {
	clean := filepath.Clean(dir)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	return clean
}

func addExcludedPath(exclude map[string]struct{}, p string) {
	clean := filepath.Clean(p)
	exclude[clean] = struct{}{}
	if abs, err := filepath.Abs(clean); err == nil {
		exclude[abs] = struct{}{}
		if resolved, evalErr := filepath.EvalSymlinks(abs); evalErr == nil {
			exclude[resolved] = struct{}{}
		}
	}
}

func isPathWithinAny(target string, dirs []string) bool {
	for _, d := range dirs {
		if isPathWithinDir(target, d) {
			return true
		}
	}
	return false
}

func isPathWithinDir(target, dir string) bool {
	targetAbs, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	dirAbs, err := filepath.Abs(dir)
	if err != nil {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(targetAbs); err == nil {
		targetAbs = resolved
	}
	if resolved, err := filepath.EvalSymlinks(dirAbs); err == nil {
		dirAbs = resolved
	}
	rel, err := filepath.Rel(dirAbs, targetAbs)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func removeRegularFileIfPresent(path string) {
	if !filepath.IsAbs(path) {
		return
	}
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return
	}
	_ = os.Remove(path)
}

func sanitizeAntigravityMessage(msg string, paths ...string) string {
	clean := redact(msg)
	candidates := make([]string, 0, len(paths)*2)
	seen := make(map[string]struct{}, len(paths)*2)
	addCand := func(p string) {
		if len(p) < 4 || filepath.Dir(p) == p {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		candidates = append(candidates, p)
	}
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		cleaned := filepath.Clean(p)
		addCand(cleaned)
		addCand(filepath.ToSlash(cleaned))
	}
	sort.Slice(candidates, func(i, j int) bool {
		return len(candidates[i]) > len(candidates[j])
	})
	for _, p := range candidates {
		if runtime.GOOS == "windows" {
			re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(p))
			clean = re.ReplaceAllString(clean, "[path]")
		} else {
			clean = strings.ReplaceAll(clean, p, "[path]")
		}
	}
	return clean
}

func antigravityBaseError(kind string) error {
	switch kind {
	case "rate_limited":
		return ErrRateLimited
	case "not_logged_in", "not_installed":
		return ErrNotConfigured
	default:
		return ErrInvalidResponse
	}
}

func firstLine(b []byte) string {
	for _, line := range strings.Split(string(b), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
