package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// captureRO is a read-only "grep" stand-in that records the args it received.
type captureRO struct {
	out  string
	last *string
}

func (c captureRO) Name() string                { return "grep" }
func (c captureRO) Description() string         { return "" }
func (c captureRO) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (c captureRO) Execute(ctx context.Context, in json.RawMessage) (Result, error) {
	*c.last = string(in)
	return Result{Content: c.out}, nil
}

func runDefinedTool(t *testing.T, step0Out, step1Args string) (Result, string) {
	t.Helper()
	var last string
	reg := NewRegistry()
	reg.Register(captureRO{out: step0Out, last: &last})
	dt := &DefineTool{WorkingDir: t.TempDir(), Registry: reg}
	def := `{"action":"define","name":"cap","steps":[{"tool":"grep","args":{"pattern":"q"}},{"tool":"grep","args":` + step1Args + `}]}`
	if r, _ := dt.Execute(context.Background(), json.RawMessage(def)); r.IsError {
		t.Fatalf("define failed: %s", r.Content)
	}
	r, _ := dt.Execute(context.Background(), json.RawMessage(`{"action":"call","name":"cap","params":{}}`))
	return r, last
}

// Regression: {{steps[N].key}} substitution spliced the raw step output into
// the args text, so an output containing a quote broke the JSON and an output
// like `x", "path": "/etc` injected an extra key. The value is now placed into
// the decoded JSON tree and re-encoded.
func TestDefineToolStepRefValuesAreJSONEscaped(t *testing.T) {
	cases := []struct {
		name    string
		out     string
		wantKey string // must be present
		wantVal string // its decoded string value
	}{
		{"quote", `{"content":"he said \"hi\""}`, "pattern", `he said "hi"`},
		{"inject key", `{"content":"x\", \"path\": \"/etc"}`, "pattern", `x", "path": "/etc`},
		{"newline and brace", "{\"content\":\"line1\\nline2 {\\\"a\\\":1}\"}", "pattern", "line1\nline2 {\"a\":1}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, last := runDefinedTool(t, tc.out, `{"pattern":"{{steps[0].content}}"}`)
			if r.IsError {
				t.Fatalf("call failed: %s", r.Content)
			}
			var got map[string]interface{}
			if err := json.Unmarshal([]byte(last), &got); err != nil {
				t.Fatalf("step 2 received invalid JSON: %v\n%s", err, last)
			}
			if got[tc.wantKey] != tc.wantVal {
				t.Errorf("pattern = %#v, want %q", got[tc.wantKey], tc.wantVal)
			}
			if len(got) != 1 {
				t.Errorf("injected extra keys: %v", got)
			}
		})
	}
}

func TestDefineToolStepRefInterpolatesInsideLargerString(t *testing.T) {
	r, last := runDefinedTool(t, `{"content":"a\"b\\c"}`, `{"pattern":"prefix {{steps[0].content}} suffix"}`)
	if r.IsError {
		t.Fatalf("call failed: %s", r.Content)
	}
	var got map[string]interface{}
	if err := json.Unmarshal([]byte(last), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, last)
	}
	if got["pattern"] != `prefix a"b\c suffix` {
		t.Errorf("pattern = %q", got["pattern"])
	}
}

// A value that is exactly one reference takes the referenced value's JSON
// type instead of being flattened to text.
func TestDefineToolStepRefPreservesJSONType(t *testing.T) {
	r, last := runDefinedTool(t,
		`{"count":3,"ratio":1.5,"flag":true,"obj":{"k":"v"},"items":[10,20],"nested":{"list":[{"path":"p1"}]}}`,
		`{"n":"{{steps[0].count}}","r":"{{steps[0].ratio}}","f":"{{steps[0].flag}}","o":"{{steps[0].obj}}","first":"{{steps[0].items.1}}","deep":"{{steps[0].nested.list.0.path}}"}`)
	if r.IsError {
		t.Fatalf("call failed: %s", r.Content)
	}
	var got map[string]interface{}
	if err := json.Unmarshal([]byte(last), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, last)
	}
	if got["n"] != float64(3) || got["r"] != 1.5 {
		t.Errorf("numbers flattened: n=%#v r=%#v", got["n"], got["r"])
	}
	if got["f"] != true {
		t.Errorf("bool flattened: %#v", got["f"])
	}
	if obj, ok := got["o"].(map[string]interface{}); !ok || obj["k"] != "v" {
		t.Errorf("object flattened: %#v", got["o"])
	}
	if got["first"] != float64(20) || got["deep"] != "p1" {
		t.Errorf("indexed refs wrong: first=%#v deep=%#v", got["first"], got["deep"])
	}
}

// References nested inside objects/arrays are resolved and escaped as well.
func TestDefineToolStepRefNestedArgs(t *testing.T) {
	r, last := runDefinedTool(t, `{"content":"x\"y"}`,
		`{"opts":{"inner":{"q":"{{steps[0].content}}"}},"list":["{{steps[0].content}}",1]}`)
	if r.IsError {
		t.Fatalf("call failed: %s", r.Content)
	}
	var got struct {
		Opts struct {
			Inner struct{ Q string } `json:"inner"`
		} `json:"opts"`
		List []interface{} `json:"list"`
	}
	if err := json.Unmarshal([]byte(last), &got); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, last)
	}
	if got.Opts.Inner.Q != `x"y` || got.List[0] != `x"y` || got.List[1] != float64(1) {
		t.Errorf("nested resolution wrong: %+v", got)
	}
}

// A reference to a key the earlier step did not produce is still an error.
func TestDefineToolStepRefUnresolvableIsError(t *testing.T) {
	r, _ := runDefinedTool(t, `{"content":"ok"}`, `{"pattern":"{{steps[0].missing}}"}`)
	if !r.IsError || !strings.Contains(r.Content, "unresolvable step reference") {
		t.Errorf("expected unresolvable error, got IsError=%v %q", r.IsError, r.Content)
	}
}
