package llm

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

var timeNow = time.Now

func TestExtractJSON(t *testing.T) {
	cases := map[string]string{
		`{"a":1}`:   `{"a":1}`,
		"  [1, 2] ": `[1,2]`,
		"Hier:\n```json\n{\"a\": \"}\"}\n```\nEnde":                  `{"a":"}"}`,
		"Hier:\n```json\n{\"code\": \"```js\\n1\\n```\"}\n```\nEnde": "{\"code\":\"```js\\n1\\n```\"}",
		"```\n{\"a\":2}\n```":                                        `{"a":2}`,
		"Text davor {\"a\": {\"b\": [1,{}]}} danach {}":              `{"a":{"b":[1,{}]}}`,
		"kaputt {\"a\": } dann {\"ok\":true}":                        `{"ok":true}`,
		`Zitat "{" und {"x":"a\"}b"}`:                                `{"x":"a\"}b"}`,
		`{"outer": broken {"nested":true}`:                           `{"nested":true}`,
		`{"outer": broken, "inner": {"nested":true}}`:                `{"nested":true}`,
		`{"outer": [1, {"nested":true}]`:                             `{"nested":true}`,
		`{"outer": broken, "inner": {"a": {"b": [1, {}]}}}`:          `{"a":{"b":[1,{}]}}`,
	}
	for in, want := range cases {
		got, err := ExtractJSON(in)
		if err != nil || string(got) != want {
			t.Errorf("ExtractJSON(%q) = %s, %v; want %s", in, got, err, want)
		}
	}
	for _, in := range []string{"", "kein json", "{\"a\":", "{ unvollständig"} {
		if _, err := ExtractJSON(in); !errors.Is(err, ErrNoJSON) {
			t.Errorf("ExtractJSON(%q) err=%v", in, err)
		}
	}
}

func TestExtractJSONLinearOnAdversarialInput(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
	}{
		{"many open braces", strings.Repeat("{", 100_000)},
		{"many open brace quotes", strings.Repeat("{\"", 50_000)},
		{"many open close invalid", strings.Repeat("{\"a\":", 50_000) + strings.Repeat("}", 50_000)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			if _, err := ExtractJSON(tc.in); !errors.Is(err, ErrNoJSON) {
				t.Fatalf("err = %v, want ErrNoJSON", err)
			}
			if d := time.Since(start); d > 2*time.Second {
				t.Fatalf("took %v (possible quadratic regression)", d)
			}
		})
	}
}

func TestSchemaValidation(t *testing.T) {
	s, err := CompileSchema([]byte(ideaSchema))
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateJSON(s, []byte(`{"title":"gut"}`)); err != nil {
		t.Fatal(err)
	}
	err = ValidateJSON(s, []byte(`{"title":1}`))
	if !errors.Is(err, ErrSchemaValidation) || !strings.Contains(err.Error(), "title") {
		t.Fatalf("err=%v", err)
	}
	if _, err := CompileSchema([]byte(`{"$ref":"https://example.com/x.json"}`)); err == nil {
		t.Fatal("remote ref loaded")
	}
}

func TestParsers(t *testing.T) {
	p, _ := NewParser(ParserClaudeJSON, ParserOptions{})
	out, err := p.Parse([]byte(`{"type":"result","subtype":"success","is_error":false,"result":"hi"}`))
	if err != nil || out.Text != "hi" || out.IsError {
		t.Fatalf("%+v %v", out, err)
	}
	out, err = p.Parse([]byte(`[{"type":"system"},{"type":"result","is_error":true,"result":"Claude AI usage limit reached|1700000000"}]`))
	if err != nil || !out.IsError || !strings.Contains(out.ErrorText, "usage limit") {
		t.Fatalf("%+v %v", out, err)
	}
	out, err = p.Parse([]byte(`{"type":"result","subtype":"error_max_turns","is_error":false}`))
	if err != nil || !out.IsError {
		t.Fatalf("%+v %v", out, err)
	}
	// Non-"result" entries with JSON null result must be skipped.
	out, err = p.Parse([]byte(`[{"type":"result","result":"winner"},{"type":"system","result":null}]`))
	if err != nil || out.Text != "winner" || out.IsError {
		t.Fatalf("null result on non-result entry: %+v %v", out, err)
	}
	if _, err := p.Parse([]byte(`[{"type":"system","result":null}]`)); err == nil {
		t.Fatal("expected no result object error for only null non-result entry")
	}
	if _, err := p.Parse([]byte("not json")); err == nil {
		t.Fatal("expected error")
	}

	ev, _ := NewParser(ParserJSONEvents, ParserOptions{TypeField: "kind", TextEventTypes: []string{"chunk"}, ResultEventTypes: []string{"done"}})
	out, err = ev.Parse([]byte("{\"kind\":\"init\"}\n{\"kind\":\"chunk\",\"text\":\"a\"}\nnoise\n{\"kind\":\"chunk\",\"content\":[{\"text\":\"b\"}]}\n"))
	if err != nil || out.Text != "ab" {
		t.Fatalf("%+v %v", out, err)
	}
	out, _ = ev.Parse([]byte("{\"kind\":\"chunk\",\"text\":\"a\"}\n{\"kind\":\"done\",\"result\":\"final\"}"))
	if out.Text != "final" {
		t.Fatalf("%+v", out)
	}
	out, err = ev.Parse([]byte(`{"kind":"error","message":"quota exceeded"}`))
	if err != nil || !out.IsError || out.ErrorText != "quota exceeded" {
		t.Fatalf("%+v %v", out, err)
	}
	if _, err := ev.Parse([]byte(`{"kind":"init"}`)); err == nil {
		t.Fatal("expected no-text error")
	}

	auto, _ := NewParser(ParserAutoTextOrEvents, ParserOptions{})
	out, _ = auto.Parse([]byte("\n{\"type\":\"text\",\"text\":\"x\"}\n"))
	if out.Format != "events" || out.Text != "x" {
		t.Fatalf("%+v", out)
	}
	out, _ = auto.Parse([]byte("{\"title\":\"plain json\"}\n"))
	if out.Format != "text" {
		t.Fatalf("%+v", out)
	}
	if _, err := NewParser("nope", ParserOptions{}); err == nil {
		t.Fatal("unknown parser accepted")
	}

	// ResultFields with spare capacity must not be mutated on is_error results.
	resFields := make([]string, 1, 8)
	resFields[0] = "result"
	errFields := []string{"detail"}
	aliasParser := JSONEventsParser{Options: ParserOptions{ResultFields: resFields, ErrorFields: errFields}}
	out, err = aliasParser.Parse([]byte(`{"type":"result","is_error":true,"detail":"boom"}`))
	if err != nil || !out.IsError || out.ErrorText != "boom" {
		t.Fatalf("alias parse = %+v, %v", out, err)
	}
	if got := resFields[:cap(resFields)]; got[1] != "" {
		t.Fatalf("ResultFields backing array mutated: %q", got)
	}
}

func TestBuildArgsRejectsModelFlagInjection(t *testing.T) {
	a, err := NewCLIAdapter(fakePreset(ParserPlainText, PromptViaStdin), CLIOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.BuildArgs("hello", "--settings=/tmp/evil.json"); err == nil {
		t.Fatal("expected model starting with '-' to be rejected")
	}
	if _, err := a.BuildArgs("hello", "-x"); err == nil {
		t.Fatal("expected model starting with '-' to be rejected")
	}
	if _, err := a.BuildArgs("hello", "claude-sonnet-4"); err != nil {
		t.Fatalf("valid model rejected: %v", err)
	}
}

func TestDetector(t *testing.T) {
	p := fakePreset(ParserPlainText, PromptViaStdin)
	p.LimitDetection.ResetTimePattern = `reset[^0-9]*(\d{10,13}|\d{4}-\d{2}-\d{2}T[0-9:]+Z)`
	d, err := NewDetector(p)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_700_000_000, 0)
	if !d.IsLimit(1, "", "HTTP 429 Too Many") || d.IsLimit(1, "error 4290x") {
		t.Fatal("limit match")
	}
	if !d.IsAuth("Error: NOT LOGGED IN") || d.IsAuth("all good") {
		t.Fatal("auth match")
	}
	if got := d.PausedUntil(now, "reset at 1700003600"); !got.Equal(time.Unix(1_700_003_600, 0)) {
		t.Fatalf("epoch: %v", got)
	}
	if got := d.PausedUntil(now, "reset at 1700003600000"); !got.Equal(time.UnixMilli(1_700_003_600_000)) {
		t.Fatalf("epoch ms: %v", got)
	}
	if got := d.PausedUntil(now, "reset 2023-11-14T23:13:20Z"); !got.Equal(time.Unix(1_700_003_600, 0)) {
		t.Fatalf("rfc3339: %v", got)
	}
	if got := d.PausedUntil(now, "reset at 1600000000"); !got.Equal(now.Add(30 * time.Minute)) {
		t.Fatalf("past reset must use default: %v", got)
	}
}

func TestBuildEnv(t *testing.T) {
	env := BuildEnv("/d", map[string]string{"A": "1", "PATH": "x", "B=C": "y", "": "z"}, map[string]string{"A": "2"})
	got := strings.Join(env, ";")
	if !strings.Contains(got, "A=2") || strings.Contains(got, "PATH=x") || strings.Contains(got, "B=C") {
		t.Fatalf("env %s", got)
	}
	if !strings.Contains(got, "HOME="+CLIHomeDir("/d")) || !strings.Contains(got, "PATH="+ToolsBinDir("/d")+string(os.PathListSeparator)) {
		t.Fatalf("env %s", got)
	}
	ie := strings.Join(InstallEnv("/d", map[string]string{"V": "1"}), ";")
	if !strings.Contains(ie, "ZENITCAST_TOOLS_BIN="+ToolsBinDir("/d")) || !strings.Contains(ie, "V=1") {
		t.Fatalf("install env %s", ie)
	}
}

func TestMergePatch(t *testing.T) {
	out, err := MergePatch([]byte(`{"a":{"b":1,"c":2},"d":[1]}`), []byte(`{"a":{"b":null,"e":3},"d":[2]}`))
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	_ = json.Unmarshal(out, &got)
	_ = json.Unmarshal([]byte(`{"a":{"c":2,"e":3},"d":[2]}`), &want)
	gb, _ := json.Marshal(got)
	wb, _ := json.Marshal(want)
	if string(gb) != string(wb) {
		t.Fatalf("got %s", gb)
	}
}
