//go:build linux

package tool

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// bgLivePermissionOK: the accessibility bus is reachable (python3 + PyGObject
// + Atspi typelib + a registry daemon).
func bgLivePermissionOK() bool {
	out, err := exec.Command("python3", "-c", "import gi; gi.require_version('Atspi','2.0'); from gi.repository import Atspi; Atspi.get_desktop(0)").CombinedOutput()
	return err == nil && !strings.Contains(string(out), "Error")
}

// bgLiveFrontmost: the ACTIVE window's application name through AT-SPI.
func bgLiveFrontmost(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("python3", "-c", `
import gi
gi.require_version('Atspi', '2.0')
from gi.repository import Atspi
active = ''
desk = Atspi.get_desktop(0)
for a in range(desk.get_child_count()):
    app = desk.get_child_at_index(a)
    if app is None:
        continue
    for w in range(app.get_child_count()):
        win = app.get_child_at_index(w)
        try:
            if win is not None and win.get_state_set().contains(Atspi.StateType.ACTIVE):
                active = app.get_name() or ''
        except Exception:
            pass
print(active)
`).Output()
	if err != nil {
		t.Logf("active window unavailable: %v", err)
		return ""
	}
	return strings.TrimSpace(string(out))
}

// bgLiveLaunch starts a program on the display (not activated by us) with its
// output captured, and waits for it to show up.
func bgLiveLaunch(t *testing.T, app string, args ...string) int {
	t.Helper()
	cmd := exec.Command(app, args...)
	cmd.Env = append(os.Environ(), "GTK_MODULES=gail:atk-bridge", "NO_AT_BRIDGE=0")
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", app, err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	for i := 0; i < 40; i++ {
		if pid := desktopFindPIDLinux(app); pid > 0 {
			time.Sleep(1200 * time.Millisecond)
			return pid
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Skipf("%s did not register on the accessibility bus", app)
	return 0
}

// TestDesktopBackgroundLiveLinuxZenity fills a zenity entry dialog through
// AT-SPI (editable text, no keystrokes), presses its OK button through its
// action, and checks the text zenity prints - the dialog's own result - while
// the ACTIVE window stays what it was.
func TestDesktopBackgroundLiveLinuxZenity(t *testing.T) {
	bgLiveGate(t)
	if _, err := exec.LookPath("zenity"); err != nil {
		t.Skip("zenity not installed")
	}
	before := bgLiveFrontmost(t)
	out := filepath.Join(os.TempDir(), "gg-zenity-out.txt")
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cmd := exec.Command("zenity", "--entry", "--title=gg-bg", "--text=Type here", "--ok-label=OK", "--cancel-label=Cancel")
	cmd.Stdout = f
	cmd.Env = append(os.Environ(), "GTK_MODULES=gail:atk-bridge", "NO_AT_BRIDGE=0")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start zenity: %v", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	var pid int
	for i := 0; i < 40; i++ {
		if pid = desktopFindPIDLinux("zenity"); pid > 0 {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if pid == 0 {
		t.Skip("zenity did not register on the accessibility bus (is at-spi2-core's registry running on this session bus?)")
	}
	// The process is on /proc before it is on the accessibility bus: wait for
	// the walk to see it (up to ~8 s).
	var els []desktopElement
	for i := 0; i < 16; i++ {
		res, err := bgLiveTry(map[string]any{"action": "snapshot_ui", "mode": "background", "app": "zenity"})
		if err == nil && !res.IsError {
			if jerr := json.Unmarshal([]byte(res.Content), &els); jerr == nil && len(els) > 0 {
				break
			}
		} else if err != nil {
			t.Logf("zenity not walkable yet: %v", err)
		}
		time.Sleep(500 * time.Millisecond)
	}
	if len(els) == 0 {
		t.Fatalf("zenity (pid %d) never appeared on the accessibility bus", pid)
	}
	time.Sleep(500 * time.Millisecond) // let the dialog finish laying out
	els = bgLiveSnapshot(t, "zenity")
	area, ok := bgLiveTextArea(els)
	if !ok {
		var seen []string
		for _, e := range els {
			seen = append(seen, e.Role+":"+e.Label+" ax="+strings.Join(e.Actions, ","))
		}
		t.Skipf("zenity exposes no text entry (%d elements): %v", len(els), seen)
	}
	typed := "typed through AT-SPI"
	res := bgLiveRun(t, map[string]any{"action": "type", "mode": "background", "app": "zenity", "ref": area.Ref, "text": typed, "clear_first": true, "observe": "none"})
	if res.IsError {
		t.Fatalf("background type: %s", res.Content)
	}
	els = bgLiveSnapshot(t, "zenity")
	if area, _ = bgLiveTextArea(els); strings.TrimSpace(area.Value) != typed {
		var seen []string
		for _, e := range els {
			if e.Value != "" {
				seen = append(seen, e.Role+":"+e.Label+"="+e.Value)
			}
		}
		t.Fatalf("entry does not hold the typed text: value=%q (values: %v)", area.Value, seen)
	}
	bgLivePress(t, "zenity", "OK", "Ok", "ok")
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("zenity exited with %v (OK should print the entry's text)", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("zenity did not exit after pressing OK through AT-SPI")
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("zenity output: %v", err)
	}
	if strings.TrimSpace(string(got)) != typed {
		t.Fatalf("zenity printed %q, want %q", strings.TrimSpace(string(got)), typed)
	}
	bgLiveFrontmostUnchanged(t, before, bgLiveFrontmost(t), "zenity control")
	t.Logf("zenity printed %q through AT-SPI only; active window before=%q", strings.TrimSpace(string(got)), before)
}
