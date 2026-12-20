//go:build windows

package tool

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func bgLivePermissionOK() bool { return true } // UI Automation needs no permission

// bgLiveFrontmost is the foreground window's process (must not change).
func bgLiveFrontmost(t *testing.T) string {
	t.Helper()
	out, err := runDesktopPowerShell(`
Add-Type @'
using System; using System.Runtime.InteropServices;
public class Win32FgLive { [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow(); }
'@
$h = [Win32FgLive]::GetForegroundWindow()
if ($h -eq [IntPtr]::Zero) { Write-Output ''; exit 0 }
$p = Get-Process | Where-Object { $_.MainWindowHandle -eq $h } | Select-Object -First 1
if ($p -eq $null) { Write-Output ('hwnd:' + $h) } else { Write-Output $p.ProcessName }
`, 20*time.Second)
	if err != nil {
		t.Logf("foreground window unavailable: %v", err)
		return ""
	}
	return strings.TrimSpace(string(out))
}

// bgLiveLaunch starts an application and waits until it has a window.
func bgLiveLaunch(t *testing.T, app string, args ...string) int {
	t.Helper()
	quoted := make([]string, 0, len(args))
	for _, a := range args {
		quoted = append(quoted, fmt.Sprintf("'%s'", strings.ReplaceAll(a, "'", "''")))
	}
	script := fmt.Sprintf("Start-Process -FilePath '%s' -ArgumentList @(%s) | Out-Null", app, strings.Join(quoted, ","))
	if _, err := runDesktopPowerShell(script, 20*time.Second); err != nil {
		t.Fatalf("start %s: %v", app, err)
	}
	name := strings.TrimSuffix(strings.ToLower(app), ".exe")
	for i := 0; i < 60; i++ {
		if pid := desktopFindPIDWindows(name); pid > 0 {
			time.Sleep(1500 * time.Millisecond) // let the window come up
			return pid
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Skipf("%s did not get a window", app)
	return 0
}

// TestDesktopBackgroundLiveWindowsNotepad types into a Notepad document
// through UI Automation (ValuePattern, no keystrokes) and reads it back; the
// window picture comes from PrintWindow; the foreground window is unchanged.
func TestDesktopBackgroundLiveWindowsNotepad(t *testing.T) {
	bgLiveGate(t)
	doc := filepath.Join(os.TempDir(), "gg-bg-control.txt")
	if err := os.WriteFile(doc, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	pid := bgLiveLaunch(t, "notepad.exe", doc)
	before := bgLiveFrontmost(t)
	els := bgLiveSnapshot(t, "Notepad")
	area, ok := bgLiveTextArea(els)
	if !ok {
		var seen []string
		for _, e := range els {
			seen = append(seen, fmt.Sprintf("%s %q ax=%v", e.Role, e.Label, e.Actions))
		}
		t.Skipf("Notepad exposes no text field (pid %d, %d elements): %v", pid, len(els), seen)
	}
	typed := " through UI Automation"
	// Notepad restores its previous (unsaved) session even when launched with
	// a fresh file, so the content is made deterministic first: a replace,
	// then the insert must append to exactly that.
	res := bgLiveRun(t, map[string]any{"action": "type", "mode": "background", "app": "Notepad", "ref": area.Ref, "text": "typed", "clear_first": true, "observe": "none"})
	if res.IsError {
		t.Fatalf("background type (clear_first): %s", res.Content)
	}
	res = bgLiveRun(t, map[string]any{"action": "type", "mode": "background", "app": "Notepad", "ref": area.Ref, "text": typed, "observe": "none"})
	if res.IsError {
		t.Fatalf("background type: %s", res.Content)
	}
	els = bgLiveSnapshot(t, "Notepad")
	area, ok = bgLiveTextArea(els)
	if !ok {
		t.Fatalf("text field gone after typing (%d elements)", len(els))
	}
	t.Logf("Notepad after type by ref: %s %q value=%q", area.Role, area.Label, area.Value)
	if strings.TrimSpace(area.Value) != "typed"+typed {
		t.Fatalf("insert did not append to the replaced content: value=%q", area.Value)
	}
	res = bgLiveRun(t, map[string]any{"action": "type", "mode": "background", "app": "Notepad", "ref": area.Ref, "text": "replaced", "clear_first": true, "observe": "none"})
	if res.IsError {
		t.Fatalf("clear_first type: %s", res.Content)
	}
	els = bgLiveSnapshot(t, "Notepad")
	if area, _ = bgLiveTextArea(els); strings.TrimSpace(area.Value) != "replaced" {
		t.Fatalf("clear_first did not replace the content: value=%q", area.Value)
	}
	// The window picture (PrintWindow) needs an interactive desktop.
	res = bgLiveRun(t, map[string]any{"action": "observe", "mode": "background", "app": "Notepad", "settle_ms": 50, "ocr": "off"})
	if res.IsError {
		t.Fatalf("background observe: %s", res.Content)
	}
	t.Logf("observed: images=%d\n%s", len(res.Images), res.Content)
	if before != "" && (len(res.Images) != 1 || !strings.Contains(res.Content, "window captured")) {
		t.Fatalf("background observe on an interactive desktop: images=%d content=%q", len(res.Images), res.Content)
	}
	bgLiveFrontmostUnchanged(t, before, bgLiveFrontmost(t), "Notepad control")
	t.Logf("Notepad: value=%q frontmost=%q", area.Value, before)
}
