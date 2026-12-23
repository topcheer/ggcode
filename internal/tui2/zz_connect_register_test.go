package tui2

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
)

// /connect and its aliases open the page; /provider stays on the model picker
// (it is the documented switch command for the local TUI and IM alike), as do
// /model and /models.
func TestConnectSlashDispatch(t *testing.T) {
	sh, sim, app, _ := connectTestShell(t, "", nil)
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "panel closed", func() bool { return sh.connectPanel == nil })
	waitForUI(t, app, "composer focus", func() bool { return app.Focused() == sh.composer.Node })
	for _, cmd := range []string{"/connect", "/providers", "/endpoints"} {
		typeAndEnter(sim, cmd)
		waitForUI(t, app, cmd+" opens the connect page", func() bool {
			return sh.connectPanel != nil && !sh.modelOpen
		})
		sim.InjectKey(tcell.KeyEsc, 0, 0)
		waitForUI(t, app, cmd+" closed", func() bool { return sh.connectPanel == nil })
		waitForUI(t, app, "composer focus after "+cmd, func() bool { return app.Focused() == sh.composer.Node })
	}
	for _, cmd := range []string{"/provider", "/model", "/models"} {
		typeAndEnter(sim, cmd)
		waitForUI(t, app, cmd+" still opens the model picker", func() bool {
			return sh.modelOpen && sh.connectPanel == nil
		})
		sim.InjectKey(tcell.KeyEsc, 0, 0)
		waitForUI(t, app, cmd+" closed", func() bool { return !sh.modelOpen })
		waitForUI(t, app, "composer focus after "+cmd, func() bool { return app.Focused() == sh.composer.Node })
	}
}

// Completion lists /connect right after /model with its description; the
// aliases are accepted but not listed (house rule for aliases).
func TestConnectSlashCompletion(t *testing.T) {
	idx := -1
	for i, spec := range slashCommandSpecs {
		if spec.name == "/model" {
			idx = i
		}
	}
	if idx < 0 || idx+1 >= len(slashCommandSpecs) {
		t.Fatal("/model missing from the completion table")
	}
	if got := slashCommandSpecs[idx+1]; got.name != "/connect" || got.desc != "Manage vendors, endpoints, API keys and discovered models" {
		t.Fatalf("spec after /model = %+v, want /connect", got)
	}
	for _, spec := range slashCommandSpecs {
		if spec.name == "/providers" || spec.name == "/endpoints" || spec.name == "/provider" {
			t.Fatalf("alias %q must not be listed in completion", spec.name)
		}
	}
}

// Both help documents carry a /connect row right after /model.
func TestConnectHelpRows(t *testing.T) {
	for _, tc := range []struct {
		name, doc, modelRow, wantRow string
	}{
		{"en", helpText, "- **/model** — switch model", "- **/connect** — vendors, endpoints, API keys and models (also /providers, /endpoints)"},
		{"zh", helpTextZH, "- **/model** — 切换模型", "- **/connect** — 管理服务商、端点、API Key 与模型（/providers、/endpoints）"},
	} {
		mi := strings.Index(tc.doc, tc.modelRow)
		ci := strings.Index(tc.doc, tc.wantRow)
		if mi < 0 || ci < 0 {
			t.Fatalf("%s help missing the /model or /connect row", tc.name)
		}
		if ci != mi+len(tc.modelRow)+1 {
			t.Fatalf("%s help: /connect row is not right after /model", tc.name)
		}
	}
}

// The panel hub lists Connections (23 panels: /pc joined in A9) and opens the page from it.
func TestConnectInspectorHubEntry(t *testing.T) {
	sh, sim, app, _ := connectTestShell(t, "", nil)
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "panel closed", func() bool { return sh.connectPanel == nil })
	waitForUI(t, app, "composer focus", func() bool { return app.Focused() == sh.composer.Node })
	typeAndEnter(sim, "/inspector")
	waitText(t, app, sim, "Panels (23)")
	// "Connections" sits below the visible window; filter to it ("connections"
	// alone also matches the MCP row's description).
	sim.InjectKeyBytes([]byte("endpoints"))
	waitForUI(t, app, "hub filtered", func() bool {
		return sh.inspectorPanel != nil && len(sh.inspectorPanel.sel.Items) == 1 && sh.inspectorPanel.sel.Items[0].ID == "connect"
	})
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "connect page opened from the hub", func() bool {
		return sh.inspectorPanel == nil && sh.connectPanel != nil
	})
}
