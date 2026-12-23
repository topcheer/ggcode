package tui2

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// settleUI waits until two consecutive frames are identical (or the deadline),
// so a coordinate click cannot land on a row that a redraw is about to move.
func settleUI(t *testing.T, app *opentui.App, sim tcell.SimulationScreen) {
	t.Helper()
	previous := uiText(t, app, sim)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
		if current := uiText(t, app, sim); current == previous {
			return
		} else {
			previous = current
		}
	}
}

// scrollToFormText pages the open form down (PgDn) until text is on screen.
func scrollToFormText(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, text string, pages int) {
	t.Helper()
	settleUI(t, app, sim)
	for i := 0; i < pages; i++ {
		if strings.Contains(uiText(t, app, sim), text) {
			return
		}
		sim.InjectKey(tcell.KeyPgDn, 0, 0)
		before := uiText(t, app, sim)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if uiText(t, app, sim) != before {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
	}
	if !strings.Contains(uiText(t, app, sim), text) {
		t.Fatalf("%q never scrolled into view", text)
	}
}

// addIMKVRowViaForm types a key/value into the "New key" controls and presses
// Add key, like the user does (the button sinks below the fold as rows are
// added, so the form is paged down to it first), then waits for the row.
func addIMKVRowViaForm(t *testing.T, sim tcell.SimulationScreen, sh *Shell, key, value string) {
	t.Helper()
	uiEval(t, sh.app, func() bool {
		sh.imForm.newKeyInput.SetValue(key)
		sh.imForm.newValueInput.SetValue(value)
		return true
	})
	scrollToFormText(t, sh.app, sim, "Add key", 8)
	settleUI(t, sh.app, sim)
	clickText(t, sim, sh.app, "Add key")
	waitForUI(t, sh.app, key+" row added", func() bool {
		return imKVRowInput(sh.imForm.envFields, key) != nil || imKVRowInput(sh.imForm.extraFields, key) != nil
	})
}

// deleteIMKVRowViaForm presses the row's Delete button and waits for the row
// to disappear.
func deleteIMKVRowViaForm(t *testing.T, sh *Shell, key string) {
	t.Helper()
	uiEval(t, sh.app, func() bool {
		for _, row := range sh.imForm.envFields {
			if row.key == key {
				row.delBtn.OnClick()
			}
		}
		return true
	})
	waitForUI(t, sh.app, key+" row deleted", func() bool {
		return imKVRowInput(sh.imForm.envFields, key) == nil
	})
}

// S4#21 review: a secret-looking env row the user just ADDED carries the
// value they typed - the "never echo a saved secret" wipe only applies to rows
// loaded from the saved adapter. Repro A: adding env.TELEGRAM_BOT_TOKEN was
// rejected "needs a value". Repro B: deleting the saved env.API_KEY row and
// adding it back with a new value silently re-saved the OLD value.
func TestIMFormAddedSecretEnvRowsKeepTypedValue(t *testing.T) {
	// Taller than the other form tests: four added/deleted rows push the "New
	// key" controls past what a 64-row card can scroll to under the footer.
	sim := newSim(t, 110, 90)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	configs := []IMAdapterConfigInfo{{
		Name: "tg-team", Platform: "custom", Enabled: true, Workspace: "/tmp/ws",
		Extra: map[string]string{"workspace": "/tmp/ws"},
		Env:   map[string]string{"API_KEY": "OLD-VALUE", "DEBUG": "1"},
	}}
	var saved []IMAdapterConfigInfo
	sh := New(Options{
		App: app, SessionName: "im-added-secret", Backend: &fakeBackend{},
		IMConfigProvider: func() []IMAdapterConfigInfo { return configs },
		OnIMSave: func(_ string, in IMAdapterConfigInfo) (IMSaveResult, error) {
			saved = append(saved, in)
			return IMSaveResult{}, nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	uiEval(t, app, func() bool { sh.OpenIMForm("tg-team"); return true })
	waitForUI(t, app, "edit form open", func() bool { return sh.imForm != nil && sh.imForm.original == "tg-team" })
	scrollFormPages(t, app, sim, 4)

	// Repro A: a new secret-looking env key keeps the typed value in its row.
	addIMKVRowViaForm(t, sim, sh, "env.TELEGRAM_BOT_TOKEN", "123:NEW")
	waitForUI(t, app, "secret row added", func() bool {
		return imKVRowInput(sh.imForm.envFields, "env.TELEGRAM_BOT_TOKEN") != nil
	})
	if got := uiEval(t, app, func() string {
		return imKVRowInput(sh.imForm.envFields, "env.TELEGRAM_BOT_TOKEN").Value()
	}); got != "123:NEW" {
		t.Fatalf("added secret row value = %q, want the typed 123:NEW (the saved-secret wipe must not touch added rows)", got)
	}

	// Repro B: delete the saved env.API_KEY row, add it back with a new value;
	// the same for a non-secret key (env.DEBUG).
	deleteIMKVRowViaForm(t, sh, "env.API_KEY")
	addIMKVRowViaForm(t, sim, sh, "env.API_KEY", "NEW-VALUE")
	deleteIMKVRowViaForm(t, sh, "env.DEBUG")
	addIMKVRowViaForm(t, sim, sh, "env.DEBUG", "2")

	clickText(t, sim, app, "Save & connect")
	waitForUI(t, app, "form saved", func() bool { return len(saved) == 1 && sh.imForm == nil })
	got := saved[0]
	if got.Env["TELEGRAM_BOT_TOKEN"] != "123:NEW" {
		t.Fatalf("added secret env key not saved as typed: %+v", got.Env)
	}
	if got.Env["API_KEY"] != "NEW-VALUE" {
		t.Fatalf("re-added secret env key must carry the new value, not the saved one: env=%+v envRemoved=%v", got.Env, got.EnvRemoved)
	}
	if got.Env["DEBUG"] != "2" {
		t.Fatalf("re-added env key must carry the new value: %+v", got.Env)
	}
	if len(got.EnvRemoved) != 0 {
		t.Fatalf("a key that was deleted and added back is no longer removed; EnvRemoved = %v", got.EnvRemoved)
	}
}

// A blank secret-looking value in a row loaded from the saved adapter keeps
// the current one, for env rows and for unknown extra keys alike (the spec
// field path is pinned by TestIMFormEditsExtraAndEnvAndMasksSecrets).
func TestIMFormBlankSecretRowsKeepCurrentValues(t *testing.T) {
	sim := newSim(t, 110, 64)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	configs := []IMAdapterConfigInfo{{
		Name: "custom-bot", Platform: "custom", Enabled: true, Workspace: "/tmp/ws",
		Extra: map[string]string{"workspace": "/tmp/ws", "hook_secret": "extra-secret-1", "plain_opt": "v1"},
		Env:   map[string]string{"API_KEY": "env-secret-1"},
	}}
	var saved []IMAdapterConfigInfo
	sh := New(Options{
		App: app, SessionName: "im-blank-secret", Backend: &fakeBackend{},
		IMConfigProvider: func() []IMAdapterConfigInfo { return configs },
		OnIMSave: func(_ string, in IMAdapterConfigInfo) (IMSaveResult, error) {
			saved = append(saved, in)
			return IMSaveResult{}, nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	uiEval(t, app, func() bool { sh.OpenIMForm("custom-bot"); return true })
	waitForUI(t, app, "edit form open", func() bool { return sh.imForm != nil && sh.imForm.original == "custom-bot" })
	scrollFormPages(t, app, sim, 4)
	// The secret rows render blank with the masked placeholder; leave them so.
	if in := imKVRowInput(sh.imForm.envFields, "env.API_KEY"); in == nil {
		t.Fatalf("env.API_KEY row missing")
	} else if in.Value() != "" {
		t.Fatalf("saved secret env value must render blank, got %q", in.Value())
	}
	if in := imKVRowInput(sh.imForm.extraFields, "hook_secret"); in == nil {
		t.Fatalf("hook_secret row missing")
	} else if in.Value() != "" {
		t.Fatalf("saved secret-looking extra value must render blank, got %q", in.Value())
	}
	// An untouched non-secret extra row keeps its value as rendered.
	if in := imKVRowInput(sh.imForm.extraFields, "plain_opt"); in == nil || in.Value() != "v1" {
		t.Fatalf("plain_opt row = %v, want v1 rendered", in)
	}
	clickText(t, sim, app, "Save & connect")
	waitForUI(t, app, "form saved", func() bool { return len(saved) == 1 && sh.imForm == nil })
	got := saved[0]
	if got.Env["API_KEY"] != "env-secret-1" {
		t.Fatalf("blank secret env row must keep the current value: %+v", got.Env)
	}
	if got.Extra["hook_secret"] != "extra-secret-1" {
		t.Fatalf("blank secret-looking extra row must keep the current value: %+v", got.Extra)
	}
	if got.Extra["plain_opt"] != "v1" {
		t.Fatalf("untouched plain extra row changed: %+v", got.Extra)
	}
	if len(got.EnvRemoved) != 0 {
		t.Fatalf("EnvRemoved = %v, want empty", got.EnvRemoved)
	}
}

// S4#21 review: a saved secret env key deleted and added back with a BLANK
// value keeps the saved one on save (the save path restores it), so the row must
// say so - the plain "value" hint made the keep-saved behaviour silent.
func TestIMFormReAddedSavedSecretKeyBlankKeepsSavedValue(t *testing.T) {
	sim := newSim(t, 110, 90)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	configs := []IMAdapterConfigInfo{{
		Name: "tg-team", Platform: "custom", Enabled: true, Workspace: "/tmp/ws",
		Extra: map[string]string{"workspace": "/tmp/ws"},
		Env:   map[string]string{"API_KEY": "OLD-VALUE"},
	}}
	var saved []IMAdapterConfigInfo
	sh := New(Options{
		App: app, SessionName: "im-readded-secret", Backend: &fakeBackend{},
		IMConfigProvider: func() []IMAdapterConfigInfo { return configs },
		OnIMSave: func(_ string, in IMAdapterConfigInfo) (IMSaveResult, error) {
			saved = append(saved, in)
			return IMSaveResult{}, nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	uiEval(t, app, func() bool { sh.OpenIMForm("tg-team"); return true })
	waitForUI(t, app, "edit form open", func() bool { return sh.imForm != nil && sh.imForm.original == "tg-team" })
	scrollFormPages(t, app, sim, 4)

	deleteIMKVRowViaForm(t, sh, "env.API_KEY")
	addIMKVRowViaForm(t, sim, sh, "env.API_KEY", "")
	in := imKVRowInput(sh.imForm.envFields, "env.API_KEY")
	if in == nil {
		t.Fatal("env.API_KEY row missing after the re-add")
	}
	if got := in.Placeholder; got != "•••• (leave blank to keep current)" {
		t.Fatalf("re-added saved secret key placeholder = %q, want the keep-current hint (blank keeps OLD-VALUE on save)", got)
	}
	if got := in.Value(); got != "" {
		t.Fatalf("re-added row must render the typed (blank) value, got %q", got)
	}
	// A brand-new secret key still has the plain hint: there is nothing saved to keep.
	addIMKVRowViaForm(t, sim, sh, "env.TELEGRAM_BOT_TOKEN", "")
	if got := imKVRowInput(sh.imForm.envFields, "env.TELEGRAM_BOT_TOKEN").Placeholder; got != "value" {
		t.Fatalf("new secret key placeholder = %q, want the plain value hint", got)
	}
	deleteIMKVRowViaForm(t, sh, "env.TELEGRAM_BOT_TOKEN")

	clickText(t, sim, app, "Save & connect")
	waitForUI(t, app, "form saved", func() bool { return len(saved) == 1 && sh.imForm == nil })
	if got := saved[0].Env["API_KEY"]; got != "OLD-VALUE" {
		t.Fatalf("blank re-added saved secret key must keep the saved value, got %+v (envRemoved %v)", saved[0].Env, saved[0].EnvRemoved)
	}
	if len(saved[0].EnvRemoved) != 0 {
		t.Fatalf("EnvRemoved = %v, want empty", saved[0].EnvRemoved)
	}
}
