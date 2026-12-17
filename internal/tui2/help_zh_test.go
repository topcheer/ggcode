package tui2

import (
	"strings"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

func TestHelpDocumentLanguageSelection(t *testing.T) {
	if got := helpDocumentFor("zh"); got != helpTextZH {
		t.Fatal("zh help document not selected")
	}
	if got := helpDocumentFor("en"); got != helpText {
		t.Fatal("en help document not selected")
	}
	if !strings.Contains(helpDocumentFor("zh"), "键盘快捷键") {
		t.Fatal("zh help document missing keyboard heading")
	}
}

func TestHelpDialogRendersChineseDocument(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "help-zh", Backend: &fakeBackend{}, Language: "zh"})
	startRun(t, app)
	typeAndEnter(sim, "/help")
	waitForUI(t, app, "help opens", func() bool { return sh.helpDLG != nil })
	if !strings.Contains(sh.helpMD.Text, "键盘快捷键") {
		t.Fatalf("help markdown = %q", sh.helpMD.Text)
	}
	sim.InjectKeyBytes([]byte("斜杠"))
	waitForUI(t, app, "help filters in Chinese", func() bool {
		return sh.helpMD != nil && strings.Contains(sh.helpMD.Text, "斜杠命令")
	})
}
