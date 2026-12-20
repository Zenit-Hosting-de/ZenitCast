package llm

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/Zenit-Hosting-de/ZenitCast/defaults"
)

// Prompt delivery modes.
const (
	PromptViaStdin = "stdin"
	PromptViaArg   = "arg"
)

// PromptPlaceholder is replaced by the prompt in invoke args when
// promptVia is "arg".
const PromptPlaceholder = "{prompt}"

// Preset describes everything that belongs to one agent CLI.
type Preset struct {
	ID                string         `json:"id"`
	DisplayName       string         `json:"displayName"`
	Vendor            Vendor         `json:"vendor"`
	Install           InstallSpec    `json:"install"`
	Uninstall         CommandSpec    `json:"uninstall"`
	Login             LoginSpec      `json:"login"`
	Invoke            InvokeSpec     `json:"invoke"`
	LimitDetection    LimitDetection `json:"limitDetection"`
	AuthErrorPatterns []string       `json:"authErrorPatterns,omitempty"`
	HealthProbe       HealthProbe    `json:"healthProbe"`
	Credentials       CredentialSpec `json:"credentials,omitzero"`
}

// CredentialSpec describes where an imported credential archive goes. Dir
// is the CLI's configuration directory relative to the CLI HOME
// (<dataDir>/cli-home), e.g. ".claude": the archive content replaces that
// directory. An empty Dir extracts the archive into HOME itself (entries are
// merged file by file).
type CredentialSpec struct {
	Dir string `json:"dir,omitempty"`
}

// CheckCredentialDir validates CredentialSpec.Dir: a relative,
// slash-separated, clean path without ".." components ("" is allowed).
func CheckCredentialDir(dir string) error {
	if dir == "" {
		return nil
	}
	if strings.ContainsAny(dir, "\\\x00:") || strings.HasPrefix(dir, "/") || path.Clean(dir) != dir || dir == "." {
		return fmt.Errorf("credentials.dir %q must be a clean relative path", dir)
	}
	for _, part := range strings.Split(dir, "/") {
		if part == ".." || part == "." || part == "" {
			return fmt.Errorf("credentials.dir %q must not contain \".\" or \"..\"", dir)
		}
	}
	return nil
}

type Vendor struct {
	Name     string `json:"name"`
	TermsURL string `json:"termsUrl"`
}

// InstallSpec: command installs the CLI below <dataDir>/tools (or HOME);
// versionCommand prints the installed version. Env holds non-secret
// variables for the install command, e.g. a pinned version.
type InstallSpec struct {
	Command        []string          `json:"command,omitempty"`
	VersionCommand []string          `json:"versionCommand,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
}

type CommandSpec struct {
	Command []string          `json:"command,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// LoginSpec: mode is "pty" (interactive login session in a pseudo terminal).
type LoginSpec struct {
	Command []string `json:"command,omitempty"`
	Mode    string   `json:"mode,omitempty"`
}

// InvokeSpec describes a generation call.
type InvokeSpec struct {
	Command       string            `json:"command"`
	Args          []string          `json:"args,omitempty"`
	PromptVia     string            `json:"promptVia"` // "stdin" | "arg"
	ModelArg      string            `json:"modelArg,omitempty"`
	Parser        string            `json:"parser"`
	ParserOptions ParserOptions     `json:"parserOptions,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
}

// LimitDetection: patterns are case-insensitive regular expressions matched
// against stderr, parser error text and short error answers. The first
// capture group of resetTimePattern is a unix epoch (s or ms) or RFC 3339 time.
// Clock times like "resets 3:45pm (Europe/Berlin)" are recognized without a
// pattern (see Detector.PausedUntil).
type LimitDetection struct {
	Patterns            []string `json:"patterns,omitempty"`
	ResetTimePattern    string   `json:"resetTimePattern,omitempty"`
	DefaultPauseMinutes int      `json:"defaultPauseMinutes,omitempty"`
	ExitCodes           []int    `json:"exitCodes,omitempty"`
}

type HealthProbe struct {
	Prompt          string `json:"prompt,omitempty"`
	IntervalMinutes int    `json:"intervalMinutes,omitempty"`
}

// Validate checks a (merged) preset for completeness and safety.
func (p *Preset) Validate() error {
	var errs []error
	if p.ID == "" {
		errs = append(errs, errors.New("id is empty"))
	}
	if p.Invoke.Command == "" {
		errs = append(errs, errors.New("invoke.command is empty"))
	}
	switch p.Invoke.PromptVia {
	case PromptViaStdin, PromptViaArg:
	default:
		errs = append(errs, fmt.Errorf("invoke.promptVia %q must be %q or %q", p.Invoke.PromptVia, PromptViaStdin, PromptViaArg))
	}
	if _, err := NewParser(p.Invoke.Parser, p.Invoke.ParserOptions); err != nil {
		errs = append(errs, err)
	}
	if p.Login.Mode != "" && p.Login.Mode != "pty" {
		errs = append(errs, fmt.Errorf("login.mode %q must be \"pty\"", p.Login.Mode))
	}
	for _, pat := range append(append([]string{}, p.LimitDetection.Patterns...), p.AuthErrorPatterns...) {
		if _, err := compilePattern(pat); err != nil {
			errs = append(errs, err)
		}
	}
	if err := CheckCredentialDir(p.Credentials.Dir); err != nil {
		errs = append(errs, err)
	}
	if p.LimitDetection.ResetTimePattern != "" {
		if _, err := regexp.Compile(p.LimitDetection.ResetTimePattern); err != nil {
			errs = append(errs, fmt.Errorf("limitDetection.resetTimePattern: %w", err))
		}
	}
	checks := [][]string{
		append([]string{p.Invoke.Command}, p.Invoke.Args...),
		p.Install.Command, p.Install.VersionCommand, p.Uninstall.Command, p.Login.Command,
	}
	if p.Invoke.ModelArg != "" {
		checks = append(checks, []string{p.Invoke.ModelArg})
	}
	for _, argv := range checks {
		if err := CheckCommand(argv); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("preset %q: %w", p.ID, errors.Join(errs...))
	}
	return nil
}

func compilePattern(p string) (*regexp.Regexp, error) {
	re, err := regexp.Compile("(?i)" + p)
	if err != nil {
		return nil, fmt.Errorf("pattern %q: %w", p, err)
	}
	return re, nil
}

// dangerousFlag must never reach a CLI, whatever its source.
const dangerousFlag = "--dangerously-skip-permissions"

// bypassMode matches a bypassPermissions permission mode inside one
// argument, e.g. a "sh -c" string ("=" or blanks, optionally quoted).
var bypassMode = regexp.MustCompile(`--permission-mode(=|\s+)["']?bypassPermissions`)

// CheckCommand rejects argv that contains --dangerously-skip-permissions or
// a bypassPermissions permission mode in any element (also inside "sh -c"
// strings). Use it for install, login and any other command run by the
// worker.
func CheckCommand(argv []string) error {
	for i, a := range argv {
		if strings.Contains(a, dangerousFlag) {
			return ErrDangerousFlag
		}
		if bypassMode.MatchString(a) ||
			(a == "--permission-mode" && i+1 < len(argv) && argv[i+1] == "bypassPermissions") {
			return ErrDangerousFlag
		}
	}
	return nil
}

// PresetRegistry holds the known presets by id.
type PresetRegistry struct {
	mu      sync.RWMutex
	presets map[string]Preset
}

// NewPresetRegistry returns an empty registry.
func NewPresetRegistry() *PresetRegistry {
	return &PresetRegistry{presets: map[string]Preset{}}
}

// LoadPresets loads the embedded presets (defaults.FS, presets/*.json) and
// then every *.json file in extraDir (e.g. "/data/presets"); a missing or
// empty extraDir is fine. Presets from extraDir replace embedded ones with
// the same id.
func LoadPresets(extraDir string) (*PresetRegistry, error) {
	r := NewPresetRegistry()
	if err := r.LoadFS(defaults.FS, "presets"); err != nil {
		return nil, err
	}
	if extraDir != "" {
		if err := r.LoadDir(extraDir); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// LoadFS adds all *.json presets in dir of fsys.
func (r *PresetRegistry) LoadFS(fsys fs.FS, dir string) error {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return fmt.Errorf("llm: read presets %s: %w", dir, err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := fs.ReadFile(fsys, path.Join(dir, e.Name()))
		if err != nil {
			return err
		}
		if err := r.AddJSON(data); err != nil {
			return fmt.Errorf("llm: preset %s: %w", e.Name(), err)
		}
	}
	return nil
}

// LoadDir adds all *.json presets in a directory on disk. A missing
// directory is not an error.
func (r *PresetRegistry) LoadDir(dir string) error {
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return r.LoadFS(os.DirFS(filepath.Clean(dir)), ".")
}

// AddJSON parses and adds one preset.
func (r *PresetRegistry) AddJSON(data []byte) error {
	var p Preset
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return err
	}
	return r.Add(p)
}

// Add validates and adds a preset.
func (r *PresetRegistry) Add(p Preset) error {
	if err := p.Validate(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.presets[p.ID] = p
	return nil
}

// Get returns a copy of the preset with the given id.
func (r *PresetRegistry) Get(id string) (Preset, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.presets[id]
	if !ok {
		return Preset{}, false
	}
	return clonePreset(p), true
}

// IDs returns all preset ids, sorted.
func (r *PresetRegistry) IDs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]string, 0, len(r.presets))
	for id := range r.presets {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func clonePreset(p Preset) Preset {
	data, _ := json.Marshal(p)
	var c Preset
	_ = json.Unmarshal(data, &c)
	return c
}

// ResolveOptions controls Resolve.
type ResolveOptions struct {
	// AllowCustomCommands permits adapters without a preset and overrides
	// that change any command (ZENITCAST_ALLOW_CUSTOM_COMMANDS).
	AllowCustomCommands bool
}

// Resolve merges the adapter configuration onto its preset and returns the
// effective preset. The adapter's "override" object is applied as a JSON
// merge patch (RFC 7386) onto the preset JSON, then extraArgs are appended
// to invoke.args. The result id is adapterID. Adapters without a preset,
// extraArgs, or overrides that change invoke.command, invoke.args,
// invoke.modelArg, install/uninstall/login commands, install.versionCommand
// or credentials.dir, that add environment variables the preset does not
// define or that change install/uninstall variables ending in _URL, are
// rejected with ErrCustomCommand unless opts.AllowCustomCommands
// is true. --dangerously-skip-permissions is always
// rejected.
func (r *PresetRegistry) Resolve(adapterID string, ac AdapterConfig, opts ResolveOptions) (Preset, error) {
	var base Preset
	if ac.Preset != "" {
		p, ok := r.Get(ac.Preset)
		if !ok {
			return Preset{}, fmt.Errorf("%w %q (adapter %q)", ErrUnknownPreset, ac.Preset, adapterID)
		}
		base = p
	} else if !opts.AllowCustomCommands {
		return Preset{}, fmt.Errorf("adapter %q has no preset: %w", adapterID, ErrCustomCommand)
	}
	merged := base
	if len(ac.Override) > 0 && string(ac.Override) != "null" {
		baseJSON, err := json.Marshal(base)
		if err != nil {
			return Preset{}, err
		}
		out, err := MergePatch(baseJSON, ac.Override)
		if err != nil {
			return Preset{}, fmt.Errorf("adapter %q override: %w", adapterID, err)
		}
		merged = Preset{}
		dec := json.NewDecoder(strings.NewReader(string(out)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&merged); err != nil {
			return Preset{}, fmt.Errorf("adapter %q override: %w", adapterID, err)
		}
	}
	if !opts.AllowCustomCommands && ac.Preset != "" && (len(ac.ExtraArgs) > 0 || commandsChanged(base, merged)) {
		return Preset{}, fmt.Errorf("adapter %q overrides a command: %w", adapterID, ErrCustomCommand)
	}
	merged.Invoke.Args = append(merged.Invoke.Args, ac.ExtraArgs...)
	merged.ID = adapterID
	if merged.DisplayName == "" {
		merged.DisplayName = adapterID
	}
	if err := merged.Validate(); err != nil {
		return Preset{}, err
	}
	return merged, nil
}

func commandsChanged(a, b Preset) bool {
	eq := func(x, y []string) bool {
		if len(x) != len(y) {
			return false
		}
		for i := range x {
			if x[i] != y[i] {
				return false
			}
		}
		return true
	}
	// newEnv reports variables that b sets but a does not define: a new
	// variable such as NODE_OPTIONS, LD_PRELOAD or BASH_ENV can make the
	// CLI or its install command load arbitrary code. Values of variables
	// the preset defines (e.g. a pinned version) may be changed.
	newEnv := func(x, y map[string]string) bool {
		for k := range y {
			if _, ok := x[k]; !ok {
				return true
			}
		}
		return false
	}
	// urlEnv reports a changed value of a variable whose name ends in _URL
	// (e.g. AGY_INSTALL_URL): the install command downloads and runs what
	// that address serves, so it is part of the command and set only in
	// the preset file (<dataDir>/presets), not in the UI.
	urlEnv := func(x, y map[string]string) bool {
		for k, v := range y {
			if strings.HasSuffix(strings.ToUpper(k), "_URL") && x[k] != v {
				return true
			}
		}
		for k := range x {
			if strings.HasSuffix(strings.ToUpper(k), "_URL") {
				if _, ok := y[k]; !ok {
					return true
				}
			}
		}
		return false
	}
	return a.Invoke.Command != b.Invoke.Command ||
		!eq(a.Invoke.Args, b.Invoke.Args) ||
		a.Invoke.PromptVia != b.Invoke.PromptVia ||
		urlEnv(a.Invoke.Env, b.Invoke.Env) ||
		urlEnv(a.Install.Env, b.Install.Env) ||
		urlEnv(a.Uninstall.Env, b.Uninstall.Env) ||
		a.Invoke.ModelArg != b.Invoke.ModelArg ||
		newEnv(a.Invoke.Env, b.Invoke.Env) ||
		newEnv(a.Install.Env, b.Install.Env) ||
		newEnv(a.Uninstall.Env, b.Uninstall.Env) ||
		!eq(a.Install.Command, b.Install.Command) ||
		!eq(a.Install.VersionCommand, b.Install.VersionCommand) ||
		!eq(a.Uninstall.Command, b.Uninstall.Command) ||
		!eq(a.Login.Command, b.Login.Command) ||
		a.Credentials.Dir != b.Credentials.Dir
}

// MergePatch applies an RFC 7386 JSON merge patch to target.
func MergePatch(target, patch []byte) ([]byte, error) {
	var t, p any
	if len(target) > 0 {
		if err := json.Unmarshal(target, &t); err != nil {
			return nil, err
		}
	}
	if err := json.Unmarshal(patch, &p); err != nil {
		return nil, err
	}
	return json.Marshal(mergeValue(t, p))
}

func mergeValue(t, p any) any {
	pm, ok := p.(map[string]any)
	if !ok {
		return p
	}
	tm, ok := t.(map[string]any)
	if !ok {
		tm = map[string]any{}
	}
	for k, v := range pm {
		if v == nil {
			delete(tm, k)
			continue
		}
		tm[k] = mergeValue(tm[k], v)
	}
	return tm
}
