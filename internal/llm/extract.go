package llm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

var fenceRe = regexp.MustCompile("(?ms)^[ \t]*```[a-zA-Z0-9_-]*[ \t]*\r?\n(.*?)^[ \t]*```[ \t]*\r?$")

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

const maxObjectFallbackDepth = 16

// firstObject scans for the first balanced {...} that is valid JSON in a
// single O(n) pass using a brace stack aware of JSON strings and escapes.
// When an outer frame fails json.Valid or remains unclosed at EOF, it falls
// back (with a bounded depth) to scanning inside that frame for a valid nested
// object.
func firstObject(s string) (json.RawMessage, bool) {
	return firstObjectAt(s, 0)
}

func firstObjectAt(s string, depth int) (json.RawMessage, bool) {
	type frame struct {
		kind  byte
		start int
	}
	var stack []frame
	inStr, esc := false, false
	for i := 0; i < len(s); i++ {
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
		if len(stack) == 0 {
			if c != '{' {
				continue
			}
			// In valid JSON an object opening brace is followed (ignoring
			// whitespace) by '"' or '}'.
			if !isJSONObjectStart(s, i+1) {
				continue
			}
			// Skip lone quoted literals such as "{" in prose.
			if i > 0 && s[i-1] == '"' && i+1 < len(s) && s[i+1] == '"' && (i+2 >= len(s) || s[i+2] != ':') {
				i++
				continue
			}
			stack = append(stack, frame{kind: '{', start: i})
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{', '[':
			stack = append(stack, frame{kind: c, start: i})
		case '}', ']':
			top := stack[len(stack)-1]
			if (top.kind == '{' && c != '}') || (top.kind == '[' && c != ']') {
				stack = stack[:0]
				continue
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 && top.kind == '{' {
				cand := s[top.start : i+1]
				if json.Valid([]byte(cand)) {
					return compact(cand), true
				}
				if depth < maxObjectFallbackDepth {
					if inner := s[top.start+1 : i]; strings.IndexByte(inner, '{') >= 0 && strings.IndexByte(inner, '}') >= 0 {
						if obj, ok := firstObjectAt(inner, depth+1); ok {
							return obj, true
						}
					}
				}
			}
		}
	}
	if depth < maxObjectFallbackDepth && len(stack) > 0 {
		if inner := s[stack[0].start+1:]; strings.IndexByte(inner, '{') >= 0 && strings.IndexByte(inner, '}') >= 0 {
			return firstObjectAt(inner, depth+1)
		}
	}
	return nil, false
}

func isJSONObjectStart(s string, i int) bool {
	for ; i < len(s); i++ {
		switch s[i] {
		case ' ', '\t', '\r', '\n':
			continue
		case '"', '}':
			return true
		default:
			return false
		}
	}
	return false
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
