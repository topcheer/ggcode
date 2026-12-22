package tui2

import (
	"strings"
	"testing"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

type listSizing struct {
	grow   float64
	height core.Dimension
}

func listSizingOf(sh *Shell) listSizing {
	return listSizing{grow: sh.list.Node.Style.FlexGrow, height: sh.list.Node.Style.Height}
}

// A new session with only startup notices keeps the welcome hint: the
// notices stay on top, the hint is centered below them.
func TestWelcomeHintShowsUnderStartupNotices(t *testing.T) {
	sim := newSim(t, 84, 40)
	app := opentui.New(opentui.Options{Screen: sim})
	sh := New(Options{App: app, SessionName: "new", Backend: &fakeBackend{}, Messages: []Message{
		{Role: "system", Text: "Zebra feature is disabled. Use /zebra on to enable."},
	}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question or describe a task")
	text := uiText(t, app, sim)
	noticeY, headlineY := strings.Index(text, "Zebra feature is disabled"), strings.Index(text, "Ask a question")
	if noticeY < 0 || headlineY < 0 || noticeY > headlineY {
		t.Fatalf("notice should sit above the welcome hint:\n%s", text)
	}
	if !strings.Contains(text, "/help") {
		t.Fatalf("welcome hint should point at /help:\n%s", text)
	}
	if !uiEval(t, app, func() bool { return sh.welcomeWrap.Visible && sh.list.Node.Visible }) {
		t.Fatal("welcome and notice list should both be visible")
	}
	if sz := uiEval(t, app, func() listSizing { return listSizingOf(sh) }); sz.grow != 0 || sz.height == core.Auto() {
		t.Fatalf("notice list should keep its natural height under the welcome: %+v", sz)
	}
	if uiEval(t, app, func() int { return sh.list.Node.Bounds.H }) != 4 {
		t.Fatalf("notice list height = %d, want 4 (padding + 2 notice rows + spare row)", uiEval(t, app, func() int { return sh.list.Node.Bounds.H }))
	}
}

// The hint hides with the first message and comes back when the transcript
// is cleared.
func TestWelcomeHintHidesAfterFirstMessage(t *testing.T) {
	sim := newSim(t, 84, 40)
	app := opentui.New(opentui.Options{Screen: sim})
	sh := New(Options{App: app, SessionName: "new", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question or describe a task")

	uiEval(t, app, func() bool { sh.AppendMessage(Message{Role: "user", Text: "hi"}); return true })
	waitForUI(t, app, "welcome hides", func() bool { return !sh.welcomeWrap.Visible })
	waitNoText(t, app, sim, "Ask a question or describe a task")
	if sz := uiEval(t, app, func() listSizing { return listSizingOf(sh) }); sz.grow != 1 || sz.height != core.Auto() {
		t.Fatalf("list should take the pane once the conversation started: %+v", sz)
	}

	uiEval(t, app, func() bool { sh.ClearTranscript(); return true })
	waitForUI(t, app, "welcome returns", func() bool { return sh.welcomeWrap.Visible })
	waitText(t, app, sim, "Ask a question or describe a task")
}

// Wider panes get the full hints, narrow ones the shorter variants, and
// nothing wraps.
func TestWelcomeHintPicksVariantsThatFit(t *testing.T) {
	sim := newSim(t, 84, 40)
	app := opentui.New(opentui.Options{Screen: sim})
	sh := New(Options{App: app, SessionName: "new", Backend: &fakeBackend{}})
	startRun(t, app)

	texts := func(width int) string {
		var b strings.Builder
		for _, l := range uiEval(t, app, func() []welcomeLine { return sh.welcomeLines(width) }) {
			b.WriteString(l.text)
			b.WriteByte('\n')
		}
		return b.String()
	}
	wide := texts(100)
	for _, want := range []string{"Ask a question or describe a task", "Ctrl+B sidebar", "# LAN chat", "Alt+I latest image", "Type /help for every shortcut and command"} {
		if !strings.Contains(wide, want) {
			t.Fatalf("wide hint lost %q:\n%s", want, wide)
		}
	}
	mid := texts(44)
	if !strings.Contains(mid, "Ctrl+P palette") || strings.Contains(mid, "Ctrl+B sidebar") || strings.Contains(mid, "LAN chat") {
		t.Fatalf("mid-width hint should use the compact variants:\n%s", mid)
	}
	narrow := texts(28)
	if !strings.Contains(narrow, "Enter send \u00b7 Ctrl+P palette") || strings.Contains(narrow, "Shift+Tab") || !strings.Contains(narrow, "/help for all shortcuts") {
		t.Fatalf("narrow hint should keep only lines that fit:\n%s", narrow)
	}
}

// The hint follows the UI language, both at startup and after /lang. The
// lines are checked directly: tcell's simulation screen keeps stale
// glyphs in the continuation cells of wide runes, so CJK screen text
// cannot be compared cell by cell.
func TestWelcomeHintFollowsLanguage(t *testing.T) {
	for _, tc := range []struct {
		name string
		lang string
	}{
		{"startup zh", "zh"},
		{"switched to zh", "en"},
	} {
		sim := newSim(t, 84, 40)
		app := opentui.New(opentui.Options{Screen: sim})
		sh := New(Options{App: app, SessionName: "new", Backend: &fakeBackend{}, Language: tc.lang})
		startRun(t, app)
		if tc.lang == "en" {
			waitText(t, app, sim, "Ask a question or describe a task")
			uiEval(t, app, func() bool { sh.SetLanguage("zh"); return true })
		}
		waitForUI(t, app, "zh welcome", func() bool {
			for _, l := range sh.welcomeLines(100) {
				if strings.Contains(l.text, "输入问题或描述任务") {
					return true
				}
			}
			return false
		})
		var got strings.Builder
		for _, l := range uiEval(t, app, func() []welcomeLine { return sh.welcomeLines(100) }) {
			got.WriteString(l.text)
			got.WriteByte('\n')
		}
		if !strings.Contains(got.String(), "全部快捷键") || !strings.Contains(got.String(), "命令面板") {
			t.Fatalf("%s: zh welcome lost its hint lines:\n%s", tc.name, got.String())
		}
		if strings.Contains(got.String(), "Ask a question") || strings.Contains(got.String(), "/help for all") {
			t.Fatalf("%s: zh welcome still shows English:\n%s", tc.name, got.String())
		}
	}
}
