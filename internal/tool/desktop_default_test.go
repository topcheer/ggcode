package tool

import (
	"encoding/json"
	"testing"
)

// driveMode marks a test's input as mode=drive when it names no mode: these
// tests exercise drive behaviour (real input plans, gates, held state), and
// background became the tool's default (desktop_control.go).
func driveMode(t *testing.T, input string) json.RawMessage {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(input), &m); err != nil || m == nil {
		t.Fatalf("test input %s: not a JSON object (%v)", input, err)
	}
	if _, ok := m["mode"]; !ok {
		m["mode"] = "drive"
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
