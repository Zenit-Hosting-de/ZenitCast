package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// DefaultAntigravityTimeout is the default timeout for Antigravity CLI image generation.
	DefaultAntigravityTimeout = 240 * time.Second
	// AntigravityModelAuto omits --model so the agy CLI selects its default model.
	AntigravityModelAuto = "auto"
)

// AntigravityModels lists supported model identifiers exposed by the Antigravity CLI provider.
var AntigravityModels = []string{
	AntigravityModelAuto,
	"gemini-4-neon-high",
	"gemini-4-carbon-high",
	"gemini-helium-high",
	"gemini-4-hydrogen-high",
}

// AntigravityStatus reports local or remote Antigravity CLI availability and auth state.
type AntigravityStatus struct {
	Installed     bool
	Authenticated bool
	Version       string
	Message       string
}

// AntigravityProbeResult reports the outcome of a TestConnection / Probe call.
type AntigravityProbeResult struct {
	OK       bool
	AuthMode string // "cli"
	Version  string
	Models   []string
	Message  string
}

// AntigravityImageRequest describes an image generation request passed to an AntigravityRunner.
type AntigravityImageRequest struct {
	Prompt         string
	NegativePrompt string
	Model          string // "" or "auto" omits --model
	AspectRatio    string
	Width          int
	Height         int
	SourceImage    []byte
	SourceMIME     string
	Timeout        time.Duration
}

// AntigravityImageResult holds raw image output returned by an AntigravityRunner.
type AntigravityImageResult struct {
	Data     []byte
	MIMEType string
	Width    int
	Height   int
	Model    string
	CostHint string
}

// AntigravityRunner executes Antigravity CLI operations (local process, worker bridge, or test mock).
type AntigravityRunner interface {
	Status(ctx context.Context) AntigravityStatus
	Probe(ctx context.Context) (AntigravityProbeResult, error)
	GenerateImage(ctx context.Context, req AntigravityImageRequest) (AntigravityImageResult, error)
}

// Antigravity implements image generation backed by the local or bridged Antigravity (agy) CLI.
type Antigravity struct {
	cfg     ProviderConfig
	runner  AntigravityRunner
	timeout time.Duration
}

// NewAntigravity constructs an Antigravity CLI provider adapter.
// It succeeds even when credentials in cfg are empty.
func NewAntigravity(cfg ProviderConfig, opts ...Option) *Antigravity {
	o := applyOptions(opts)
	if strings.TrimSpace(cfg.ID) == "" {
		cfg.ID = "antigravity"
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultAntigravityTimeout
	}
	runner := o.antigravityRunner
	if runner == nil {
		runner = NewLocalAntigravityRunner(o.antigravityDataDir)
	}
	return &Antigravity{
		cfg:     cfg,
		runner:  runner,
		timeout: timeout,
	}
}

// ID returns the provider identifier (defaults to "antigravity").
func (a *Antigravity) ID() string {
	if a.cfg.ID != "" {
		return a.cfg.ID
	}
	return "antigravity"
}

// DisplayName returns the human-readable provider name.
func (a *Antigravity) DisplayName() string {
	return "Antigravity (agy CLI)"
}

// Capabilities returns the supported capabilities of the Antigravity provider.
func (a *Antigravity) Capabilities() Capabilities {
	return Capabilities{
		ID:          a.ID(),
		DisplayName: a.DisplayName(),
		Kinds:       []string{KindImage},
		Models: map[string][]string{
			KindImage: slices.Clone(AntigravityModels),
		},
		AspectRatios: []string{
			"1:1", "4:5", "5:4", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3",
		},
		SupportsImageToVideo: false,
		SupportsVoices:       false,
		AllowPrivate:         false,
	}
}

// Status reports the runner's current installation and authentication state.
func (a *Antigravity) Status(ctx context.Context) AntigravityStatus {
	if a.runner == nil {
		return AntigravityStatus{Message: "antigravity runner is not configured"}
	}
	return a.runner.Status(ctx)
}

// TestConnection probes the Antigravity runner and returns auth mode and available models.
func (a *Antigravity) TestConnection(ctx context.Context) (authMode string, models []string, err error) {
	if a.runner == nil {
		return "", nil, newProviderError(a.ID(), 0, "antigravity runner is not configured", ErrNotConfigured)
	}
	res, err := a.runner.Probe(ctx)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", nil, err
		}
		return "", nil, err
	}
	if !res.OK {
		msg := strings.TrimSpace(res.Message)
		if msg == "" {
			msg = "antigravity CLI probe failed"
		}
		return "", nil, newProviderError(a.ID(), 0, msg, ErrNotConfigured, a.cfg.secrets()...)
	}
	authMode = strings.TrimSpace(res.AuthMode)
	if authMode == "" {
		authMode = "cli"
	}
	if len(res.Models) > 0 {
		models = slices.Clone(res.Models)
	} else {
		models = slices.Clone(AntigravityModels)
	}
	return authMode, models, nil
}

// GenerateImage generates a single image using the configured AntigravityRunner.
func (a *Antigravity) GenerateImage(ctx context.Context, req ImageRequest) (Output, error) {
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return Output{}, newProviderError(a.ID(), 0, "prompt is required", ErrInvalidResponse)
	}

	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(a.cfg.DefaultImageModel)
	}
	if model == "" {
		model = AntigravityModelAuto
	}
	if strings.HasPrefix(model, "-") {
		return Output{}, newProviderError(a.ID(), 0, "invalid model name", ErrInvalidResponse)
	}
	model = UpgradeLegacyModel(a.ID(), KindImage, model)

	if a.runner == nil {
		return Output{}, newProviderError(a.ID(), 0, "antigravity runner is not configured", ErrNotConfigured)
	}

	enhancedPrompt, enhancedNegative := EnhanceImagePrompt(prompt, req.NegativePrompt, req.AspectRatio, ExtractVisualPreset(req.Params))

	EmitProgress(ctx, ProgressUpdate{
		Stage:       "requesting",
		Message:     "Sending image request to Antigravity CLI",
		ProgressPct: 15,
	})

	res, err := a.runner.GenerateImage(ctx, AntigravityImageRequest{
		Prompt:         enhancedPrompt,
		NegativePrompt: enhancedNegative,
		Model:          model,
		AspectRatio:    strings.TrimSpace(req.AspectRatio),
		Width:          req.Width,
		Height:         req.Height,
		SourceImage:    req.SourceImage,
		SourceMIME:     strings.TrimSpace(req.SourceMIME),
		Timeout:        a.timeout,
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return Output{}, err
		}
		var pe *ProviderError
		if errors.As(err, &pe) {
			return Output{}, err
		}
		return Output{}, newProviderError(a.ID(), 0, err.Error(), err, a.cfg.secrets()...)
	}

	if int64(len(res.Data)) > DefaultMaxImageBytes {
		return Output{}, newProviderError(a.ID(), 0, fmt.Sprintf("image exceeds %d bytes limit", DefaultMaxImageBytes), ErrMediaTooLarge)
	}

	mime, err := validateMediaBytes(res.Data, KindImage)
	if err != nil {
		return Output{}, newProviderError(a.ID(), 0, err.Error(), ErrInvalidResponse)
	}

	outModel := strings.TrimSpace(res.Model)
	if outModel == "" {
		outModel = model
	}

	out := Output{
		Kind:      KindImage,
		Data:      res.Data,
		MIMEType:  mime,
		Width:     res.Width,
		Height:    res.Height,
		Provider:  a.ID(),
		Model:     outModel,
		CostHint:  strings.TrimSpace(res.CostHint),
		Extension: ExtensionForMIME(mime),
	}
	enrichOutput(&out)
	if out.Width <= 0 || out.Height <= 0 {
		out.Width, out.Height = aspectRatioToDimensions(req.AspectRatio, req.Width, req.Height)
	}
	return out, nil
}

type antigravityStreamSummary struct {
	conversationID  string
	subagentConvIDs []string
	status          string
	response        string
	errorMsg        string
}

func buildAntigravityImagePrompt(req AntigravityImageRequest, refImagePath string) string {
	var b strings.Builder
	b.WriteString("Generate a single image using the image-generator subagent (Nano Banana 3) or generate_image tool. ")
	b.WriteString("Honor the requested aspect ratio and photorealism or visual fidelity faithfully without synthetic gloss or unwanted text. ")
	b.WriteString("Do not run shell commands or modify repository files.\n\n")

	b.WriteString("Prompt: ")
	b.WriteString(strings.TrimSpace(req.Prompt))
	b.WriteString("\n")

	if neg := strings.TrimSpace(req.NegativePrompt); neg != "" {
		b.WriteString("Avoid: ")
		b.WriteString(neg)
		b.WriteString("\n")
	}

	if ar := strings.TrimSpace(req.AspectRatio); ar != "" {
		b.WriteString("Aspect ratio: ")
		b.WriteString(ar)
		b.WriteString("\n")
	}

	if req.Width > 0 && req.Height > 0 {
		fmt.Fprintf(&b, "Dimensions: %dx%d\n", req.Width, req.Height)
	}

	if ref := strings.TrimSpace(refImagePath); ref != "" {
		b.WriteString("Reference image path: ")
		b.WriteString(ref)
		b.WriteString("\n")
	}

	b.WriteString("\nAfter the image is saved, reply ONLY with the exact absolute file path to the saved image file.")
	return b.String()
}

type antigravitySubagentInfo struct {
	Subagents []struct {
		ConversationID string `json:"conversation_id"`
	} `json:"subagents"`
}

type antigravityStreamEvent struct {
	Event          string                   `json:"event"`
	Type           string                   `json:"type"`
	ConversationID string                   `json:"conversation_id"`
	Status         string                   `json:"status"`
	Response       string                   `json:"response"`
	Text           string                   `json:"text"`
	Error          json.RawMessage          `json:"error"`
	SubagentInfo   *antigravitySubagentInfo `json:"subagent_info"`
	Data           *antigravityStreamEvent  `json:"data"`
	Result         *antigravityStreamEvent  `json:"result"`
}

func extractAntigravityErrorField(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var obj struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(trimmed, &obj); err == nil {
		if msg := strings.TrimSpace(obj.Message); msg != "" {
			return msg
		}
		if msg := strings.TrimSpace(obj.Error); msg != "" {
			return msg
		}
	}
	return strings.TrimSpace(string(trimmed))
}

func parseAntigravityStreamOutput(stdout []byte) antigravityStreamSummary {
	var summary antigravityStreamSummary
	seenSubagents := make(map[string]struct{})
	addSubagent := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, ok := seenSubagents[id]; ok {
			return
		}
		seenSubagents[id] = struct{}{}
		summary.subagentConvIDs = append(summary.subagentConvIDs, id)
	}

	var fallbackResponse string
	applyEvent := func(ev *antigravityStreamEvent) {
		if ev == nil {
			return
		}
		if ev.ConversationID != "" && summary.conversationID == "" {
			summary.conversationID = strings.TrimSpace(ev.ConversationID)
		}
		if ev.SubagentInfo != nil {
			for _, sub := range ev.SubagentInfo.Subagents {
				addSubagent(sub.ConversationID)
			}
		}
		if ev.Data != nil {
			if ev.Data.ConversationID != "" && summary.conversationID == "" {
				summary.conversationID = strings.TrimSpace(ev.Data.ConversationID)
			}
			if ev.Data.SubagentInfo != nil {
				for _, sub := range ev.Data.SubagentInfo.Subagents {
					addSubagent(sub.ConversationID)
				}
			}
		}

		kind := strings.ToLower(strings.TrimSpace(ev.Event))
		if kind == "" {
			kind = strings.ToLower(strings.TrimSpace(ev.Type))
		}

		switch kind {
		case "init":
			if ev.ConversationID != "" {
				summary.conversationID = strings.TrimSpace(ev.ConversationID)
			}
		case "step_update":
			if r := strings.TrimSpace(ev.Response); r != "" {
				fallbackResponse = r
			} else if t := strings.TrimSpace(ev.Text); t != "" {
				fallbackResponse = t
			}
			if ev.Data != nil {
				if r := strings.TrimSpace(ev.Data.Response); r != "" {
					fallbackResponse = r
				} else if t := strings.TrimSpace(ev.Data.Text); t != "" {
					fallbackResponse = t
				}
			}
		case "result":
			target := ev
			if ev.Result != nil {
				target = ev.Result
			}
			if target.ConversationID != "" {
				summary.conversationID = strings.TrimSpace(target.ConversationID)
			}
			if s := strings.TrimSpace(target.Status); s != "" {
				summary.status = s
			} else if s := strings.TrimSpace(ev.Status); s != "" {
				summary.status = s
			}
			if r := strings.TrimSpace(target.Response); r != "" {
				summary.response = r
			} else if r := strings.TrimSpace(ev.Response); r != "" {
				summary.response = r
			}
			if e := extractAntigravityErrorField(target.Error); e != "" {
				summary.errorMsg = e
			} else if e := extractAntigravityErrorField(ev.Error); e != "" {
				summary.errorMsg = e
			}
		default:
			if s := strings.TrimSpace(ev.Status); s != "" {
				summary.status = s
			}
			if r := strings.TrimSpace(ev.Response); r != "" {
				summary.response = r
			}
			if e := extractAntigravityErrorField(ev.Error); e != "" {
				summary.errorMsg = e
			}
			if ev.Result != nil {
				if ev.Result.ConversationID != "" && summary.conversationID == "" {
					summary.conversationID = strings.TrimSpace(ev.Result.ConversationID)
				}
				if s := strings.TrimSpace(ev.Result.Status); s != "" {
					summary.status = s
				}
				if r := strings.TrimSpace(ev.Result.Response); r != "" {
					summary.response = r
				}
				if e := extractAntigravityErrorField(ev.Result.Error); e != "" {
					summary.errorMsg = e
				}
			}
		}
	}

	raw := strings.TrimSpace(string(stdout))
	if raw == "" {
		return summary
	}

	// First try parsing the entire output as a single JSON envelope.
	if strings.HasPrefix(raw, "{") {
		var single antigravityStreamEvent
		if err := json.Unmarshal([]byte(raw), &single); err == nil {
			applyEvent(&single)
			if summary.response == "" && fallbackResponse != "" {
				summary.response = fallbackResponse
			}
			return summary
		}
	}

	// Otherwise parse line-by-line as NDJSON stream-json output.
	parsedAny := false
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var ev antigravityStreamEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		parsedAny = true
		applyEvent(&ev)
	}

	if !parsedAny {
		summary.response = raw
		return summary
	}
	if summary.response == "" && fallbackResponse != "" {
		summary.response = fallbackResponse
	}
	return summary
}

var (
	reAntigravityRateLimit = regexp.MustCompile(`(?i)(quota|rate[\s_-]?limit|resource_exhausted|resource exhausted|\b429\b|usage limit|too many requests)`)
	reAntigravityAuth      = regexp.MustCompile(`(?i)(not logged in|not authenticated|please log in|login required|authentication required|unauthenticated|unauthorized|\b401\b|invalid credentials|missing credentials|credentials expired|no credentials found)`)
	reAntigravityNotFound  = regexp.MustCompile(`(?i)(executable file not found|not installed|no such file)`)
	reWhitespaceRun        = regexp.MustCompile(`\s+`)
)

func classifyAntigravityError(exitCode int, stdout, stderr, errMsg string) (kind string, msg string) {
	haystack := strings.Join([]string{errMsg, stderr, stdout}, "\n")
	switch {
	case reAntigravityRateLimit.MatchString(haystack):
		kind = "rate_limited"
	case reAntigravityAuth.MatchString(haystack):
		kind = "not_logged_in"
	case reAntigravityNotFound.MatchString(haystack):
		kind = "not_installed"
	default:
		kind = ""
	}

	raw := strings.TrimSpace(errMsg)
	if raw == "" {
		raw = strings.TrimSpace(stderr)
	}
	if raw == "" {
		raw = strings.TrimSpace(stdout)
	}
	if raw == "" {
		if exitCode != 0 {
			raw = fmt.Sprintf("agy CLI exited with code %d", exitCode)
		} else {
			raw = "antigravity CLI request failed"
		}
	}

	msg = strings.TrimSpace(reWhitespaceRun.ReplaceAllString(redact(raw), " "))
	if len(msg) > 300 {
		limit := 297
		for limit > 0 && !utf8.RuneStart(msg[limit]) {
			limit--
		}
		msg = msg[:limit] + "..."
	}
	return kind, msg
}

var (
	reHTTPURL      = regexp.MustCompile(`(?i)https?://\S+`)
	reFileURI      = regexp.MustCompile(`(?i)file://([^\s"'<>|*?\x60()\[\]]+?\.(?:png|jpg|jpeg|webp|gif))`)
	reWinImgPath   = regexp.MustCompile(`(?i)[A-Za-z]:[\\/][^\r\n"'<>|*?\x60]+?\.(?:png|jpg|jpeg|webp|gif)\b`)
	reUnixImgPath  = regexp.MustCompile(`(?i)(?:^|[\s"'(\[<=,:;\x60])(/[^\s"'<>|*?\x60]+?\.(?:png|jpg|jpeg|webp|gif))\b`)
	imageExtsValid = map[string]bool{
		".png":  true,
		".jpg":  true,
		".jpeg": true,
		".webp": true,
		".gif":  true,
	}
)

func cleanCandidateImagePath(raw string) string {
	p := strings.TrimSpace(raw)
	p = strings.TrimLeft(p, " \t\r\n\"'`([{<")
	p = strings.TrimRight(p, " \t\r\n\"'`.,;:!?)]}>")
	if p == "" {
		return ""
	}
	if !imageExtsValid[strings.ToLower(filepath.Ext(p))] {
		return ""
	}
	return p
}

func extractCandidateImagePaths(text string) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}

	var out []string
	seen := make(map[string]struct{})
	add := func(raw string) {
		p := cleanCandidateImagePath(raw)
		if p == "" {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}

	// Extract file:// URIs first so they are cleanly decoded without matching as HTTP URLs.
	for _, m := range reFileURI.FindAllStringSubmatch(text, -1) {
		if len(m) < 2 {
			continue
		}
		pathPart := m[1]
		if decoded, err := url.PathUnescape(pathPart); err == nil {
			pathPart = decoded
		}
		// file:///C:/path -> C:/path on Windows-style drive paths.
		if len(pathPart) >= 4 && pathPart[0] == '/' &&
			((pathPart[1] >= 'A' && pathPart[1] <= 'Z') || (pathPart[1] >= 'a' && pathPart[1] <= 'z')) &&
			pathPart[2] == ':' && (pathPart[3] == '/' || pathPart[3] == '\\') {
			pathPart = pathPart[1:]
		}
		add(pathPart)
	}

	// Blank out http(s) URLs and file:// URIs before scanning raw filesystem paths.
	sanitized := reHTTPURL.ReplaceAllString(text, " ")
	sanitized = reFileURI.ReplaceAllString(sanitized, " ")

	for _, m := range reWinImgPath.FindAllString(sanitized, -1) {
		add(m)
	}
	for _, m := range reUnixImgPath.FindAllStringSubmatch(sanitized, -1) {
		if len(m) < 2 {
			continue
		}
		if strings.HasPrefix(m[1], "//") {
			continue
		}
		add(m[1])
	}

	return out
}

func canonicalizeAllowedRoots(allowedRoots []string) []string {
	var roots []string
	seen := make(map[string]struct{}, len(allowedRoots))
	for _, r := range allowedRoots {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		absRoot, err := filepath.Abs(r)
		if err != nil {
			continue
		}
		canonRoot, err := filepath.EvalSymlinks(absRoot)
		if err != nil {
			continue
		}
		key := normalizePathForSet(canonRoot)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		roots = append(roots, canonRoot)
	}
	return roots
}

func isPathWithinRoot(target, root string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." || rel == "" {
		return false
	}
	if filepath.IsAbs(rel) {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func isPathWithinAnyRoot(target string, roots []string) bool {
	for _, root := range roots {
		if isPathWithinRoot(target, root) {
			return true
		}
	}
	return false
}

func normalizePathForSet(p string) string {
	clean := filepath.Clean(p)
	if runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

func loadContainedImageFile(path string, allowedRoots []string, maxBytes int64) ([]byte, string, error) {
	if path == "" || strings.ContainsRune(path, '\x00') {
		return nil, "", fmt.Errorf("%w: invalid image path", ErrInvalidResponse)
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxImageBytes
	}

	roots := canonicalizeAllowedRoots(allowedRoots)
	if len(roots) == 0 {
		return nil, "", fmt.Errorf("%w: no valid allowed image roots", ErrInvalidResponse)
	}

	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, "", fmt.Errorf("%w: invalid image path: %v", ErrInvalidResponse, err)
	}

	linfo, err := os.Lstat(absPath)
	if err != nil {
		return nil, "", fmt.Errorf("%w: cannot stat image file: %v", ErrInvalidResponse, err)
	}
	if linfo.Mode()&os.ModeSymlink != 0 || !linfo.Mode().IsRegular() {
		return nil, "", fmt.Errorf("%w: image path must be a regular non-symlink file", ErrInvalidResponse)
	}

	resolvedParent, err := filepath.EvalSymlinks(filepath.Dir(absPath))
	if err != nil {
		return nil, "", fmt.Errorf("%w: cannot resolve image parent directory: %v", ErrInvalidResponse, err)
	}
	resolved := filepath.Join(resolvedParent, filepath.Base(absPath))
	if !isPathWithinAnyRoot(resolved, roots) {
		return nil, "", fmt.Errorf("%w: image path escapes allowed roots", ErrInvalidResponse)
	}

	if linfo.Size() > maxBytes {
		return nil, "", fmt.Errorf("%w: image file exceeds %d bytes limit", ErrMediaTooLarge, maxBytes)
	}

	f, err := os.Open(resolved)
	if err != nil {
		return nil, "", fmt.Errorf("%w: cannot open image file: %v", ErrInvalidResponse, err)
	}
	defer f.Close()

	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() {
		return nil, "", fmt.Errorf("%w: opened image path is not a regular file", ErrInvalidResponse)
	}
	if !os.SameFile(linfo, finfo) {
		return nil, "", fmt.Errorf("%w: image file changed during read", ErrInvalidResponse)
	}
	if finfo.Size() > maxBytes {
		return nil, "", fmt.Errorf("%w: image file exceeds %d bytes limit", ErrMediaTooLarge, maxBytes)
	}

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("%w: cannot read image file: %v", ErrInvalidResponse, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, "", fmt.Errorf("%w: image file exceeds %d bytes limit", ErrMediaTooLarge, maxBytes)
	}

	mime, err := validateMediaBytes(data, KindImage)
	if err != nil {
		return nil, "", err
	}
	return data, mime, nil
}

func findNewestContainedImage(allowedRoots []string, notBefore time.Time, excludePaths map[string]struct{}, maxBytes int64) (string, []byte, string, error) {
	roots := canonicalizeAllowedRoots(allowedRoots)
	if len(roots) == 0 {
		return "", nil, "", fmt.Errorf("%w: no valid allowed image roots", ErrInvalidResponse)
	}

	excluded := make(map[string]struct{}, len(excludePaths))
	for p := range excludePaths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		excluded[normalizePathForSet(p)] = struct{}{}
		if abs, err := filepath.Abs(p); err == nil {
			excluded[normalizePathForSet(abs)] = struct{}{}
			if canon, err := filepath.EvalSymlinks(abs); err == nil {
				excluded[normalizePathForSet(canon)] = struct{}{}
			}
		}
	}

	type candidate struct {
		path    string
		modTime time.Time
	}
	var candidates []candidate

	for _, root := range roots {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			if !imageExtsValid[strings.ToLower(filepath.Ext(path))] {
				return nil
			}
			if _, skip := excluded[normalizePathForSet(path)]; skip {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil
			}
			if !notBefore.IsZero() && info.ModTime().Before(notBefore) {
				return nil
			}
			candidates = append(candidates, candidate{
				path:    path,
				modTime: info.ModTime(),
			})
			return nil
		})
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].modTime.Equal(candidates[j].modTime) {
			return candidates[i].path > candidates[j].path
		}
		return candidates[i].modTime.After(candidates[j].modTime)
	})

	for _, c := range candidates {
		data, mime, err := loadContainedImageFile(c.path, roots, maxBytes)
		if err != nil {
			continue
		}
		return c.path, data, mime, nil
	}

	return "", nil, "", fmt.Errorf("%w: no valid generated image found", ErrInvalidResponse)
}
