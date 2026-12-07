package llm

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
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
