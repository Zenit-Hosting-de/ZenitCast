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

type objNode struct {
	start    int
	end      int
	parent   int
	hasChild bool
}

// firstObject scans for the first balanced {...} that is valid JSON in a
// single O(n) pass using a brace stack aware of JSON strings and escapes.
// When an outer frame fails json.Valid or remains unclosed at EOF, it picks
// the highest valid nested object from the already-recorded brace tree
// without re-scanning the input.
func firstObject(s string) (json.RawMessage, bool) {
	type frame struct {
		kind    byte
		nodeIdx int // index in nodes for '{', or enclosing '{' index (or -1) for '['
	}
	var stack []frame
	var nodes []objNode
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
			nodes = nodes[:0]
			nodes = append(nodes, objNode{start: i, parent: -1})
			stack = append(stack, frame{kind: '{', nodeIdx: 0})
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			parent := stack[len(stack)-1].nodeIdx
			idx := len(nodes)
			nodes = append(nodes, objNode{start: i, parent: parent})
			stack = append(stack, frame{kind: '{', nodeIdx: idx})
		case '[':
			stack = append(stack, frame{kind: '[', nodeIdx: stack[len(stack)-1].nodeIdx})
		case '}', ']':
			top := stack[len(stack)-1]
			if (top.kind == '{' && c != '}') || (top.kind == '[' && c != ']') {
				if obj, ok := bestValidNested(s, nodes); ok {
					return obj, true
				}
				nodes = nodes[:0]
				stack = stack[:0]
				continue
			}
			stack = stack[:len(stack)-1]
			if top.kind == '{' {
				nodes[top.nodeIdx].end = i + 1
				if p := nodes[top.nodeIdx].parent; p >= 0 {
					nodes[p].hasChild = true
				}
				if len(stack) == 0 {
					cand := s[nodes[top.nodeIdx].start : i+1]
					if json.Valid([]byte(cand)) {
						return compact(cand), true
					}
					if obj, ok := bestValidNested(s, nodes); ok {
						return obj, true
					}
					nodes = nodes[:0]
				}
			}
		}
	}
	return bestValidNested(s, nodes)
}

func bestValidNested(s string, nodes []objNode) (json.RawMessage, bool) {
	// nodes is indexed in opening order; iterate over closed leaf objects first
	// (disjoint substrings, total bytes <= len(s)), then binary-search the
	// first valid leaf's ancestor chain for the highest valid enclosing object.
	for i := range nodes {
		if nodes[i].end == 0 || nodes[i].hasChild {
			continue
		}
		if !json.Valid([]byte(s[nodes[i].start:nodes[i].end])) {
			continue
		}
		chain := []int{i}
		for p := nodes[i].parent; p >= 0; p = nodes[p].parent {
			if nodes[p].end > 0 {
				chain = append(chain, p)
			}
		}
		lo, hi := 0, len(chain)-1
		for lo < hi {
			mid := (lo + hi + 1) / 2
			n := nodes[chain[mid]]
			if json.Valid([]byte(s[n.start:n.end])) {
				lo = mid
			} else {
				hi = mid - 1
			}
		}
		best := nodes[chain[lo]]
		return compact(s[best.start:best.end]), true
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
