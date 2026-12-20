package tui2

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func largeTranscriptMessages(n int) []Message {
	msgs := make([]Message, 0, n)
	body := "Here is a summary of the change:\n\n- updated the shell layout\n- added **streaming** markdown rows\n\n```go\nfunc main() { println(\"hello\") }\n```\n"
	for i := 0; i < n; i++ {
		if i%2 == 0 {
			msgs = append(msgs, Message{Role: "user", Text: "Message " + strings.Repeat("detail ", 6)})
		} else {
			msgs = append(msgs, Message{Role: "assistant", Text: body})
		}
	}
	return msgs
}

func BenchmarkShellLargeTranscriptBuild(b *testing.B) {
	msgs := largeTranscriptMessages(1000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sim := tcell.NewSimulationScreen("UTF-8")
		if err := sim.Init(); err != nil {
			b.Fatal(err)
		}
		sim.SetSize(100, 30)
		app := opentui.New(opentui.Options{Screen: sim})
		sh := New(Options{
			App:         app,
			SessionName: "perf",
			Backend:     &fakeBackend{},
			Messages:    msgs,
		})
		app.RenderFrame()
		_ = sh
		sim.Fini()
	}
}

func BenchmarkShellStreamingRefresh(b *testing.B) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		b.Fatal(err)
	}
	defer sim.Fini()
	sim.SetSize(100, 30)
	app := opentui.New(opentui.Options{Screen: sim})
	sh := New(Options{
		App:         app,
		SessionName: "perf",
		Backend:     &fakeBackend{},
		Messages:    largeTranscriptMessages(1000),
	})
	e := sh.appendEntry(&Entry{Kind: EntryAssistant, Text: "streaming"}, true)
	app.RenderFrame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		e.Text += " token"
		sh.refreshEntry(e)
		app.RenderFrame()
	}
}

func soakMixedMessages(n int) []Message {
	msgs := make([]Message, 0, n)
	for i := 0; i < n; i++ {
		switch i % 5 {
		case 0:
			msgs = append(msgs, Message{Role: "user", Text: fmt.Sprintf("prompt %d: inspect the repository and explain the change", i)})
		case 1:
			msgs = append(msgs, Message{Role: "assistant", Text: strings.Repeat("summary of the change with markdown detail. ", 4)})
		case 2:
			msgs = append(msgs, Message{Role: "thinking", Text: fmt.Sprintf("thinking %d: compare the legacy and new implementations", i)})
		case 3:
			msgs = append(msgs, Message{Role: "tool", ToolID: fmt.Sprintf("call-%d", i), ToolName: "grep", ToolArgs: fmt.Sprintf(`{"pattern":"symbol-%d"}`, i), ToolResult: strings.Repeat("match line\n", 3)})
		default:
			msgs = append(msgs, Message{Role: "tool", ToolID: fmt.Sprintf("call-%d", i), ToolName: "bash", ToolArgs: fmt.Sprintf(`{"command":"echo %d"}`, i), ToolResult: "ok", ToolError: i%10 == 0})
		}
	}
	return msgs
}

func TestSoakLargeMixedTranscriptSetMessages(t *testing.T) {
	const entries = 5000
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	defer sim.Fini()
	sim.SetSize(120, 40)
	app := opentui.New(opentui.Options{Screen: sim})
	sh := New(Options{App: app, SessionName: "soak", Backend: &fakeBackend{}})
	msgs := soakMixedMessages(entries)

	start := time.Now()
	sh.SetMessages(msgs)
	app.RenderFrame()
	elapsed := time.Since(start)

	if len(sh.entries) != entries {
		t.Fatalf("entries = %d, want %d", len(sh.entries), entries)
	}
	tools := 0
	for _, e := range sh.entries {
		if e.Kind == EntryTool {
			tools++
		}
	}
	if tools == 0 {
		t.Fatal("soak transcript contains no tool entries")
	}
	// The bound guards against O(n) regressions; the race detector's
	// instrumentation makes the same work several times slower.
	limit := 500 * time.Millisecond
	if raceEnabled {
		limit = 5 * time.Second
	}
	if elapsed > limit {
		t.Fatalf("SetMessages + first render took %s, want <%s", elapsed, limit)
	}
	t.Logf("soak %d entries (%d tools): SetMessages + first render in %s", entries, tools, elapsed)
}

func BenchmarkShellLargeTranscriptScroll(b *testing.B) {
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		b.Fatal(err)
	}
	defer sim.Fini()
	sim.SetSize(120, 40)
	app := opentui.New(opentui.Options{Screen: sim})
	sh := New(Options{
		App:         app,
		SessionName: "perf-scroll",
		Backend:     &fakeBackend{},
		Messages:    largeTranscriptMessages(1000),
	})
	app.RenderFrame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		scroll := -3
		if (i/100)%2 == 1 {
			scroll = 3
		}
		sh.list.ScrollBy(scroll)
		app.RenderFrame()
	}
}
