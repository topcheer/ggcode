package tui2

import (
	"context"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

func TestToolCallChunkAndDoneShareOneRow(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{
			Type: provider.StreamEventToolCallChunk,
			Tool: provider.ToolCallDelta{ID: "t1", Name: "bash", Arguments: []byte(`{"command":"echo`)},
		})
		req.OnEvent(provider.StreamEvent{
			Type: provider.StreamEventToolCallDone,
			Tool: provider.ToolCallDelta{ID: "t1", Name: "bash", Arguments: []byte(`{"command":"echo hi"}`)},
		})
		req.OnEvent(provider.StreamEvent{
			Type:   provider.StreamEventToolResult,
			Tool:   provider.ToolCallDelta{ID: "t1", Name: "bash"},
			Result: "hi\n",
		})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "chunk", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "echo")
	waitText(t, app, sim, "TOOL")
	waitText(t, app, sim, "done")
	waitForUI(t, app, "one tool row after chunk+done+result", func() bool {
		count := 0
		for _, e := range sh.entries {
			if e.Kind == EntryTool {
				count++
				if e.Tool.ID != "t1" || e.Tool.Args != `{"command":"echo hi"}` || e.Tool.Result != "hi\n" || e.Tool.Running {
					return false
				}
			}
		}
		return count == 1 && !sh.running
	})
}

func TestToolResultWithoutDoneStillRenders(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		// Some runtimes/bridges can surface only the result event.
		req.OnEvent(provider.StreamEvent{
			Type:   provider.StreamEventToolResult,
			Tool:   provider.ToolCallDelta{ID: "t9", Name: "bash", Arguments: []byte(`{"command":"ls"}`)},
			Result: "README.md",
		})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "fallback", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "ls")
	waitText(t, app, sim, "TOOL")
	waitForUI(t, app, "fallback tool row finished", func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryTool {
				return e.Tool.Name == "bash" && e.Tool.Result == "README.md" && !e.Tool.Running && e.Done
			}
		}
		return false
	})
}
