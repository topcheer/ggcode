package tui2

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// L2b N2 (#6263 cross-review): the QR dialog's Copy URL button label is the
// catalog value for the shell's language. The f4 test exercised the button
// through the node tree but never compared the label; OpenQRDialog now keeps
// the button (s.qrCopyBtn) so the label is pinned in zh and fr, and the
// handle clears with the dialog. Mutation: the label back to the English
// literal -> RED.
func TestCopyURLButtonLabelFollowsTheLanguage(t *testing.T) {
	for _, lang := range []string{"zh", "fr"} {
		want := langCatalog(lang)["Copy URL"]
		if want == "" || want == "Copy URL" {
			t.Fatalf("%s catalog has no translation for Copy URL", lang)
		}
		sim := newSim(t, 100, 36)
		app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
		sh := New(Options{App: app, SessionName: "copy-url-" + lang, Backend: &fakeBackend{}, Language: lang})
		stop := startRun(t, app)
		waitStripped(t, app, sim, trUILang(lang, "Ask a question or describe a task"))
		opened := false
		uiEval(t, app, func() bool {
			opened = sh.OpenQRDialog("QR", "https://share.example/#token=tok", "", "")
			return true
		})
		if !opened {
			t.Fatalf("%s: OpenQRDialog refused", lang)
		}
		if got := uiEval(t, app, func() string { return sh.qrCopyBtn.Label }); got != want {
			t.Errorf("%s: Copy URL label = %q, want the catalog value %q", lang, got, want)
		}
		sim.InjectKey(tcell.KeyEsc, 0, 0)
		waitForUI(t, app, "qr dialog closed", func() bool { return sh.qrDlg == nil })
		if !uiEval(t, app, func() bool { return sh.qrCopyBtn == nil }) {
			t.Errorf("%s: the Copy URL handle must clear with the dialog", lang)
		}
		// A dialog without a URL has no button and no handle.
		uiEval(t, app, func() bool {
			opened = sh.OpenQRDialog("QR only", "", "QR-LINE", "")
			return true
		})
		if !opened || !uiEval(t, app, func() bool { return sh.qrCopyBtn == nil }) {
			t.Fatalf("%s: a QR without a URL must not carry a Copy URL button", lang)
		}
		stop()
	}
}

// L2b N5 (#6263 cross-review): the status lines and toasts that still carried
// the English literal next to a catalogued sibling - the /update apply
// ("Preparing update", "Preparing update…", "Update failed"), the sub-agent
// end states ("Agent failed: %s", "Agent completed: %s") and the branch
// switch status ("Switched to %s") - go through trUI, so a zh shell reads
// them in Chinese. (cmd/ggcode's own "Switched to " status uses Shell.TrUI
// with the same key.) Mutation: any site back to the literal -> its row fails.
func TestBareLiteralsRoutedThroughCatalogZh(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "bare-zh", Backend: &fakeBackend{}, Language: "zh",
		OnUpdateApply: func() (string, error) { return "", errors.New("download: 503") },
		OnSessionBranch: func(int, bool) (BranchResult, error) {
			return BranchResult{Summary: SessionSummary{ID: "fork-1", Title: "fork"}}, nil
		},
	})
	stop := startRun(t, app)
	defer stop()
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])
	for _, key := range []string{"Preparing update", "Preparing update…", "Update failed", "Agent failed: %s", "Agent completed: %s", "Switched to %s"} {
		if sh.trUI(key) == key {
			t.Fatalf("zh catalog has no translation for %q", key)
		}
	}
	// /update without a review hook applies directly; the apply fails.
	typeAndEnter(sim, "/update")
	waitForUI(t, app, "update failure toast", func() bool { return lastToastText(sh) == sh.trUI("Update failed") })
	if got := uiEval(t, app, func() string { return sh.statusText.Value }); got != sh.trUI("Update failed") {
		t.Fatalf("status after a failed update = %q, want %q", got, sh.trUI("Update failed"))
	}
	if !strings.Contains(strings.Join(entriesText(sh), "\n"), sh.trUI("Preparing update…")) {
		t.Fatalf("the transcript lacks the translated preparing row:\n%s", strings.Join(entriesText(sh), "\n"))
	}
	// Sub-agent end states (the first update creates the entry; the end
	// state arrives on a later one, as in a real run).
	uiEval(t, app, func() bool {
		sh.applyAgentUpdate(AgentUpdate{ID: "sa-1", Name: "scout", Status: "working"})
		sh.applyAgentUpdate(AgentUpdate{ID: "sa-1", Name: "scout", Done: true, IsError: true})
		return true
	})
	if got, want := uiEval(t, app, func() string { return sh.statusText.Value }), fmt.Sprintf(sh.trUI("Agent failed: %s"), "scout"); got != want {
		t.Fatalf("status after a failed agent = %q, want %q", got, want)
	}
	uiEval(t, app, func() bool {
		sh.applyAgentUpdate(AgentUpdate{ID: "sa-2", Name: "mapper", Status: "working"})
		sh.applyAgentUpdate(AgentUpdate{ID: "sa-2", Name: "mapper", Done: true})
		return true
	})
	if got, want := uiEval(t, app, func() string { return sh.statusText.Value }), fmt.Sprintf(sh.trUI("Agent completed: %s"), "mapper"); got != want {
		t.Fatalf("status after a completed agent = %q, want %q", got, want)
	}
	// /branch: the switched status names the new session.
	uiEval(t, app, func() bool { sh.branchSession(false, ""); return true })
	if got, want := uiEval(t, app, func() string { return sh.statusText.Value }), fmt.Sprintf(sh.trUI("Switched to %s"), "fork"); got != want {
		t.Fatalf("status after a branch = %q, want %q", got, want)
	}
}
