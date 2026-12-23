package tui2

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/widgets"
)

// The whatsapp setup recipe is the legacy panel's name-only create: nothing
// required, the two optional extras the adapter reads, and /whatsapp + /wa
// route to it (tui2-retirement S4#14).
func TestIMPlatformSpecWhatsApp(t *testing.T) {
	spec, ok := imPlatformByID("whatsapp")
	if !ok {
		t.Fatal("no whatsapp spec: /whatsapp falls through to the unfiltered /im")
	}
	if spec.Title != "WhatsApp" || imPlatformTitle("whatsapp") != "WhatsApp" {
		t.Fatalf("title = %q / %q", spec.Title, imPlatformTitle("whatsapp"))
	}
	var keys []string
	for _, f := range spec.Fields {
		if f.Required {
			t.Fatalf("field %q must be optional: a whatsapp adapter is created with a name only", f.Key)
		}
		keys = append(keys, f.Key)
	}
	if !reflect.DeepEqual(keys, []string{"store_dir", "proxy"}) {
		t.Fatalf("fields = %v, want store_dir and proxy", keys)
	}
	if !strings.Contains(spec.Setup, "Linked devices") {
		t.Fatalf("setup hint = %q", spec.Setup)
	}
	// The scoped panel's `n` opens the form of the platform its query names.
	if byTitle, ok := imPlatformByTitle("whatsapp"); !ok || byTitle.ID != "whatsapp" {
		t.Fatal("imPlatformByTitle must resolve whatsapp")
	}
}

// /whatsapp and /wa open the unified panel scoped to whatsapp; before the spec
// existed both fell through to the unfiltered /im.
func TestIMWhatsAppSlashOpensScopedPanel(t *testing.T) {
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "im-wa", Backend: &fakeBackend{},
		IMConfigProvider: func() []IMAdapterConfigInfo { return nil },
	})
	startRun(t, app)
	waitText(t, app, sim, "im-wa")
	for _, cmd := range []string{"/whatsapp", "/wa"} {
		typeAndEnter(sim, cmd)
		waitForUI(t, app, cmd+" opened the scoped panel", func() bool {
			return sh.imPanel != nil && sh.imPanel.id == "im.panel" && sh.imPanel.filter.Value() == "whatsapp"
		})
		sim.InjectKey(tcell.KeyEsc, 0, 0)
		waitForUI(t, app, "panel closed", func() bool { return sh.imPanel == nil })
	}
}

// imWhatsAppTestState records the whatsapp create flow: what was saved and
// which adapter the QR was requested for. OnIMQR answers the whatsapp "not
// yet" error notYetTimes times before the login QR, like an adapter that is
// still connecting to WhatsApp.
type imWhatsAppTestState struct {
	mu          sync.Mutex
	notYetTimes int
	adapters    []IMAdapterConfigInfo
	saved       []IMAdapterConfigInfo
	qrCalls     []string
}

func (st *imWhatsAppTestState) snapshot() (saved, qrCalls []string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, in := range st.saved {
		saved = append(saved, in.Name+"/"+in.Platform)
	}
	return saved, append([]string(nil), st.qrCalls...)
}

// imWhatsAppCreateShell opens /whatsapp with no adapters, then `n` (the scoped
// panel opens the whatsapp form directly) and waits for the form.
func imWhatsAppCreateShell(t *testing.T, language string, notYetTimes int) (*Shell, tcell.SimulationScreen, *opentui.App, *imWhatsAppTestState) {
	t.Helper()
	st := &imWhatsAppTestState{notYetTimes: notYetTimes}
	old := imQRWhenReadyInterval
	imQRWhenReadyInterval = 10 * time.Millisecond
	t.Cleanup(func() { imQRWhenReadyInterval = old })
	sim := newSim(t, 110, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "im-wa-create", Backend: &fakeBackend{},
		IMProvider: func() []IMAdapterInfo {
			st.mu.Lock()
			defer st.mu.Unlock()
			out := make([]IMAdapterInfo, 0, len(st.adapters))
			for _, c := range st.adapters {
				out = append(out, IMAdapterInfo{Name: c.Name, Platform: c.Platform, Enabled: c.Enabled, Status: "pairing"})
			}
			return out
		},
		IMConfigProvider: func() []IMAdapterConfigInfo {
			st.mu.Lock()
			defer st.mu.Unlock()
			return append([]IMAdapterConfigInfo(nil), st.adapters...)
		},
		OnIMSave: func(original string, in IMAdapterConfigInfo) (IMSaveResult, error) {
			st.mu.Lock()
			defer st.mu.Unlock()
			st.saved = append(st.saved, in)
			st.adapters = append(st.adapters, in)
			return IMSaveResult{}, nil
		},
		OnIMQR: func(name string) (IMQRSource, error) {
			st.mu.Lock()
			defer st.mu.Unlock()
			st.qrCalls = append(st.qrCalls, name)
			if len(st.qrCalls) <= st.notYetTimes {
				return IMQRSource{}, imQRNotYetError("whatsapp", name)
			}
			return IMQRSource{Kind: IMQRLogin, Platform: "WhatsApp", QR: "WA-QR-LINE", Hint: "Scan with the WhatsApp phone app to log this adapter in."}, nil
		},
	})
	if language != "" {
		sh.SetLanguage(language)
	}
	stop := startRun(t, app)
	t.Cleanup(stop)
	waitText(t, app, sim, "im-wa-create")
	typeAndEnter(sim, "/whatsapp")
	waitForUI(t, app, "scoped panel open", func() bool { return sh.imPanel != nil })
	sim.InjectKey(tcell.KeyRune, 'n', 0)
	waitText(t, app, sim, "Setup WhatsApp")
	waitForUI(t, app, "whatsapp form open", func() bool { return sh.imForm != nil && sh.imForm.platform.ID == "whatsapp" })
	uiEval(t, app, func() bool {
		sh.imForm.name.SetValue("wa-main")
		sh.imForm.workspace.SetValue("/tmp/ws")
		setIMFormField(sh.imForm, "store_dir", "/tmp/wa-store")
		return true
	})
	return sh, sim, app, st
}

// A name-only create (plus the optional store_dir) saves the adapter and at
// once opens its login QR - the QR comes from the running adapter, so the
// save is where pairing starts - with the legacy toast (S4#14).
func TestIMWhatsAppCreateOpensLoginQRAndToasts(t *testing.T) {
	sh, sim, app, st := imWhatsAppCreateShell(t, "", 0)
	clickText(t, sim, app, "Save & connect")
	waitForUI(t, app, "saved and QR opened", func() bool {
		saved, qrCalls := st.snapshot()
		return len(saved) == 1 && len(qrCalls) == 1 && sh.qrDlg != nil
	})
	st.mu.Lock()
	in := st.saved[0]
	st.mu.Unlock()
	if in.Name != "wa-main" || in.Platform != "whatsapp" || !in.Enabled || in.Extra["store_dir"] != "/tmp/wa-store" {
		t.Fatalf("saved = %+v", in)
	}
	_, qrCalls := st.snapshot()
	if qrCalls[0] != "wa-main" {
		t.Fatalf("QR requested for %v, want the new adapter", qrCalls)
	}
	if got := imBulkLastToast(sh); got != `Adapter "wa-main" created — scan QR code to pair` {
		t.Fatalf("toast = %q", got)
	}
	if got := uiEval(t, app, func() string { return sh.qrDlg.Title.Value }); got != "WhatsApp - login QR" {
		t.Fatalf("title = %q", got)
	}
}

// zh users get the legacy Chinese pairing toast, and the "not yet" answer is
// translated too (the adapter emits the QR once connected).
func TestIMWhatsAppCreateZhAndNotYetText(t *testing.T) {
	sh, sim, app, st := imWhatsAppCreateShell(t, "zh", 0)
	_, err := ResolveIMQR(context.Background(), IMQRDeps{Platform: func(string) string { return "whatsapp" }}, "wa")
	if err == nil || err.Error() != "wa is waiting for WhatsApp to emit the login QR - press q again in a moment" {
		t.Fatalf("not-yet err = %v", err)
	}
	if got := sh.imQRErrText(err); got != "wa 正在等待 WhatsApp 给出登录二维码 - 稍后再按 q" {
		t.Fatalf("zh not-yet = %q", got)
	}
	if got := sh.imQRErrText(err); got == err.Error() {
		t.Fatal("the zh shell must translate the not-yet text")
	}
	if got := sh.imQRErrText(context.DeadlineExceeded); got != context.DeadlineExceeded.Error() {
		t.Fatalf("other errors stay verbatim: %q", got)
	}
	clickText(t, sim, app, "Save & connect")
	waitForUI(t, app, "saved and QR opened", func() bool {
		_, qrCalls := st.snapshot()
		return sh.qrDlg != nil && len(qrCalls) == 1
	})
	if got := imBulkLastToast(sh); got != `适配器 "wa-main" 已创建 — 扫码配对` {
		t.Fatalf("zh toast = %q", got)
	}
}

// The adapter may still be connecting when the save returns: the auto-open
// retries the "not yet" answer until the QR is there, instead of reporting a
// failure the user would have to retry by hand.
func TestIMWhatsAppCreateRetriesUntilQRAppears(t *testing.T) {
	sh, sim, app, st := imWhatsAppCreateShell(t, "", 3)
	clickText(t, sim, app, "Save & connect")
	waitForUI(t, app, "QR opened after the retries", func() bool {
		_, qrCalls := st.snapshot()
		return sh.qrDlg != nil && len(qrCalls) == 4
	})
	if got := imBulkLastToast(sh); strings.Contains(got, "failed") {
		t.Fatalf("the retries must not surface as a failure: %q", got)
	}
}

// After the retries run out the "not yet" answer is reported like any other
// resolver error, in the words the platform deserves.
func TestIMWhatsAppCreateReportsNotYetAfterRetries(t *testing.T) {
	sh, sim, app, st := imWhatsAppCreateShell(t, "", imQRWhenReadyAttempts+5)
	clickText(t, sim, app, "Save & connect")
	waitForUI(t, app, "gave up", func() bool {
		_, qrCalls := st.snapshot()
		return len(qrCalls) == imQRWhenReadyAttempts
	})
	if uiEval(t, app, func() bool { return sh.qrDlg != nil }) {
		t.Fatal("no QR was ever emitted, so no dialog")
	}
	if got := imBulkLastToast(sh); got != "IM pairing QR failed" {
		t.Fatalf("toast = %q", got)
	}
}

// The post-create auto-open resolves once per retry and ends in exactly one
// dialog: two "not yet" answers make the QR the third resolve, nothing is
// resolved again once it is up, and `q` on the panel afterwards opens the QR
// once more (a fourth resolve, a new dialog) (#6221 follow-up).
func TestIMWhatsAppAutoOpenOpensOneDialogThenQReopens(t *testing.T) {
	sh, sim, app, st := imWhatsAppCreateShell(t, "", 2)
	clickText(t, sim, app, "Save & connect")
	waitForUI(t, app, "QR opened on the third resolve", func() bool {
		_, qrCalls := st.snapshot()
		return sh.qrDlg != nil && len(qrCalls) == 3
	})
	first := uiEval(t, app, func() *widgets.Dialog { return sh.qrDlg })
	// Settle window: several retry intervals after the open, the loop must be
	// over - the same dialog is still up and no further resolve happened.
	time.Sleep(10 * imQRWhenReadyInterval)
	if got := uiEval(t, app, func() bool { return sh.qrDlg == first }); !got {
		t.Fatal("the auto-open must leave exactly the one dialog it opened")
	}
	if _, qrCalls := st.snapshot(); len(qrCalls) != 3 {
		t.Fatalf("resolves = %d, want 3 (two not-yet, then the QR) and none after the dialog opened", len(qrCalls))
	}
	if got := uiEval(t, app, func() string { return sh.qrDlg.Title.Value }); got != "WhatsApp - login QR" {
		t.Fatalf("title = %q", got)
	}

	// Close it, then `q` on the whatsapp panel resolves once more and opens
	// a new dialog for the same adapter.
	uiEval(t, app, func() bool { sh.qrDlg.Close(); return true })
	waitForUI(t, app, "dialog closed", func() bool { return sh.qrDlg == nil })
	waitForUI(t, app, "panel back", func() bool { return sh.imPanel != nil })
	uiEval(t, app, func() bool { app.Focus(sh.imPanel.sel.Node); return true })
	sim.InjectKey(tcell.KeyRune, 'q', 0)
	waitForUI(t, app, "q opened the QR again", func() bool {
		_, qrCalls := st.snapshot()
		return sh.qrDlg != nil && sh.qrDlg != first && len(qrCalls) == 4
	})
	_, qrCalls := st.snapshot()
	if qrCalls[3] != "wa-main" {
		t.Fatalf("the fourth resolve was for %v, want wa-main", qrCalls)
	}
	time.Sleep(10 * imQRWhenReadyInterval)
	if _, qrCalls := st.snapshot(); len(qrCalls) != 4 {
		t.Fatalf("resolves after q = %d, want 4 (one resolve, one dialog)", len(qrCalls))
	}
}

// The whatsapp platform panel (a form's return panel) keeps the legacy `i`
// inline-create key as an alias of `n`.
func TestIMWhatsAppPlatformPanelIKeyOpensForm(t *testing.T) {
	sh, _, app, _ := imWhatsAppCreateShell(t, "", 0)
	uiEval(t, app, func() bool {
		sh.imForm.dlg.Close()
		sh.OpenIMPlatformPanel("whatsapp")
		app.Focus(sh.imPanel.sel.Node)
		return true
	})
	waitForUI(t, app, "platform panel open", func() bool { return sh.imPanel != nil && sh.imPanel.id == "im.platform.whatsapp" })
	if !uiEval(t, app, func() bool {
		return sh.imPanel.cfg.OnKey(sh.imPanel, &core.KeyEvent{Key: core.KeyRune, Rune: 'i'})
	}) {
		t.Fatal("`i` on the whatsapp platform panel must open the form")
	}
	waitForUI(t, app, "form open", func() bool { return sh.imForm != nil && sh.imForm.platform.ID == "whatsapp" })
}
