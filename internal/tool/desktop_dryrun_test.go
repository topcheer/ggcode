package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func runDesktopDryRun(t *testing.T, input string) Result {
	t.Helper()
	res, err := DesktopControlTool{}.Execute(context.Background(), json.RawMessage(input))
	if err != nil {
		t.Fatalf("Execute(%s): unexpected error %v", input, err)
	}
	return res
}

func TestDesktopDryRunClick(t *testing.T) {
	res := runDesktopDryRun(t, `{"action":"click","x":100,"y":200,"dry_run":true}`)
	if res.IsError {
		t.Fatalf("dry_run click: got an error result %+v", res)
	}
	for _, want := range []string{
		"dry_run click: nothing posted or captured",
		"gate: would run (no confirmation needed)",
		"planned",
		"move(100.0,200.0)",
		"mouse_down(100.0,200.0) left",
		"mouse_up(100.0,200.0) left",
	} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("dry_run click content lacks %q:\n%s", want, res.Content)
		}
	}
	if strings.Contains(res.Content, "Observed") {
		t.Errorf("dry_run click ran an observation:\n%s", res.Content)
	}
}

func TestDesktopDryRunDoubleAndRightClick(t *testing.T) {
	res := runDesktopDryRun(t, `{"action":"double_click","x":10,"y":20,"dry_run":true}`)
	if !strings.Contains(res.Content, "mouse_down(10.0,20.0) left n=2") {
		t.Errorf("double_click plan lacks the n=2 click state:\n%s", res.Content)
	}
	res = runDesktopDryRun(t, `{"action":"right_click","x":10,"y":20,"dry_run":true}`)
	if !strings.Contains(res.Content, "mouse_down(10.0,20.0) right") {
		t.Errorf("right_click plan lacks the right button:\n%s", res.Content)
	}
}

func TestDesktopDryRunTypeAndScroll(t *testing.T) {
	res := runDesktopDryRun(t, `{"action":"type","text":"hello","dry_run":true}`)
	if !strings.Contains(res.Content, `unicode("hello")`) {
		t.Errorf("type plan lacks the unicode event:\n%s", res.Content)
	}
	res = runDesktopDryRun(t, `{"action":"scroll","x":10,"y":20,"direction":"down","amount":3,"dry_run":true}`)
	if !strings.Contains(res.Content, "scroll(10.0,20.0 dx=0 dy=-3)") {
		t.Errorf("scroll plan wrong:\n%s", res.Content)
	}
	res = runDesktopDryRun(t, `{"action":"drag","x":1,"y":2,"to_x":30,"to_y":40,"dry_run":true}`)
	if !strings.Contains(res.Content, "mouse_drag(") || !strings.Contains(res.Content, "mouse_down(1.0,2.0) left") {
		t.Errorf("drag plan wrong:\n%s", res.Content)
	}
}

func TestDesktopDryRunKeyCombo(t *testing.T) {
	res := runDesktopDryRun(t, `{"action":"key_combo","text":"cmd+c","dry_run":true}`)
	if res.IsError {
		t.Fatalf("dry_run key_combo: got an error %+v", res)
	}
	for _, want := range []string{"key_down(cmd)", "key_down(c)", "key_up(c)", "key_up(cmd)"} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("cmd+c plan lacks %q:\n%s", want, res.Content)
		}
	}
}

func TestDesktopDryRunModifierClickAndHoldKey(t *testing.T) {
	res := runDesktopDryRun(t, `{"action":"modifier_click","x":50,"y":60,"text":"cmd+shift","dry_run":true}`)
	if res.IsError {
		t.Fatalf("dry_run modifier_click: got an error %+v", res)
	}
	for _, want := range []string{"key_down(cmd)", "key_down(shift)", "mouse_down(50.0,60.0) left [cmd+shift]", "mouse_up(50.0,60.0) left [cmd+shift]", "key_up(shift)", "key_up(cmd)"} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("modifier_click plan lacks %q:\n%s", want, res.Content)
		}
	}
	res = runDesktopDryRun(t, `{"action":"hold_key","text":"shift","duration":300,"dry_run":true}`)
	if res.IsError {
		t.Fatalf("dry_run hold_key: got an error %+v", res)
	}
	for _, want := range []string{"key_down(shift)", "sleep(300ms)", "key_up(shift)"} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("hold_key plan lacks %q:\n%s", want, res.Content)
		}
	}
	res = runDesktopDryRun(t, `{"action":"modifier_click","x":1,"y":2,"text":"bogus","dry_run":true}`)
	if !res.IsError || !strings.Contains(res.Content, "dry_run modifier_click") {
		t.Errorf("modifier_click with unknown modifier: got %+v want an error", res)
	}
}

func TestDesktopDryRunRiskyActionIsReportedNotRefused(t *testing.T) {
	res := runDesktopDryRun(t, `{"action":"quit_app","text":"Safari","dry_run":true}`)
	if res.IsError {
		t.Fatalf("dry_run quit_app: got an error result %+v, want a preview", res)
	}
	if !strings.Contains(res.Content, "gate: would require confirm_risky") {
		t.Errorf("dry_run quit_app lacks the gate line:\n%s", res.Content)
	}
	if !strings.Contains(res.Content, `would ask the OS to quit_app "Safari"`) {
		t.Errorf("dry_run quit_app lacks the prose note:\n%s", res.Content)
	}
	// The same action without dry_run is still refused by the gate.
	plain, err := DesktopControlTool{}.Execute(context.Background(), json.RawMessage(`{"action":"quit_app","text":"Safari"}`))
	if err != nil {
		t.Fatalf("quit_app without confirm: unexpected error %v", err)
	}
	if !plain.IsError || !strings.Contains(plain.Content, "confirm_risky") {
		t.Errorf("quit_app without confirm: got %+v want the gate refusal", plain)
	}
	// A risky key combo renders both the gate and the planned events.
	res = runDesktopDryRun(t, `{"action":"key_combo","text":"cmd+q","dry_run":true}`)
	if res.IsError || !strings.Contains(res.Content, "gate: would require confirm_risky") {
		t.Errorf("dry_run cmd+q: got %+v want the gate line", res)
	}
	if !strings.Contains(res.Content, "key_down(q)") {
		t.Errorf("dry_run cmd+q lacks the planned events:\n%s", res.Content)
	}
}

func TestDesktopDryRunPlatformActionNote(t *testing.T) {
	res := runDesktopDryRun(t, `{"action":"launch_app","text":"Safari","dry_run":true}`)
	if res.IsError {
		t.Fatalf("dry_run launch_app: got an error %+v", res)
	}
	if !strings.Contains(res.Content, `would ask the OS to launch_app "Safari"`) {
		t.Errorf("dry_run launch_app lacks the note:\n%s", res.Content)
	}
	if strings.Contains(res.Content, "planned") {
		t.Errorf("dry_run launch_app claims planned events:\n%s", res.Content)
	}
}

func TestDesktopDryRunBatch(t *testing.T) {
	res := runDesktopDryRun(t, `{"action":"batch","dry_run":true,"actions":[{"action":"click","x":1,"y":2},{"action":"move","x":3,"y":4}]}`)
	if res.IsError {
		t.Fatalf("dry_run batch: got an error %+v", res)
	}
	if strings.Count(res.Content, "dry_run ") != 2 {
		t.Errorf("dry_run batch: want two dry-run items:\n%s", res.Content)
	}
	for _, want := range []string{"move(1.0,2.0)", "move(3.0,4.0)"} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("dry_run batch lacks %q:\n%s", want, res.Content)
		}
	}
	if strings.Contains(res.Content, "Observed") {
		t.Errorf("dry_run batch ran an observation:\n%s", res.Content)
	}
}

func TestDesktopDryRunUnknownRef(t *testing.T) {
	res := runDesktopDryRun(t, `{"action":"click","ref":"@d999","dry_run":true}`)
	if !res.IsError || !strings.Contains(res.Content, "unknown element ref") {
		t.Errorf("dry_run with unknown ref: got %+v want an unknown-ref error", res)
	}
}
