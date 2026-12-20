package llm

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Parser names.
const (
	ParserClaudeJSON       = "claude-json"
	ParserPlainText        = "plain-text"
	ParserJSONEvents       = "json-events"
	ParserAutoTextOrEvents = "auto-text-or-events"
)

// ParsedOutput is what a parser extracts from stdout.
type ParsedOutput struct {
	Text      string // answer text
	IsError   bool   // the CLI reported an error in its structured output
	ErrorText string // error message from structured output
	Format    string // "text", "events" or "claude-json"
}

// OutputParser turns stdout into answer text. stderr is never passed.
type OutputParser interface {
	Name() string
	Parse(stdout []byte) (ParsedOutput, error)
}

// ParserOptions configure json-events / auto-text-or-events. Empty fields
// fall back to the defaults documented per field.
type ParserOptions struct {
	TypeField        string   `json:"typeField,omitempty"`        // default "type"
	TextEventTypes   []string `json:"textEventTypes,omitempty"`   // default text, message, assistant, content, delta
	ResultEventTypes []string `json:"resultEventTypes,omitempty"` // default result, final
	ErrorEventTypes  []string `json:"errorEventTypes,omitempty"`  // default error
	TextFields       []string `json:"textFields,omitempty"`       // default text, content, message, delta
	ResultFields     []string `json:"resultFields,omitempty"`     // default result, text, content, response
	ErrorFields      []string `json:"errorFields,omitempty"`      // default error, message, detail
}

func (o ParserOptions) withDefaults() ParserOptions {
	def := func(v []string, d ...string) []string {
		if len(v) == 0 {
			return d
		}
		return v
	}
	if o.TypeField == "" {
		o.TypeField = "type"
	}
	o.TextEventTypes = def(o.TextEventTypes, "text", "message", "assistant", "content", "delta")
	o.ResultEventTypes = def(o.ResultEventTypes, "result", "final")
	o.ErrorEventTypes = def(o.ErrorEventTypes, "error")
	o.TextFields = def(o.TextFields, "text", "content", "message", "delta")
	o.ResultFields = def(o.ResultFields, "result", "text", "content", "response")
	o.ErrorFields = def(o.ErrorFields, "error", "message", "detail")
	return o
}

// NewParser returns the parser with the given name.
func NewParser(name string, opts ParserOptions) (OutputParser, error) {
	switch name {
	case ParserClaudeJSON:
		return ClaudeJSONParser{}, nil
	case ParserPlainText:
		return PlainTextParser{}, nil
	case ParserJSONEvents:
		return JSONEventsParser{Options: opts}, nil
	case ParserAutoTextOrEvents:
		return AutoTextOrEventsParser{Options: opts}, nil
	}
	return nil, fmt.Errorf("unknown parser %q", name)
}

// PlainTextParser returns stdout as answer text.
type PlainTextParser struct{}

func (PlainTextParser) Name() string { return ParserPlainText }
func (PlainTextParser) Parse(stdout []byte) (ParsedOutput, error) {
	return ParsedOutput{Text: strings.TrimSpace(string(stdout)), Format: "text"}, nil
}

// ClaudeJSONParser reads the result object of "claude -p --output-format json"
// ({"type":"result","is_error":…,"result":"…"}). It also accepts an array of
// messages or several JSON lines and uses the last "result" object. Error
// subtypes (error_during_execution, error_max_turns, …) may carry their
// messages in "errors" (string array) instead of "result".
type ClaudeJSONParser struct{}

func (ClaudeJSONParser) Name() string { return ParserClaudeJSON }

type claudeResult struct {
	Type    string          `json:"type"`
	Subtype string          `json:"subtype"`
	IsError bool            `json:"is_error"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
	Errors  json.RawMessage `json:"errors"`
}

func (ClaudeJSONParser) Parse(stdout []byte) (ParsedOutput, error) {
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		return ParsedOutput{}, errors.New("claude-json: empty output")
	}
	var candidates []claudeResult
	if trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &candidates); err != nil {
			return ParsedOutput{}, fmt.Errorf("claude-json: %w", err)
		}
	} else {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		for {
			var r claudeResult
			if err := dec.Decode(&r); err != nil {
				if len(candidates) == 0 {
					return ParsedOutput{}, fmt.Errorf("claude-json: %w", err)
				}
				break
			}
			candidates = append(candidates, r)
		}
	}
	for i := len(candidates) - 1; i >= 0; i-- {
		r := candidates[i]
		if r.Type != "result" && (len(r.Result) == 0 || string(bytes.TrimSpace(r.Result)) == "null") {
			continue
		}
		text := rawToText(r.Result)
		out := ParsedOutput{Text: text, Format: "claude-json"}
		if r.IsError || (r.Subtype != "" && strings.HasPrefix(r.Subtype, "error")) {
			out.IsError = true
			out.ErrorText = strings.TrimSpace(strings.Join(nonEmpty(text, rawToErrorText(r.Error), rawErrorsToText(r.Errors), r.Subtype), " "))
		}
		return out, nil
	}
	return ParsedOutput{}, errors.New("claude-json: no result object")
}

// JSONEventsParser reads line-delimited JSON events. Init, status and tool
// events are ignored; text events are concatenated; a result event wins over
// collected text; error events set IsError.
type JSONEventsParser struct{ Options ParserOptions }

func (JSONEventsParser) Name() string { return ParserJSONEvents }

func (p JSONEventsParser) Parse(stdout []byte) (ParsedOutput, error) {
	o := p.Options.withDefaults()
	var texts, errs []string
	var result string
	haveResult, sawEvent := false, false
	sc := bufio.NewScanner(bytes.NewReader(stdout))
	sc.Buffer(make([]byte, 64*1024), len(stdout)+1)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal(line, &ev); err != nil {
			continue
		}
		typ, _ := ev[o.TypeField].(string)
		if typ == "" {
			continue
		}
		sawEvent = true
		switch {
		case contains(o.ErrorEventTypes, typ):
			if s := firstText(ev, o.ErrorFields); s != "" {
				errs = append(errs, s)
			} else {
				errs = append(errs, typ)
			}
		case contains(o.ResultEventTypes, typ):
			if isTrue(ev["is_error"]) {
				errs = append(errs, firstText(ev, slices.Concat(o.ResultFields, o.ErrorFields)))
				continue
			}
			if s := firstText(ev, o.ResultFields); s != "" {
				result, haveResult = s, true
			}
		case contains(o.TextEventTypes, typ):
			if s := firstText(ev, o.TextFields); s != "" {
				texts = append(texts, s)
			}
		}
	}
	if err := sc.Err(); err != nil {
		return ParsedOutput{}, fmt.Errorf("json-events: %w", err)
	}
	if !sawEvent {
		return ParsedOutput{}, errors.New("json-events: no events in output")
	}
	out := ParsedOutput{Format: "events", Text: strings.TrimSpace(strings.Join(texts, ""))}
	if haveResult {
		out.Text = strings.TrimSpace(result)
	}
	if len(errs) > 0 {
		out.IsError = true
		out.ErrorText = strings.Join(errs, "; ")
		return out, nil
	}
	if out.Text == "" {
		return out, errors.New("json-events: no text in events")
	}
	return out, nil
}

// AutoTextOrEventsParser uses json-events when the first non-empty line is a
// JSON object with a type field, else plain-text.
type AutoTextOrEventsParser struct{ Options ParserOptions }

func (AutoTextOrEventsParser) Name() string { return ParserAutoTextOrEvents }

func (p AutoTextOrEventsParser) Parse(stdout []byte) (ParsedOutput, error) {
	o := p.Options.withDefaults()
	rem := stdout
	for len(rem) > 0 {
		var line []byte
		line, rem, _ = bytes.Cut(rem, []byte("\n"))
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var ev map[string]any
		if line[0] == '{' && json.Unmarshal(line, &ev) == nil {
			if _, ok := ev[o.TypeField].(string); ok {
				return JSONEventsParser(p).Parse(stdout)
			}
		}
		break
	}
	return PlainTextParser{}.Parse(stdout)
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if strings.EqualFold(v, s) {
			return true
		}
	}
	return false
}

func isTrue(v any) bool { b, _ := v.(bool); return b }

func nonEmpty(s ...string) []string {
	var out []string
	for _, v := range s {
		if strings.TrimSpace(v) != "" {
			out = append(out, v)
		}
	}
	return out
}

// firstText returns the first field that yields text.
func firstText(ev map[string]any, fields []string) string {
	for _, f := range fields {
		if s := anyToText(ev[f]); s != "" {
			return s
		}
	}
	return ""
}

// anyToText extracts text from strings, {"text":…}/{"message":…} objects and
// arrays of content blocks.
func anyToText(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		var b strings.Builder
		for _, e := range t {
			b.WriteString(anyToText(e))
		}
		return b.String()
	case map[string]any:
		for _, k := range []string{"text", "content", "message", "result"} {
			if s := anyToText(t[k]); s != "" {
				return s
			}
		}
	}
	return ""
}

func rawToText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return string(raw)
	}
	if s, ok := v.(string); ok {
		return s
	}
	return string(raw)
}

// rawErrorsToText joins the entries of an "errors" array ("; "-separated).
// Non-array values are handled like "error".
func rawErrorsToText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var list []any
	if err := json.Unmarshal(raw, &list); err != nil {
		return rawToErrorText(raw)
	}
	var parts []string
	for _, e := range list {
		if s := strings.TrimSpace(anyToText(e)); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "; ")
}

func rawToErrorText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return string(raw)
	}
	if s := anyToText(v); s != "" {
		return s
	}
	return string(raw)
}
