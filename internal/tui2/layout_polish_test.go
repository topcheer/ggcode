package tui2

import (
	"strings"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

func TestTopHeaderHiddenAndSidebarMovedRight(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "layout",
		Backend: &fakeBackend{info: SessionInfo{Model: "demo-model", Mode: "supervised"}},
	})
	startRun(t, app)
	waitText(t, app, sim, "SESSIONS")

	text := screenText(sim)
	if strings.Contains(text, "ctrl+p commands") {
		t.Fatalf("top header row should not be rendered:\n%s", text)
	}
	width := uiEval(t, app, func() int { return app.Root().Bounds.W })
	sb := uiEval(t, app, func() int { return sh.sidebarWrap.Bounds.X })
	if sb <= width/2 {
		t.Fatalf("sidebar X = %d, want on the right half of width %d", sb, width)
	}
	if sb+sidebarWidth != width {
		t.Fatalf("sidebar right edge = %d, want terminal width %d", sb+sidebarWidth, width)
	}
}

func TestTranscriptUsesColoredRoleMarkersWithWhitespace(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "markers", Backend: &fakeBackend{},
		Messages: []Message{
			{Role: "user", Text: "hello question"},
			{Role: "reasoning", Text: "hidden thought"},
			{Role: "assistant", Text: "answer text"},
			{Role: "tool", ToolID: "t1", ToolName: "bash", ToolArgs: `{"command":"ls -la"}`, ToolResult: "fileA"},
		},
	})
	startRun(t, app)
	text := waitText(t, app, sim, "answer text")

	for _, banned := range []string{"YOU", "ASSISTANT", "TOOL", "THINKING"} {
		if strings.Contains(text, banned) {
			t.Fatalf("transcript should not show role label %q:\n%s", banned, text)
		}
	}
	for _, want := range []string{"❯ hello question", "✦", "click to expand", "● answer text", "● ls -la"} {
		if !strings.Contains(text, want) {
			t.Fatalf("transcript missing marker/content %q:\n%s", want, text)
		}
	}

	// Each entry should be separated by a blank row in the main pane.
	mainW := uiEval(t, app, func() int {
		if sh.sidebarWrap == nil {
			return app.Root().Bounds.W
		}
		return app.Root().Bounds.W - sh.sidebarWrap.Bounds.W
	})
	lines := strings.Split(text, "\n")
	mainLine := func(i int) string {
		if i < 0 || i >= len(lines) {
			return ""
		}
		r := []rune(lines[i])
		if len(r) > mainW {
			r = r[:mainW]
		}
		return strings.TrimSpace(string(r))
	}
	userRow := rowContaining(text, "hello question")
	if userRow < 0 || mainLine(userRow+1) != "" {
		t.Fatalf("expected blank spacer after user entry (row %d):\n%s", userRow, text)
	}
	assistantRow := rowContaining(text, "answer text")
	if assistantRow < 0 || mainLine(assistantRow+1) != "" {
		t.Fatalf("expected blank spacer after assistant entry (row %d):\n%s", assistantRow, text)
	}

	// Role colors follow the legacy marker palette: assistant blue accent,
	// reasoning purple, successful tool green.
	th := sh.theme
	if got := sh.entryRoleColor(&Entry{Kind: EntryAssistant}); got != th.Accent {
		t.Fatalf("assistant marker color = %v, want Accent %v", got, th.Accent)
	}
	if got := sh.entryRoleColor(&Entry{Kind: EntryReasoning}); got != th.Thinking {
		t.Fatalf("reasoning marker color = %v, want Thinking %v", got, th.Thinking)
	}
	if got := sh.entryRoleColor(&Entry{Kind: EntryTool, Tool: ToolState{}}); got != th.Success {
		t.Fatalf("tool marker color = %v, want Success %v", got, th.Success)
	}
}

func TestLayoutCompactAndTall(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h int
	}{{"compact", 80, 24}, {"tall", 120, 40}} {
		t.Run(tc.name, func(t *testing.T) {
			sim := newSim(t, tc.w, tc.h)
			app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
			sh := New(Options{
				App: app, SessionName: "layout-" + tc.name,
				Backend: &fakeBackend{info: SessionInfo{Model: "demo-model", Mode: "supervised"}},
			})
			startRun(t, app)
			text := waitText(t, app, sim, "SESSIONS")
			if strings.Contains(text, "ctrl+p commands") {
				t.Fatalf("%s: top header row should not be rendered:\n%s", tc.name, text)
			}
			if !strings.Contains(text, "Ready") {
				t.Fatalf("%s: status line missing:\n%s", tc.name, text)
			}
			width := uiEval(t, app, func() int { return app.Root().Bounds.W })
			sb := uiEval(t, app, func() int { return sh.sidebarWrap.Bounds.X })
			if sb <= width/2 {
				t.Fatalf("%s: sidebar X = %d, want right half of width %d", tc.name, sb, width)
			}
		})
	}
}

func TestTinyLayoutKeepsComposerUsable(t *testing.T) {
	sim := newSim(t, 40, 10)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "layout-tiny",
		Backend: &fakeBackend{info: SessionInfo{Model: "demo-model", Mode: "supervised"}},
	})
	stop := startRun(t, app)
	defer stop()
	waitForUI(t, app, "tiny layout composer focus", func() bool {
		return sh.composer != nil && app.Focused() == sh.composer.Node
	})
	if strings.TrimSpace(screenText(sim)) == "" {
		t.Fatal("tiny layout rendered an empty screen")
	}
}

func TestChinesePlaceholderAtSmallSize(t *testing.T) {
	sim := newSim(t, 60, 15)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "layout-zh", Language: "zh",
		Backend: &fakeBackend{info: SessionInfo{Model: "demo-model", Mode: "supervised"}},
	})
	stop := startRun(t, app)
	defer stop()
	waitForUI(t, app, "zh composer placeholder", func() bool {
		return sh.composer != nil && strings.Contains(sh.composer.Placeholder, "输入消息")
	})
	if !strings.Contains(sh.composer.Placeholder, "Ctrl+P") {
		t.Fatalf("zh placeholder lost keyboard hints: %q", sh.composer.Placeholder)
	}
}
