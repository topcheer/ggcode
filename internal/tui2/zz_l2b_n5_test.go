package tui2

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

// The exact-key /update status lines ("Preparing update", "Update failed") go
// through SetStatus's own trUI (F1 NB4): the inner s.trUI was a second lookup
// of an already-translated value - a no-op at set time in every catalog, which
// the first loop proves - and it left the OLD language's text in statusRaw, so
// a live /lang switch could not re-render the line (SetLanguage re-translates
// statusRaw). The fmt.Sprintf status sites (branches.go "Switched to %s",
// agents.go "Agent failed: %s", cmd/ggcode's TrUI "Switched to %s") keep their
// inner trUI: the catalog is an exact-key map and the formatted sentence is
// never a key, so there the inner call is what translates.
//
// Both lifecycle sites are pinned on the live switch (F2 #6274 note 1). The
// old test observed only "Update failed" after a switch, so the inner trUI
// re-added at "Preparing update" survived it. Slash dispatch and the apply
// hook run on the UI goroutine, so the hook is the switch seam: it reports
// the line it found (raw and rendered), waits for the test to read it, makes
// the switch itself (the SetLanguage call the old test posted from outside)
// and reports the line again - this is the in-flight "Preparing update" line
// re-rendered in the new language - before failing as before. Mutation: the
// inner trUI back at "Preparing update" -> statusRaw holds the zh text, which
// SetLanguage cannot re-translate -> the in-flight and ja assertions RED; back
// at "Update failed" -> statusRaw holds the ja text -> the key assertion RED.
func TestUpdateStatusFollowsALiveLanguageSwitch(t *testing.T) {
	for lang, cat := range catalogs {
		for _, key := range []string{"Preparing update", "Update failed"} {
			once := cat[key]
			if once == "" || once == key {
				t.Fatalf("%s catalog has no translation for %q", lang, key)
			}
			if twice := cat[once]; twice != "" {
				t.Errorf("%s: %q translates twice (%q is itself a key -> %q): dropping the inner trUI would not be byte-identical", lang, key, once, twice)
			}
		}
	}
	type line struct{ raw, text string }
	found := make(chan line, 1)    // the line the hook found when the apply began
	switched := make(chan line, 1) // the same line after the live switch
	release := make(chan struct{}) // the test reads, then lets the apply finish
	var releaseOnce sync.Once
	letFinish := func() { releaseOnce.Do(func() { close(release) }) }
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var sh *Shell
	sh = New(Options{
		App: app, SessionName: "status-lang", Backend: &fakeBackend{}, Language: "zh",
		OnUpdateApply: func() (string, error) {
			found <- line{raw: sh.statusRaw, text: sh.statusText.Value}
			<-release
			sh.SetLanguage("ja")
			switched <- line{raw: sh.statusRaw, text: sh.statusText.Value}
			return "", errors.New("download: 503")
		},
	})
	stop := startRun(t, app)
	defer stop()
	// Deferred after stop, so it runs first: on a failure path the hook must not
	// stay parked on the gate (the UI goroutine would never reach Quit).
	defer letFinish()
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])
	typeAndEnter(sim, "/update")
	read := func(ch chan line, what string) line {
		t.Helper()
		select {
		case l := <-ch:
			return l
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for the apply hook to report %s", what)
			return line{}
		}
	}
	// In flight: the zh line as set, and the catalog key behind it.
	if got := read(found, "the in-flight line"); got.raw != "Preparing update" || got.text != zhUIStrings["Preparing update"] {
		t.Fatalf("preparing line in flight = raw %q / text %q, want the key and the zh value %q", got.raw, got.text, zhUIStrings["Preparing update"])
	}
	letFinish()
	// The live switch re-renders the preparing line in the new language.
	if got := read(switched, "the switched line"); got.raw != "Preparing update" || got.text != jaUIStrings["Preparing update"] {
		t.Fatalf("preparing line after the switch to ja = raw %q / text %q, want the key and the ja value %q", got.raw, got.text, jaUIStrings["Preparing update"])
	}
	waitForUI(t, app, "update failure toast", func() bool { return lastToastText(sh) == sh.trUI("Update failed") })
	// The failure line follows the same rule in the switched language: the
	// rendered ja value over the raw key (what SetLanguage re-translates).
	if got, want := uiEval(t, app, func() string { return sh.statusText.Value }), jaUIStrings["Update failed"]; got != want {
		t.Fatalf("status after a failed update in ja = %q, want %q", got, want)
	}
	if got := uiEval(t, app, func() string { return sh.statusRaw }); got != "Update failed" {
		t.Fatalf("statusRaw holds %q, want the catalog key (what SetLanguage re-translates)", got)
	}
	// And a later live switch re-renders that line too.
	uiEval(t, app, func() bool { sh.SetLanguage("zh"); return true })
	if got, want := uiEval(t, app, func() string { return sh.statusText.Value }), zhUIStrings["Update failed"]; got != want {
		t.Fatalf("status after the switch back to zh = %q, want %q", got, want)
	}
}

// The update *panel* path (OpenUpdateReview -> Confirm) sets the same kind of
// exact-key status lines - "Downloading update…" at the click, "Update prepared"
// or "Update failed" when the off-UI-thread apply lands (update_panel.go) - and
// passed them through an inner s.trUI as lifecycle.go used to (F3 #6280 note
// 2): in a non-English shell statusRaw then held the translated text, which
// SetLanguage cannot re-translate, so a live /lang switch during or after an
// update left the line in the old language. The two neighbours keep their trUI
// on purpose: the failure toast (toast() renders verbatim) and the
// "Update failed: %s" entry (formatted after translating).
//
// Pinned on the live switch. The apply hook runs off the UI thread here, so it
// only parks on a gate; the test switches the language on the UI goroutine
// while the download line is up and after each landing line, and reads raw and
// rendered text through uiEval. Mutation: the inner trUI back at "Downloading
// update…" -> RED "download line in flight" (raw "正在下载更新…"); at "Update
// prepared" -> RED "prepared line in ja" (raw "更新の準備ができました"); at
// "Update failed" -> RED "failed line in zh" (raw "更新失败") - each time the
// raw key is the translated text, which SetLanguage cannot re-translate.
func TestUpdatePanelStatusFollowsALiveLanguageSwitch(t *testing.T) {
	for lang, cat := range catalogs {
		for _, key := range []string{"Downloading update…", "Update prepared"} {
			once := cat[key]
			if once == "" || once == key {
				t.Fatalf("%s catalog has no translation for %q", lang, key)
			}
			if twice := cat[once]; twice != "" {
				t.Errorf("%s: %q translates twice (%q is itself a key -> %q): dropping the inner trUI would not be byte-identical", lang, key, once, twice)
			}
		}
	}
	type line struct{ raw, text string }
	begun := make(chan struct{}, 1) // the apply began (off the UI thread): the download line is up
	release := make(chan struct{})  // the test has read the line and switched: the apply may land
	var releaseOnce sync.Once
	letFinish := func() { releaseOnce.Do(func() { close(release) }) }
	var failApply atomic.Bool
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "panel-status-lang", Backend: &fakeBackend{}, Language: "zh",
		OnUpdateReview: func() (UpdateReview, error) {
			return UpdateReview{CurrentVersion: "v1.0.0", LatestVersion: "v1.1.0", HasUpdate: true}, nil
		},
		OnUpdateApply: func() (string, error) {
			begun <- struct{}{}
			<-release
			if failApply.Load() {
				return "", errors.New("download: 503")
			}
			return "updated to v1.1.0", nil
		},
	})
	stop := startRun(t, app)
	defer stop()
	// Deferred after stop, so it runs first: on a failure path the apply must not
	// stay parked on the gate (the UI goroutine would never reach Quit).
	defer letFinish()
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])
	readLine := func() line {
		return uiEval(t, app, func() line { return line{raw: sh.statusRaw, text: sh.statusText.Value} })
	}
	switchLang := func(lang string) { uiEval(t, app, func() bool { sh.SetLanguage(lang); return true }) }
	wantLine := func(what, raw, text string) {
		t.Helper()
		if got := readLine(); got.raw != raw || got.text != text {
			t.Fatalf("%s = raw %q / text %q, want raw %q and text %q", what, got.raw, got.text, raw, text)
		}
	}
	confirm := func() {
		t.Helper()
		typeAndEnter(sim, "/update")
		waitForUI(t, app, "update panel", func() bool { return sh.updatePanel != nil })
		// The action label is catalogued too: look it up in the shell's language.
		label := uiEval(t, app, func() string { return sh.trUI("Confirm") })
		if found, _ := clickPanelAction(t, app, sh.updatePanel, label); !found {
			t.Fatal("update panel has no Confirm action")
		}
	}

	// Round 1, zh -> ja while the download line is up: the click's
	// "Downloading update…" and the success landing's "Update prepared".
	confirm()
	select {
	case <-begun:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for the apply to begin")
	}
	wantLine("download line in flight", "Downloading update…", zhUIStrings["Downloading update…"])
	switchLang("ja")
	wantLine("download line after the switch to ja", "Downloading update…", jaUIStrings["Downloading update…"])
	letFinish()
	waitForUI(t, app, "update prepared landing", func() bool { return sh.updatePanel == nil && lastEntryIs(sh, EntrySystem, "updated to v1.1.0") })
	wantLine("prepared line in ja", "Update prepared", jaUIStrings["Update prepared"])
	switchLang("zh")
	wantLine("prepared line after the switch back to zh", "Update prepared", zhUIStrings["Update prepared"])

	// Round 2, zh -> ja after the failure lands: the failure landing's
	// "Update failed" (the gate is already open, so this apply returns at once).
	failApply.Store(true)
	focusComposer(t, app, sim, sh)
	confirm()
	waitForUI(t, app, "update failed landing", func() bool { return sh.updatePanel == nil && lastEntryIs(sh, EntryError, "download: 503") })
	wantLine("failed line in zh", "Update failed", zhUIStrings["Update failed"])
	switchLang("ja")
	wantLine("failed line after the switch to ja", "Update failed", jaUIStrings["Update failed"])
}

// The two /branch guard toasts (branches.go) render through trUI (F1 NB6):
// toast() shows its text verbatim, so a revert to the bare English literal
// would read English in a zh shell - TestTrUILiteralsAreCatalogued only checks
// the key exists, nothing rendered these two. Mutation: either literal back to
// the bare English -> RED.
func TestBranchGuardToastsFollowTheLanguage(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "branch-guards-zh", Backend: &fakeBackend{}, Language: "zh"})
	stop := startRun(t, app)
	defer stop()
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])
	for _, g := range []struct {
		name, key string
		guard     func(bool)
	}{
		{"run in progress", "Run in progress \u00b7 esc to cancel", func(v bool) { sh.running = v }},
		{"compacting", "Compacting context \u00b7 please wait", func(v bool) { sh.compacting = v }},
	} {
		want := zhUIStrings[g.key]
		if want == "" || want == g.key {
			t.Fatalf("zh catalog has no translation for %q", g.key)
		}
		before := len(sh.toastHistorySnapshot())
		uiEval(t, app, func() bool {
			g.guard(true)
			defer g.guard(false)
			sh.branchSession(false, "")
			return true
		})
		if got := len(uiEval(t, app, func() []toastRecord { return sh.toastHistorySnapshot() })); got != before+1 {
			t.Fatalf("%s: the guard toasted %d times, want exactly one", g.name, got-before)
		}
		if got := lastToastText(sh); got != want {
			t.Errorf("%s: guard toast = %q, want the zh catalog value %q", g.name, got, want)
		}
	}
}
