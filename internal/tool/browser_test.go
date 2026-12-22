package tool

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestBrowserToolInterface(t *testing.T) {
	b := NewBrowser()

	if b.Name() != "browser" {
		t.Errorf("Name() = %q, want %q", b.Name(), "browser")
	}

	desc := strings.ToLower(b.Description())
	if !strings.Contains(desc, "devtools protocol") || !strings.Contains(desc, "spa") {
		t.Errorf("Description should mention DevTools Protocol and SPA support, got: %s", desc)
	}

	params := b.Parameters()
	var schema map[string]interface{}
	if err := json.Unmarshal(params, &schema); err != nil {
		t.Fatalf("Parameters() returned invalid JSON: %v", err)
	}

	props, ok := schema["properties"].(map[string]interface{})
	if !ok {
		t.Fatal("schema missing properties")
	}

	requiredProps := []string{"action", "url", "session", "selector", "text", "expression", "wait_for", "headless", "description"}
	for _, prop := range requiredProps {
		if _, ok := props[prop]; !ok {
			t.Errorf("schema missing property %q", prop)
		}
	}

	// The Chrome profile is fixed per ggcode session (context-derived), not a
	// tool argument; only the explicit shared-profile opt-in remains.
	if _, ok := props["profile"]; ok {
		t.Error(`schema must not expose a "profile" property`)
	}
	if _, ok := props["shared_profile"]; !ok {
		t.Error(`schema missing property "shared_profile"`)
	}

	required, ok := schema["required"].([]interface{})
	if !ok {
		t.Fatal("schema missing required array")
	}
	foundAction, foundDesc := false, false
	for _, r := range required {
		if r == "action" {
			foundAction = true
		}
		if r == "description" {
			foundDesc = true
		}
	}
	if !foundAction {
		t.Error("schema should require 'action'")
	}
	if !foundDesc {
		t.Error("schema should require 'description'")
	}
}

func TestBrowserToolUnknownAction(t *testing.T) {
	b := NewBrowser()
	input, _ := json.Marshal(map[string]string{
		"action":      "invalid_action",
		"description": "test",
	})
	result, err := b.Execute(nil, input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.IsError {
		t.Error("expected error result for unknown action")
	}
	if !strings.Contains(result.Content, "unknown action") {
		t.Errorf("error should mention unknown action, got: %s", result.Content)
	}
}

func TestBrowserNavigateRejectsFileScheme(t *testing.T) {
	b := NewBrowser()
	for _, rawURL := range []string{
		"file:///Users/x/.ssh/id_rsa",
		"file:///etc/passwd",
		"chrome://settings",
		"data:text/html,<script>1</script>",
		"javascript:alert(1)",
		"/Users/x/relative",
	} {
		input, _ := json.Marshal(map[string]string{
			"action": "navigate",
			"url":    rawURL,
		})
		result, err := b.Execute(nil, input)
		if err != nil {
			t.Fatalf("url %s: unexpected error: %v", rawURL, err)
		}
		if !result.IsError {
			t.Errorf("url %s: expected error result", rawURL)
		}
		if !strings.Contains(result.Content, "http/https") {
			t.Errorf("url %s: error should explain the http/https-only policy, got: %s", rawURL, result.Content)
		}
	}
}

func TestBrowserProfileManagement(t *testing.T) {
	b := NewBrowser()
	if b == nil {
		t.Fatal("NewBrowser returned nil")
	}
	if b.profiles == nil {
		t.Fatal("profiles map not initialized")
	}
}

func TestBrowserCloserInterface(t *testing.T) {
	b := NewBrowser()

	var _ Closer = b

	if err := b.Close(); err != nil {
		t.Errorf("Close() on fresh browser should not error: %v", err)
	}

	if err := b.Close(); err != nil {
		t.Errorf("Close() twice should be safe: %v", err)
	}
}

func TestBrowserSchemaHasSharedProfileAndSession(t *testing.T) {
	b := NewBrowser()
	var schema map[string]interface{}
	if err := json.Unmarshal(b.Parameters(), &schema); err != nil {
		t.Fatal(err)
	}
	props := schema["properties"].(map[string]interface{})

	if _, ok := props["profile"]; ok {
		t.Fatal(`schema must not expose a "profile" property - the profile is fixed per session`)
	}
	sharedDesc, _ := props["shared_profile"].(map[string]interface{})
	if sharedDesc == nil {
		t.Fatal("missing 'shared_profile' property")
	}
	descStr, _ := sharedDesc["description"].(string)
	if !strings.Contains(strings.ToLower(descStr), "profile") || !strings.Contains(strings.ToLower(descStr), "session") {
		t.Errorf("shared_profile description should explain the per-session profile, got: %s", descStr)
	}

	if _, ok := props["session"]; !ok {
		t.Error("missing 'session' property")
	}
}

func TestBrowserMissingAction(t *testing.T) {
	b := NewBrowser()
	input, _ := json.Marshal(map[string]string{
		"description": "test without action",
	})
	result, _ := b.Execute(nil, input)
	if !result.IsError {
		t.Error("expected error for missing action")
	}
}

func TestFindChromeExecutable(t *testing.T) {

	path := findChromeExecutable()
	if path == "" {
		t.Skip("no Chrome/Chromium installed on this machine")
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("findChromeExecutable returned invalid path: %s: %v", path, err)
	}
}

func TestGetChromeVersion(t *testing.T) {
	path := findChromeExecutable()
	if path == "" {
		t.Skip("no Chrome/Chromium installed")
	}
	ver := getChromeVersion(context.Background(), path)
	if ver == 0 {
		t.Skip("could not determine Chrome version")
	}
	if ver < 50 {
		t.Errorf("Chrome version %d seems too low", ver)
	}
	t.Logf("Detected Chrome version: %d", ver)
}

func TestChromeNotFoundHelp(t *testing.T) {
	msg := chromeNotFoundHelp()
	if !strings.Contains(msg, "Chrome") {
		t.Errorf("error message should mention Chrome: %s", msg)
	}
	if !strings.Contains(strings.ToLower(msg), "install") {
		t.Errorf("error message should include install instructions: %s", msg)
	}
}

func TestBrowserFormatJSResult(t *testing.T) {
	tests := []struct {
		input    interface{}
		contains string
	}{
		{nil, "undefined"},
		{"hello", "hello"},
		{float64(42), "42"},
		{float64(3.14), "3.14"},
		{true, "true"},
		{false, "false"},
		{[]interface{}{"a", "b", "c"}, "[a, b, c]"},
	}

	for _, tt := range tests {
		result := formatJSResult(tt.input)
		if !strings.Contains(result, tt.contains) {
			t.Errorf("formatJSResult(%v) = %q, expected to contain %q", tt.input, result, tt.contains)
		}
	}
}

func TestRegistryCloseAll(t *testing.T) {
	r := NewRegistry()
	browser := NewBrowser()
	if err := r.Register(browser); err != nil {
		t.Fatal(err)
	}

	if err := r.Register(WebFetch{}); err != nil {
		t.Fatal(err)
	}

	errs := r.CloseAll()
	if len(errs) != 0 {
		t.Errorf("CloseAll should not return errors, got: %v", errs)
	}

	browser.mu.Lock()
	cleared := len(browser.profiles) == 0
	browser.mu.Unlock()
	if !cleared {
		t.Error("CloseAll should have cleared browser profiles")
	}
}
