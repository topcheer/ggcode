package hooks

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A hook the user switched off from the TUI (/hooks disable) stays in the
// config with Disabled=true and Dispatch skips it - on the synchronous path
// (a blocking hook no longer blocks) and on the async path alike.
func TestDispatchSkipsDisabledHooksSync(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker.txt")
	blocking := Hook{
		Match:    "*",
		Command:  hookCmd(t, "stderr-exit", 2, "should never run"),
		Disabled: true,
	}
	cfg := HookConfig{PreToolUse: []Hook{blocking, writeMarkerHook(t, marker)}}

	res := Dispatch(cfg, HookEnv{Event: EventPreToolUse, ToolName: "write_file"})

	if !res.Allowed {
		t.Fatalf("a disabled blocking hook must not block; Allowed=false output=%q", res.Output)
	}
	if got := readMarker(t, marker); got != "fired" {
		t.Fatalf("the enabled hook after the disabled one must still run (marker=%q)", got)
	}
}

func TestDispatchSkipsDisabledHooksAsync(t *testing.T) {
	dir := t.TempDir()
	enabled := filepath.Join(dir, "enabled.txt")
	disabled := filepath.Join(dir, "disabled.txt")
	cfg := HookConfig{OnAgentStop: []Hook{
		{Command: hookCmd(t, "write", "fired", disabled), Disabled: true},
		writeMarkerHook(t, enabled),
	}}

	Dispatch(cfg, HookEnv{Event: EventOnAgentStop})

	deadline := time.Now().Add(5 * time.Second)
	for readMarker(t, enabled) == "" {
		if time.Now().After(deadline) {
			t.Fatalf("enabled async hook did not run; marker=%q", readMarker(t, enabled))
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Both hooks would have been spawned together had the disabled one been
	// routed; give it the chance to misbehave before declaring it skipped.
	time.Sleep(200 * time.Millisecond)
	if got := readMarker(t, disabled); got != "" {
		t.Fatalf("disabled async hook ran (marker=%q)", got)
	}
}

func TestActiveHooksFiltersOnlyDisabled(t *testing.T) {
	list := []Hook{{Command: "a"}, {Command: "b", Disabled: true}, {Command: "c"}, {Command: "d", Disabled: true}}
	got := activeHooks(list)
	if len(got) != 2 || got[0].Command != "a" || got[1].Command != "c" {
		t.Fatalf("activeHooks = %+v, want [a c]", got)
	}
	// Nothing disabled: the original slice comes back untouched.
	same := []Hook{{Command: "a"}, {Command: "b"}}
	if out := activeHooks(same); &out[0] != &same[0] {
		t.Fatalf("activeHooks copied a list with no disabled hook")
	}
	if out := activeHooks(nil); len(out) != 0 {
		t.Fatalf("activeHooks(nil) = %+v", out)
	}
}

// The agent runs pre_tool_use / post_tool_use / on_user_message hooks through
// RunPreHooks / RunPostHooks / RunUserMessageHooks (the raw config list), not
// through Dispatch: a disabled hook must be dropped on those paths too, or
// /hooks disable would print "disabled" while the hook keeps blocking tools.
func TestAgentSyncRunnersSkipDisabledHooks(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker.txt")
	disabled := Hook{Match: "*", Command: hookCmd(t, "stderr-exit", 2, "should never run"), Disabled: true}
	enabled := writeMarkerHook(t, marker)
	runners := map[string]func([]Hook, HookEnv) HookResult{
		"RunPreHooks": RunPreHooks, "RunPostHooks": RunPostHooks, "RunUserMessageHooks": RunUserMessageHooks,
	}
	for name, run := range runners {
		os.Remove(marker)
		res := run([]Hook{disabled, enabled}, HookEnv{ToolName: "write_file"})
		if !res.Allowed {
			t.Fatalf("%s: a disabled blocking hook must not block (output=%q)", name, res.Output)
		}
		if got := readMarker(t, marker); got != "fired" {
			t.Fatalf("%s: the enabled hook must still run (marker=%q)", name, got)
		}
	}
}
