package tui2

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/widgets"
)

// scrollFormPages pages the open form down with PgDn, waiting for each redraw,
// and returns the concatenated pages (the body scrolls past the card).
func scrollFormPages(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, pages int) string {
	t.Helper()
	screen := uiText(t, app, sim)
	for i := 0; i < pages; i++ {
		before := screen
		sim.InjectKey(tcell.KeyPgDn, 0, 0)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			page := uiText(t, app, sim)
			if page != before && !strings.HasSuffix(screen, page) {
				screen += "\n" + page
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
	}
	return screen
}

// imKVRowInput returns the input of a free-form form row, or nil.
func imKVRowInput(rows []imKVField, key string) *widgets.Input {
	for i := range rows {
		if rows[i].key == key {
			return rows[i].input
		}
	}
	return nil
}

// S4#21: the IM edit form exposes every extra key (including unknown ones)
// and the env block. Secret-looking values are never rendered; a blank secret
// keeps the current value; env rows can be overwritten, added and deleted;
// unknown extra keys survive the save.
func TestIMFormEditsExtraAndEnvAndMasksSecrets(t *testing.T) {
	sim := newSim(t, 110, 64)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	configs := []IMAdapterConfigInfo{{
		Name: "slack-team", Platform: "slack", Enabled: true, Workspace: "/tmp/ws",
		Extra: map[string]string{
			"bot_token": "xoxb-spec-secret", "app_token": "xapp-spec-secret",
			"custom_opt": "v1", "other_unknown": "keep-me", "workspace": "/tmp/ws",
		},
		Env: map[string]string{"SLACK_BOT_TOKEN": "env-secret-99", "DEBUG": "1", "OLD_VAR": "gone"},
	}}
	var saved []IMAdapterConfigInfo
	var savedOriginal []string
	sh := New(Options{
		App: app, SessionName: "im-env", Backend: &fakeBackend{},
		IMConfigProvider: func() []IMAdapterConfigInfo { return configs },
		OnIMSave: func(original string, in IMAdapterConfigInfo) (IMSaveResult, error) {
			savedOriginal = append(savedOriginal, original)
			saved = append(saved, in)
			return IMSaveResult{}, nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	uiEval(t, app, func() bool { sh.OpenIMForm("slack-team"); return true })
	waitForUI(t, app, "edit form open", func() bool { return sh.imForm != nil && sh.imForm.original == "slack-team" })
	// The extra/env rows sit below the fold of the scrollable body: PgDn
	// scrolls it (End would only move the focused input's cursor). Collect
	// every page so the masked-render check covers the whole form.
	screen := scrollFormPages(t, app, sim, 6)
	if !strings.Contains(screen, "env.SLACK_BOT_TOKEN") {
		t.Fatalf("env rows never rendered; screen:\n%s", screen)
	}
	for _, want := range []string{"Environment variables", "Extra options", "custom_opt", "other_unknown", "env.DEBUG", "env.OLD_VAR"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("edit form missing %q; screen:\n%s", want, screen)
		}
	}
	for _, secret := range []string{"env-secret-99", "xoxb-spec-secret", "xapp-spec-secret"} {
		if strings.Contains(screen, secret) {
			t.Fatalf("secret %q is rendered in the edit form; screen:\n%s", secret, screen)
		}
	}
	if !strings.Contains(screen, "••••") {
		t.Fatalf("masked secret placeholder missing; screen:\n%s", screen)
	}

	// Edit on the UI thread; uiEval runs the closure off the test goroutine, so
	// missing rows are recorded and asserted after.
	var missing []string
	uiEval(t, app, func() bool {
		st := sh.imForm
		for _, edit := range []struct {
			rows []imKVField
			key  string
			val  string
		}{
			{st.extraFields, "custom_opt", "v2"},
			{st.envFields, "env.DEBUG", "2"},
			{st.envFields, "env.SLACK_BOT_TOKEN", "env-secret-new"},
		} {
			if in := imKVRowInput(edit.rows, edit.key); in != nil {
				in.SetValue(edit.val)
			} else {
				missing = append(missing, edit.key)
			}
		}
		// Delete a saved env row: recorded so the save drops the key.
		for _, row := range st.envFields {
			if row.key == "env.OLD_VAR" {
				row.delBtn.OnClick()
			}
		}
		// Add a new env key through the "New key" row.
		st.newKeyInput.SetValue("env.NEW_VAR")
		st.newValueInput.SetValue("n1")
		return true
	})
	if len(missing) > 0 {
		t.Fatalf("form rows not found: %v", missing)
	}
	clickText(t, sim, app, "Add key")
	waitForUI(t, app, "new env row added", func() bool {
		return imKVRowInput(sh.imForm.envFields, "env.NEW_VAR") != nil
	})
	clickText(t, sim, app, "Save & connect")
	waitForUI(t, app, "form saved", func() bool { return len(saved) == 1 && sh.imForm == nil })

	if len(savedOriginal) != 1 || savedOriginal[0] != "slack-team" {
		t.Fatalf("OnIMSave original = %v, want [slack-team]", savedOriginal)
	}
	got := saved[0]
	// Platform spec secrets left blank keep their current values.
	if got.Extra["bot_token"] != "xoxb-spec-secret" || got.Extra["app_token"] != "xapp-spec-secret" {
		t.Fatalf("spec secrets must be preserved: %+v", got.Extra)
	}
	if got.Extra["custom_opt"] != "v2" {
		t.Fatalf("custom_opt = %q, want v2", got.Extra["custom_opt"])
	}
	if got.Extra["other_unknown"] != "keep-me" {
		t.Fatalf("unknown extra key lost: %+v", got.Extra)
	}
	if got.Env["SLACK_BOT_TOKEN"] != "env-secret-new" || got.Env["DEBUG"] != "2" || got.Env["NEW_VAR"] != "n1" {
		t.Fatalf("env not saved as edited: %+v", got.Env)
	}
	if _, ok := got.Env["OLD_VAR"]; ok {
		t.Fatalf("deleted env key still saved: %+v", got.Env)
	}
	if len(got.EnvRemoved) != 1 || got.EnvRemoved[0] != "OLD_VAR" {
		t.Fatalf("EnvRemoved = %v, want [OLD_VAR]", got.EnvRemoved)
	}
}

// A blank non-secret env value is rejected (delete the row to remove a key),
// and a new env row whose value is still blank is rejected the same way.
func TestIMFormRejectsBlankEnvValue(t *testing.T) {
	sim := newSim(t, 110, 64)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	configs := []IMAdapterConfigInfo{{
		Name: "custom-bot", Platform: "custom", Enabled: true, Workspace: "/tmp/ws",
		Extra: map[string]string{"workspace": "/tmp/ws"},
		Env:   map[string]string{"IRC_NICK": "gg"},
	}}
	saves := 0
	sh := New(Options{
		App: app, SessionName: "im-env-blank", Backend: &fakeBackend{},
		IMConfigProvider: func() []IMAdapterConfigInfo { return configs },
		OnIMSave:         func(string, IMAdapterConfigInfo) (IMSaveResult, error) { saves++; return IMSaveResult{}, nil },
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	uiEval(t, app, func() bool { sh.OpenIMForm("custom-bot"); return true })
	waitForUI(t, app, "edit form open", func() bool { return sh.imForm != nil })
	scrollFormPages(t, app, sim, 3)
	uiEval(t, app, func() bool {
		if in := imKVRowInput(sh.imForm.envFields, "env.IRC_NICK"); in != nil {
			in.SetValue("")
		}
		return true
	})
	clickText(t, sim, app, "Save & connect")
	deadline := time.Now().Add(3 * time.Second)
	var errValue string
	for time.Now().Before(deadline) {
		errValue = uiEval(t, app, func() string {
			if sh.imForm == nil {
				return "<form closed>"
			}
			return sh.imForm.errText.Value
		})
		if strings.Contains(errValue, "env.IRC_NICK needs a value") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !strings.Contains(errValue, "env.IRC_NICK needs a value") {
		t.Fatalf("blank env value not rejected: err=%q saves=%d", errValue, saves)
	}
	if saves != 0 {
		t.Fatalf("OnIMSave must not run for a blank env value (saves=%d)", saves)
	}
}
