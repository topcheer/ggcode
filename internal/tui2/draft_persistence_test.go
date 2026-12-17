package tui2

import (
	"os"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

func newDraftTestShell(t *testing.T, sessions []SessionSummary, active string) *Shell {
	t.Helper()
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	return New(Options{
		App:             app,
		SessionName:     active,
		Sessions:        sessions,
		ActiveSessionID: active,
		Backend:         &fakeBackend{},
		DraftsDir:       t.TempDir(),
	})
}

func TestDraftPersistenceSavesAndClears(t *testing.T) {
	sh := newDraftTestShell(t, nil, "draft-a")
	sh.onComposerChange("hello draft")
	sh.flushPendingDraft()

	path, err := sh.draftPathForSession("draft-a")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("draft file missing: %v", err)
	}
	if got := string(data); got != "hello draft" {
		t.Fatalf("draft = %q, want %q", got, "hello draft")
	}

	sh.onComposerChange("   ")
	sh.flushPendingDraft()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("empty draft still exists (err=%v)", err)
	}
}

func TestDraftPersistenceRestoresOnStartup(t *testing.T) {
	drafts := t.TempDir()
	if err := saveDraftForTest(t, drafts, "draft-b", "restored draft"); err != nil {
		t.Fatal(err)
	}
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "draft-b", Backend: &fakeBackend{}, DraftsDir: drafts})
	if got := sh.composer.Value(); got != "restored draft" {
		t.Fatalf("composer = %q, want restored draft", got)
	}
}

func TestDraftPersistencePerSessionSwitch(t *testing.T) {
	sessions := []SessionSummary{
		{ID: "a", Title: "A"},
		{ID: "b", Title: "B"},
	}
	sh := newDraftTestShell(t, sessions, "a")

	sh.onComposerChange("draft A")
	sh.flushPendingDraft()
	if !sh.SelectSession("b") {
		t.Fatal("select session b failed")
	}
	if got := sh.composer.Value(); got != "" {
		t.Fatalf("session b composer = %q, want empty", got)
	}

	sh.onComposerChange("draft B")
	sh.flushPendingDraft()
	if !sh.SelectSession("a") {
		t.Fatal("select session a failed")
	}
	if got := sh.composer.Value(); got != "draft A" {
		t.Fatalf("session a composer = %q, want draft A", got)
	}

	pathB, err := sh.draftPathForSession("b")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(pathB)
	if err != nil {
		t.Fatalf("session b draft missing: %v", err)
	}
	if got := string(data); got != "draft B" {
		t.Fatalf("session b draft = %q, want draft B", got)
	}
}

func TestDraftPersistenceClearedOnSubmit(t *testing.T) {
	sh := newDraftTestShell(t, nil, "draft-submit")
	sh.onComposerChange("unsent")
	sh.flushPendingDraft()

	path, err := sh.draftPathForSession("draft-submit")
	if err != nil {
		t.Fatal(err)
	}
	sh.Submit("send me")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("submitted draft still exists (err=%v)", err)
	}
}

// saveDraftForTest writes a draft directly for a session, bypassing the shell.
func saveDraftForTest(t *testing.T, dir, sessionID, text string) error {
	t.Helper()
	s := &Shell{draftsDir: dir}
	return s.saveSessionDraft(sessionID, text)
}

func TestDraftPersistenceOnTypedInput(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "typed-draft", Backend: &fakeBackend{}, DraftsDir: t.TempDir()})
	startRun(t, app)
	sim.InjectKeyBytes([]byte("typed draft"))
	waitForUI(t, app, "typed text lands", func() bool { return sh.composer.Value() == "typed draft" })
	sh.flushPendingDraft()
	path, err := sh.draftPathForSession("typed-draft")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("typed draft missing: %v", err)
	}
	if got := string(data); got != "typed draft" {
		t.Fatalf("typed draft = %q", got)
	}
}

func TestDraftPersistenceSurvivesCompactingSubmit(t *testing.T) {
	sh := newDraftTestShell(t, nil, "draft-compacting")
	sh.onComposerChange("keep me")
	sh.flushPendingDraft()

	path, err := sh.draftPathForSession("draft-compacting")
	if err != nil {
		t.Fatal(err)
	}
	sh.compacting = true
	sh.Submit("send me")
	sh.compacting = false
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("draft removed while compacting: %v", err)
	}
}
