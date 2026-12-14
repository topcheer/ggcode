package tui2

import (
	"strings"
	"testing"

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
