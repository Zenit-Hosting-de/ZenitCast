package llm

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/defaults"
)

func TestDefaultConfigValid(t *testing.T) {
	c := DefaultConfig()
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(c)
	c2, err := ParseConfig(b)
	if err != nil {
		t.Fatal(err)
	}
	if c2.Route("draft-variants").Strategy != StrategyFanOut || c2.Route("unknown").Strategy != StrategyPrimaryFallback {
		t.Fatal("routes")
	}
	reg, _ := LoadPresets("")
	for id, ac := range c.Adapters {
		if _, err := reg.Resolve(id, ac, ResolveOptions{}); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
}

func TestParseConfigArchitectureExample(t *testing.T) {
	doc := `{
	  "queue": { "maxParallel": 2 },
	  "adapters": {
	    "claude": { "preset": "claude", "enabled": true, "model": null, "timeoutSeconds": 180 },
	    "antigravity": { "preset": "antigravity", "enabled": false, "model": "gemini-x" }
	  },
	  "routing": { "tasks": { "ideas": { "strategy": "round-robin", "adapters": ["antigravity", "claude"] } } }
	}`
	c, err := ParseConfig([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if c.Queue.MaxParallel != 2 || c.Queue.Retry.MaxAttempts != 3 || c.Queue.Retry.Multiplier != 3 {
		t.Fatalf("queue %+v", c.Queue)
	}
	if strings.Join(c.Routing.Default.Adapters, ",") != "antigravity,claude" {
		t.Fatalf("default route %+v", c.Routing.Default)
	}
	if c.Adapters["antigravity"].Timeout() != DefaultTimeout || c.Adapters["claude"].Timeout() != 180*time.Second {
		t.Fatal("timeouts")
	}
}

func TestParseConfigErrors(t *testing.T) {
	bad := []string{
		`{"queue":{"maxParallel":9}}`,
		`{"adapters":{"a":{"preset":"claude"}},"routing":{"default":{"strategy":"random","adapters":["a"]}}}`,
		`{"adapters":{"a":{"preset":"claude"}},"routing":{"default":{"strategy":"fan-out","adapters":["b"]}}}`,
		`{"adapters":{"a b":{"preset":"claude"}}}`,
		`{"adapters":{"a":{"preset":"claude","extraArgs":["--dangerously-skip-permissions"]}}}`,
		`{"adapters":{"a":{"preset":"claude","override":{"invoke":{"args":["--dangerously-skip-permissions"]}}}}}`,
		`{"adapters":{"a":{"preset":"claude","override":{"invoke":{"args":["\u002d\u002ddangerously-skip-permissions"]}}}}}`,
		`{"adapters":{"a":{"preset":"claude","override":{"invoke":{"args":["--permission-mode","bypass\u0050ermissions"]}}}}}`,
		`{"adapters":{"a":{"preset":"claude","override":{"install":{"command":["sh","-c","claude --permission-mode=bypassPermissions"]}}}}}`,
		`{"queue":{"retry":{"multiplier":0.5}}}`,
		`not json`,
	}
	for _, doc := range bad {
		if _, err := ParseConfig([]byte(doc)); err == nil {
			t.Errorf("accepted %s", doc)
		}
	}
}

func TestBackoff(t *testing.T) {
	r := RetryConfig{InitialBackoffSeconds: 10, Multiplier: 3, MaxBackoffSeconds: 60}
	want := []time.Duration{10 * time.Second, 30 * time.Second, 60 * time.Second, 60 * time.Second}
	for i, w := range want {
		if got := r.Backoff(i + 1); got != w {
			t.Errorf("Backoff(%d)=%v want %v", i+1, got, w)
		}
	}
}

// A newly added adapter that is only listed in routing.default must be used
// for the built-in tasks, since the shipped config does not pin task routes
// to specific adapters.
func TestDefaultTaskRoutesInheritDefaultAdapters(t *testing.T) {
	raw, err := defaults.FS.ReadFile("config/llm.json")
	if err != nil {
		t.Fatal(err)
	}
	c, err := ParseConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	c.Adapters["claude"] = AdapterConfig{Preset: "claude", Enabled: false}
	c.Adapters["antigravity"] = AdapterConfig{Preset: "antigravity", Enabled: false}
	c.Adapters["fake"] = AdapterConfig{Preset: "claude", Enabled: true}
	c.Routing.Default.Adapters = append(c.Routing.Default.Adapters, "fake")
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	want := map[string]Strategy{"ideas": StrategyPrimaryFallback, "drafts": StrategyPrimaryFallback, "draft-variants": StrategyFanOut}
	for task, strat := range want {
		rc := c.Route(task)
		if rc.Strategy != strat {
			t.Errorf("%s: strategy %q, want %q", task, rc.Strategy, strat)
		}
		if !slices.Contains(rc.Adapters, "fake") {
			t.Errorf("%s: adapters %v miss the new adapter", task, rc.Adapters)
		}
	}
}

func TestRouteFallsBackWhenTaskHasNoUsableAdapter(t *testing.T) {
	c := Config{
		Adapters: map[string]AdapterConfig{
			"claude": {Preset: "claude", Enabled: false},
			"fake":   {Preset: "claude", Enabled: true},
		},
		Routing: RoutingConfig{
			Default: RouteConfig{Strategy: StrategyPrimaryFallback, Adapters: []string{"fake"}},
			Tasks: map[string]RouteConfig{
				"drafts":         {Strategy: StrategyPrimaryFallback, Adapters: []string{"claude"}},
				"draft-variants": {Strategy: StrategyFanOut, Adapters: []string{"claude", "gone"}},
				"ideas":          {Strategy: StrategyRoundRobin},
			},
		},
	}
	for task, strat := range map[string]Strategy{"drafts": StrategyPrimaryFallback, "draft-variants": StrategyFanOut, "ideas": StrategyRoundRobin} {
		rc := c.Route(task)
		if rc.Strategy != strat || strings.Join(rc.Adapters, ",") != "fake" {
			t.Errorf("%s: %+v", task, rc)
		}
	}
	// A task route with at least one usable adapter is kept as configured.
	c.Adapters["claude"] = AdapterConfig{Preset: "claude", Enabled: true}
	if rc := c.Route("drafts"); strings.Join(rc.Adapters, ",") != "claude" {
		t.Errorf("drafts: %+v", rc)
	}
}

func TestParseConfigTaskRouteWithoutAdapters(t *testing.T) {
	doc := `{"adapters":{"a":{"preset":"claude","enabled":true}},
	  "routing":{"tasks":{"draft-variants":{"strategy":"fan-out"}}}}`
	c, err := ParseConfig([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if rc := c.Route("draft-variants"); rc.Strategy != StrategyFanOut || strings.Join(rc.Adapters, ",") != "a" {
		t.Fatalf("%+v", rc)
	}
}

func TestNewlyEnabled(t *testing.T) {
	before := Config{Adapters: map[string]AdapterConfig{"a": {Enabled: true}, "b": {Enabled: false}, "c": {Enabled: true}}}
	after := Config{Adapters: map[string]AdapterConfig{"a": {Enabled: true}, "b": {Enabled: true}, "c": {Enabled: false}, "d": {Enabled: true}, "e": {}}}
	if got := strings.Join(NewlyEnabled(before, after), ","); got != "b,d" {
		t.Fatalf("NewlyEnabled = %s", got)
	}
}

// 0 in queue.retry means "not set": the defaults apply, so a retry never
// happens without a wait, and maxAttempts 1 is the way to turn retries off.
func TestRetryZeroMeansDefault(t *testing.T) {
	c, err := ParseConfig([]byte(`{"queue":{"retry":{"maxAttempts":0,"initialBackoffSeconds":0,"multiplier":0,"maxBackoffSeconds":0}},"adapters":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := c.Queue.Retry, DefaultConfig().Queue.Retry; got != want {
		t.Fatalf("retry %+v, want defaults %+v", got, want)
	}
	if d := c.Queue.Retry.Backoff(1); d != 10*time.Second {
		t.Fatalf("first backoff %v", d)
	}
	c, err = ParseConfig([]byte(`{"queue":{"retry":{"maxAttempts":1}},"adapters":{}}`))
	if err != nil || c.Queue.Retry.MaxAttempts != 1 {
		t.Fatalf("maxAttempts 1: %+v %v", c.Queue.Retry, err)
	}
}

func TestBackoffOverflowAndInvalidMultiplier(t *testing.T) {
	maxDur := time.Duration(math.MaxInt64/time.Second) * time.Second
	if d := (RetryConfig{InitialBackoffSeconds: 10, Multiplier: 100, MaxBackoffSeconds: 0}).Backoff(100); d != maxDur {
		t.Fatalf("overflow backoff = %v, want %v", d, maxDur)
	}
	for _, mult := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		c := DefaultConfig()
		c.Queue.Retry.Multiplier = mult
		if err := c.Validate(); err == nil {
			t.Errorf("Validate accepted multiplier %v", mult)
		}
		if d := (RetryConfig{InitialBackoffSeconds: 5, Multiplier: mult, MaxBackoffSeconds: 60}).Backoff(3); d != 5*time.Second {
			t.Errorf("Backoff with multiplier %v = %v, want 5s", mult, d)
		}
	}
	if d := (RetryConfig{InitialBackoffSeconds: 0, Multiplier: 3, MaxBackoffSeconds: 60}).Backoff(2); d != 0 {
		t.Fatalf("zero initial backoff = %v, want 0", d)
	}
}
