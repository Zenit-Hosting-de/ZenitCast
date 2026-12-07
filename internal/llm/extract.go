package llm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

var fenceRe = regexp.MustCompile("(?s)```[a-zA-Z0-9_-]*[ \t]*\r?\n(.*?)```")

// ExtractJSON returns the answer JSON from an LLM text: the whole text if it
// is a JSON object (or array), else the content of the first ``` code fence
// that contains an object, else the first complete top-level JSON object in
// the text (text before and after is ignored).
func ExtractJSON(text string) (json.RawMessage, error) {
	t := strings.TrimSpace(text)
	if t == "" {
		return nil, ErrNoJSON
	}
	if (t[0] == '{' || t[0] == '[') && json.Valid([]byte(t)) {
		return compact(t), nil
	}
	for _, m := range fenceRe.FindAllStringSubmatch(t, -1) {
		inner := strings.TrimSpace(m[1])
		if inner != "" && (inner[0] == '{' || inner[0] == '[') && json.Valid([]byte(inner)) {
			return compact(inner), nil
		}
		if obj, ok := firstObject(inner); ok {
			return obj, nil
		}
	}
	if obj, ok := firstObject(t); ok {
		return obj, nil
	}
	return nil, ErrNoJSON
}

func compact(s string) json.RawMessage {
	var b bytes.Buffer
	if err := json.Compact(&b, []byte(s)); err != nil {
		return json.RawMessage(s)
	}
	return b.Bytes()
}

// firstObject scans for the first balanced {...} that is valid JSON.
func firstObject(s string) (json.RawMessage, bool) {
	for start := strings.IndexByte(s, '{'); start >= 0; {
		if end := matchBrace(s, start); end > 0 {
			cand := s[start : end+1]
			if json.Valid([]byte(cand)) {
				return compact(cand), true
			}
		}
		next := strings.IndexByte(s[start+1:], '{')
		if next < 0 {
			break
		}
		start += 1 + next
	}
	return nil, false
}

// matchBrace returns the index of the brace closing s[start] ('{'), aware of
// JSON strings, or -1.
func matchBrace(s string, start int) int {
	depth, inStr, esc := 0, false, false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inStr {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{', '[':
			depth++
		case '}', ']':
			depth--
			if depth == 0 {
				if c == '}' {
					return i
				}
				return -1
			}
		}
	}
	return -1
}

// CompileSchema compiles a JSON schema document. Remote and file $refs are
// not loaded.
func CompileSchema(doc []byte) (*jsonschema.Schema, error) {
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(doc))
	if err != nil {
		return nil, fmt.Errorf("schema: %w", err)
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(noLoader{})
	const loc = "mem:///answer.schema.json"
	if err := c.AddResource(loc, v); err != nil {
		return nil, fmt.Errorf("schema: %w", err)
	}
	s, err := c.Compile(loc)
	if err != nil {
		return nil, fmt.Errorf("schema: %w", err)
	}
	return s, nil
}

type noLoader struct{}

func (noLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("loading %s is not allowed", url)
}

// ValidateJSON validates raw JSON against schema. The returned error wraps
// ErrSchemaValidation and carries the validator's message.
func ValidateJSON(schema *jsonschema.Schema, raw []byte) error {
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSchemaValidation, err)
	}
	if err := schema.Validate(v); err != nil {
		return fmt.Errorf("%w: %v", ErrSchemaValidation, err)
	}
	return nil
}
