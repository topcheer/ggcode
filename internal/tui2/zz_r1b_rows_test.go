package tui2

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/opentui"
)

// U1 remainder (PR-R1b): a running tool row follows its streamed tail
// (tail-aligned like the legacy chat.FormatBody), alt+p freezes that view
// while the stream continues, ctrl+o opens the whole tail in a panel that
// follows the newest line, and ctrl+x / the row's abort segment cancel the run
// through the same CancelRun path as the double Esc interrupt.

// streamingToolBackend emits one bash tool call (t1) and holds the turn open
// until release or ctx cancellation, like the PR-R1 streaming test.
func streamingToolBackend(release chan struct{}, cancelled *atomic.Bool) *fakeBackend {
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{
			Type: provider.StreamEventToolCallChunk,
			Tool: provider.ToolCallDelta{ID: "t1", Name: "bash", Arguments: []byte(`{"command":"sleep 100"`)},
		})
		req.OnEvent(provider.StreamEvent{
			Type: provider.StreamEventToolCallDone,
			Tool: provider.ToolCallDelta{ID: "t1", Name: "bash", Arguments: []byte(`{"command":"sleep 100"}`)},
		})
		select {
		case <-release:
		case <-ctx.Done():
			if cancelled != nil {
				cancelled.Store(true)
			}
			return ctx.Err()
		}
		req.OnEvent(provider.StreamEvent{
			Type:   provider.StreamEventToolResult,
			Tool:   provider.ToolCallDelta{ID: "t1", Name: "bash"},
			Result: "done\n",
		})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	return backend
}

// startStreamingTool drives a shell until tool t1 runs, expands its row and
// returns the shell.
func startStreamingTool(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, backend *fakeBackend, session string) *Shell {
	t.Helper()
	sh := New(Options{App: app, SessionName: session, Backend: backend})
	startRun(t, app) // cleanup is registered with the test
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "go")
	waitForUI(t, app, "running tool row", func() bool { return sh.newestRunningTool(nil) != nil })
	uiEval(t, app, func() bool {
		e := sh.newestRunningTool(nil)
		if e != nil {
			e.Tool.Expanded = true
			sh.refreshEntry(e)
		}
		return true
	})
	return sh
}

// streamLines feeds n numbered lines to tool t1 ("out-001" .. "out-NNN").
func streamLines(sh *Shell, n int) {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "out-%03d\n", i)
	}
	sh.ToolProgress("t1", "bash", b.String())
}

func TestTailTextToLinesKeepsNewestWrappedLines(t *testing.T) {
	if got, hidden := tailTextToLines("a\nb\nc\n", 40, 10); got != "a\nb\nc" || hidden != 0 {
		t.Fatalf("short text must pass through: %q hidden=%d", got, hidden)
	}
	got, hidden := tailTextToLines("1\n2\n3\n4\n5", 40, 3)
	if got != "3\n4\n5" || hidden != 2 {
		t.Fatalf("tail = %q hidden=%d, want the last 3 lines and 2 cut", got, hidden)
	}
	// Long lines wrap first; the budget counts wrapped lines.
	got, hidden = tailTextToLines(strings.Repeat("x", 30)+"\n"+"y", 10, 2)
	if got != "xxxxxxxxxx\ny" || hidden != 2 {
		t.Fatalf("wrapped tail = %q hidden=%d, want the last wrapped line of the long row plus y", got, hidden)
	}
	if got, _ := tailTextToLines("", 40, 10); got != "" {
		t.Fatalf("empty text = %q", got)
	}
	if got, _ := tailTextToLines("a\r\nb\r\n", 40, 10); got != "a\nb" {
		t.Fatalf("CRLF text = %q, want normalized lines", got)
	}
}

// (a) follow/pause: the expanded running row keeps the newest lines; alt+p
// freezes the view while Output keeps updating; alt+p again returns to the
// live tail.
func TestRunningRowFollowsTailAndPauses(t *testing.T) {
	sim := newSim(t, 110, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	release := make(chan struct{})
	sh := startStreamingTool(t, app, sim, streamingToolBackend(release, nil), "tool-follow")

	streamLines(sh, 30)
	text := waitText(t, app, sim, "… 20 more lines")
	if !strings.Contains(text, "out-030") {
		t.Fatalf("the newest streamed line must be in view:\n%s", text)
	}
	if strings.Contains(text, "out-005") {
		t.Fatalf("the tail view must scroll the oldest lines out:\n%s", text)
	}
	// The row carries its affordance line (click targets for the same keys).
	for _, want := range []string{"⏸ pause", "⤢ full output", "✕ abort"} {
		if rowContaining(text, want) < 0 {
			t.Fatalf("the running row must show %q:\n%s", want, text)
		}
	}

	sim.InjectKey(tcell.KeyRune, 'p', tcell.ModAlt)
	waitForUI(t, app, "row paused", func() bool {
		e := sh.newestRunningTool(nil)
		return e != nil && e.Tool.Paused
	})
	text = waitText(t, app, sim, "▶ follow")
	if !strings.Contains(text, "paused") {
		t.Fatalf("a paused row must say so in its header:\n%s", text)
	}
	// The stream continues underneath; the view stays frozen.
	streamLines(sh, 40)
	waitForUI(t, app, "stream kept updating", func() bool {
		e := sh.newestRunningTool(nil)
		return e != nil && strings.Contains(e.Tool.Output, "out-040")
	})
	text = uiText(t, app, sim)
	if strings.Contains(text, "out-040") || !strings.Contains(text, "out-030") {
		t.Fatalf("a paused row must keep the frozen tail while output continues:\n%s", text)
	}

	sim.InjectKey(tcell.KeyRune, 'p', tcell.ModAlt)
	text = waitText(t, app, sim, "out-040")
	waitForUI(t, app, "row resumed", func() bool {
		e := sh.newestRunningTool(nil)
		return e != nil && !e.Tool.Paused && e.Tool.PausedOutput == ""
	})
	if !strings.Contains(text, "… 30 more lines") || strings.Contains(text, "▶ follow") {
		t.Fatalf("resuming must return to the live tail and the pause segment:\n%s", text)
	}
	close(release)
	waitForUI(t, app, "turn completes", func() bool { return !sh.running })
}

// (b) ctrl+o opens the running tool's whole streamed tail in a panel that
// follows the newest line; Esc returns to the transcript; the result replaces
// the tail once the call ends.
func TestRunningToolOutputPanelFollowsAndCloses(t *testing.T) {
	sim := newSim(t, 110, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	release := make(chan struct{})
	sh := startStreamingTool(t, app, sim, streamingToolBackend(release, nil), "tool-panel")

	streamLines(sh, 12)
	waitText(t, app, sim, "… 2 more lines") // the row keeps 10 of 12
	sim.InjectKey(tcell.KeyCtrlO, 0, 0)
	waitForUI(t, app, "panel open", func() bool { return sh.toolPanel != nil && sh.liveTopLayer() != nil })
	text := waitText(t, app, sim, "output (streaming)")
	for _, want := range []string{"out-001", "out-012", "esc close"} {
		if !strings.Contains(text, want) {
			t.Fatalf("the panel must show the whole tail (%q missing):\n%s", want, text)
		}
	}
	// Ctrl+O toggles the open panel closed and open again.
	sim.InjectKey(tcell.KeyCtrlO, 0, 0)
	waitForUI(t, app, "panel toggled closed", func() bool { return sh.toolPanel == nil })
	sim.InjectKey(tcell.KeyCtrlO, 0, 0)
	waitForUI(t, app, "panel toggled open", func() bool { return sh.toolPanel != nil && sh.toolOutputPanelIsTop() })
	// The panel follows the stream: the newest line arrives, the head scrolls out.
	streamLines(sh, 60)
	text = waitText(t, app, sim, "out-060")
	if strings.Contains(text, "out-001") {
		t.Fatalf("the panel follows the newest line, so the head must scroll out:\n%s", text)
	}
	// ...and it is the panel body that carries the stream, not the row behind it.
	body := uiEval(t, app, func() string {
		if sh.toolPanel == nil {
			return ""
		}
		return sh.toolPanel.body.Value
	})
	if !strings.Contains(body, "out-060") || !strings.Contains(body, "out-001") {
		t.Fatalf("the panel body must hold the whole streamed tail:\n%q", body)
	}
	// Esc returns to the transcript; the row survives and the composer has focus again.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "panel closed", func() bool { return sh.toolPanel == nil && sh.liveTopLayer() == nil })
	waitForUI(t, app, "focus returns to composer", func() bool { return app.Focused() == sh.composer.Node })
	if sh.newestRunningTool(nil) == nil {
		t.Fatalf("the running row must survive the panel")
	}
	// Reopened, the panel shows the result once the call ends and stops saying
	// it streams.
	sim.InjectKey(tcell.KeyCtrlO, 0, 0)
	waitForUI(t, app, "panel reopened", func() bool { return sh.toolPanel != nil })
	close(release)
	waitForUI(t, app, "turn completes", func() bool { return !sh.running })
	text = waitText(t, app, sim, "done")
	if strings.Contains(text, "output (streaming)") || strings.Contains(text, "out-060") {
		t.Fatalf("a finished tool's panel shows the result, not the stale tail:\n%s", text)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "panel closed again", func() bool { return sh.toolPanel == nil })
	// Nothing running: ctrl+o says so instead of opening a layer.
	sim.InjectKey(tcell.KeyCtrlO, 0, 0)
	waitText(t, app, sim, "No running tool")
	if sh.toolPanel != nil || sh.liveTopLayer() != nil {
		t.Fatalf("ctrl+o must not open the panel when no tool runs")
	}
}

// A pause does not outlive its call: whether the call finishes normally or the
// turn is abandoned, the row stops being paused and drops its snapshot.
func TestRunningRowPauseClearsWhenTheCallEnds(t *testing.T) {
	sim := newSim(t, 110, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	release := make(chan struct{})
	sh := startStreamingTool(t, app, sim, streamingToolBackend(release, nil), "tool-pause-finish")
	streamLines(sh, 5)
	waitText(t, app, sim, "⏸ pause") // the pause affordance needs streamed output
	sim.InjectKey(tcell.KeyRune, 'p', tcell.ModAlt)
	waitForUI(t, app, "row paused", func() bool {
		e := sh.newestRunningTool(nil)
		return e != nil && e.Tool.Paused && e.Tool.PausedOutput != ""
	})
	// Output that arrives after the pause is counted, not shown, in the actions
	// line (streamLines replaces the tail: 8 lines after a 5-line snapshot = +3).
	streamLines(sh, 8)
	waitText(t, app, sim, "+3 lines")
	if text := uiText(t, app, sim); strings.Contains(text, "out-008") {
		t.Fatalf("a paused row must not show the lines that arrived after the pause:\n%s", text)
	}
	close(release)
	waitForUI(t, app, "turn completes", func() bool { return !sh.running })
	final := uiEval(t, app, func() ToolState {
		for _, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.ID == "t1" {
				return e.Tool
			}
		}
		return ToolState{}
	})
	if final.Running || final.Paused || final.PausedOutput != "" || final.Cancelled || final.Result != "done\n" {
		t.Fatalf("a finished call drops its pause and shows the result: %+v", final)
	}
	if text := uiText(t, app, sim); strings.Contains(text, "paused") || strings.Contains(text, "+3 lines") {
		t.Fatalf("a finished row shows no pause marker:\n%s", text)
	}
}

// The "+N lines" sign must hold on the payloads the shipped producer emits.
// Every production registry wires RunCommand with a JobManager, so the TUI's
// run_command streams through the job path: a 5-line window per 300 ms poll
// plus the final window, so a 300-line command arrives as ~11 windows of at
// most 4 newlines each; counting the windows would read at most +4 however
// long the stream. The producer reports its cumulative line count next to
// every window (tool.ToolProgressLinesFunc), and the row prefers it. Captured
// from the real RunCommand on its production wiring and replayed through
// ApplyToolProgress with alt+p at the halfway window, the sign must read
// exactly the lines that arrived after the pause.
func TestPausedRowCountsLinesFromRealRunCommandPayloads(t *testing.T) {
	type emit struct {
		text  string
		lines int
	}
	var emits []emit
	ctx := context.WithValue(context.Background(), toolpkg.ToolProgressKey{}, toolpkg.ToolProgressFunc(
		func(_, _, output string) { emits = append(emits, emit{text: output}) },
	))
	ctx = context.WithValue(ctx, toolpkg.ToolProgressLinesKey{}, toolpkg.ToolProgressLinesFunc(
		func(_ string, n int) {
			// The count follows its window; a count without one still records.
			if len(emits) > 0 && emits[len(emits)-1].lines == 0 {
				emits[len(emits)-1].lines = n
				return
			}
			emits = append(emits, emit{lines: n})
		},
	))
	// Production wiring: the registry's RunCommand always carries a
	// JobManager (builtin.go via interactive_core.go); without one the tool
	// would take the cmd.Run() streaming branch the TUI never uses.
	dir := t.TempDir()
	rc := toolpkg.RunCommand{WorkingDir: dir, JobManager: toolpkg.NewCommandJobManager(dir)}
	started := time.Now()
	// The producer is this test binary re-run as the line emitter
	// (zz_line_emitter_helper_test.go) through the production shell runner:
	// 300 lines at 10 ms each, the cadence the bash `for i in $(seq ...)`
	// loop used to provide - which the PowerShell runner on Windows cannot
	// parse (parse error -> IsError before the first window). PowerShell
	// needs the call operator in front of a quoted path.
	emitCmd := fmt.Sprintf("'%s' '-test.run=^TestHelperEmitLines$' -- %d %s", os.Args[0], lineEmitterLines, lineEmitterInterval)
	if runtime.GOOS == "windows" {
		emitCmd = "& " + emitCmd
	}
	input, err := json.Marshal(map[string]any{"command": emitCmd, "timeout": 60})
	if err != nil {
		t.Fatalf("marshal run_command input: %v", err)
	}
	res, err := rc.Execute(ctx, input)
	if err != nil {
		t.Fatalf("run_command: %v", err)
	}
	if res.IsError {
		t.Fatalf("run_command failed: %s", res.Content)
	}
	// Producer contract: one window per 300 ms poll plus the final one, at
	// most 5 lines each, carrying a monotonically growing cumulative count
	// that ends at the stream's length. The expected count follows the measured
	// duration (a loaded machine stretches the 10 ms sleeps), not a fixed range.
	elapsed := time.Since(started)
	expect := int(elapsed/(300*time.Millisecond)) + 2
	if n := len(emits); n < expect-2 || n > expect+3 {
		t.Fatalf("a 300-line command at 10 ms per line (%s) must emit ~%d windows, got %d", elapsed, expect, n)
	}
	for i, e := range emits {
		if e.text == "" || e.lines <= 0 {
			t.Fatalf("window %d must carry text and count: %+v", i, e)
		}
		if n := strings.Count(e.text, "\n"); n > 4 {
			t.Fatalf("window %d carries %d newlines, want a 5-line window at most", i, n)
		}
		if i > 0 && e.lines < emits[i-1].lines {
			t.Fatalf("window %d count %d is below the previous %d", i, e.lines, emits[i-1].lines)
		}
	}
	if last := emits[len(emits)-1].lines; last != 300 {
		t.Fatalf("final cumulative count = %d, want 300", last)
	}
	// The production path ends with the job's completion window.
	if final := emits[len(emits)-1]; !strings.HasPrefix(final.text, "[completed] ") || !strings.Contains(final.text, "line-300") {
		t.Fatalf("final window = %q, want the completed-prefixed tail showing line-300", final.text)
	}

	// Replay into the row the way the coalescer delivers updates (UI thread).
	sim := newSim(t, 110, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := startStreamingTool(t, app, sim, streamingToolBackend(make(chan struct{}), nil), "tool-pause-replay")
	half := len(emits) / 2
	uiEval(t, app, func() bool {
		for i := 0; i < half; i++ {
			sh.ApplyToolProgress("t1", "bash", emits[i].text, emits[i].lines)
		}
		return true
	})
	waitText(t, app, sim, "⏸ pause") // the pause affordance needs streamed output
	sim.InjectKey(tcell.KeyRune, 'p', tcell.ModAlt)
	waitForUI(t, app, "row paused", func() bool {
		e := sh.newestRunningTool(nil)
		return e != nil && e.Tool.Paused && e.Tool.PausedLines == emits[half-1].lines
	})
	uiEval(t, app, func() bool {
		for i := half; i < len(emits); i++ {
			sh.ApplyToolProgress("t1", "bash", emits[i].text, emits[i].lines)
		}
		return true
	})
	want := 300 - emits[half-1].lines
	if want < 100 {
		t.Fatalf("the replay leaves only %d lines after the pause; want a long tail", want)
	}
	waitText(t, app, sim, fmt.Sprintf("+%d lines", want))
	e := sh.newestRunningTool(nil)
	if e.Tool.OutputLines != 300 || e.Tool.PausedLines != emits[half-1].lines {
		t.Fatalf("OutputLines=%d PausedLines=%d, want 300 and %d", e.Tool.OutputLines, e.Tool.PausedLines, emits[half-1].lines)
	}
	if got := len(e.Tool.Output); got > maxToolOutput {
		t.Fatalf("the row keeps the capped tail: %d bytes", got)
	}
	// Window-only payloads (a producer without the count) still fall back to
	// counting the window, so a plain producer's sign stays small but true.
	uiEval(t, app, func() bool {
		sh.ApplyToolProgress("t1", "bash", "[...] x\ny", 0)
		return true
	})
	if got := uiEval(t, app, func() int { return sh.newestRunningTool(nil).Tool.OutputLines }); got != 1 {
		t.Fatalf("a payload without a count is counted itself: OutputLines=%d, want 1", got)
	}
	// Resuming (▶ follow) clears the pause snapshot together with its line
	// count: a resumed row never reports lines since a pause that is gone.
	type followState struct {
		paused       bool
		pausedLines  int
		pausedOutput string
	}
	state := uiEval(t, app, func() followState {
		e := sh.newestRunningTool(nil)
		sh.setToolFollow(e, true)
		return followState{paused: e.Tool.Paused, pausedLines: e.Tool.PausedLines, pausedOutput: e.Tool.PausedOutput}
	})
	if state.paused || state.pausedLines != 0 || state.pausedOutput != "" {
		t.Fatalf("resume must clear the pause and its count: %+v", state)
	}
}

// (c) inline abort: ctrl+x and the row's abort segment cancel the run through
// CancelRun - the same path and the same end state as the double Esc
// interrupt: the row ends cancelled, never successful.
func TestRunningRowAbortCancelsLikeInterrupt(t *testing.T) {
	cases := []struct {
		name  string
		abort func(t *testing.T, sh *Shell, sim tcell.SimulationScreen, app *opentui.App)
	}{
		{"ctrl+x", func(t *testing.T, sh *Shell, sim tcell.SimulationScreen, _ *opentui.App) {
			sim.InjectKey(tcell.KeyCtrlX, 0, 0)
		}},
		{"esc esc (legacy interrupt)", func(t *testing.T, sh *Shell, sim tcell.SimulationScreen, _ *opentui.App) {
			sim.InjectKey(tcell.KeyEsc, 0, 0)
			sim.InjectKey(tcell.KeyEsc, 0, 0)
		}},
		{"click abort segment", func(t *testing.T, sh *Shell, sim tcell.SimulationScreen, app *opentui.App) {
			row := settledRowContaining(t, app, sim, "✕ abort")
			// screenText is one rune per cell and the segments carry multi-byte
			// glyphs, so the column is a rune count, not a byte offset.
			line := strings.Split(uiText(t, app, sim), "\n")[row]
			clickCell(t, sim, utf8.RuneCountInString(line[:strings.Index(line, "abort")])+2, row)
		}},
		{"ctrl+x with the output panel open", func(t *testing.T, sh *Shell, sim tcell.SimulationScreen, app *opentui.App) {
			sim.InjectKey(tcell.KeyCtrlO, 0, 0)
			waitForUI(t, app, "panel open", func() bool { return sh.toolPanel != nil && sh.toolOutputPanelIsTop() })
			sim.InjectKey(tcell.KeyCtrlX, 0, 0)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sim := newSim(t, 110, 40)
			app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
			var cancelled atomic.Bool
			sh := startStreamingTool(t, app, sim, streamingToolBackend(make(chan struct{}), &cancelled), "tool-abort")
			streamLines(sh, 5)
			waitText(t, app, sim, "⏸ pause") // the pause affordance needs streamed output
			// A paused row is abandoned too: its snapshot must not survive the cancel.
			sim.InjectKey(tcell.KeyRune, 'p', tcell.ModAlt)
			waitForUI(t, app, "row paused", func() bool {
				e := sh.newestRunningTool(nil)
				return e != nil && e.Tool.Paused
			})

			c.abort(t, sh, sim, app)
			// The flag the backend goroutine sets is the proof the context was
			// cancelled; read it only after it is set (no cross-goroutine race).
			waitForUI(t, app, "backend context cancelled through CancelRun", func() bool { return sh.cancelRequested && cancelled.Load() })
			waitForUI(t, app, "turn cancelled", func() bool { return !sh.running })
			final := uiEval(t, app, func() ToolState {
				for _, e := range sh.entries {
					if e.Kind == EntryTool && e.Tool.ID == "t1" {
						return e.Tool
					}
				}
				return ToolState{}
			})
			if final.Running || !final.Cancelled || final.IsError || final.Result != "" {
				t.Fatalf("the aborted row must end cancelled like an interrupt: %+v", final)
			}
			if final.Paused || final.PausedOutput != "" {
				t.Fatalf("the abandonment must clear the pause snapshot: %+v", final)
			}
			if final.Duration <= 0 {
				t.Fatalf("the aborted row freezes its duration: %+v", final)
			}
			if sh.toolPanel != nil {
				t.Fatalf("the output panel must not outlive the aborted run")
			}
		})
	}
	// With nothing running the key says so instead of touching anything.
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim})
	sh := New(Options{App: app, SessionName: "tool-abort-idle", Backend: &fakeBackend{}})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")
	sim.InjectKey(tcell.KeyCtrlX, 0, 0)
	waitText(t, app, sim, "No running tool to abort")
	if sh.cancelRequested || sh.running {
		t.Fatalf("ctrl+x with no running tool must not request a cancel")
	}
}

// A cancel requested from off the UI thread (relay, IM adapter) ends the turn
// through the same abandonment loop: the open panel stops saying it streams.
func TestRunningToolOutputPanelReflectsCancel(t *testing.T) {
	sim := newSim(t, 110, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := startStreamingTool(t, app, sim, streamingToolBackend(make(chan struct{}), nil), "tool-panel-cancel")
	streamLines(sh, 5)
	sim.InjectKey(tcell.KeyCtrlO, 0, 0)
	waitText(t, app, sim, "output (streaming)")
	sh.CancelRunExternal()
	waitForUI(t, app, "turn cancelled", func() bool { return !sh.running })
	text := waitText(t, app, sim, "cancelled")
	if strings.Contains(text, "output (streaming)") {
		t.Fatalf("the panel must reflect the cancelled run, not a stale stream:\n%s", text)
	}
	hint := uiEval(t, app, func() string {
		if sh.toolPanel == nil {
			return ""
		}
		return sh.toolPanel.hint.Value
	})
	if hint != sh.trUI("esc close") {
		t.Fatalf("a finished run's panel drops the follow hint: %q", hint)
	}
}

// Behind a foreign layer the running-tool keys say so instead of silently
// doing nothing; once the layer is gone they act again.
func TestRunningToolKeysRespectOpenLayers(t *testing.T) {
	sim := newSim(t, 110, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := startStreamingTool(t, app, sim, streamingToolBackend(make(chan struct{}), nil), "tool-keys-layers")
	streamLines(sh, 5)
	waitText(t, app, sim, "⏸ pause")                 // the pause affordance needs streamed output
	sim.InjectKey(tcell.KeyRune, 'p', tcell.ModCtrl) // the command palette
	waitText(t, app, sim, "Commands")
	before := uiEval(t, app, func() int { return len(sh.toastHistorySnapshot()) })
	// Each key must say so for itself: the on-screen text alone could be the
	// first toast still living (3 s), so wait for the history to grow per key.
	want := before
	for _, key := range []struct {
		name  string
		press func()
	}{
		{"ctrl+x", func() { sim.InjectKey(tcell.KeyCtrlX, 0, 0) }},
		{"ctrl+o", func() { sim.InjectKey(tcell.KeyCtrlO, 0, 0) }},
		{"alt+p", func() { sim.InjectKey(tcell.KeyRune, 'p', tcell.ModAlt) }},
	} {
		key.press()
		want++
		wantNow := want
		waitForUI(t, app, key.name+" said so", func() bool { return len(sh.toastHistorySnapshot()) >= wantNow })
	}
	waitText(t, app, sim, "Close the dialog first")
	records := uiEval(t, app, func() []toastRecord { return sh.toastHistorySnapshot() })
	if len(records) != before+3 {
		t.Fatalf("toast history = %d records, want %d (one per key)", len(records), before+3)
	}
	for _, rec := range records[:3] {
		if rec.Message != sh.trUI("Close the dialog first") {
			t.Fatalf("toast = %q, want the close-the-dialog notice", rec.Message)
		}
	}
	if sh.cancelRequested || sh.toolPanel != nil {
		t.Fatalf("the keys must not act behind the palette: cancel=%v panel=%v", sh.cancelRequested, sh.toolPanel != nil)
	}
	if e := sh.newestRunningTool(nil); e == nil || e.Tool.Paused {
		t.Fatalf("alt+p must not pause the row behind the palette: %+v", e)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Commands")
	sim.InjectKey(tcell.KeyRune, 'p', tcell.ModAlt)
	waitForUI(t, app, "alt+p pauses once the layer is gone", func() bool {
		e := sh.newestRunningTool(nil)
		return e != nil && e.Tool.Paused
	})
}

// A pending approval stacked over the output panel wins over every running-tool
// key: the keys say so and the panel stays as it was.
func TestRunningToolKeysUnderApprovalKeepThePanel(t *testing.T) {
	sim := newSim(t, 110, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := startStreamingTool(t, app, sim, streamingToolBackend(make(chan struct{}), nil), "tool-keys-approval")
	streamLines(sh, 5)
	sim.InjectKey(tcell.KeyCtrlO, 0, 0)
	waitForUI(t, app, "panel open", func() bool { return sh.toolPanel != nil && sh.toolOutputPanelIsTop() })
	uiEval(t, app, func() bool {
		sh.openApprovalDialog("apr-1", "bash", "ls", make(chan permission.Decision, 1))
		return true
	})
	waitForUI(t, app, "approval stacked over the panel", func() bool { return sh.approval != nil && !sh.toolOutputPanelIsTop() })
	want := uiEval(t, app, func() int { return len(sh.toastHistorySnapshot()) })
	for _, press := range []func(){
		func() { sim.InjectKey(tcell.KeyCtrlO, 0, 0) },
		func() { sim.InjectKey(tcell.KeyCtrlX, 0, 0) },
		func() { sim.InjectKey(tcell.KeyRune, 'p', tcell.ModAlt) },
	} {
		press()
		want++
		wantNow := want
		waitForUI(t, app, "the key said so under the approval", func() bool { return len(sh.toastHistorySnapshot()) >= wantNow })
	}
	waitText(t, app, sim, "Close the dialog first")
	if sh.toolPanel == nil || sh.cancelRequested {
		t.Fatalf("the approval must win over the keys: panel=%v cancel=%v", sh.toolPanel != nil, sh.cancelRequested)
	}
	if e := sh.newestRunningTool(nil); e == nil || e.Tool.Paused {
		t.Fatalf("alt+p must not pause the row under the approval: %+v", e)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0) // esc later: the approval goes, the panel stays
	waitForUI(t, app, "approval dismissed", func() bool { return sh.approval == nil })
	if sh.toolPanel == nil {
		t.Fatalf("the panel must survive the approval")
	}
	// The approval itself wins even when it is not the top layer: a pending
	// approval with nothing stacked over it still makes the keys say so.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "panel closed", func() bool { return sh.toolPanel == nil && sh.liveTopLayer() == nil })
	uiEval(t, app, func() bool { sh.approval = &approvalState{}; return true })
	want = uiEval(t, app, func() int { return len(sh.toastHistorySnapshot()) })
	for _, press := range []func(){
		func() { sim.InjectKey(tcell.KeyCtrlO, 0, 0) },
		func() { sim.InjectKey(tcell.KeyCtrlX, 0, 0) },
	} {
		press()
		want++
		wantNow := want
		waitForUI(t, app, "the key said so under the bare approval", func() bool { return len(sh.toastHistorySnapshot()) >= wantNow })
	}
	if sh.toolPanel != nil || sh.cancelRequested {
		t.Fatalf("a pending approval must win over the keys: panel=%v cancel=%v", sh.toolPanel != nil, sh.cancelRequested)
	}
	uiEval(t, app, func() bool { sh.approval = nil; return true })
}
