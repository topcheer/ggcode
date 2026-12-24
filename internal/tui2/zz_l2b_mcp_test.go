package tui2

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// lastToastText returns the newest toast the shell recorded ("" when none).
func lastToastText(sh *Shell) string {
	records := sh.toastHistorySnapshot()
	if len(records) == 0 {
		return ""
	}
	return records[0].Message
}

// L2b e3 (#6252): the /mcp panel's action toasts and status line are catalog
// keys with placeholders, so a zh shell reads "正在重连 web-reader" and
// "MCP：reconnect web-reader" with the server name in place. Before, the
// reconnect / refresh / disable / enable toasts, the failure toast and the
// status line were English-only concatenations next to translated chrome.
func TestMCPPanelToastsLocalizedZh(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	fail := false
	infos := []MCPInfo{{Name: "web-reader", Transport: "http", Connected: true, ToolNames: []string{"fetch"}}}
	sh := New(Options{
		App: app, SessionName: "mcp-zh", Backend: &fakeBackend{}, Language: "zh",
		MCPProvider: func() []MCPInfo {
			mu.Lock()
			defer mu.Unlock()
			return append([]MCPInfo(nil), infos...)
		},
		OnMCPAction: func(action, name string) error {
			mu.Lock()
			defer mu.Unlock()
			if fail {
				return errors.New("boom")
			}
			return nil
		},
	})
	startRun(t, app)
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])
	typeAndEnter(sim, "/mcp")
	waitForUI(t, app, "mcp panel", func() bool { return sh.mcpPanel != nil })
	waitStripped(t, app, sim, zhUIStrings["MCP servers"])

	// Reconnect through the real key path (Enter on the first row).
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	wantToast := fmt.Sprintf(zhUIStrings["Reconnecting %s"], "web-reader")
	waitForUI(t, app, "zh reconnect toast", func() bool { return lastToastText(sh) == wantToast })
	if wantStatus := fmt.Sprintf(zhUIStrings["MCP: %s %s"], "reconnect", "web-reader"); sh.statusRaw != wantStatus {
		t.Errorf("status after reconnect = %q, want %q", sh.statusRaw, wantStatus)
	}

	// A failing action names the action and the error in one zh sentence.
	mu.Lock()
	fail = true
	mu.Unlock()
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	wantFail := fmt.Sprintf(zhUIStrings["MCP %s failed: %s"], "reconnect", "boom")
	waitForUI(t, app, "zh failure toast", func() bool { return lastToastText(sh) == wantFail })
	if strings.Contains(wantFail, "failed:") || wantFail == "MCP reconnect failed: boom" {
		t.Fatalf("zh failure toast is the English concatenation: %q", wantFail)
	}
}

// L2b e3: the two unavailable notices (no MCP provider / no config editor in
// this session) are catalog keys too - transcript row and status line in zh.
func TestMCPUnavailableNoticesLocalizedZh(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "mcp-unavailable-zh", Backend: &fakeBackend{}, Language: "zh"})
	startRun(t, app)
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])

	n := len(sh.entries)
	typeAndEnter(sim, "/mcp")
	if got := lastEntry(t, app, sh, n); got != zhUIStrings["MCP is unavailable in this session."] {
		t.Errorf("/mcp without a provider: transcript row = %q, want %q", got, zhUIStrings["MCP is unavailable in this session."])
	}
	if sh.statusRaw != "MCP unavailable" {
		t.Errorf("/mcp without a provider: status = %q", sh.statusRaw)
	}
	waitStripped(t, app, sim, zhUIStrings["MCP unavailable"])

	uiEval(t, app, func() bool { sh.OpenMCPForm(""); return true })
	last := sh.entries[len(sh.entries)-1].Text
	if last != zhUIStrings["MCP configuration editing is unavailable in this session."] {
		t.Errorf("OpenMCPForm without a provider: transcript row = %q", last)
	}
	if sh.statusRaw != "MCP editing unavailable" {
		t.Errorf("OpenMCPForm without a provider: status = %q", sh.statusRaw)
	}
	waitStripped(t, app, sim, zhUIStrings["MCP editing unavailable"])
}

// L2b f4 (#6252): the "Copy URL" button of the generic QR dialog and of the
// inline connection-panel QR view is a catalog key (zh "复制链接"); both used
// to be the English literal next to translated chrome.
func TestCopyURLButtonLocalizedZh(t *testing.T) {
	sim := newSim(t, 100, 36)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "copy-url-zh", Backend: &fakeBackend{}, Language: "zh",
		OnETunnelStatus: func() ETunnelStatus { return ETunnelStatus{Active: false} },
		OnETunnelStart: func() (ETunnelInvite, error) {
			return ETunnelInvite{URL: "https://public.example/#token=qr", QRCode: "QR-LINE"}, nil
		},
	})
	stop := startRun(t, app)
	defer stop()
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])
	if zhUIStrings["Copy URL"] == "Copy URL" {
		t.Fatal("zh catalog has no translation for Copy URL")
	}

	// Generic QR dialog (qr_dialog.go): /pc invite, IM pairing, WeChat. The sim
	// garbles a CJK Button label drawn beside a footer hint (a go-opentui
	// rendering quirk, the same with the English label before this change), so
	// the button is located through the node tree ("qr.copy" in the dialog
	// footer) and exercised: the click copies the URL and the toast is the zh
	// "Copied URL" - and the key itself is translated in every catalog, so the
	// label the button draws is the catalog value.
	if trUILang("zh", "Copy URL") == "Copy URL" {
		t.Fatal("zh catalog has no translation for Copy URL")
	}
	opened := false
	uiEval(t, app, func() bool {
		opened = sh.OpenQRDialog("邀请", "https://share.example/#token=tok", "", "")
		return true
	})
	if !opened {
		t.Fatal("OpenQRDialog refused")
	}
	var btn *core.Node
	waitForUI(t, app, "qr.copy button in the dialog footer", func() bool {
		btn = findNode(sh.qrDlg.Footer, "qr.copy")
		return btn != nil && !btn.Bounds.Empty()
	})
	clickCell(t, sim, btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y)
	if want := zhUIStrings["Copied URL"]; want == "Copied URL" {
		t.Fatal("zh catalog has no translation for Copied URL")
	}
	waitForUI(t, app, "zh Copied URL toast", func() bool { return lastToastText(sh) == zhUIStrings["Copied URL"] })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "qr dialog closed", func() bool { return sh.qrDlg == nil })

	// Inline QR view of the connection panel (connection_panel.go): /et tunnel.
	typeAndEnter(sim, "/et")
	waitForUI(t, app, "webui panel", func() bool { return sh.webuiPanel != nil })
	clickText(t, sim, app, "Start tunnel [s]")
	waitForUI(t, app, "inline QR opened", func() bool {
		return sh.webuiPanel != nil && sh.webuiPanel.qrActive
	})
	waitStripped(t, app, sim, zhUIStrings["Copy URL"])
}
