//go:build darwin && cgo

package mac

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestAXTreeSeesChromiumWebContent: Chromium (and Electron) apps only build
// their accessibility tree after a client announces itself with
// AXEnhancedUserInterface, which gg_ax_tree does. Without it the walk saw
// the menu bar and the window title but not a single button of the page
// (seen live through screen-eval: the planner clicked blind). Opens a real
// Chrome window on the desktop, so it is opt-in (GGCODE_SCREEN_LIVE=1); it
// also skips when Chrome is missing or Accessibility is not granted.
func TestAXTreeSeesChromiumWebContent(t *testing.T) {
	if os.Getenv("GGCODE_SCREEN_LIVE") == "" {
		t.Skip("live screen test; set GGCODE_SCREEN_LIVE=1 to run it")
	}
	if !Permissions().Accessibility {
		t.Skip("Accessibility permission not granted")
	}
	chrome := "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
	if _, err := os.Stat(chrome); err != nil {
		t.Skip("Chrome not installed")
	}
	profile, err := os.MkdirTemp("", "axprobe-*")
	if err != nil {
		t.Skip("temp profile:", err)
	}
	defer os.RemoveAll(profile)
	page := "data:text/html,<title>Probe</title><h1>Probe page</h1><button id='plus' style='font-size:30px;padding:20px'>+</button><input id='name' placeholder='Customer name' style='font-size:24px'>"
	cmd := exec.Command(chrome, "--user-data-dir="+profile, "--no-first-run", "--no-default-browser-check",
		"--window-size=1000,700", "--window-position=40,40", "--app="+page)
	if err := cmd.Start(); err != nil {
		t.Skip("chrome:", err)
	}
	defer func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() }()
	time.Sleep(4 * time.Second)
	var roles []string
	seen := ""
	for i := 0; i < 8 && len(roles) == 0; i++ {
		res, err := AXTree(AXOptions{MaxDepth: 10, MaxNodes: 400, ChildCap: 80, Budget: 2 * time.Second})
		if err != nil {
			t.Fatalf("AXTree: %v", err)
		}
		seen += fmt.Sprintf(" [%s: %d elements]", res.App, len(res.Elements))
		if res.App != "Google Chrome" {
			time.Sleep(700 * time.Millisecond)
			continue
		}
		for _, e := range res.Elements {
			if e.Role == "AXButton" || e.Role == "AXTextField" || e.Role == "AXWebArea" {
				roles = append(roles, fmt.Sprintf("%s:%q@%.0f,%.0f %.0fx%.0f", e.Role, e.Label, e.X, e.Y, e.W, e.H))
			}
		}
		time.Sleep(700 * time.Millisecond)
	}
	if len(roles) == 0 {
		t.Fatalf("walk of Chrome found no web content; the AXEnhancedUserInterface announcement is missing (walks:%s)", seen)
	}
	t.Logf("web elements: %s", strings.Join(roles, " | "))
	if !strings.Contains(strings.Join(roles, " "), `AXButton:"+"@`) {
		t.Fatalf("page button missing from the walk: %s", strings.Join(roles, " | "))
	}
}
