// pc_panel regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tui2

import (
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/widgets"
)

// ---- from zz_pc_panel_test.go ----

// pcTestRows is the host snapshot the panel tests render: one row per state -
// active, awaiting its first app (group, bound to this workspace), expired and
// unnamed.
func pcTestRows() []PCSessionRow {
	soon := time.Now().Add(72 * time.Hour)
	return []PCSessionRow{
		{SessionID: "aaaa1111bbbb2222", Label: "phone", State: "active", ParticipantCount: 1, ExpiresAt: soon},
		{SessionID: "cccc3333dddd4444", Label: "tablet", State: "awaiting_hello", GroupMode: true, ExpiresAt: soon, Bound: true},
		{SessionID: "eeee5555ffff6666", State: "active", ExpiresAt: time.Now().Add(-time.Hour), Expired: true},
	}
}

// pcSentinelInvite stands in for a real invite URI: the payload embeds the
// session key, so it must never reach the screen outside the QR dialog.
const pcSentinelInvite = "privateclaw://connect?payload=SENTINELPAYLOAD"

// pcTestState is the fake host: recording callbacks over pcTestRows. The
// blocking half of an action applies the row change the real client would
// make (a created session appears, a closed one disappears) and returns the
// configured error, so the list the page reopens on matches the host.
type pcTestState struct {
	mu        sync.Mutex
	info      PCInfo
	actions   []string // op:id:label:group as the panel requested them
	dones     []string // op:id:err as OnPCDone saw them
	invites   []string
	actionErr error // prepare half (UI goroutine)
	runErr    error // blocking half (off the UI goroutine)
	inviteErr error
	doneErr   error // the done half's return (the unbind after a close)
	runSleep  time.Duration
	// runGoroutine / doneGoroutine / uiGoroutine are filled by the goroutine
	// pins of the create test (runtime.Stack ids; no blocking posts).
	runGoroutine  string
	doneGoroutine string
	uiGoroutine   string
	app           *opentui.App
}

func (st *pcTestState) snapshotRows() []PCSessionRow {
	st.mu.Lock()
	defer st.mu.Unlock()
	return append([]PCSessionRow(nil), st.info.Sessions...)
}

func (st *pcTestState) actionsSnapshot() []string {
	st.mu.Lock()
	defer st.mu.Unlock()
	return append([]string(nil), st.actions...)
}

func (st *pcTestState) donesSnapshot() []string {
	st.mu.Lock()
	defer st.mu.Unlock()
	return append([]string(nil), st.dones...)
}

func (st *pcTestState) setErrs(action, run error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.actionErr, st.runErr = action, run
}

func (st *pcTestState) setDoneErr(err error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.doneErr = err
}

func pcTestPCInfo(rows []PCSessionRow) PCInfo {
	return PCInfo{Adapter: "_pc_builtin", Relay: "relay.privateclaw.us", Status: "connected", Sessions: append([]PCSessionRow(nil), rows...)}
}

// pcTestShell is a /pc panel over rows with recording callbacks; the list has
// focus so the single-key actions fire.
func pcTestShell(t *testing.T, language string, rows []PCSessionRow) (*Shell, tcell.SimulationScreen, *opentui.App, *pcTestState) {
	t.Helper()
	st := &pcTestState{}
	if rows == nil {
		rows = pcTestRows()
	}
	st.info = pcTestPCInfo(rows)
	sim := newSim(t, 120, 36)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	st.app = app
	sh := New(Options{
		App: app, SessionName: "pc", Backend: &fakeBackend{info: SessionInfo{Vendor: "openai", Endpoint: "default", Model: "gpt-a", Mode: "supervised"}},
		ModelOptions: []ModelOption{{Vendor: "openai", Endpoint: "default", Model: "gpt-a"}},
		PCProvider: func() PCInfo {
			st.mu.Lock()
			defer st.mu.Unlock()
			return st.info
		},
		OnPCInvite: func(sessionID string) (string, error) {
			st.mu.Lock()
			defer st.mu.Unlock()
			st.invites = append(st.invites, sessionID)
			return pcSentinelInvite, st.inviteErr
		},
		OnPCAction: func(op string, req PCRequest) (func() (PCResult, error), error) {
			st.mu.Lock()
			st.actions = append(st.actions, fmt.Sprintf("%s:%s:%s:%v", op, req.SessionID, req.Label, req.Group))
			actionErr, runErr, sleep := st.actionErr, st.runErr, st.runSleep
			st.mu.Unlock()
			if actionErr != nil {
				return nil, actionErr
			}
			return func() (PCResult, error) {
				// Goroutine pin: the blocking half must not run on the UI goroutine.
				st.mu.Lock()
				st.runGoroutine = pcGoroutineID()
				st.mu.Unlock()
				if sleep > 0 {
					time.Sleep(sleep)
				}
				res := PCResult{SessionID: req.SessionID}
				st.mu.Lock()
				defer st.mu.Unlock()
				if op == pcOpClose {
					// Like the real client: the local session goes before the relay
					// answer, so a failed close still removes the row.
					kept := st.info.Sessions[:0]
					for _, row := range st.info.Sessions {
						if row.SessionID != req.SessionID {
							kept = append(kept, row)
						}
					}
					st.info.Sessions = kept
				}
				if runErr != nil {
					return PCResult{}, runErr
				}
				switch op {
				case pcOpCreate:
					res.SessionID = "new0000sess1111"
					res.InviteURI = pcSentinelInvite
					st.info.Sessions = append(st.info.Sessions, PCSessionRow{SessionID: res.SessionID, Label: req.Label, GroupMode: req.Group, State: "awaiting_hello", ExpiresAt: time.Now().Add(72 * time.Hour)})
				case pcOpBind, pcOpUnbind:
					for i := range st.info.Sessions {
						if st.info.Sessions[i].SessionID == req.SessionID {
							st.info.Sessions[i].Bound = op == pcOpBind
						}
					}
				}
				return res, nil
			}, nil
		},
		OnPCDone: func(op string, req PCRequest, res PCResult, err error) error {
			// Goroutine pin: OnPCDone must run on the UI goroutine.
			st.mu.Lock()
			defer st.mu.Unlock()
			st.doneGoroutine = pcGoroutineID()
			st.dones = append(st.dones, fmt.Sprintf("%s:%s:%v", op, req.SessionID, err))
			return st.doneErr
		},
	})
	if language != "" {
		sh.SetLanguage(language)
	}
	stop := startRun(t, app)
	t.Cleanup(stop)
	pcResize(t, app, sim, 120, 60)
	st.mu.Lock()
	st.uiGoroutine = uiEval(t, app, func() string { return pcGoroutineID() })
	st.mu.Unlock()
	waitText(t, app, sim, "pc")
	typeAndEnter(sim, "/pc")
	waitForUI(t, app, "pc panel listed", func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return sh.pcPanel != nil && sh.pcPanel.sel != nil && len(sh.pcPanel.sel.Items) == len(st.info.Sessions)
	})
	pcFocusList(t, app, sh)
	return sh, sim, app, st
}

// pcGoroutineID names the calling goroutine ("goroutine N") from its stack, so
// the tests can pin which goroutine a callback ran on without blocking the UI
// loop (a post-and-wait pin deadlocks once the test's polling fills the post
// buffer).
func pcGoroutineID() string {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	line := strings.SplitN(string(buf[:n]), " ", 3)
	if len(line) < 2 {
		return "?"
	}
	return line[0] + " " + line[1]
}

// pcResize posts the terminal size the app only learns through a resize event
// (tcell's sim starts at 80x25 for the app however it was sized), so the QR
// dialog has room for the code and the URI line.
func pcResize(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, w, h int) {
	t.Helper()
	sim.SetSize(w, h)
	waitForUI(t, app, "resize applied", func() bool {
		aw, ah := app.Size()
		return aw == w && ah == h
	})
}

// pcFocusList focuses the list (a reopened panel starts on its filter, where
// single keys are text).
func pcFocusList(t *testing.T, app *opentui.App, sh *Shell) {
	t.Helper()
	uiEval(t, app, func() bool {
		if sh.pcPanel != nil && sh.pcPanel.sel != nil {
			app.Focus(sh.pcPanel.sel.Node)
		}
		return true
	})
}

func pcSelectRow(t *testing.T, app *opentui.App, sh *Shell, id string) {
	t.Helper()
	uiEval(t, app, func() bool {
		sh.pcPanel.selectByID(id)
		app.Focus(sh.pcPanel.sel.Node)
		return true
	})
}

func pcLastToast(sh *Shell) string {
	records := sh.toastHistorySnapshot()
	if len(records) == 0 {
		return ""
	}
	return records[0].Message
}

func pcStatus(t *testing.T, app *opentui.App, sh *Shell) string {
	t.Helper()
	return uiEval(t, app, func() string { return sh.statusText.Value })
}

// pcLeak checks every rendered surface for the invite sentinel.
func pcAssertNoInvite(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, sh *Shell, where string) {
	t.Helper()
	screen := uiText(t, app, sim)
	status := pcStatus(t, app, sh)
	var toasts []string
	for _, rec := range sh.toastHistorySnapshot() {
		toasts = append(toasts, rec.Message)
	}
	// The list rows, the detail pane, the title and the hint are read from
	// the widgets (a URI on a row / in the detail pane may sit below the
	// sim's fold), the transcript tail covers the share projection.
	widgetsText := uiEval(t, app, func() []string {
		var out []string
		if pl := sh.pcPanel; pl != nil {
			if pl.sel != nil {
				for _, it := range pl.sel.Items {
					out = append(out, it.Label, it.Description)
				}
			}
			if pl.dlg != nil {
				out = append(out, pl.dlg.Title.Value)
			}
			if pl.hint != nil {
				out = append(out, pl.hint.Value)
			}
		}
		if pl := sh.pcForm; pl != nil && pl.dlg != nil {
			out = append(out, pl.dlg.Title.Value)
		}
		return out
	})
	tail := uiEval(t, app, func() string {
		var b strings.Builder
		for _, it := range sh.transcriptTail(50, 8000) {
			b.WriteString(it.Role)
			b.WriteString(it.Text)
		}
		return b.String()
	})
	widgetsText = append(widgetsText, tail)
	for _, rendered := range append(append([]string{screen, status}, toasts...), widgetsText...) {
		if strings.Contains(rendered, "privateclaw://") || strings.Contains(rendered, "SENTINELPAYLOAD") {
			t.Fatalf("%s: invite URI leaked into rendered text: %q", where, rendered)
		}
	}
}

// A row that appears after the page opened is selected on reopen: the page
// must refresh before selecting (#6240 review; the append and the reopen run
// in one UI turn so no poll can deliver the row first).
func TestPCPanelReopenSelectsARowThatAppearedAfterOpen(t *testing.T) {
	sh, sim, app, st := pcTestShell(t, "", nil)
	waitText(t, app, sim, "PrivateClaw sessions")
	got := uiEval(t, app, func() string {
		st.mu.Lock()
		st.info.Sessions = append(st.info.Sessions, PCSessionRow{SessionID: "late0000sess1", Label: "late", State: "active"})
		st.mu.Unlock()
		sh.openPCSelecting("late0000sess1")
		if it, ok := sh.pcPanel.selected(); ok {
			return it.ID
		}
		return ""
	})
	if got != "late0000sess1" {
		t.Fatalf("reopen selected %q, want the late row late0000sess1", got)
	}
}

// PCInfo / PCSessionRow never grow a key / invite / URI / secret field: the
// invite (which embeds the session key) lives in PCResult and reaches the UI
// only inside the QR dialog (#6240 review: adding PCInfo.SessionKey left every
// host test green).
func TestPCInfoCarriesNoSecretFields(t *testing.T) {
	for _, typ := range []reflect.Type{reflect.TypeOf(PCInfo{}), reflect.TypeOf(PCSessionRow{})} {
		for i := 0; i < typ.NumField(); i++ {
			name := strings.ToLower(typ.Field(i).Name)
			for _, bad := range []string{"key", "invite", "uri", "secret", "payload"} {
				if strings.Contains(name, bad) {
					t.Errorf("%s.%s: secret-shaped field on the page's view; invite material belongs in PCResult only", typ.Name(), typ.Field(i).Name)
				}
			}
		}
	}
}

// The page lists every session with its state glyph, mode, participants and
// expiry, the relay status line, and a detail pane without any invite material.
func TestPCPanelRendersRowsDetailAndStatusWithoutInvite(t *testing.T) {
	sh, sim, app, _ := pcTestShell(t, "", nil)
	waitText(t, app, sim, "PrivateClaw sessions")
	waitText(t, app, sim, "phone \u00b7 aaaa1111bbbb")
	waitText(t, app, sim, "tablet \u00b7 cccc3333dddd")
	waitText(t, app, sim, "PrivateClaw sessions \u00b7 Relay relay.privateclaw.us \u00b7 connected")
	// The detail pane shows the full id of the selected row and no invite.
	pcSelectRow(t, app, sh, "aaaa1111bbbb2222")
	waitText(t, app, sim, "aaaa1111bbbb2222")
	items := uiEval(t, app, func() []widgets.SelectItem { return append([]widgets.SelectItem(nil), sh.pcPanel.sel.Items...) })
	if len(items) != 3 {
		t.Fatalf("rows = %d, want 3", len(items))
	}
	if !strings.HasPrefix(items[0].Label, "\u25cf phone") || !strings.HasPrefix(items[1].Label, "\u25d0 tablet") || !strings.HasPrefix(items[2].Label, "\u25cb (unnamed)") {
		t.Fatalf("row labels = %q / %q / %q, want glyph by state and the unnamed fallback", items[0].Label, items[1].Label, items[2].Label)
	}
	if got := items[0].Description; !strings.HasPrefix(got, "1:1 \u00b7 1 participants \u00b7 expires ") {
		t.Fatalf("active row description = %q", got)
	}
	if got := items[1].Description; !strings.HasPrefix(got, "group session \u00b7 0 participants \u00b7 expires ") || !strings.HasSuffix(got, " \u00b7 bound") {
		t.Fatalf("bound group row description = %q", got)
	}
	if got := items[2].Description; got != "1:1 \u00b7 0 participants \u00b7 expired" {
		t.Fatalf("expired row description = %q", got)
	}
	// Filter by label narrows to one row; the id matches too.
	uiEval(t, app, func() bool { app.Focus(sh.pcPanel.filter.Node); return true })
	sim.InjectKeyBytes([]byte("tablet"))
	waitForUI(t, app, "filter narrowed", func() bool { return len(sh.pcPanel.sel.Items) == 1 && sh.pcPanel.sel.Items[0].ID == "cccc3333dddd4444" })
	sim.InjectKeyBytes([]byte("ffff"))
	// Wait for the filter's full value: pasted text can arrive in chunks, and
	// a late chunk after the reset below would re-pollute the filter.
	waitForUI(t, app, "filter no match", func() bool {
		return sh.pcPanel.query() == "tabletffff" && len(sh.pcPanel.sel.Items) == 0
	})
	waitText(t, app, sim, "no matching sessions")
	uiEval(t, app, func() bool {
		sh.pcPanel.filter.SetValue("")
		sh.pcPanel.applyFilter("", false)
		return true
	})
	waitForUI(t, app, "filter reset", func() bool { return len(sh.pcPanel.sel.Items) == 3 })
	pcAssertNoInvite(t, app, sim, sh, "list")
	// Footer actions are present.
	for _, want := range []string{"New session", "Invite QR", "Renew", "Close session"} {
		if sh.pcPanel.actionButton(want) == nil {
			t.Fatalf("footer action %q missing", want)
		}
	}
}

// Detail Markdown and the adapter status line by state.
func TestPCPanelDetailAndRelayLine(t *testing.T) {
	sh := &Shell{}
	soon := time.Date(2026, 12, 31, 10, 4, 0, 0, time.UTC)
	got := sh.pcDetail(PCSessionRow{SessionID: "aaaa1111bbbb2222", Label: "phone", State: "active", ParticipantCount: 2, ExpiresAt: soon, Bound: true})
	for _, want := range []string{"**Session**: aaaa1111bbbb2222", "**Label**: phone", "**State**: active", "**Mode**: 1:1", "**Participants**: 2", "**Binding**: bound to this workspace"} {
		if !strings.Contains(got, want) {
			t.Errorf("detail missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "privateclaw://") {
		t.Fatalf("detail carries an invite:\n%s", got)
	}
	got = sh.pcDetail(PCSessionRow{SessionID: "x", State: "awaiting_hello", GroupMode: true, Expired: true})
	for _, want := range []string{"**Label**: (unnamed)", "**State**: awaiting_hello \u00b7 expired", "**Mode**: group session", "**Expires**: expired", "**Binding**: not bound"} {
		if !strings.Contains(got, want) {
			t.Errorf("expired detail missing %q:\n%s", want, got)
		}
	}
	if got := sh.pcRelayLine(PCInfo{Relay: "relay.example", Status: "error", LastError: "dial tcp: i/o timeout"}); got != "Relay relay.example \u00b7 error: dial tcp: i/o timeout" {
		t.Fatalf("relay line = %q", got)
	}
	if got := sh.pcRelayLine(PCInfo{}); got != "Relay relay.privateclaw.us \u00b7 not running" {
		t.Fatalf("default relay line = %q", got)
	}
	// An invite echoed inside a last error never reaches the title.
	if got := sh.pcRelayLine(PCInfo{Status: "error", LastError: "bad frame privateclaw://connect?payload=LEAK x"}); strings.Contains(got, "LEAK") {
		t.Fatalf("relay line leaked the payload: %q", got)
	}
	// Glyphs: unknown states never claim a working session.
	if pcGlyph(PCSessionRow{State: "zombie"}) != "\u25cb" || pcGlyph(PCSessionRow{State: "active", Expired: true}) != "\u25cb" {
		t.Fatal("glyph for an unknown / expired state must be hollow")
	}
	if got := pcScrubInvite("relay said privateclaw://connect?payload=ABC and more"); got != "relay said privateclaw://\u2026 and more" {
		t.Fatalf("pcScrubInvite = %q", got)
	}
}

// Keyboard: arrows move the selection, enter binds an unbound session, enter on
// a bound one asks before unbinding, and single keys are text while the
// filter is focused.
func TestPCPanelKeyboardBindUnbindAndFilterGuard(t *testing.T) {
	sh, sim, app, st := pcTestShell(t, "", nil)
	pcSelectRow(t, app, sh, "aaaa1111bbbb2222")
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitForUI(t, app, "arrow moved the selection", func() bool {
		item, _ := sh.pcPanel.selected()
		return item.ID == "cccc3333dddd4444"
	})
	// enter on the bound row asks first; Esc unbinds nothing.
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "unbind confirmation open", func() bool { return sh.pcConfirm != nil })
	if screen := uiText(t, app, sim); !strings.Contains(screen, "Unbind session") || !strings.Contains(screen, "tablet \u00b7 cccc3333dddd") {
		t.Fatalf("unbind confirmation body wrong:\n%s", screen)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "confirmation closed", func() bool { return sh.pcConfirm == nil })
	if got := st.actionsSnapshot(); len(got) != 0 {
		t.Fatalf("Esc on the confirmation unbound something: %v", got)
	}
	// enter again + confirm unbinds exactly once.
	pcFocusList(t, app, sh)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "unbind confirmation reopen", func() bool { return sh.pcConfirm != nil })
	clickIMConfirm(t, app, sh.pcConfirm, "pc.unbind.confirm")
	waitForUI(t, app, "unbind ran", func() bool {
		got := st.actionsSnapshot()
		return len(got) == 1 && got[0] == "unbind:cccc3333dddd4444:tablet:true"
	})
	waitForUI(t, app, "unbound toast", func() bool { return pcLastToast(sh) == "Unbound" })
	waitForUI(t, app, "row shows unbound", func() bool {
		return sh.pcPanel != nil && !strings.HasSuffix(sh.pcPanel.sel.Items[1].Description, "bound")
	})
	// enter on the unbound row binds it.
	pcFocusList(t, app, sh)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "bind ran", func() bool {
		got := st.actionsSnapshot()
		return len(got) == 2 && got[1] == "bind:cccc3333dddd4444:tablet:true"
	})
	waitForUI(t, app, "bound toast", func() bool { return pcLastToast(sh) == "Bound to session cccc3333dddd" })
	// Single keys are text while the filter is focused.
	uiEval(t, app, func() bool { app.Focus(sh.pcPanel.filter.Node); return true })
	sim.InjectKeyBytes([]byte("x"))
	waitForUI(t, app, "filter took the key", func() bool { return sh.pcPanel.query() == "x" })
	if sh.pcConfirm != nil || len(st.actionsSnapshot()) != 2 {
		t.Fatal("typing x in the filter closed a session")
	}
}

// n opens the new-session form; the label, the group toggle and ctrl+s reach
// the host as a create whose blocking half runs off the UI goroutine, the done
// half lands on it, the QR dialog shows the invite - the only place it is
// visible - and the list reopens on the new row once the dialog closes.
func TestPCPanelCreateFormRunsOffThreadAndShowsQR(t *testing.T) {
	sh, sim, app, st := pcTestShell(t, "", nil)
	sim.InjectKey(tcell.KeyRune, 'n', 0)
	waitForUI(t, app, "form open", func() bool { return sh.pcForm != nil && sh.pcForm.label != nil })
	if got := uiEval(t, app, func() string { return sh.pcForm.dlg.Title.Value }); got != "New session" {
		t.Fatalf("form title = %q", got)
	}
	waitText(t, app, sim, "Group session: off")
	sim.InjectKeyBytes([]byte("demo"))
	waitForUI(t, app, "label typed", func() bool { return sh.pcForm.label.Value() == "demo" })
	// The toggle button flips to a group session.
	if !uiEval(t, app, func() bool {
		n := sh.pcForm.group.Node
		if n.EventFunc == nil {
			return false
		}
		n.EventFunc(n, &core.Event{Type: core.EventMouse, Mouse: core.MouseEvent{Action: core.MouseClick}})
		return true
	}) {
		t.Fatal("group toggle has no handler")
	}
	waitText(t, app, sim, "Group session: on")
	input := uiEval(t, app, func() *widgets.Input { return sh.pcForm.label })
	sim.InjectKey(tcell.KeyCtrlS, 0, 0)
	waitForUI(t, app, "create dispatched", func() bool {
		got := st.actionsSnapshot()
		return len(got) == 1 && got[0] == "create::demo:true"
	})
	waitForUI(t, app, "form closed", func() bool { return sh.pcForm == nil })
	// The typed label does not outlive the dialog.
	if got := uiEval(t, app, func() string { return input.Value() }); got != "" {
		t.Fatalf("label input kept %q after the dialog closed", got)
	}
	waitForUI(t, app, "busy cleared", func() bool { return !sh.pcBusy })
	waitForUI(t, app, "blocking half off the UI goroutine, done half on it", func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.runGoroutine != "" && st.runGoroutine != st.uiGoroutine && st.doneGoroutine == st.uiGoroutine &&
			len(st.dones) == 1 && st.dones[0] == "create::<nil>"
	})
	waitForUI(t, app, "created toast", func() bool { return pcLastToast(sh) == "Session demo created" })
	// The QR dialog is up and is the only place the invite shows.
	waitForUI(t, app, "qr dialog open", func() bool { return sh.qrDlg != nil })
	waitText(t, app, sim, "PrivateClaw invite")
	waitText(t, app, sim, "Scan on the phone")
	screen := uiText(t, app, sim)
	if !strings.Contains(screen, "privateclaw://connect?payload=SENTINELPAYLOAD") {
		t.Fatalf("QR dialog does not show the invite URI:\n%s", screen)
	}
	if strings.Contains(pcStatus(t, app, sh), "SENTINELPAYLOAD") {
		t.Fatal("status line carries the invite")
	}
	for _, rec := range sh.toastHistorySnapshot() {
		if strings.Contains(rec.Message, "SENTINELPAYLOAD") {
			t.Fatalf("toast carries the invite: %q", rec.Message)
		}
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "qr dialog closed", func() bool { return sh.qrDlg == nil })
	waitNoText(t, app, sim, "SENTINELPAYLOAD")
	waitText(t, app, sim, "demo \u00b7 new0000sess1")
	pcAssertNoInvite(t, app, sim, sh, "after create")
	// The reopened list selects the row the action created (#6240 review: the
	// page selected on the stale items before the refresh).
	if got := uiEval(t, app, func() string {
		if it, ok := sh.pcPanel.selected(); ok {
			return it.ID
		}
		return ""
	}); got != "new0000sess1111" {
		t.Fatalf("reopened list selected %q, want the created row new0000sess1111", got)
	}
}

// Esc on the form cancels: no action, the panel reopens, the input is wiped.
func TestPCPanelFormCancel(t *testing.T) {
	sh, sim, app, st := pcTestShell(t, "", nil)
	sim.InjectKey(tcell.KeyRune, 'n', 0)
	waitForUI(t, app, "form open", func() bool { return sh.pcForm != nil && sh.pcForm.label != nil })
	input := uiEval(t, app, func() *widgets.Input { return sh.pcForm.label })
	sim.InjectKeyBytes([]byte("draft"))
	waitForUI(t, app, "typed", func() bool { return sh.pcForm.label.Value() == "draft" })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "form closed and panel back", func() bool { return sh.pcForm == nil && sh.pcPanel != nil })
	if got := uiEval(t, app, func() string { return input.Value() }); got != "" {
		t.Fatalf("label input kept %q after cancel", got)
	}
	if got := st.actionsSnapshot(); len(got) != 0 {
		t.Fatalf("cancel dispatched an action: %v", got)
	}
}

// x asks before closing; nothing runs until the confirm button; the host's done
// half runs on the error path too (the unbind after a close) and the row is
// gone either way because the client drops the local session first.
func TestPCPanelCloseRequiresConfirmAndDoneRunsOnError(t *testing.T) {
	sh, sim, app, st := pcTestShell(t, "", nil)
	pcSelectRow(t, app, sh, "aaaa1111bbbb2222")
	sim.InjectKey(tcell.KeyRune, 'x', 0)
	waitForUI(t, app, "close confirmation open", func() bool { return sh.pcConfirm != nil })
	if got := st.actionsSnapshot(); len(got) != 0 {
		t.Fatalf("close ran before confirm: %v", got)
	}
	if screen := uiText(t, app, sim); !strings.Contains(screen, "Close session") || !strings.Contains(screen, "phone \u00b7 aaaa1111bbbb") || !strings.Contains(screen, "lose access") {
		t.Fatalf("confirmation body wrong:\n%s", screen)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "confirmation closed", func() bool { return sh.pcConfirm == nil })
	if got := st.actionsSnapshot(); len(got) != 0 {
		t.Fatalf("Esc on the confirmation closed a session: %v", got)
	}
	// Confirm: exactly one close, the success toast, the row is gone.
	pcFocusList(t, app, sh)
	sim.InjectKey(tcell.KeyRune, 'x', 0)
	waitForUI(t, app, "close confirmation reopen", func() bool { return sh.pcConfirm != nil })
	clickIMConfirm(t, app, sh.pcConfirm, "pc.close.confirm")
	waitForUI(t, app, "close ran", func() bool {
		got := st.actionsSnapshot()
		return len(got) == 1 && got[0] == "close:aaaa1111bbbb2222:phone:false"
	})
	waitForUI(t, app, "closed toast", func() bool { return pcLastToast(sh) == "Session phone closed" })
	waitNoText(t, app, sim, "phone \u00b7 aaaa1111bbbb")
	waitForUI(t, app, "done half saw the success", func() bool {
		got := st.donesSnapshot()
		return len(got) == 1 && got[0] == "close:aaaa1111bbbb2222:<nil>"
	})

	// Error path: the relay call fails, the done half still runs (it unbinds
	// the workspace), the failure toast carries the mapped text and the list
	// drops the row the client already removed.
	st.setErrs(nil, errors.New("close_session timed out after 30s"))
	pcSelectRow(t, app, sh, "cccc3333dddd4444")
	sim.InjectKey(tcell.KeyRune, 'x', 0)
	waitForUI(t, app, "close confirmation for the failing row", func() bool { return sh.pcConfirm != nil })
	clickIMConfirm(t, app, sh.pcConfirm, "pc.close.confirm")
	waitForUI(t, app, "done half ran on the error", func() bool {
		got := st.donesSnapshot()
		return len(got) == 2 && strings.HasSuffix(got[1], "close_session timed out after 30s")
	})
	waitForUI(t, app, "failure toast", func() bool { return strings.HasPrefix(pcLastToast(sh), "Close failed: ") })
	waitNoText(t, app, sim, "tablet \u00b7 cccc3333dddd")
}

// A close the relay performed but whose workspace unbind failed is still a
// closed session: the success toast stands and the unbind error is a second,
// warning toast - never "Close failed" for a session that did close (A10 d4).
// The host's done half still returns the error to its own callers.
func TestPCPanelCloseSucceededButUnbindFailedWarnsInsteadOfFailing(t *testing.T) {
	sh, sim, app, st := pcTestShell(t, "", nil)
	pcSelectRow(t, app, sh, "aaaa1111bbbb2222")
	doneErr := errors.New("unbind: store locked")
	st.setDoneErr(doneErr)
	sim.InjectKey(tcell.KeyRune, 'x', 0)
	waitForUI(t, app, "close confirmation open", func() bool { return sh.pcConfirm != nil })
	clickIMConfirm(t, app, sh.pcConfirm, "pc.close.confirm")
	waitForUI(t, app, "warning toast", func() bool {
		return strings.HasPrefix(pcLastToast(sh), "Closed, but the workspace was not unbound: ")
	})
	// Newest first: the warning, then the success toast; nothing says failed.
	records := uiEval(t, app, func() []toastRecord { return sh.toastHistorySnapshot() })
	if len(records) != 2 {
		t.Fatalf("toasts = %d, want the success toast and the warning: %+v", len(records), records)
	}
	// The detail is the unbind error's own text, redacted and scrubbed (L2b N1)
	// - the host's binding-store error, not a relay's, so it is not run through
	// the generic friendly mapping that hid it - and the toast carries the
	// warning colour.
	detail := uiEval(t, app, func() string { return sh.pcUnbindDetail(doneErr) })
	if detail != "unbind: store locked" {
		t.Fatalf("pcUnbindDetail = %q, want the unbind error's text as written", detail)
	}
	// As written, but still redacted: a key-shaped value in the error is masked.
	secret := "sk-" + strings.Repeat("a", 24)
	if got := uiEval(t, app, func() string { return sh.pcUnbindDetail(errors.New("unbind: " + secret)) }); strings.Contains(got, secret) || !strings.Contains(got, "sk-a") {
		t.Fatalf("pcUnbindDetail leaked a key-shaped value: %q", got)
	}
	if records[0].Message != "Closed, but the workspace was not unbound: "+detail || records[0].Fg != sh.theme.Warning {
		t.Fatalf("warning toast = %+v, want %q with the unbind error's text (%q)", records[0], pcUnbindWarningKey, detail)
	}
	if records[1].Message != "Session phone closed" || records[1].Fg != sh.theme.Success {
		t.Fatalf("success toast = %+v, want the plain close toast in the success colour", records[1])
	}
	for _, rec := range records {
		if strings.HasPrefix(rec.Message, "Close failed") {
			t.Fatalf("a closed session must not report a failure: %q", rec.Message)
		}
	}
	if got := pcStatus(t, app, sh); strings.HasPrefix(got, "Close failed") {
		t.Fatalf("status = %q, want the success path's status", got)
	}
	// The row is gone (the client dropped it) and the done half saw success.
	waitNoText(t, app, sim, "phone \u00b7 aaaa1111bbbb")
	if got := st.donesSnapshot(); len(got) != 1 || got[0] != "close:aaaa1111bbbb2222:<nil>" {
		t.Fatalf("done half saw %v, want the successful close", got)
	}
}

// L2b N3 (#6261 post-merge audit): a done-half error on an operation other
// than close is the operation's result - the failure path (the "<op> failed"
// toast with the mapped text, the failure status), no success toast and no
// projection - even though the host's done half returns nil for non-close ops
// today (cmd/ggcode/tui_pc.go done). The branch was unpinned: a mutation
// there survived. Mutation: drop `default: err = doneErr` in pcDone -> the
// renew "succeeds" -> RED.
func TestPCPanelNonCloseDoneErrorFailsTheOperation(t *testing.T) {
	rec := &projectionRecorder{}
	sh, sim, app, st := pcTestShell(t, "", nil)
	sh.SetSystemRowSink(rec.sink)
	doneErr := errors.New("unbind: store locked")
	st.setDoneErr(doneErr)
	pcSelectRow(t, app, sh, "cccc3333dddd4444")
	sim.InjectKey(tcell.KeyRune, 'R', 0)
	detail := uiEval(t, app, func() string { return sh.pcSafeError(pcOpRenew, doneErr) })
	want := "Renew failed: " + detail
	waitForUI(t, app, "renew failure toast", func() bool { return pcLastToast(sh) == want })
	for _, rec := range uiEval(t, app, func() []toastRecord { return sh.toastHistorySnapshot() }) {
		if rec.Message == "Session tablet renewed" {
			t.Fatalf("a renew whose done half failed must not toast success: %+v", rec)
		}
	}
	if got := rec.list(); len(got) != 0 {
		t.Fatalf("a failed operation must not reach the mobile projection: %v", got)
	}
	if got := pcStatus(t, app, sh); !strings.HasPrefix(got, "Renew failed \u00b7 cccc3333dddd") {
		t.Fatalf("status = %q, want the renew failure status", got)
	}
	if got := st.donesSnapshot(); len(got) != 1 || got[0] != "renew:cccc3333dddd4444:<nil>" {
		t.Fatalf("done half saw %v, want the successful renew", got)
	}
}

// D4 projection (A10 d5): every /pc success toast reaches the mobile share
// through SetSystemRowSink with the toast's own text and no transcript row,
// like /connect's. A failure and the unbind warning carry host error text and
// stay on the terminal.
func TestPCPanelToastsReachTheMobileProjection(t *testing.T) {
	rec := &projectionRecorder{}
	sh, sim, app, st := pcTestShell(t, "", nil)
	sh.SetSystemRowSink(rec.sink)
	before := uiEval(t, app, func() int { return len(sh.entries) })
	want := []string{"Session phone closed", "Session tablet renewed", "Unbound", "Bound to session cccc3333dddd", "Session demo created"}

	// Close: x on the phone row, then the confirm button.
	pcSelectRow(t, app, sh, "aaaa1111bbbb2222")
	sim.InjectKey(tcell.KeyRune, 'x', 0)
	waitForUI(t, app, "close confirmation open", func() bool { return sh.pcConfirm != nil })
	clickIMConfirm(t, app, sh.pcConfirm, "pc.close.confirm")
	waitForUI(t, app, "close projected", func() bool { return len(rec.list()) == 1 })
	// Renew the tablet row.
	pcSelectRow(t, app, sh, "cccc3333dddd4444")
	sim.InjectKey(tcell.KeyRune, 'R', 0)
	waitForUI(t, app, "renew projected", func() bool { return len(rec.list()) == 2 })
	// Enter on the bound row asks, the confirm unbinds; enter again binds.
	pcFocusList(t, app, sh)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "unbind confirmation open", func() bool { return sh.pcConfirm != nil })
	clickIMConfirm(t, app, sh.pcConfirm, "pc.unbind.confirm")
	waitForUI(t, app, "unbind projected", func() bool { return len(rec.list()) == 3 })
	pcFocusList(t, app, sh)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "bind projected", func() bool { return len(rec.list()) == 4 })
	// Create through the form; the invite QR dialog closes on esc.
	pcFocusList(t, app, sh)
	sim.InjectKey(tcell.KeyRune, 'n', 0)
	waitForUI(t, app, "form open", func() bool { return sh.pcForm != nil && sh.pcForm.label != nil })
	sim.InjectKeyBytes([]byte("demo"))
	waitForUI(t, app, "label typed", func() bool { return sh.pcForm.label.Value() == "demo" })
	sim.InjectKey(tcell.KeyCtrlS, 0, 0)
	waitForUI(t, app, "create projected", func() bool { return len(rec.list()) == 5 })
	// The QR dialog renders off the UI goroutine: wait for it before Esc.
	waitForUI(t, app, "qr dialog open", func() bool { return sh.qrDlg != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "qr dialog closed", func() bool { return sh.qrDlg == nil })
	waitForUI(t, app, "list back after the QR dialog", func() bool { return sh.pcPanel != nil && sh.pcPanel.sel != nil })

	if got := rec.list(); !slices.Equal(got, want) {
		t.Fatalf("projected lines = %q, want the five success toasts %q", got, want)
	}
	after := uiEval(t, app, func() int { return len(sh.entries) })
	if after != before {
		t.Fatalf("projection added transcript rows: %d -> %d", before, after)
	}
	// A failed close is host error text: it stays on the terminal.
	st.setErrs(nil, errors.New("close_session timed out after 30s"))
	pcSelectRow(t, app, sh, "cccc3333dddd4444")
	sim.InjectKey(tcell.KeyRune, 'x', 0)
	waitForUI(t, app, "failing close confirmation open", func() bool { return sh.pcConfirm != nil })
	clickIMConfirm(t, app, sh.pcConfirm, "pc.close.confirm")
	waitForUI(t, app, "failure toast", func() bool { return strings.HasPrefix(pcLastToast(sh), "Close failed: ") })
	if got := rec.list(); !slices.Equal(got, want) {
		t.Fatalf("a failure reached the projection: %q", got)
	}
	// The unbind warning after a successful close is host error text too.
	st.setErrs(nil, nil)
	st.setDoneErr(errors.New("unbind: store locked"))
	pcSelectRow(t, app, sh, "new0000sess1111")
	sim.InjectKey(tcell.KeyRune, 'x', 0)
	waitForUI(t, app, "closing close confirmation open", func() bool { return sh.pcConfirm != nil })
	clickIMConfirm(t, app, sh.pcConfirm, "pc.close.confirm")
	waitForUI(t, app, "unbind warning toast", func() bool {
		return strings.HasPrefix(pcLastToast(sh), "Closed, but the workspace was not unbound: ")
	})
	if got := rec.list(); !slices.Equal(got, append(append([]string(nil), want...), "Session demo closed")) {
		t.Fatalf("projected lines after the warned close = %q, want only the success toast added", got)
	}
}

// A bind failure is the host's own sentence and is shown as written (F1 NB3):
// the /pc host folds a failed rollback into the bind error so the user learns
// the adapter may still be bound to the workspace, and the friendly mapping
// would have reduced that to "Request failed. Please retry shortly". The
// sentence follows the failed rollback step (F2 #6274 note 2): a failed unbind
// says the adapter may stay bound, a failed restart that it is unbound and
// stopped (F3 #6280 note 1: that path always leaves it stopped) - both as
// written. As written still means redacted and scrubbed of invite material.
// Mutation: pcFail back to pcSafeError for bind -> the toast is the generic
// sentence -> RED (first and third bind alike).
func TestPCPanelBindFailureShowsTheHostSentence(t *testing.T) {
	sh, sim, app, st := pcTestShell(t, "", nil)
	pcSelectRow(t, app, sh, "aaaa1111bbbb2222")
	bindErr := errors.New("bind session: session write: bindings file locked; rolling back the workspace binding failed, the adapter may stay bound to this workspace: unbind adapter: bindings file locked")
	st.setErrs(nil, bindErr)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "bind failure toast", func() bool { return strings.HasPrefix(pcLastToast(sh), "Bind failed: ") })
	toast := pcLastToast(sh)
	want := "Bind failed: " + uiEval(t, app, func() string { return sh.pcUnbindDetail(bindErr) })
	if toast != want || !strings.Contains(toast, "may stay bound to this workspace") {
		t.Fatalf("bind failure toast = %q, want the host's sentence %q", toast, want)
	}
	if strings.Contains(toast, "Request failed") || strings.Contains(toast, "Raw error") {
		t.Fatalf("the bind failure went through the generic mapping: %q", toast)
	}
	if !strings.HasPrefix(pcStatus(t, app, sh), "Bind failed \u00b7 aaaa1111bbbb") {
		t.Fatalf("status after the bind failure = %q", pcStatus(t, app, sh))
	}
	// Redacted as written: a key-shaped value in the host's sentence is masked.
	secret := "sk-" + strings.Repeat("b", 24)
	st.setErrs(nil, fmt.Errorf("bind session: store said %s", secret))
	pcSelectRow(t, app, sh, "aaaa1111bbbb2222")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "second bind failure toast", func() bool {
		return len(st.donesSnapshot()) == 2 && strings.HasPrefix(pcLastToast(sh), "Bind failed: ")
	})
	if pcLastToast(sh) == "" || strings.Contains(pcLastToast(sh), secret) || !strings.Contains(pcLastToast(sh), "sk-b") {
		t.Fatalf("bind failure toast leaked a key-shaped value: %q", pcLastToast(sh))
	}
	// The restart-failure sentence (F2 #6274 note 2) reaches the screen the same
	// way: the host's rollback unbound the adapter but could not restart it, so
	// the sentence says it is unbound and stopped - shown as written, not the
	// unbind sentence, not the old hedge and not the generic mapping.
	restartErr := errors.New(`bind session: session write: bindings file locked; the workspace binding was rolled back but the adapter was not restarted: it is unbound and stopped: restart adapter: start adapter "privateclaw": adapter bootstrap refused`)
	st.setErrs(nil, restartErr)
	pcSelectRow(t, app, sh, "aaaa1111bbbb2222")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "restart-failure bind toast", func() bool {
		return len(st.donesSnapshot()) == 3 && strings.HasPrefix(pcLastToast(sh), "Bind failed: ")
	})
	if toast := pcLastToast(sh); !strings.Contains(toast, "it is unbound and stopped") || strings.Contains(toast, "may stay bound to this workspace") || strings.Contains(toast, "may be stopped") || strings.Contains(toast, "Request failed") {
		t.Fatalf("restart-failure bind toast = %q, want the host's stopped sentence as written", toast)
	}
}

// Every client error reaches the screen as one translated line: a relay
// timeout through the friendly mapping, a raw frame without its tail (and
// never an invite it echoed), a refusal verbatim.
func TestPCPanelErrorLines(t *testing.T) {
	sh, sim, app, st := pcTestShell(t, "", nil)
	pcSelectRow(t, app, sh, "aaaa1111bbbb2222")
	st.setErrs(nil, errors.New("renew_session timed out after 30s"))
	sim.InjectKey(tcell.KeyRune, 'R', 0)
	waitForUI(t, app, "renew failure toast", func() bool { return strings.HasPrefix(pcLastToast(sh), "Renew failed: ") })
	toast := pcLastToast(sh)
	if strings.Contains(toast, "Raw error") {
		t.Fatalf("raw error tail shown: %q", toast)
	}
	if !strings.HasPrefix(pcStatus(t, app, sh), "Renew failed \u00b7 aaaa1111bbbb") {
		t.Fatalf("status after failure = %q", pcStatus(t, app, sh))
	}
	// A relay frame that echoes an invite payload: the payload never shows.
	st.setErrs(nil, errors.New(`relay:error {"code":"bad","message":"rejected privateclaw://connect?payload=LEAKME"}`))
	pcFocusList(t, app, sh)
	sim.InjectKey(tcell.KeyRune, 'R', 0)
	waitForUI(t, app, "second failure toast", func() bool {
		return len(st.donesSnapshot()) == 2 && strings.HasPrefix(pcLastToast(sh), "Renew failed: ")
	})
	if strings.Contains(pcLastToast(sh), "LEAKME") || strings.Contains(pcLastToast(sh), "privateclaw://connect") {
		t.Fatalf("failure toast carries the relay frame: %q", pcLastToast(sh))
	}
	pcAssertNoInvite(t, app, sim, sh, "after relay error")
	// A refusal is the host's sentence, shown as written with a warning.
	st.setErrs(&PCRefusal{Reason: "No active session - open a session first"}, nil)
	pcFocusList(t, app, sh)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "refusal toast", func() bool { return pcLastToast(sh) == "No active session - open a session first" })
	if got := pcStatus(t, app, sh); got != "No active session - open a session first" {
		t.Fatalf("status after refusal = %q", got)
	}
	// A plain prepare error goes through the mapping too.
	st.setErrs(errors.New(`Get "https://relay.test/x": status 401: {"error":"bad key sk-sentinel-123"}`), nil)
	pcFocusList(t, app, sh)
	sim.InjectKey(tcell.KeyRune, 'R', 0)
	waitForUI(t, app, "prepare failure toast", func() bool {
		return strings.HasPrefix(pcLastToast(sh), "Renew failed: ") && !strings.HasPrefix(pcLastToast(sh), "Renew failed: renew_session")
	})
	if strings.Contains(pcLastToast(sh), "sk-sentinel-123") {
		t.Fatalf("prepare error leaked a key: %q", pcLastToast(sh))
	}
}

// A second operation while one is running is refused; the UI keeps answering.
func TestPCPanelBusyRefusesSecondOperation(t *testing.T) {
	sh, sim, app, st := pcTestShell(t, "", nil)
	pcSelectRow(t, app, sh, "aaaa1111bbbb2222")
	st.mu.Lock()
	st.runSleep = 800 * time.Millisecond
	st.mu.Unlock()
	sim.InjectKey(tcell.KeyRune, 'R', 0)
	waitForUI(t, app, "busy", func() bool { return sh.pcBusy })
	if got := pcStatus(t, app, sh); !strings.HasPrefix(got, "Renewing session") {
		t.Fatalf("status while renewing = %q", got)
	}
	sim.InjectKey(tcell.KeyRune, 'R', 0)
	waitForUI(t, app, "second press refused", func() bool { return pcLastToast(sh) == "PrivateClaw operation already in progress" })
	sim.InjectKey(tcell.KeyRune, 'x', 0)
	waitForUI(t, app, "close during busy refused without a confirmation", func() bool {
		return sh.pcConfirm == nil && len(st.actionsSnapshot()) == 1
	})
	waitForUI(t, app, "renewal toast", func() bool { return pcLastToast(sh) == "Session phone renewed" })
	if sh.pcBusy {
		t.Fatal("still busy after the result")
	}
	// r refreshes the list in place (memory only, no action).
	sim.InjectKey(tcell.KeyRune, 'r', 0)
	waitForUI(t, app, "refresh kept the list", func() bool { return sh.pcPanel != nil && len(sh.pcPanel.sel.Items) == 3 })
	if got := st.actionsSnapshot(); len(got) != 1 {
		t.Fatalf("refresh dispatched an action: %v", got)
	}
}

// q shows the invite QR for the selected row; the URI is resolved on the UI
// goroutine and is visible only while the dialog is up.
func TestPCPanelInviteQRLeaksNothingOutsideTheDialog(t *testing.T) {
	sh, sim, app, st := pcTestShell(t, "", nil)
	pcSelectRow(t, app, sh, "cccc3333dddd4444")
	sim.InjectKey(tcell.KeyRune, 'q', 0)
	waitForUI(t, app, "invite resolved", func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return len(st.invites) == 1 && st.invites[0] == "cccc3333dddd4444"
	})
	waitForUI(t, app, "qr dialog open", func() bool { return sh.qrDlg != nil })
	waitText(t, app, sim, "SENTINELPAYLOAD")
	if got := pcStatus(t, app, sh); strings.Contains(got, "SENTINEL") || !strings.HasPrefix(got, "PrivateClaw invite \u00b7 cccc3333dddd") {
		t.Fatalf("status while the QR is up = %q", got)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "qr dialog closed", func() bool { return sh.qrDlg == nil })
	waitNoText(t, app, sim, "SENTINELPAYLOAD")
	waitNoText(t, app, sim, "privateclaw://")
	pcAssertNoInvite(t, app, sim, sh, "after the QR dialog")
	// An invite failure is one danger line, nothing else.
	st.mu.Lock()
	st.inviteErr = errors.New("session cccc3333dddd4444 not found")
	st.mu.Unlock()
	pcFocusList(t, app, sh)
	sim.InjectKey(tcell.KeyRune, 'q', 0)
	waitForUI(t, app, "invite failure toast", func() bool { return strings.HasPrefix(pcLastToast(sh), "Invite failed: ") })
	if sh.qrDlg != nil {
		t.Fatal("a failed invite opened a QR dialog")
	}
}

// Without a PCProvider the page reports unavailability instead of opening;
// without the action hook the keys refuse the same way.
func TestPCPanelUnavailableWithoutHooks(t *testing.T) {
	sim := newSim(t, 100, 26)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "pc-none", Backend: &fakeBackend{}})
	startRun(t, app)
	uiEval(t, app, func() bool { sh.OpenPC(); return true })
	waitForUI(t, app, "unavailable toast", func() bool {
		records := sh.toastHistorySnapshot()
		return len(records) == 1 && records[0].Message == "PrivateClaw is unavailable in this session"
	})
	if sh.pcPanel != nil {
		t.Fatal("panel opened without a provider")
	}
	// A provider without the action hook opens the list but refuses n / enter.
	sim2 := newSim(t, 120, 36)
	app2 := opentui.New(opentui.Options{Screen: sim2, Mouse: true})
	info := pcTestPCInfo(pcTestRows())
	sh2 := New(Options{App: app2, SessionName: "pc-ro", Backend: &fakeBackend{}, PCProvider: func() PCInfo { return info }})
	startRun(t, app2)
	waitText(t, app2, sim2, "pc-ro")
	typeAndEnter(sim2, "/pc")
	waitForUI(t, app2, "read-only panel listed", func() bool { return sh2.pcPanel != nil && len(sh2.pcPanel.sel.Items) == 3 })
	pcFocusList(t, app2, sh2)
	sim2.InjectKey(tcell.KeyRune, 'n', 0)
	waitForUI(t, app2, "n refused without the action hook", func() bool {
		return pcLastToast(sh2) == "PrivateClaw is unavailable in this session" && sh2.pcForm == nil
	})
	pcFocusList(t, app2, sh2)
	sim2.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app2, "enter refused without the action hook", func() bool {
		return pcLastToast(sh2) == "PrivateClaw is unavailable in this session" && !sh2.pcBusy
	})
}

// zh: every fixed string of the page has a zh entry and the panel renders the
// translated title / rows / hint (CJK rows are read from the widgets).
func TestPCPanelZhStrings(t *testing.T) {
	for _, key := range pcPanelStrings {
		sh := &Shell{}
		sh.SetLanguage("zh")
		if got := sh.trUI(key); got == key {
			t.Errorf("zh translation missing for %q", key)
		}
	}
	sh, sim, app, _ := pcTestShell(t, "zh", nil)
	if got := uiEval(t, app, func() string { return sh.pcPanel.dlg.Title.Value }); got != "PrivateClaw 会话 · 中继 relay.privateclaw.us · 已连接" {
		t.Fatalf("zh title = %q", got)
	}
	if got := uiEval(t, app, func() string { return sh.pcPanel.sel.Items[1].Description }); !strings.HasPrefix(got, "群组会话 · 0 位参与者 · ") || !strings.HasSuffix(got, "已绑定") {
		t.Fatalf("zh row description = %q", got)
	}
	if got := uiEval(t, app, func() string { return sh.pcPanel.sel.Items[2].Label }); !strings.HasPrefix(got, "\u25cb （未命名）") {
		t.Fatalf("zh unnamed row = %q", got)
	}
	if got := uiEval(t, app, func() string { return sh.pcPanel.hint.Value }); !strings.HasPrefix(got, "3 个会话 · Tab 列表 · enter 绑定") {
		t.Fatalf("zh hint = %q", got)
	}
	if got := uiEval(t, app, func() string { return sh.pcPanel.dlg.Title.Value }); got != "PrivateClaw 会话 · 中继 relay.privateclaw.us · 已连接" {
		t.Fatalf("zh list title = %q", got)
	}
	// The confirmations and toasts render zh too.
	pcSelectRow(t, app, sh, "aaaa1111bbbb2222")
	sim.InjectKey(tcell.KeyRune, 'x', 0)
	waitForUI(t, app, "zh confirmation open", func() bool { return sh.pcConfirm != nil })
	waitStripped(t, app, sim, "关闭会话“phone · aaaa1111bbbb”？")
	waitStripped(t, app, sim, "参与者将失去访问")
}

// The four action buttons go through the catalog (#6240 review nit: the keys
// existed in every catalog but the labels bypassed trUI).
func TestPCPanelActionLabelsLocalized(t *testing.T) {
	for _, lang := range append([]string{"zh"}, catalogLanguages()...) {
		sh, _, app, _ := pcTestShell(t, lang, nil)
		cat := langCatalog(lang)
		if lang == "zh" {
			cat = zhUIStrings
		}
		var want []string
		for _, key := range []string{"New session", "Invite QR", "Renew", "Close session"} {
			want = append(want, cat[key])
		}
		got := uiEval(t, app, func() []string {
			var out []string
			for _, a := range sh.pcActions(nil) {
				out = append(out, a.Label(sh.pcPanel))
			}
			return out
		})
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("%s action labels = %q, want %q", lang, got, want)
		}
	}
}

// pcPanelStrings is every fixed string the page passes through trUI, in
// English; each must have an entry in every catalog (TestCatalogKeyParity
// keeps the other nine in step with zh).
var pcPanelStrings = []string{
	"PrivateClaw sessions", "Sessions", "Filter sessions by label or id\u2026", "PrivateClaw is unavailable in this session",
	"PrivateClaw operation already in progress", "not running", "connecting", "idle", "Relay %s", "Session", "Label", "State", "Mode",
	"Participants", "Expires", "Binding", "active", "awaiting_hello", "group session", "(unnamed)", "%d participants", "expired",
	"bound to this workspace", "not bound", "%d sessions", "no matching sessions", "n new", "enter bind", "q invite", "R renew",
	"x close", "r refresh", "esc close", "New session", "Invite QR", "Renew", "Close session", "Unbind session", "Unbind",
	"e.g. phone", "Group session: off", "Group session: on",
	"A 1:1 session pairs one phone; a group session lets several participants join.",
	"The invite link is generated after the relay confirms; scan it on the phone.", "ctrl+s save \u00b7 esc cancel", "Save", "Cancel",
	"Close session \u201c%s\u201d?", "Participants lose access; the invite link stops working. This cannot be undone.",
	"Unbind session \u201c%s\u201d?", "Messages from this relay session no longer reach this workspace. The session itself stays open.",
	"Session %s created", "Session %s renewed", "Session %s closed", "Bound to session %s", "Closed, but the workspace was not unbound: %s",
	"Create failed", "Renew failed", "Close failed",
	"Bind failed", "Unbind failed", "Invite failed", "Creating session\u2026", "Renewing session\u2026", "Closing session\u2026", "Binding session\u2026",
	"Unbinding session\u2026", "PrivateClaw invite", "Scan on the phone \u00b7 c copies the link", "Generating QR...",
	"Session not found: it may have been closed.", "No active session - open a session first",
}

// Every catalog language: each /pc label resolves through its catalog (an
// allowlisted language-neutral term such as "Base URL" is the one exception).
func TestPCCatalogLanguagesResolveEveryLabel(t *testing.T) {
	for _, lang := range catalogLanguages() {
		sh := &Shell{}
		sh.SetLanguage(lang)
		for _, key := range pcPanelStrings {
			if untranslatedOK[key] {
				continue
			}
			if got := sh.trUI(key); got == key {
				t.Errorf("%s: translation missing for %q", lang, key)
			}
		}
	}
}
