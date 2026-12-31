// tool regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	goimage "image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_issue5842_midtool_test.go ----

// #5842 mid-tool interruption checkpoints. injectPendingInterruptions used
// to run only at LLM iteration boundaries, so an interjection typed while a
// single long tool executed sat in the channel buffer until the batch
// finished - tens of minutes for long run_command/generate chains. These
// batteries pin the three observable guarantees of the progress-side
// checkpoint: the handler is drained while the tool still runs, a
// retraction-stop cancels the running tool and aborts the remaining batch,
// and the interjection is acknowledged on the run stream immediately.

type issue5842State struct {
	mu             sync.Mutex
	available      bool
	blocks         []provider.ContentBlock
	handlerCalls   int
	handlerMidTool int
	streamRunning  bool
}

func (s *issue5842State) setAvailable(blocks []provider.ContentBlock) {
	s.mu.Lock()
	s.available = true
	s.blocks = blocks
	s.mu.Unlock()
}

func (s *issue5842State) setStreamRunning(v bool) {
	s.mu.Lock()
	s.streamRunning = v
	s.mu.Unlock()
}

func (s *issue5842State) handler() []provider.ContentBlock {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlerCalls++
	if s.streamRunning {
		s.handlerMidTool++
	}
	if !s.available || len(s.blocks) == 0 {
		return nil
	}
	b := s.blocks
	s.blocks = nil
	return b
}

func (s *issue5842State) midToolDrains() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.handlerMidTool
}

type issue5842StreamTool struct {
	name    string
	state   *issue5842State
	selfEnd time.Duration

	mu           sync.Mutex
	execCount    int
	ctxCancelled bool
}

func (t *issue5842StreamTool) Name() string        { return t.name }
func (t *issue5842StreamTool) Description() string { return "streams progress while running" }
func (t *issue5842StreamTool) Parameters() json.RawMessage {
	return json.RawMessage(`{}`)
}

func (t *issue5842StreamTool) Execute(ctx context.Context, _ json.RawMessage) (tool.Result, error) {
	t.mu.Lock()
	t.execCount++
	t.mu.Unlock()
	if t.state != nil {
		t.state.setStreamRunning(true)
		defer t.state.setStreamRunning(false)
	}
	progress, _ := ctx.Value(tool.ToolProgressKey{}).(tool.ToolProgressFunc)
	deadline := time.After(t.selfEnd)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			t.mu.Lock()
			t.ctxCancelled = true
			t.mu.Unlock()
			return tool.Result{Content: "cancelled mid-stream", IsError: true}, nil
		case <-deadline:
			return tool.Result{Content: "stream finished"}, nil
		case <-tick.C:
			if progress != nil {
				progress("t5842", t.name, "chunk")
			}
		}
	}
}

func (t *issue5842StreamTool) wasCtxCancelled() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.ctxCancelled
}

type issue5842MarkerTool struct {
	mu       sync.Mutex
	executed int
}

func (t *issue5842MarkerTool) Name() string        { return "midtool_marker" }
func (t *issue5842MarkerTool) Description() string { return "records execution" }
func (t *issue5842MarkerTool) Parameters() json.RawMessage {
	return json.RawMessage(`{}`)
}

func (t *issue5842MarkerTool) Execute(context.Context, json.RawMessage) (tool.Result, error) {
	t.mu.Lock()
	t.executed++
	t.mu.Unlock()
	return tool.Result{Content: "marker ran"}, nil
}

func (t *issue5842MarkerTool) executions() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.executed
}

func issue5842RunDone() chan error {
	return make(chan error, 1)
}

// TestIssue5842MidToolDrain pins the core perception fix: the interruption
// handler is drained WHILE the streaming tool still executes, so the
// interjection leaves the channel-side buffer immediately instead of
// waiting for the iteration boundary after the tool finishes.
func TestIssue5842MidToolDrain(t *testing.T) {
	state := &issue5842State{}
	stream := &issue5842StreamTool{name: "midtool_stream", state: state, selfEnd: 600 * time.Millisecond}

	p := &mockProvider{chatResponses: []*provider.ChatResponse{
		{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{
			provider.ToolUseBlock("t5842-a", "midtool_stream", json.RawMessage("{}")),
		}}},
		{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{
			provider.TextBlock("done"),
		}}},
	}}
	registry := tool.NewRegistry()
	if err := registry.Register(stream); err != nil {
		t.Fatalf("register stream tool: %v", err)
	}
	a := NewAgent(p, registry, "", 6)
	a.SetInterruptionHandler(state.handler)
	a.SetToolProgressCallback(func(string, string, string) {})

	done := issue5842RunDone()
	go func() {
		done <- a.RunStream(context.Background(), "run the stream tool", func(provider.StreamEvent) {})
	}()

	time.Sleep(150 * time.Millisecond)
	state.setAvailable([]provider.ContentBlock{provider.TextBlock("switch to approach B while you work")})

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunStream failed: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("RunStream did not finish")
	}

	if state.midToolDrains() == 0 {
		t.Fatal("interruption handler was never drained while the streaming tool was still running - interjections sit in the channel buffer for the whole tool duration (#5842)")
	}

	p.mu.Lock()
	captured := p.capturedMsgs
	p.mu.Unlock()
	if len(captured) < 2 {
		t.Fatalf("expected at least 2 provider calls, got %d", len(captured))
	}
	var sawInterjection, sawPreamble bool
	for _, m := range captured[1] {
		for _, b := range m.Content {
			if b.Type == "text" && strings.Contains(b.Text, "switch to approach B while you work") {
				sawInterjection = true
			}
			if b.Type == "text" && strings.Contains(b.Text, "New user guidance arrived") {
				sawPreamble = true
			}
		}
	}
	if !sawInterjection || !sawPreamble {
		t.Fatalf("second provider call missing interjection/preamble: interjection=%v preamble=%v", sawInterjection, sawPreamble)
	}
}

// TestIssue5842RetractStopCancelsLongTool pins the retraction path: a
// mid-tool "stop" must cancel the executing tool at the next progress
// event and must stop the run; the batch's already-started sibling runs at
// most once (concurrent batch, batch_concurrency.go).
func TestIssue5842RetractStopCancelsLongTool(t *testing.T) {
	state := &issue5842State{}
	blocker := &issue5842StreamTool{name: "midtool_blocker", state: state, selfEnd: 2 * time.Second}
	marker := &issue5842MarkerTool{}

	p := &mockProvider{chatResponses: []*provider.ChatResponse{
		{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{
			provider.ToolUseBlock("t5842-b1", "midtool_blocker", json.RawMessage("{}")),
			provider.ToolUseBlock("t5842-b2", "midtool_marker", json.RawMessage("{}")),
		}}},
		{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{
			provider.TextBlock("done"),
		}}},
	}}
	registry := tool.NewRegistry()
	if err := registry.Register(blocker); err != nil {
		t.Fatalf("register blocker: %v", err)
	}
	if err := registry.Register(marker); err != nil {
		t.Fatalf("register marker: %v", err)
	}
	a := NewAgent(p, registry, "", 6)
	a.SetInterruptionHandler(state.handler)
	a.SetToolProgressCallback(func(string, string, string) {})

	done := issue5842RunDone()
	go func() {
		done <- a.RunStream(context.Background(), "run the blocker then the marker", func(provider.StreamEvent) {})
	}()

	time.Sleep(150 * time.Millisecond)
	state.setAvailable([]provider.ContentBlock{provider.TextBlock("stop")})

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("RunStream did not finish")
	}

	if !blocker.wasCtxCancelled() {
		t.Fatal("mid-tool retraction-stop did not cancel the executing tool - a 30-minute command would keep running to completion (#5842)")
	}
	// The batch runs its calls concurrently (batch_concurrency.go): the
	// marker already started with the blocker, so it may have run once -
	// never twice - and the retraction still cancels the executing tool.
	if n := marker.executions(); n > 1 {
		t.Fatalf("remaining batch tool executed %d times after mid-tool retraction-stop, want at most 1", n)
	}
}

// TestIssue5842MidToolAckEvent pins the perception feedback: a system
// stream event acknowledges the interjection while the tool still runs.
func TestIssue5842MidToolAckEvent(t *testing.T) {
	state := &issue5842State{}
	stream := &issue5842StreamTool{name: "midtool_stream", state: state, selfEnd: 600 * time.Millisecond}

	p := &mockProvider{chatResponses: []*provider.ChatResponse{
		{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{
			provider.ToolUseBlock("t5842-c", "midtool_stream", json.RawMessage("{}")),
		}}},
		{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{
			provider.TextBlock("done"),
		}}},
	}}
	registry := tool.NewRegistry()
	if err := registry.Register(stream); err != nil {
		t.Fatalf("register stream tool: %v", err)
	}
	a := NewAgent(p, registry, "", 6)
	a.SetInterruptionHandler(state.handler)
	a.SetToolProgressCallback(func(string, string, string) {})

	var evMu sync.Mutex
	var events []provider.StreamEvent
	done := issue5842RunDone()
	go func() {
		done <- a.RunStream(context.Background(), "run the stream tool", func(ev provider.StreamEvent) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		})
	}()

	time.Sleep(150 * time.Millisecond)
	state.setAvailable([]provider.ContentBlock{provider.TextBlock("note this while you work")})

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("RunStream did not finish")
	}

	evMu.Lock()
	defer evMu.Unlock()
	for _, ev := range events {
		if ev.Type == provider.StreamEventSystem && strings.Contains(ev.Text, "mid-run") {
			return
		}
	}
	t.Fatal("no mid-run acknowledgment system event was emitted while the long tool executed - the user gets zero feedback that the interjection was perceived (#5842)")
}

// TestIssue5842InterjectionLandsAfterToolResult pins the protocol-order
// invariant that makes mid-tool staging safe on every provider: the staged
// interjection message lands AFTER the tool_result message, never between
// tool_use and tool_result.
func TestIssue5842InterjectionLandsAfterToolResult(t *testing.T) {
	state := &issue5842State{}
	stream := &issue5842StreamTool{name: "midtool_stream", state: state, selfEnd: 600 * time.Millisecond}

	p := &mockProvider{chatResponses: []*provider.ChatResponse{
		{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{
			provider.ToolUseBlock("t5842-d", "midtool_stream", json.RawMessage("{}")),
		}}},
		{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{
			provider.TextBlock("done"),
		}}},
	}}
	registry := tool.NewRegistry()
	if err := registry.Register(stream); err != nil {
		t.Fatalf("register stream tool: %v", err)
	}
	a := NewAgent(p, registry, "", 6)
	a.SetInterruptionHandler(state.handler)
	a.SetToolProgressCallback(func(string, string, string) {})

	done := issue5842RunDone()
	go func() {
		done <- a.RunStream(context.Background(), "run the stream tool", func(provider.StreamEvent) {})
	}()

	time.Sleep(150 * time.Millisecond)
	state.setAvailable([]provider.ContentBlock{provider.TextBlock("land after the result please")})

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunStream failed: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("RunStream did not finish")
	}

	p.mu.Lock()
	captured := p.capturedMsgs
	p.mu.Unlock()
	if len(captured) < 2 {
		t.Fatalf("expected at least 2 provider calls, got %d", len(captured))
	}
	toolResultIdx, interjectionIdx := -1, -1
	for i, m := range captured[1] {
		for _, b := range m.Content {
			if b.Type == "tool_result" && b.ToolID == "t5842-d" && toolResultIdx < 0 {
				toolResultIdx = i
			}
			if b.Type == "text" && strings.Contains(b.Text, "land after the result please") && interjectionIdx < 0 {
				interjectionIdx = i
			}
		}
	}
	if toolResultIdx < 0 || interjectionIdx < 0 {
		t.Fatalf("tool_result idx=%d interjection idx=%d (message missing)", toolResultIdx, interjectionIdx)
	}
	if interjectionIdx < toolResultIdx {
		t.Fatalf("interjection (msg %d) landed BEFORE the tool_result message (msg %d) - violates the tool_use/tool_result adjacency contract on strict providers", interjectionIdx, toolResultIdx)
	}
}

// ---- from zz_model_image_fit_test.go ----

// Every tool-result image passes the chat_tool_loop choke point fitted -
// plugin gRPC results included, since they arrive as plain Result.Images.
func TestToolResultImagesAreFittedForModel(t *testing.T) {
	img := goimage.NewRGBA(goimage.Rect(0, 0, 1600, 400))
	for x := 0; x < 1600; x++ {
		for y := 0; y < 400; y++ {
			img.Set(x, y, color.RGBA{uint8(x % 256), 50, 160, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	registry := tool.NewRegistry()
	if err := registry.Register(mockTool{name: "shot", result: tool.Result{Content: "ok", Images: []tool.ResultImage{{MIME: "image/png", Base64: base64.StdEncoding.EncodeToString(buf.Bytes())}}}}); err != nil {
		t.Fatal(err)
	}
	mp := &mockProvider{chatResponses: []*provider.ChatResponse{
		{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.ToolUseBlock("c1", "shot", []byte(`{}`))}}},
		{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("done")}}},
	}}
	a := NewAgent(mp, registry, "", 2)
	a.SetSupportsVision(true)
	if err := a.RunStream(context.Background(), "hi", func(provider.StreamEvent) {}); err != nil {
		t.Fatal(err)
	}
	var fitted *provider.ContentImage
	for _, msgs := range mp.capturedMsgs {
		for _, m := range msgs {
			for _, b := range m.Content {
				if b.Type == "tool_result" && len(b.Images) > 0 {
					fitted = &b.Images[0]
				}
			}
		}
	}
	if fitted == nil {
		t.Fatal("no tool-result image reached the provider (vision off?)")
	}
	if fitted.MIME != "image/jpeg" {
		t.Fatalf("tool-result image MIME = %q, want image/jpeg", fitted.MIME)
	}
	data, err := base64.StdEncoding.DecodeString(fitted.Base64)
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := goimage.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "jpeg" || cfg.Width != 800 || cfg.Height != 200 {
		t.Fatalf("encoded body = %v %s %dx%d, want jpeg 800x200", err, format, cfg.Width, cfg.Height)
	}
}

// A NoFit result image (a 1:1 observation shot whose coordinates the result
// text relies on) crosses the choke point exactly as produced. Dropping the
// exemption turns this red: the image would arrive as JPEG 800x200.
func TestToolResultNoFitImagePassesTheChokePointUntouched(t *testing.T) {
	img := goimage.NewRGBA(goimage.Rect(0, 0, 1600, 400))
	for x := 0; x < 1600; x++ {
		for y := 0; y < 400; y++ {
			img.Set(x, y, color.RGBA{10, uint8(x % 256), 90, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	original := base64.StdEncoding.EncodeToString(buf.Bytes())
	registry := tool.NewRegistry()
	if err := registry.Register(mockTool{name: "observe", result: tool.Result{Content: "1.00x", Images: []tool.ResultImage{{MIME: "image/png", Base64: original, Width: 1600, Height: 400, NoFit: true}}}}); err != nil {
		t.Fatal(err)
	}
	mp := &mockProvider{chatResponses: []*provider.ChatResponse{
		{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.ToolUseBlock("c1", "observe", []byte(`{}`))}}},
		{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("done")}}},
	}}
	a := NewAgent(mp, registry, "", 2)
	a.SetSupportsVision(true)
	if err := a.RunStream(context.Background(), "hi", func(provider.StreamEvent) {}); err != nil {
		t.Fatal(err)
	}
	for _, imgs := range lastCallToolResultImages(t, mp) {
		if len(imgs) != 1 || imgs[0].MIME != "image/png" || imgs[0].Base64 != original {
			t.Fatalf("NoFit image was changed at the choke point: %+v (want one image/png block of %d bytes of base64)", imgs, len(original))
		}
	}
}

// ---- from zz_r1d_progress_lines_test.go ----

// withToolProgress installs the text window callback and, only when the
// consumer wants it, the cumulative line-count callback - both pinned to the
// call's id - and leaves a context that already carries a source alone.
func TestWithToolProgressInstallsLinesCallbackPinnedToCall(t *testing.T) {
	a := &Agent{}
	var texts []string
	a.onToolProgress = func(id, _, out string) { texts = append(texts, id+":"+out) }

	ctx := a.withToolProgress(context.Background(), "call-1")
	if ctx.Value(tool.ToolProgressKey{}) == nil {
		t.Fatal("the text callback must be installed")
	}
	if ctx.Value(tool.ToolProgressLinesKey{}) != nil {
		t.Fatal("no line-count consumer: no line-count key")
	}

	var gotLines []string
	var gotCounts []int
	a.onToolProgressLines = func(id string, n int) {
		gotLines = append(gotLines, id)
		gotCounts = append(gotCounts, n)
	}
	ctx = a.withToolProgress(context.Background(), "call-1")
	lines, _ := ctx.Value(tool.ToolProgressLinesKey{}).(tool.ToolProgressLinesFunc)
	if lines == nil {
		t.Fatal("the line-count callback must be installed when set")
	}
	lines("", 42)
	text, _ := ctx.Value(tool.ToolProgressKey{}).(tool.ToolProgressFunc)
	// midToolInterruptCheckpoint on a zero agent is a no-op; only the id pin matters here.
	text("", "run_command", "[...] x")
	if len(gotLines) != 1 || gotLines[0] != "call-1" || gotCounts[0] != 42 {
		t.Fatalf("line count must carry the call id: %v %v", gotLines, gotCounts)
	}
	if len(texts) != 1 || texts[0] != "call-1:[...] x" {
		t.Fatalf("text window must carry the call id: %v", texts)
	}

	// A context that already carries a source keeps it (the first installer wins).
	nested := a.withToolProgress(ctx, "call-2")
	nestedLines, _ := nested.Value(tool.ToolProgressLinesKey{}).(tool.ToolProgressLinesFunc)
	nestedLines("", 7)
	if gotLines[len(gotLines)-1] != "call-1" {
		t.Fatalf("an existing source must be left alone, got id %q", gotLines[len(gotLines)-1])
	}

	// No text consumer at all: nothing installed.
	a.onToolProgress = nil
	if fresh := a.withToolProgress(context.Background(), "call-3"); fresh.Value(tool.ToolProgressKey{}) != nil || fresh.Value(tool.ToolProgressLinesKey{}) != nil {
		t.Fatal("without a text consumer nothing is installed")
	}
}

// ---- from zz_reverify_escalation_test.go ----

func TestReverifyEscalationAgedMutationFires(t *testing.T) {
	s := newReverifyState()

	s.recordToolResult("grep", `{"pattern":"foo"}`, "No matches found for pattern foo", false, 1)

	s.recordToolResult("edit_file", `{"path":"a.go"}`, "ok", false, 2)

	msg := s.checkStaleTrap("The fix is complete, everything works now.", 8)
	if msg == "" {
		t.Fatal("expected escalation for aged negative + mutation + success claim, got none")
	}
	for _, want := range []string{"[stale-observation-reverify]", "grep", "Re-run"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("message missing %q: %s", want, msg)
		}
	}
	if s.warnings != 1 {
		t.Fatalf("warnings = %d, want 1", s.warnings)
	}

	if again := s.checkStaleTrap("all tests pass", 9); again != "" {
		t.Fatalf("consumed observation re-fired: %s", again)
	}
}

func TestReverifyEscalationFreshObservationNoFire(t *testing.T) {
	s := newReverifyState()
	s.recordToolResult("grep", `{"pattern":"foo"}`, "no matches", false, 5)
	if msg := s.checkStaleTrap("done, everything works", 6); msg != "" {
		t.Fatalf("fresh observation (age 1) must not fire, got: %s", msg)
	}
}

func TestReverifyEscalationNoMutationNoFire(t *testing.T) {
	s := newReverifyState()
	s.recordToolResult("grep", `{"pattern":"foo"}`, "no matches", false, 1)

	s.recordToolResult("read_file", `{"path":"x.go"}`, "contents...", false, 3)
	if msg := s.checkStaleTrap("the task is finished", 9); msg != "" {
		t.Fatalf("aged but un-mutated observation must not fire, got: %s", msg)
	}
}

func TestReverifyEscalationErrorAcknowledgedNoFire(t *testing.T) {
	s := newReverifyState()
	s.recordToolResult("grep", `{"pattern":"foo"}`, "no matches", false, 1)
	s.recordToolResult("edit_file", `{"path":"a.go"}`, "ok", false, 2)
	msg := s.checkStaleTrap("The earlier search returned nothing, but the build still failed; investigating the error.", 8)
	if msg != "" {
		t.Fatalf("error-acknowledging text must not fire, got: %s", msg)
	}
}

func TestReverifyEscalationSupersededByNewerEvidence(t *testing.T) {
	s := newReverifyState()
	s.recordToolResult("grep", `{"pattern":"foo"}`, "no matches", false, 1)
	s.recordToolResult("edit_file", `{"path":"a.go"}`, "ok", false, 2)

	s.recordToolResult("grep", `{"pattern":"foo"}`, "a.go:3: foo found here", false, 4)
	if msg := s.checkStaleTrap("found the reference, everything is fixed", 8); msg != "" {
		t.Fatalf("superseded observation must not fire, got: %s", msg)
	}
}

func TestReverifyEscalationDifferentQueryDoesNotSupersede(t *testing.T) {
	s := newReverifyState()

	s.recordToolResult("grep", `{"pattern":"TODO"}`, "no matches found", false, 1)

	s.recordToolResult("edit_file", `{"path":"a.go"}`, "ok", false, 3)

	s.recordToolResult("grep", `{"pattern":"func main"}`, "a.go:10: func main() {", false, 5)

	msg := s.checkStaleTrap("All TODOs are cleaned up, everything is done now.", 8)
	if msg == "" {
		t.Fatal("different-query success must not supersede the TODO observation; expected escalation, got none")
	}
	if !strings.Contains(msg, "TODO") {
		t.Fatalf("escalation should reference the surviving TODO observation: %s", msg)
	}

	s2 := newReverifyState()
	s2.recordToolResult("tool_x", `{"q":"first"}`, "empty", false, 1)
	s2.recordToolResult("edit_file", `{"path":"a.go"}`, "ok", false, 2)
	s2.recordToolResult("tool_x", "", "real content now", false, 4)
	if m := s2.checkStaleTrap("done, everything works", 8); m != "" {
		t.Fatalf("empty-args success should retain old broad-supersede fallback, got: %s", m)
	}
}

func TestReverifyEscalationNonPositiveTextNoFire(t *testing.T) {
	s := newReverifyState()
	s.recordToolResult("search_files", `{"pattern":"foo"}`, "No results", false, 1)
	s.recordToolResult("write_file", `{"path":"b.go"}`, "ok", false, 2)
	if msg := s.checkStaleTrap("Next I will inspect the parser.", 8); msg != "" {
		t.Fatalf("non-claim text must not fire, got: %s", msg)
	}
}

func TestReverifyEscalationWarningCap(t *testing.T) {
	s := newReverifyState()

	s.recordToolResult("grep", `{"pattern":"a"}`, "no matches", false, 1)
	s.recordToolResult("glob", `{"pattern":"b"}`, "no files found", false, 2)
	s.recordToolResult("search_files", `{"pattern":"c"}`, "no results", false, 3)
	s.recordToolResult("edit_file", `{"path":"a.go"}`, "ok", false, 4)
	if m1 := s.checkStaleTrap("done, everything works", 10); m1 == "" {
		t.Fatal("first escalation expected")
	}
	if m2 := s.checkStaleTrap("all set, the issue is fixed", 11); m2 == "" {
		t.Fatal("second escalation expected")
	}
	if m3 := s.checkStaleTrap("complete, problem resolved", 12); m3 != "" {
		t.Fatalf("warning cap (2) exceeded: %s", m3)
	}
}

func TestReverifyEscalationToolErrorNotObserved(t *testing.T) {
	s := newReverifyState()

	s.recordToolResult("grep", `{"pattern":"foo"}`, "command failed: exit 1", true, 1)
	s.recordToolResult("edit_file", `{"path":"a.go"}`, "ok", false, 2)
	if msg := s.checkStaleTrap("everything is fixed", 8); msg != "" {
		t.Fatalf("tool error must not be recorded as negative observation, got: %s", msg)
	}
}

func TestReverifySummarizeArgsAndFirstLine(t *testing.T) {
	if got := reverifySummarizeArgs(""); got != "" {
		t.Fatalf("empty args summary = %q, want empty", got)
	}
	long := strings.Repeat("x", 120)
	if got := reverifySummarizeArgs(long); len(got) != 83 || !strings.HasSuffix(got, "...") {
		t.Fatalf("long args summary not truncated: %q", got)
	}
	if got := reverifyFirstLine("\n\n  line one  \nline two"); got != "line one" {
		t.Fatalf("firstLine = %q, want %q", got, "line one")
	}
}

// ---- from zz_tool_dedup_crash_test.go ----

func withCrashSidecarDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	old := journalDirFunc
	journalDirFunc = func() string { return dir }
	t.Cleanup(func() { journalDirFunc = old })
	return dir
}

func writeSidecar(t *testing.T, sessionID string, calls []crashMutatingCall) {
	t.Helper()
	var b strings.Builder
	for _, c := range calls {
		line, _ := json.Marshal(c)
		b.Write(line)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(crashSidecarPath(sessionID), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCrashDedupSuppressesReplayedCall(t *testing.T) {
	withCrashSidecarDir(t)
	sid := "crash-supp"
	writeSidecar(t, sid, []crashMutatingCall{
		{Name: "im", Args: `{"adapter":"dd","message":"deploy done"}`, At: time.Now().Add(-2 * time.Minute)},
	})
	g := newCrashReplayGuard()
	if n := SeedCrashDedup(&Agent{sessionID: sid, crashGuard: g}, sid); n != 1 {
		t.Fatalf("seeded = %d, want 1", n)
	}
	res := g.suppressCrashReplay("im", `{"adapter":"dd","message":"deploy done"}`)
	if res == nil {
		t.Fatal("replayed call not suppressed")
	}
	if res.IsError {
		t.Fatal("suppression must be advisory, not error")
	}
	if !strings.Contains(res.Content, "[crash-window dedup]") {
		t.Fatalf("advisory prefix missing: %q", res.Content)
	}
	if !strings.Contains(res.Content, `"im"`) {
		t.Fatalf("advisory should name the tool: %q", res.Content)
	}
}

func TestCrashDedupWindowExpiry(t *testing.T) {
	withCrashSidecarDir(t)
	sid := "crash-old"
	writeSidecar(t, sid, []crashMutatingCall{
		{Name: "im", Args: `{"m":"x"}`, At: time.Now().Add(-31 * time.Minute)},
	})
	g := newCrashReplayGuard()
	if n := SeedCrashDedup(&Agent{sessionID: sid, crashGuard: g}, sid); n != 0 {
		t.Fatalf("seeded = %d, want 0 (outside window)", n)
	}
	if res := g.suppressCrashReplay("im", `{"m":"x"}`); res != nil {
		t.Fatalf("expired entry suppressed: %v", res)
	}
}

func TestCrashDedupTornTailTolerated(t *testing.T) {
	withCrashSidecarDir(t)
	sid := "crash-torn"
	good, _ := json.Marshal(crashMutatingCall{Name: "im", Args: `{"m":"y"}`, At: time.Now().Add(-time.Minute)})
	torn := `{"n":"im","a":"{broken`
	if err := os.WriteFile(crashSidecarPath(sid), append(append(good, '\n'), []byte(torn)...), 0o644); err != nil {
		t.Fatal(err)
	}
	g := newCrashReplayGuard()
	if n := SeedCrashDedup(&Agent{sessionID: sid, crashGuard: g}, sid); n != 1 {
		t.Fatalf("seeded = %d, want 1 intact line", n)
	}
}

func TestCrashDedupSeedOneShot(t *testing.T) {
	withCrashSidecarDir(t)
	sid := "crash-once"
	writeSidecar(t, sid, []crashMutatingCall{
		{Name: "im", Args: `{"m":"z"}`, At: time.Now().Add(-time.Minute)},
	})
	g := newCrashReplayGuard()
	SeedCrashDedup(&Agent{sessionID: sid, crashGuard: g}, sid)
	if _, err := os.Stat(crashSidecarPath(sid)); !os.IsNotExist(err) {
		t.Fatal("sidecar not consumed after seed")
	}
	if n := SeedCrashDedup(&Agent{sessionID: sid, crashGuard: g}, sid); n != 0 {
		t.Fatalf("second seed = %d, want 0", n)
	}
}

func TestCrashSidecarClearedOnJournalLifecycle(t *testing.T) {
	withCrashSidecarDir(t)
	sid := "crash-lifecycle"
	if err := os.WriteFile(crashSidecarPath(sid), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	MarkCompleted(sid, true, 1, 0)
	if _, err := os.Stat(crashSidecarPath(sid)); !os.IsNotExist(err) {
		t.Fatal("MarkCompleted did not clear sidecar")
	}
	os.WriteFile(crashSidecarPath(sid), []byte("{}\n"), 0o644)
	MarkRunning(sid, "fresh run", os.Getpid())
	if _, err := os.Stat(crashSidecarPath(sid)); !os.IsNotExist(err) {
		t.Fatal("MarkRunning did not clear stale sidecar")
	}
}

func TestAppendCrashSidecarGating(t *testing.T) {
	withCrashSidecarDir(t)
	sid := "crash-append"
	t.Setenv("GGCODE_TOOL_DEDUP", "")
	a := &Agent{sessionID: sid, crashGuard: newCrashReplayGuard()}
	a.appendCrashSidecar("read_file", `{}`)
	a.appendCrashSidecar("im", `{"m":"1"}`)
	data, err := os.ReadFile(crashSidecarPath(sid))
	if err != nil {
		t.Fatal("sidecar not created for mutating call")
	}
	if !strings.Contains(string(data), `"im"`) {
		t.Fatalf("mutating call missing from sidecar: %s", data)
	}
	if strings.Contains(string(data), "read_file") {
		t.Fatal("non-mutating tool leaked into sidecar")
	}
}

// A read-only shell poll is not a side effect: it is neither recorded to the
// sidecar nor refused after a crash restore (the removed 60 s ledger replayed
// its stale output instead of re-running it).
func TestCrashReplayGuard_IgnoresReadOnlyShellPoll(t *testing.T) {
	withCrashSidecarDir(t)
	sid := "crash-readonly-poll"
	t.Setenv("GGCODE_TOOL_DEDUP", "")
	a := &Agent{sessionID: sid, crashGuard: newCrashReplayGuard()}
	a.appendCrashSidecar("run_command", `{"command":"cat build.log"}`)
	if _, err := os.Stat(crashSidecarPath(sid)); !os.IsNotExist(err) {
		t.Fatal("read-only shell poll must not be recorded to the sidecar")
	}
	writeSidecar(t, sid, []crashMutatingCall{
		{Name: "run_command", Args: `{"command":"cat build.log"}`, At: time.Now().Add(-time.Minute)},
		{Name: "run_command", Args: `{"command":"sed -i s/a/b/ x.go"}`, At: time.Now().Add(-time.Minute)},
	})
	if n := SeedCrashDedup(&Agent{sessionID: sid, crashGuard: a.crashGuard}, sid); n != 2 {
		t.Fatalf("seeded = %d, want 2 (filtering happens at suppression time)", n)
	}
	if res := a.crashGuard.suppressCrashReplay("run_command", `{"command":"cat build.log"}`); res != nil {
		t.Fatalf("read-only poll must re-run after a crash restore, got: %q", res.Content)
	}
	if res := a.crashGuard.suppressCrashReplay("run_command", `{"command":"sed -i s/a/b/ x.go"}`); res == nil {
		t.Fatal("a workspace-rewriting command replayed after a crash must be refused")
	}
}

// Identical mutating calls inside one live run are never suppressed any more:
// the second one runs (the user asked for the dedup ledger to be gone).
func TestCrashReplayGuard_NoLiveSuppression(t *testing.T) {
	g := newCrashReplayGuard()
	if res := g.suppressCrashReplay("git_commit", `{"message":"x"}`); res != nil {
		t.Fatalf("without a seeded crash window nothing may be suppressed, got: %q", res.Content)
	}
}
