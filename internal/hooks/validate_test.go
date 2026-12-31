package hooks

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidateHooks_AllValid(t *testing.T) {
	cfg := HookConfig{
		PreToolUse: []Hook{
			{Match: "write_file", Command: "echo ok"},
		},
		PostToolUse: []Hook{
			{Match: "write_file", Command: "echo ok", InjectOutput: true},
		},
		OnAgentStop: []Hook{
			{Match: "*", Type: HookTypeHTTP, URL: "https://example.com"},
		},
	}
	errs := ValidateHooks(cfg)
	if len(errs) != 0 {
		t.Errorf("expected no errors, got %v", errs)
	}
}

func TestValidateHooks_HTTPMissingURL(t *testing.T) {
	cfg := HookConfig{
		PreToolUse: []Hook{
			{Match: "write_file", Type: HookTypeHTTP},
		},
	}
	errs := ValidateHooks(cfg)
	if len(errs) != 1 {
		t.Fatalf("expected 1 error, got %d: %v", len(errs), errs)
	}
	if errs[0] != "pre_tool_use[0]: type=http requires url" {
		t.Errorf("unexpected error: %s", errs[0])
	}
}

func TestValidateHooks_CommandMissingCommand(t *testing.T) {
	cfg := HookConfig{
		PostToolUse: []Hook{
			{Match: "write_file"},
		},
	}
	errs := ValidateHooks(cfg)
	if len(errs) != 1 {
		t.Fatalf("expected 1 error, got %d: %v", len(errs), errs)
	}
}

func TestValidateHooks_MissingMatch(t *testing.T) {
	cfg := HookConfig{
		PreToolUse: []Hook{
			{Command: "echo ok"},
		},
	}
	errs := ValidateHooks(cfg)
	if len(errs) != 1 {
		t.Fatalf("expected 1 error, got %d: %v", len(errs), errs)
	}
}

func TestValidateHooks_InvalidTimeout(t *testing.T) {
	cfg := HookConfig{
		PreToolUse: []Hook{
			{Match: "*", Type: HookTypeHTTP, URL: "https://example.com", Timeout: "not-a-duration"},
		},
	}
	errs := ValidateHooks(cfg)
	if len(errs) != 1 {
		t.Fatalf("expected 1 error, got %d: %v", len(errs), errs)
	}
}

func TestValidateHooks_InjectOutputWrongEvent(t *testing.T) {
	cfg := HookConfig{
		PreToolUse: []Hook{
			{Match: "*", Command: "echo ok", InjectOutput: true},
		},
	}
	errs := ValidateHooks(cfg)
	if len(errs) != 1 {
		t.Fatalf("expected 1 error, got %d: %v", len(errs), errs)
	}
}

func TestValidateHooks_Empty(t *testing.T) {
	cfg := HookConfig{}
	errs := ValidateHooks(cfg)
	if len(errs) != 0 {
		t.Errorf("empty config should have no errors, got %v", errs)
	}
}

func TestValidateHooks_OnCompaction(t *testing.T) {
	cfg := HookConfig{
		OnCompaction: []Hook{
			{Match: "*", Command: "echo compacted"},
		},
	}
	errs := ValidateHooks(cfg)
	if len(errs) != 0 {
		t.Errorf("on_compaction hook should be valid, got %v", errs)
	}
}

func TestValidateHooks_OnCompaction_Invalid(t *testing.T) {

	cfg := HookConfig{
		OnCompaction: []Hook{
			{Match: "", Command: ""},
		},
	}
	errs := ValidateHooks(cfg)
	if len(errs) < 2 {
		t.Fatalf("expected at least 2 errors for invalid on_compaction hook, got %d: %v", len(errs), errs)
	}
	foundMatchErr := false
	foundCmdErr := false
	for _, e := range errs {
		if strings.Contains(e, "on_compaction[0]: match is required") {
			foundMatchErr = true
		}
		if strings.Contains(e, "on_compaction[0]: type=command requires command") {
			foundCmdErr = true
		}
	}
	if !foundMatchErr {
		t.Errorf("expected match-required error, got %v", errs)
	}
	if !foundCmdErr {
		t.Errorf("expected command-required error, got %v", errs)
	}
}

// OnCompaction hooks are fire-and-forget: RunCompactionHooks returns at once
// and the hook runs in the background -- proven by the marker file appearing
// after RunCompactionHooks has already returned.
func TestRunCompactionHooks_FireAndForget(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker.txt")
	cfg := HookConfig{
		OnCompaction: []Hook{writeMarkerHook(t, marker)},
	}

	RunCompactionHooks(cfg, HookEnv{
		TokenBefore: 50000,
		TokenAfter:  15000,
	})

	deadline := time.Now().Add(5 * time.Second)
	for readMarker(t, marker) == "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := readMarker(t, marker); got != "fired" {
		t.Fatalf("on_compaction hook did not fire after Dispatch returned (marker=%q)", got)
	}
}

func TestBuildPayload_OnCompaction(t *testing.T) {
	p := BuildPayload(HookEnv{
		Event:       EventOnCompaction,
		TokenBefore: 50000,
		TokenAfter:  15000,
	})
	if p.Compaction == nil {
		t.Fatal("expected Compaction payload")
	}
	if p.Compaction.TokenBefore != 50000 || p.Compaction.TokenAfter != 15000 {
		t.Errorf("unexpected compaction payload: %+v", p.Compaction)
	}
	if p.Compaction.Reclaimed != 35000 {
		t.Errorf("expected reclaimed=35000, got %d", p.Compaction.Reclaimed)
	}
}
