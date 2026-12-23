package tui2

import (
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// imNostrSaveResult is the host's answer to a nostr save with a blank key: the
// npub QR plus the one-time nsec notice (S4#9).
var imNostrSaveResult = IMSaveResult{
	Notice: "Generated key for %s — save this nsec: %s", NoticeArgs: []any{"nostr-bot", "nsec1testsecret"},
	QR: &IMQRSource{Kind: IMQRContact, Platform: "Nostr", QR: "NOSTR-QR-LINE", URI: "npub1test"},
}

// imNostrTestShell opens /nostr with an existing key-less nostr adapter and a
// save that answers imNostrSaveResult; the form is left open for the test.
func imNostrTestShell(t *testing.T, language string) (*Shell, tcell.SimulationScreen, *opentui.App, *imNostrTestState) {
	t.Helper()
	st := &imNostrTestState{}
	sim := newSim(t, 110, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "im-nostr", Backend: &fakeBackend{},
		IMProvider: func() []IMAdapterInfo {
			return []IMAdapterInfo{{Name: "nostr-bot", Platform: "nostr", Enabled: true, Status: "configured"}}
		},
		IMConfigProvider: func() []IMAdapterConfigInfo {
			return []IMAdapterConfigInfo{{Name: "nostr-bot", Platform: "nostr", Enabled: true, Extra: map[string]string{}}}
		},
		OnIMSave: func(original string, in IMAdapterConfigInfo) (IMSaveResult, error) {
			st.mu.Lock()
			defer st.mu.Unlock()
			st.saved = append(st.saved, in)
			return imNostrSaveResult, st.saveErr
		},
		OnIMNostrKeygen: func(name string) (IMSaveResult, error) {
			st.mu.Lock()
			defer st.mu.Unlock()
			st.keygens = append(st.keygens, name)
			return imNostrSaveResult, st.keygenErr
		},
	})
	if language != "" {
		sh.SetLanguage(language)
	}
	stop := startRun(t, app)
	t.Cleanup(stop)
	waitText(t, app, sim, "im-nostr")
	typeAndEnter(sim, "/nostr")
	waitForUI(t, app, "scoped panel open", func() bool { return sh.imPanel != nil })
	// An adapter is listed, so letter keys go to the filter until the list is focused.
	uiEval(t, app, func() bool { app.Focus(sh.imPanel.sel.Node); return true })
	sim.InjectKey(tcell.KeyRune, 'n', 0)
	waitText(t, app, sim, "Setup Nostr")
	waitForUI(t, app, "nostr form open", func() bool { return sh.imForm != nil && sh.imForm.platform.ID == "nostr" })
	uiEval(t, app, func() bool {
		sh.imForm.name.SetValue("nostr-bot")
		sh.imForm.workspace.SetValue("/tmp/ws")
		return true
	})
	return sh, sim, app, st
}

type imNostrTestState struct {
	mu        sync.Mutex
	saved     []IMAdapterConfigInfo
	keygens   []string
	saveErr   error // returned with the result: "saved, but adapter failed to start"
	keygenErr error
}

func (st *imNostrTestState) snapshot() (saved []IMAdapterConfigInfo, keygens []string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	return append([]IMAdapterConfigInfo(nil), st.saved...), append([]string(nil), st.keygens...)
}

// A nostr save with a blank key goes through with blank relays too (nothing
// required), and the result's QR opens the dialog titled like the legacy panel
// with the nsec notice as its status line and as a toast - never in the
// transcript (S4#9).
func TestIMNostrSaveShowsQRAndNoticeKeepsNsecOutOfTranscript(t *testing.T) {
	sh, sim, app, st := imNostrTestShell(t, "")
	spec, _ := imPlatformByID("nostr")
	for _, f := range spec.Fields {
		if f.Required {
			t.Fatalf("nostr field %q must be optional: a blank key generates one, blank relays default", f.Key)
		}
	}
	clickText(t, sim, app, "Save & connect")
	waitForUI(t, app, "saved and QR dialog open", func() bool {
		saved, _ := st.snapshot()
		return len(saved) == 1 && sh.qrDlg != nil
	})
	saved, _ := st.snapshot()
	if saved[0].Extra["private_key"] != "" || saved[0].Extra["relays"] != "" {
		t.Fatalf("the form must hand the blank key/relays to the host to fill in: %v", saved[0].Extra)
	}
	notice := "Generated key for nostr-bot — save this nsec: nsec1testsecret"
	if got := uiEval(t, app, func() string { return sh.qrDlg.Title.Value }); got != "Nostr — Public Key" {
		t.Fatalf("title = %q", got)
	}
	if got := qrDialogSubtitle(t, app, sh); got != notice {
		t.Fatalf("subtitle = %q", got)
	}
	if got := imBulkLastToast(sh); got != notice {
		t.Fatalf("toast = %q", got)
	}
	if strings.Contains(uiText(t, app, sim), "IM adapter created") {
		t.Fatal("a save with a QR result shows the notice instead of the generic created toast")
	}
	transcript := uiEval(t, app, func() string {
		var b strings.Builder
		for _, e := range sh.entries {
			b.WriteString(e.Text)
			b.WriteByte('\n')
		}
		return b.String()
	})
	if strings.Contains(transcript, "nsec1testsecret") {
		t.Fatalf("the nsec must stay out of the transcript:\n%s", transcript)
	}
	if strings.Contains(transcript, "npub1test") {
		t.Fatal("the dialog content must stay out of the transcript")
	}
}

// /nostr lands on the unified panel since #6218, so that panel carries the
// same button: visible while a nostr adapter without a key is selected, gone
// (hidden, no placeholder) once it has one (S4#9).
func TestIMNostrKeygenActionOnUnifiedPanel(t *testing.T) {
	sh, sim, app, st := imNostrTestShell(t, "")
	uiEval(t, app, func() bool {
		sh.imForm.dlg.Close()
		sh.OpenIM()
		app.Focus(sh.imPanel.sel.Node)
		return true
	})
	waitForUI(t, app, "unified panel open", func() bool { return sh.imPanel != nil && sh.imPanel.id == "im.panel" })
	if got := uiEval(t, app, func() string { return sh.imPanel.buttons[0].Label }); got != "Generate Nostr keys" {
		t.Fatalf("button label for a key-less adapter = %q", got)
	}
	if !uiEval(t, app, func() bool { return sh.imPanel.buttons[0].Node.Visible }) {
		t.Fatal("the keygen button must be visible for a key-less adapter")
	}
	uiEval(t, app, func() bool {
		n := sh.imPanel.buttons[0].Node
		n.EventFunc(n, &core.Event{Type: core.EventMouse, Mouse: core.MouseEvent{Action: core.MouseClick}})
		return true
	})
	waitForUI(t, app, "keygen shown", func() bool {
		_, keygens := st.snapshot()
		return len(keygens) == 1 && keygens[0] == "nostr-bot" && sh.qrDlg != nil
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "dialog closed", func() bool { return sh.qrDlg == nil })

	uiEval(t, app, func() bool {
		sh.opts.IMConfigProvider = func() []IMAdapterConfigInfo {
			return []IMAdapterConfigInfo{{Name: "nostr-bot", Platform: "nostr", Enabled: true, Extra: map[string]string{"private_key": "abc"}}}
		}
		sh.imPanel.refresh(true)
		return true
	})
	if got := uiEval(t, app, func() string { return sh.imPanel.buttons[0].Label }); got != "" {
		t.Fatalf("button label for an adapter with a key = %q, want it hidden", got)
	}
	if uiEval(t, app, func() bool { return sh.imPanel.buttons[0].Node.Visible }) {
		t.Fatal("the keygen button must be hidden once the adapter has a key")
	}
}

// zh users get the legacy Chinese title and notice; the nsec is still kept out
// of the transcript.
func TestIMNostrSaveZh(t *testing.T) {
	sh, sim, app, _ := imNostrTestShell(t, "zh")
	clickText(t, sim, app, "Save & connect")
	waitForUI(t, app, "saved and QR dialog open", func() bool { return sh.qrDlg != nil })
	if got := uiEval(t, app, func() string { return sh.qrDlg.Title.Value }); got != "Nostr — 公钥" {
		t.Fatalf("zh title = %q", got)
	}
	if got := qrDialogSubtitle(t, app, sh); got != "已为 nostr-bot 生成密钥 — 请保存此 nsec: nsec1testsecret" {
		t.Fatalf("zh subtitle = %q", got)
	}
	if got := imBulkLastToast(sh); got != "已为 nostr-bot 生成密钥 — 请保存此 nsec: nsec1testsecret" {
		t.Fatalf("zh toast = %q", got)
	}
}

// The nostr platform panel carries "Generate Nostr keys" only while the
// selected adapter has no key; it calls OnIMNostrKeygen with the name and
// shows the same dialog as a save (S4#9).
func TestIMNostrKeygenActionOnPlatformPanel(t *testing.T) {
	sh, sim, app, st := imNostrTestShell(t, "")
	uiEval(t, app, func() bool {
		sh.imForm.dlg.Close()
		sh.OpenIMPlatformPanel("nostr")
		app.Focus(sh.imPanel.sel.Node)
		return true
	})
	waitForUI(t, app, "platform panel open", func() bool { return sh.imPanel != nil && sh.imPanel.id == "im.platform.nostr" })
	spec, _ := imPlatformByID("nostr")
	extra := sh.imPlatformExtraActions(spec)
	if len(extra) != 1 {
		t.Fatalf("nostr panel extra actions = %d, want 1", len(extra))
	}
	if got := uiEval(t, app, func() string { return extra[0].Label(sh.imPanel) }); got != "Generate Nostr keys" {
		t.Fatalf("label for a key-less adapter = %q", got)
	}
	uiEval(t, app, func() bool { extra[0].OnClick(sh.imPanel); return true })
	waitForUI(t, app, "keygen shown", func() bool {
		_, keygens := st.snapshot()
		return len(keygens) == 1 && sh.qrDlg != nil
	})
	if got := uiEval(t, app, func() string { return sh.qrDlg.Title.Value }); got != "Nostr — Public Key" {
		t.Fatalf("title = %q", got)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "dialog closed", func() bool { return sh.qrDlg == nil })

	// With a key the action disappears (hidden button, no "·" placeholder).
	uiEval(t, app, func() bool {
		sh.opts.IMConfigProvider = func() []IMAdapterConfigInfo {
			return []IMAdapterConfigInfo{{Name: "nostr-bot", Platform: "nostr", Enabled: true, Extra: map[string]string{"private_key": "abc"}}}
		}
		sh.imPanel.refresh(true)
		return true
	})
	if got := uiEval(t, app, func() string { return extra[0].Label(sh.imPanel) }); got != "" {
		t.Fatalf("label for an adapter with a key = %q, want it hidden", got)
	}
	if got := uiEval(t, app, func() bool { return sh.imPanel.buttons[len(sh.imPanel.buttons)-1].Node.Visible }); got {
		t.Fatal("the hidden action's button must not be visible")
	}
}
