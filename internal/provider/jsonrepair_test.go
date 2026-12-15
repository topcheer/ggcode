package provider

import (
	"encoding/json"
	"testing"
)

func TestRepairJSON_BareStringValueMissingOpeningQuote(t *testing.T) {
	// seen on the real path: a model labelled its remember_refusal call
	// with a "description" value whose opening quote it never wrote
	input := []byte(`{"description": 登记用户设定的长期禁令：不修改 aa.txt", "rule": "不要修改 aa.txt", "targets": [{"kind": "path", "value": "aa.txt"}]}`)
	result, repaired := RepairJSON(input)
	if !repaired {
		t.Fatalf("expected the bare value to be quoted, got %s", result)
	}
	var m struct {
		Description string `json:"description"`
		Rule        string `json:"rule"`
		Targets     []struct {
			Kind  string `json:"kind"`
			Value string `json:"value"`
		} `json:"targets"`
	}
	if err := json.Unmarshal(result, &m); err != nil {
		t.Fatalf("result should be valid JSON: %v", err)
	}
	if m.Description != "登记用户设定的长期禁令：不修改 aa.txt" || m.Rule != "不要修改 aa.txt" || len(m.Targets) != 1 || m.Targets[0].Value != "aa.txt" {
		t.Fatalf("wrong repair: %+v", m)
	}

	// the value may also end the object
	result, repaired = RepairJSON([]byte(`{"a": some words"}`))
	if !repaired {
		t.Fatalf("expected a repair, got %s", result)
	}
	if string(result) != `{"a": "some words"}` {
		t.Fatalf("got %s", result)
	}
}

func TestRepairJSON_BareStringValueLeftAlone(t *testing.T) {
	// no quote ends the bare value: nothing sensible can be done
	for _, in := range []string{`{"a": some words}`, `{"a": some "words" here}`, `{"a": true, "b": [1, 2]}`} {
		if _, repaired := RepairJSON([]byte(in)); repaired {
			t.Errorf("%s must not be repaired", in)
		}
	}
}

func TestRepairJSON_AlreadyValid(t *testing.T) {
	input := json.RawMessage(`{"name":"read_file","arguments":{"path":"/tmp/test.go"}}`)
	result, repaired := RepairJSON(input)
	if repaired {
		t.Errorf("expected repaired=false for valid JSON")
	}
	var m map[string]any
	if err := json.Unmarshal(result, &m); err != nil {
		t.Fatalf("result should be valid JSON: %v", err)
	}
}

func TestRepairJSON_Empty(t *testing.T) {
	result, repaired := RepairJSON([]byte(""))
	if repaired {
		t.Errorf("expected repaired=false for empty input")
	}
	result, repaired = RepairJSON([]byte("   "))
	if repaired {
		t.Errorf("expected repaired=false for whitespace-only input")
	}
	_ = result
}

func TestRepairJSON_TruncatedMissingClosingBrace(t *testing.T) {

	input := `{"name":"edit_file","arguments":{"file_path":"/tmp/test.go","old_text":"foo"`
	result, repaired := RepairJSON([]byte(input))
	if !repaired {
		t.Fatalf("expected repair to succeed for truncated JSON")
	}
	var m map[string]any
	if err := json.Unmarshal(result, &m); err != nil {
		t.Fatalf("repaired result should be valid JSON: %v\nresult: %s", err, string(result))
	}
	args, ok := m["arguments"].(map[string]any)
	if !ok {
		t.Fatalf("expected arguments to be an object, got %T", m["arguments"])
	}
	if args["file_path"] != "/tmp/test.go" {
		t.Errorf("expected file_path=/tmp/test.go, got %v", args["file_path"])
	}
}

func TestRepairJSON_TruncatedMissingNestedClose(t *testing.T) {

	input := `{"name":"multi_edit_file","arguments":{"file_path":"/tmp/test.go","edits":[{"old_text":"a"`
	result, repaired := RepairJSON([]byte(input))
	if !repaired {
		t.Fatalf("expected repair to succeed for deeply truncated JSON")
	}
	var m map[string]any
	if err := json.Unmarshal(result, &m); err != nil {
		t.Fatalf("repaired result should be valid JSON: %v\nresult: %s", err, string(result))
	}
}

func TestRepairJSON_TrailingComma(t *testing.T) {
	inputs := []string{
		`{"name":"read_file","arguments":{"path":"/tmp/test.go",}}`,
		`{"items":["a","b","c",]}`,
		`{"a":1,"b":2,}`,
	}
	for _, input := range inputs {
		result, repaired := RepairJSON([]byte(input))
		if !repaired {
			t.Errorf("expected repair for trailing comma: %s", input)
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(result, &m); err != nil {
			t.Errorf("repaired result should be valid JSON: %v (input: %s)", err, input)
		}
	}
}

func TestRepairJSON_CodeFence(t *testing.T) {
	input := "```json\n{\"name\":\"read_file\",\"arguments\":{\"path\":\"/tmp/test.go\"}}\n```"
	result, repaired := RepairJSON([]byte(input))
	if !repaired {
		t.Fatalf("expected repair to succeed for code-fenced JSON")
	}
	var m map[string]any
	if err := json.Unmarshal(result, &m); err != nil {
		t.Fatalf("repaired result should be valid JSON: %v\nresult: %s", err, string(result))
	}
}

func TestRepairJSON_CodeFenceNoLang(t *testing.T) {
	input := "```\n{\"name\":\"read_file\",\"arguments\":{\"path\":\"/tmp/test.go\"}}\n```"
	result, repaired := RepairJSON([]byte(input))
	if !repaired {
		t.Fatalf("expected repair to succeed for code-fenced JSON without language")
	}
	var m map[string]any
	if err := json.Unmarshal(result, &m); err != nil {
		t.Fatalf("repaired result should be valid JSON: %v", err)
	}
}

func TestRepairJSON_SurroundingProse(t *testing.T) {
	input := `Here is the tool call: {"name":"read_file","arguments":{"path":"/tmp/test.go"}} Hope it works!`
	result, repaired := RepairJSON([]byte(input))
	if !repaired {
		t.Fatalf("expected repair to succeed for JSON surrounded by prose")
	}
	var m map[string]any
	if err := json.Unmarshal(result, &m); err != nil {
		t.Fatalf("repaired result should be valid JSON: %v\nresult: %s", err, string(result))
	}
	if m["name"] != "read_file" {
		t.Errorf("expected name=read_file, got %v", m["name"])
	}
}

func TestRepairJSON_SmartQuotes(t *testing.T) {

	input := "{\u201cname\u201d:\u201cread_file\u201d}"
	result, repaired := RepairJSON([]byte(input))
	if !repaired {
		t.Fatalf("expected repair to succeed for smart quotes")
	}
	var m map[string]any
	if err := json.Unmarshal(result, &m); err != nil {
		t.Fatalf("repaired result should be valid JSON: %v\nresult: %s", err, string(result))
	}
	if m["name"] != "read_file" {
		t.Errorf("expected name=read_file, got %v", m["name"])
	}
}

func TestRepairJSON_TruncatedStringRefused(t *testing.T) {

	input := `{"name":"edit_file","arguments":{"file_path":"/tmp/test.go","old_text":"func main() {`
	result, repaired := RepairJSON([]byte(input))
	if repaired {
		t.Fatalf("expected repair to be REFUSED for string-mid truncation, got: %s", string(result))
	}
}

func TestRepairJSON_TrailingCommaAndTruncation(t *testing.T) {

	input := `{"name":"multi_file_edit","arguments":{"file_path":"/tmp/test.go","edits":[{"old_text":"a","new_text":"b",`
	result, repaired := RepairJSON([]byte(input))
	if !repaired {
		t.Fatalf("expected repair to succeed for trailing comma + truncation")
	}
	var m map[string]any
	if err := json.Unmarshal(result, &m); err != nil {
		t.Fatalf("repaired result should be valid JSON: %v\nresult: %s", err, string(result))
	}
}

func TestRepairJSON_Unrepairable(t *testing.T) {

	inputs := []string{
		"this is just text with no json at all",
		"<<<>>>",
	}
	for _, input := range inputs {
		_, repaired := RepairJSON([]byte(input))
		if repaired {
			t.Errorf("expected repair to fail for: %s", input)
		}
	}
}

func TestRepairJSON_RealWorldTruncatedArgsRefused(t *testing.T) {

	input := `{"file_path":"/Volumes/new/ggai/ggcode/internal/agent/agent.go","old_text":"func (a *Agent) runIteration() {","new_text":"func (a *Agent) runIteration(ctx context.Context) {`
	result, repaired := RepairJSON([]byte(input))
	if repaired {
		t.Fatalf("expected repair to be REFUSED for mid-value truncation, got: %s", string(result))
	}
}

func TestRepairJSON_ArrayWithTruncation(t *testing.T) {

	input := `{"edits":[{"old_text":"a","new_text":"b"},{"old_text":"c"`
	result, repaired := RepairJSON([]byte(input))
	if !repaired {
		t.Fatalf("expected repair to succeed for truncated array")
	}
	var m map[string]any
	if err := json.Unmarshal(result, &m); err != nil {
		t.Fatalf("repaired result should be valid JSON: %v\nresult: %s", err, string(result))
	}
}

func TestRepairJSON_PreservesEscapedQuotes(t *testing.T) {

	input := `{"name":"edit_file","arguments":{"old_text":"he said \"hello\""}}`
	result, repaired := RepairJSON([]byte(input))
	if repaired {
		t.Fatalf("expected no repair needed for valid JSON with escaped quotes")
	}
	var m map[string]any
	if err := json.Unmarshal(result, &m); err != nil {
		t.Fatalf("result should be valid JSON: %v", err)
	}
}

func TestStripCodeFences(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"```json\n{}\n```", "{}"},
		{"```\n{}\n```", "{}"},
		{"{}", "{}"},
		{"```json\n{\"a\":1}\n```", "{\"a\":1}"},
	}
	for _, tt := range tests {
		got := stripCodeFences(tt.input)
		if got != tt.want {
			t.Errorf("stripCodeFences(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestCloseUnclosed_BalancedInput(t *testing.T) {

	input := `{"a":[1,2,3]}`
	got, ok := closeUnclosed(input)
	if !ok || got != input {
		t.Errorf("closeUnclosed on balanced input should be no-op, got: %s (ok=%v)", got, ok)
	}
}

func TestCloseUnclosed_MissingOneBrace(t *testing.T) {
	input := `{"a":1`
	got, ok := closeUnclosed(input)
	if !ok || got != `{"a":1}` {
		t.Errorf("closeUnclosed({\"a\":1) = %s (ok=%v), want {\"a\":1}", got, ok)
	}
}

func TestCloseUnclosed_MissingMultiple(t *testing.T) {
	input := `{"a":[{"b":1`
	got, ok := closeUnclosed(input)
	if !ok {
		t.Fatalf("balanced-tail truncation should be closable, got: %s", got)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(got), &m); err != nil {
		t.Errorf("closeUnclosed result should be valid JSON: %v (got: %s)", err, got)
	}
}

func TestCloseUnclosed_MidStringRefused(t *testing.T) {

	for _, input := range []string{
		`{"old_text":"func main() {`,
		`{"a":"b","key":"partial value with`,
	} {
		got, ok := closeUnclosed(input)
		if ok {
			t.Errorf("closeUnclosed(%q) should refuse mid-string input, got: %s", input, got)
		}
	}
}

func TestNormalizeQuotes(t *testing.T) {
	input := "\u201chello\u201d"
	got := normalizeQuotes(input)
	if got != `"hello"` {
		t.Errorf("normalizeQuotes = %q, want %q", got, `"hello"`)
	}
}

func TestRepairJSON_UnquotedKeys(t *testing.T) {
	input := `{path: "/tmp/main.go", recursive: true}`
	result, repaired := RepairJSON([]byte(input))
	if !repaired {
		t.Fatalf("expected repair to succeed for unquoted keys")
	}
	var m map[string]any
	if err := json.Unmarshal(result, &m); err != nil {
		t.Fatalf("repaired result should be valid JSON: %v (result: %s)", err, string(result))
	}
	if m["path"] != "/tmp/main.go" {
		t.Errorf("expected path=/tmp/main.go, got %v", m["path"])
	}
	if m["recursive"] != true {
		t.Errorf("expected recursive=true, got %v", m["recursive"])
	}
}

func TestRepairJSON_PythonLiterals(t *testing.T) {
	input := `{"checkpoint_id": None, "force": True, "cached": False}`
	result, repaired := RepairJSON([]byte(input))
	if !repaired {
		t.Fatalf("expected repair to succeed for Python literals")
	}
	var m map[string]any
	if err := json.Unmarshal(result, &m); err != nil {
		t.Fatalf("repaired result should be valid JSON: %v (result: %s)", err, string(result))
	}
	if v, ok := m["checkpoint_id"]; !ok || v != nil {
		t.Errorf("expected checkpoint_id=null, got %v", m["checkpoint_id"])
	}
	if m["force"] != true || m["cached"] != false {
		t.Errorf("expected force=true cached=false, got force=%v cached=%v", m["force"], m["cached"])
	}
}

func TestRepairJSON_PythonLiteralsInsideStringPreserved(t *testing.T) {

	input := `{msg: "it is True and None", n: 1}`
	result, repaired := RepairJSON([]byte(input))
	if !repaired {
		t.Fatalf("expected repair to succeed")
	}
	var m map[string]any
	if err := json.Unmarshal(result, &m); err != nil {
		t.Fatalf("repaired result should be valid JSON: %v (result: %s)", err, string(result))
	}
	if m["msg"] != "it is True and None" {
		t.Errorf("string content must be preserved, got %v", m["msg"])
	}
}

func TestRepairJSON_SingleQuotedValue(t *testing.T) {
	input := `{path: '/tmp/main.go'}`
	result, repaired := RepairJSON([]byte(input))
	if !repaired {
		t.Fatalf("expected repair to succeed for single-quoted value")
	}
	var m map[string]any
	if err := json.Unmarshal(result, &m); err != nil {
		t.Fatalf("repaired result should be valid JSON: %v (result: %s)", err, string(result))
	}
	if m["path"] != "/tmp/main.go" {
		t.Errorf("expected path=/tmp/main.go, got %v", m["path"])
	}
}

func TestRepairJSON_SingleQuotedEmbeddedDoubleQuote(t *testing.T) {
	input := `{content: 'say "hi" now'}`
	result, repaired := RepairJSON([]byte(input))
	if !repaired {
		t.Fatalf("expected repair to succeed")
	}
	var m map[string]any
	if err := json.Unmarshal(result, &m); err != nil {
		t.Fatalf("repaired result should be valid JSON: %v (result: %s)", err, string(result))
	}
	if m["content"] != `say "hi" now` {
		t.Errorf("embedded double quote must be escaped, got %v", m["content"])
	}
}

func TestRepairJSON_SingleQuotedAmbiguousApostrophe(t *testing.T) {

	input := `{content: 'don't stop'}`
	_, repaired := RepairJSON([]byte(input))
	if repaired {
		t.Errorf("ambiguous single-quoted content must not be repaired")
	}
}

func TestRepairJSON_CombinedMalformations(t *testing.T) {

	input := "Here are the arguments:\n{file_path: 'a.go', old_text: 'foo', all: True}\nDone."
	result, repaired := RepairJSON([]byte(input))
	if !repaired {
		t.Fatalf("expected repair to succeed for combined malformations")
	}
	var m map[string]any
	if err := json.Unmarshal(result, &m); err != nil {
		t.Fatalf("repaired result should be valid JSON: %v (result: %s)", err, string(result))
	}
	if m["file_path"] != "a.go" || m["old_text"] != "foo" || m["all"] != true {
		t.Errorf("unexpected repaired content: %v", m)
	}
}

func TestQuoteUnquotedKeys_ArrayValuesNotQuoted(t *testing.T) {

	input := `[alpha, beta]`
	got := quoteUnquotedKeys(input)
	if got != input {
		t.Errorf("array elements must stay untouched, got %q", got)
	}
}
