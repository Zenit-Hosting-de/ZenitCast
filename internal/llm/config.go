package llm

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Strategy is a routing strategy.
type Strategy string

const (
	StrategyPrimaryFallback Strategy = "primary-fallback"
	StrategyRoundRobin      Strategy = "round-robin"
	StrategyFanOut          Strategy = "fan-out"
)

// Valid reports whether s is a known strategy.
func (s Strategy) Valid() bool {
	switch s {
	case StrategyPrimaryFallback, StrategyRoundRobin, StrategyFanOut:
		return true
	}
	return false
}

// Config is the "llm" configuration document.
type Config struct {
	Queue    QueueConfig              `json:"queue"`
	Adapters map[string]AdapterConfig `json:"adapters"`
	Routing  RoutingConfig            `json:"routing"`
}

type QueueConfig struct {
	MaxParallel int         `json:"maxParallel"`
	Retry       RetryConfig `json:"retry"`
}

type RetryConfig struct {
	MaxAttempts           int     `json:"maxAttempts"`
	InitialBackoffSeconds int     `json:"initialBackoffSeconds"`
	Multiplier            float64 `json:"multiplier"`
	MaxBackoffSeconds     int     `json:"maxBackoffSeconds"`
}

// Backoff returns the delay before retry number attempt (1 = first retry).
func (r RetryConfig) Backoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if r.InitialBackoffSeconds <= 0 {
		return 0
	}
	maxSec := float64(math.MaxInt64 / time.Second)
	if r.MaxBackoffSeconds > 0 && float64(r.MaxBackoffSeconds) < maxSec {
		maxSec = float64(r.MaxBackoffSeconds)
	}
	d := float64(r.InitialBackoffSeconds)
	if d >= maxSec {
		return time.Duration(maxSec) * time.Second
	}
	mult := r.Multiplier
	if math.IsNaN(mult) || math.IsInf(mult, 0) || mult < 1 {
		mult = 1
	}
	for i := 1; i < attempt; i++ {
		d *= mult
		if math.IsNaN(d) || math.IsInf(d, 0) || d >= maxSec {
			return time.Duration(maxSec) * time.Second
		}
	}
	return time.Duration(d * float64(time.Second))
}

// AdapterConfig configures one adapter in the "llm" document.
type AdapterConfig struct {
	// Preset id (e.g. "claude"). Empty means a custom adapter that is fully
	// described by Override (requires AllowCustomCommands).
	Preset         string `json:"preset,omitempty"`
	Enabled        bool   `json:"enabled"`
	Model          string `json:"model,omitempty"` // null/"" = CLI default
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
	// ExtraArgs are appended to invoke.args.
	ExtraArgs []string `json:"extraArgs,omitempty"`
	// Override is a partial preset applied as JSON merge patch, e.g.
	// {"invoke":{"parser":"plain-text"},"limitDetection":{"patterns":["…"]}}.
	Override json.RawMessage `json:"override,omitempty"`
}

// Timeout returns the configured timeout or DefaultTimeout.
func (a AdapterConfig) Timeout() time.Duration {
	if a.TimeoutSeconds <= 0 {
		return DefaultTimeout
	}
	return time.Duration(a.TimeoutSeconds) * time.Second
}

type RoutingConfig struct {
	Default RouteConfig            `json:"default"`
	Tasks   map[string]RouteConfig `json:"tasks,omitempty"`
}

// RouteConfig is one route. In routing.tasks, Adapters may be empty: the
// task then uses the adapters of routing.default (see Config.Route).
type RouteConfig struct {
	Strategy Strategy `json:"strategy"`
	Adapters []string `json:"adapters,omitempty"`
}

// DefaultTimeout applies when neither request nor adapter set a timeout.
const DefaultTimeout = 180 * time.Second

// DefaultConfig returns the built-in "llm" document.
func DefaultConfig() Config {
	return Config{
		Queue: QueueConfig{
			MaxParallel: 1,
			Retry:       RetryConfig{MaxAttempts: 3, InitialBackoffSeconds: 10, Multiplier: 3, MaxBackoffSeconds: 300},
		},
		Adapters: map[string]AdapterConfig{
			"claude":      {Preset: "claude", Enabled: true, TimeoutSeconds: 180},
			"antigravity": {Preset: "antigravity", Enabled: true, TimeoutSeconds: 240},
		},
		Routing: RoutingConfig{
			Default: RouteConfig{Strategy: StrategyPrimaryFallback, Adapters: []string{"claude", "antigravity"}},
			Tasks: map[string]RouteConfig{
				"ideas":          {Strategy: StrategyPrimaryFallback},
				"drafts":         {Strategy: StrategyPrimaryFallback},
				"draft-variants": {Strategy: StrategyFanOut},
			},
		},
	}
}

// ParseConfig decodes an "llm" document, fills zero values with defaults
// and validates it.
func ParseConfig(data []byte) (Config, error) {
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return Config{}, fmt.Errorf("llm config: %w", err)
	}
	c.ApplyDefaults()
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

// ApplyDefaults fills unset queue values with defaults. Adapters and routing
// are taken as given, except that a missing default route lists all adapters
// (sorted) with primary-fallback.
func (c *Config) ApplyDefaults() {
	d := DefaultConfig()
	if c.Queue.MaxParallel == 0 {
		c.Queue.MaxParallel = d.Queue.MaxParallel
	}
	r := &c.Queue.Retry
	if r.MaxAttempts == 0 {
		r.MaxAttempts = d.Queue.Retry.MaxAttempts
	}
	if r.InitialBackoffSeconds == 0 {
		r.InitialBackoffSeconds = d.Queue.Retry.InitialBackoffSeconds
	}
	if r.Multiplier == 0 {
		r.Multiplier = d.Queue.Retry.Multiplier
	}
	if r.MaxBackoffSeconds == 0 {
		r.MaxBackoffSeconds = d.Queue.Retry.MaxBackoffSeconds
	}
	if c.Adapters == nil {
		c.Adapters = map[string]AdapterConfig{}
	}
	if c.Routing.Default.Strategy == "" {
		c.Routing.Default.Strategy = StrategyPrimaryFallback
	}
	if len(c.Routing.Default.Adapters) == 0 {
		ids := make([]string, 0, len(c.Adapters))
		for id := range c.Adapters {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		c.Routing.Default.Adapters = ids
	}
}

// Validate checks structural consistency (not presets; see Resolve).
func (c *Config) Validate() error {
	var errs []error
	if c.Queue.MaxParallel < 1 || c.Queue.MaxParallel > 8 {
		errs = append(errs, fmt.Errorf("queue.maxParallel %d must be between 1 and 8", c.Queue.MaxParallel))
	}
	r := c.Queue.Retry
	if r.MaxAttempts < 1 {
		errs = append(errs, errors.New("queue.retry.maxAttempts must be >= 1"))
	}
	if r.InitialBackoffSeconds < 0 || r.MaxBackoffSeconds < 0 {
		errs = append(errs, errors.New("queue.retry backoff seconds must be >= 0"))
	}
	if math.IsNaN(r.Multiplier) || math.IsInf(r.Multiplier, 0) || r.Multiplier < 1 {
		errs = append(errs, errors.New("queue.retry.multiplier must be >= 1"))
	}
	for id, a := range c.Adapters {
		if id == "" || strings.ContainsAny(id, " /:") {
			errs = append(errs, fmt.Errorf("adapter id %q is invalid", id))
		}
		if a.TimeoutSeconds < 0 {
			errs = append(errs, fmt.Errorf("adapters.%s.timeoutSeconds must be >= 0", id))
		}
		if err := CheckCommand(a.ExtraArgs); err != nil {
			errs = append(errs, fmt.Errorf("adapters.%s.extraArgs: %w", id, err))
		}
		if len(a.Override) > 0 && overrideHasDangerousFlag(a.Override) {
			errs = append(errs, fmt.Errorf("adapters.%s.override: %w", id, ErrDangerousFlag))
		}
	}
	check := func(name string, rc RouteConfig, inherit bool) {
		if !rc.Strategy.Valid() {
			errs = append(errs, fmt.Errorf("%s.strategy %q is invalid", name, rc.Strategy))
		}
		if len(rc.Adapters) == 0 && !inherit {
			errs = append(errs, fmt.Errorf("%s.adapters is empty", name))
		}
		for _, id := range rc.Adapters {
			if _, ok := c.Adapters[id]; !ok {
				errs = append(errs, fmt.Errorf("%s references unknown adapter %q", name, id))
			}
		}
	}
	if len(c.Adapters) > 0 {
		check("routing.default", c.Routing.Default, false)
	}
	for task, rc := range c.Routing.Tasks {
		check("routing.tasks."+task, rc, true) // empty: inherit routing.default
	}
	if len(errs) > 0 {
		return fmt.Errorf("llm config: %w", errors.Join(errs...))
	}
	return nil
}

// Route returns the route for a task. Tasks without an own route use
// routing.default. A task route keeps its strategy but inherits the adapters
// of routing.default when it lists none or none of them is a configured,
// enabled adapter, so an adapter added only to routing.default is not
// silently ignored by tasks that still name the old adapters.
func (c *Config) Route(task string) RouteConfig {
	rc, ok := c.Routing.Tasks[task]
	if !ok {
		return c.Routing.Default
	}
	if rc.Strategy == "" {
		rc.Strategy = c.Routing.Default.Strategy
	}
	if !c.anyEnabled(rc.Adapters) {
		rc.Adapters = c.Routing.Default.Adapters
	}
	return rc
}

// NewlyEnabled returns the ids of adapters that are enabled in after but
// were missing or disabled in before, sorted.
func NewlyEnabled(before, after Config) []string {
	var ids []string
	for id, ac := range after.Adapters {
		if !ac.Enabled {
			continue
		}
		if prev, ok := before.Adapters[id]; ok && prev.Enabled {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// anyEnabled reports whether ids contains a configured, enabled adapter.
func (c *Config) anyEnabled(ids []string) bool {
	for _, id := range ids {
		if a, ok := c.Adapters[id]; ok && a.Enabled {
			return true
		}
	}
	return false
}

// overrideHasDangerousFlag decodes a raw JSON merge-patch override so JSON
// unicode escapes (e.g. \u002d\u002ddangerously-skip-permissions) and split
// ["--permission-mode", "bypassPermissions"] arrays cannot slip past
// Config.Validate(). Falls back to a raw substring check on invalid JSON.
func overrideHasDangerousFlag(raw json.RawMessage) bool {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		s := string(raw)
		return strings.Contains(s, dangerousFlag) || bypassMode.MatchString(s)
	}
	return valueHasDangerousFlag(v)
}

func valueHasDangerousFlag(v any) bool {
	switch t := v.(type) {
	case string:
		return CheckCommand([]string{t}) != nil
	case []any:
		strs := make([]string, 0, len(t))
		for _, elem := range t {
			if s, ok := elem.(string); ok {
				strs = append(strs, s)
				continue
			}
			if valueHasDangerousFlag(elem) {
				return true
			}
		}
		return CheckCommand(strs) != nil
	case map[string]any:
		for k, val := range t {
			if CheckCommand([]string{k}) != nil || valueHasDangerousFlag(val) {
				return true
			}
		}
	}
	return false
}
