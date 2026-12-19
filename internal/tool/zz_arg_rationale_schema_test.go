package tool

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestInjectArgRationaleSchema_WriteToolsGainField(t *testing.T) {
	params := json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}`)
	out := injectArgRationaleSchema("run_command", params)
	if !strings.Contains(string(out), "arg_rationale") {
		t.Fatalf("write tool schema must gain arg_rationale, got: %s", out)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("injected schema must stay valid JSON: %v", err)
	}
	props, ok := m["properties"].(map[string]any)
	if !ok {
		t.Fatalf("properties must be an object, got: %T", m["properties"])
	}
	if _, ok := props["command"]; !ok {
		t.Fatal("existing properties must survive injection")
	}
	if _, ok := props["arg_rationale"]; !ok {
		t.Fatal("arg_rationale must be in properties")
	}

	if strings.Contains(string(out), `"arg_rationale"`) && strings.Contains(string(out), `"required":["command","arg_rationale"]`) {
		t.Fatal("arg_rationale must never be required")
	}
}

func TestInjectArgRationaleSchema_ReadOnlyPassesThrough(t *testing.T) {
	params := json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string"}}}`)
	out := injectArgRationaleSchema("grep", params)
	if strings.Contains(string(out), "arg_rationale") {
		t.Fatal("read-only tool schema must pass through unchanged")
	}
}

func TestInjectArgRationaleSchema_Idempotent(t *testing.T) {
	params := json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`)
	once := injectArgRationaleSchema("write_file", params)
	twice := injectArgRationaleSchema("write_file", once)
	if string(once) != string(twice) {
		t.Fatalf("double injection must be a no-op: %s vs %s", once, twice)
	}
}

func TestInjectArgRationaleSchema_MalformedPassesThrough(t *testing.T) {
	bad := json.RawMessage(`{not-json`)
	if got := injectArgRationaleSchema("edit_file", bad); string(got) != string(bad) {
		t.Fatalf("malformed schema must pass through untouched, got: %s", got)
	}
}

// start_command and apply_patch take the same heavy parameters as run_command
// and the edit tools (a long shell command; a multi-hunk patch) and were the
// only write tools left out of the list, so their calls carried no rationale
// into the decision audit.
func TestInjectArgRationaleSchema_CommandAndPatchToolsGainField(t *testing.T) {
	params := json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}`)
	for _, name := range []string{"run_command", "start_command", "apply_patch"} {
		out := injectArgRationaleSchema(name, params)
		var m map[string]any
		if err := json.Unmarshal(out, &m); err != nil {
			t.Fatalf("%s: injected schema must stay valid JSON: %v", name, err)
		}
		props, ok := m["properties"].(map[string]any)
		if !ok {
			t.Fatalf("%s: properties must be an object, got: %T", name, m["properties"])
		}
		if _, ok := props["arg_rationale"]; !ok {
			t.Errorf("%s: schema must advertise arg_rationale, got: %s", name, out)
		}
	}
}

func TestInjectArgRationaleSchema_DescriptionDoesNotPromiseRemovedGate(t *testing.T) {
	// The argument-complexity preflight was removed (060672136); a description
	// that still says calls are "blocked" / "required after a first rejection"
	// sends the model looking for a rejection that never comes.
	for _, gone := range []string{"gate blocks", "round-trip", "it is required"} {
		if strings.Contains(argRationaleDesc, gone) {
			t.Errorf("arg_rationale description still promises the removed gate (%q): %q", gone, argRationaleDesc)
		}
	}
	if !strings.Contains(argRationaleDesc, "decision-audit") {
		t.Errorf("arg_rationale description must say what the field is for: %q", argRationaleDesc)
	}
}
