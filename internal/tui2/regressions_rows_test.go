// rows regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tui2

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
)

// ---- from zz_connect_register_test.go ----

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

// ---- from zz_pc_register_test.go ----

// /pc and its alias open the page; the model picker stays closed.
func TestPCSlashDispatch(t *testing.T) {
	sh, sim, app, _ := pcTestShell(t, "", nil)
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "panel closed", func() bool { return sh.pcPanel == nil })
	waitForUI(t, app, "composer focus", func() bool { return app.Focused() == sh.composer.Node })
	for _, cmd := range []string{"/pc", "/privateclaw"} {
		typeAndEnter(sim, cmd)
		waitForUI(t, app, cmd+" opens the pc page", func() bool {
			return sh.pcPanel != nil && !sh.modelOpen && sh.connectPanel == nil
		})
		sim.InjectKey(tcell.KeyEsc, 0, 0)
		waitForUI(t, app, cmd+" closed", func() bool { return sh.pcPanel == nil })
		waitForUI(t, app, "composer focus after "+cmd, func() bool { return app.Focused() == sh.composer.Node })
	}
}

// Completion lists /pc right after /im with its description; the alias is
// accepted but not listed (house rule for aliases).
func TestPCSlashCompletion(t *testing.T) {
	idx := -1
	for i, spec := range slashCommandSpecs {
		if spec.name == "/im" {
			idx = i
		}
	}
	if idx < 0 || idx+1 >= len(slashCommandSpecs) {
		t.Fatal("/im missing from the completion table")
	}
	if got := slashCommandSpecs[idx+1]; got.name != "/pc" || got.desc != "Manage PrivateClaw relay sessions (create, invite QR, renew, close, bind)" {
		t.Fatalf("spec after /im = %+v, want /pc", got)
	}
	for _, spec := range slashCommandSpecs {
		if spec.name == "/privateclaw" {
			t.Fatal("alias /privateclaw must not be listed in completion")
		}
	}
}

// Both help documents carry a /pc row right after /im.
func TestPCHelpRows(t *testing.T) {
	for _, tc := range []struct {
		name, doc, imRow, wantRow string
	}{
		{"en", helpText, "- **/im** — unified IM workbench: add / edit / delete adapters, bind / rebind, pairing code, mute, enable/disable", "- **/pc** — PrivateClaw relay sessions (also /privateclaw): list, new (label / group), invite QR, renew, close, bind this workspace"},
		{"zh", helpTextZH, "- **/im** — 统一 IM 工作台：新增/编辑/删除适配器、绑定/改绑、绑定码、静音、启用/禁用", "- **/pc** — PrivateClaw 中继会话（/privateclaw）：列表、新建（标签/群组）、邀请二维码、续期、关闭、绑定当前工作区"},
	} {
		mi := strings.Index(tc.doc, tc.imRow)
		ci := strings.Index(tc.doc, tc.wantRow)
		if mi < 0 || ci < 0 {
			t.Fatalf("%s help missing the /im or /pc row", tc.name)
		}
		if ci != mi+len(tc.imRow)+1 {
			t.Fatalf("%s help: /pc row is not right after /im", tc.name)
		}
	}
}

// The command palette lists the page with its slash hint.
func TestPCPaletteEntry(t *testing.T) {
	sh := &Shell{}
	var found bool
	for _, c := range sh.paletteCommands() {
		if c.id == "pc.open" {
			found = true
			if c.title != "PrivateClaw sessions" || !strings.Contains(c.desc, "/pc") || c.run == nil {
				t.Fatalf("palette entry = %+v", c)
			}
		}
	}
	if !found {
		t.Fatal("palette has no pc.open entry")
	}
	if paletteShortcutHints["pc.open"] != "/pc" {
		t.Fatalf("palette hint for pc.open = %q, want /pc", paletteShortcutHints["pc.open"])
	}
	if trUILang("zh", "PrivateClaw sessions") == "PrivateClaw sessions" {
		t.Fatal("palette title must be a catalog key")
	}
}

// The panel hub lists PrivateClaw (23 panels) and opens the page from it.
func TestPCInspectorHubEntry(t *testing.T) {
	sh, sim, app, _ := pcTestShell(t, "", nil)
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "panel closed", func() bool { return sh.pcPanel == nil })
	waitForUI(t, app, "composer focus", func() bool { return app.Focused() == sh.composer.Node })
	typeAndEnter(sim, "/inspector")
	waitText(t, app, sim, "Panels (23)")
	sim.InjectKeyBytes([]byte("privateclaw"))
	waitForUI(t, app, "hub filtered", func() bool {
		return sh.inspectorPanel != nil && len(sh.inspectorPanel.sel.Items) == 1 && sh.inspectorPanel.sel.Items[0].ID == "pc"
	})
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "pc page opened from the hub", func() bool {
		return sh.inspectorPanel == nil && sh.pcPanel != nil
	})
}
