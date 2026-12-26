package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// D4 (S4#43 S4#54): sub-agent and teammate activity is mirrored to the
// phone through the tunnel's subagent_* frames - progress verbatim, result
// bodies never, completion as one bounded redacted line.

// tunnelDenylist matches every credential key a share URL can carry; no
// subagent_* frame may carry one.
var tunnelDenylist = regexp.MustCompile(`auth_ticket=|renew_token=|kx_pub=|#token=`)

func waitPhoneFrames(t *testing.T, phone *recordingPhoneTransport, n int) []tunnel.GatewayMessage {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if len(phone.frames()) >= n {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	return phone.frames()
}

func phoneFramesOfType(msgs []tunnel.GatewayMessage, typ string) []tunnel.GatewayMessage {
	var out []tunnel.GatewayMessage
	for _, m := range msgs {
		if m.Type == typ {
			out = append(out, m)
		}
	}
	return out
}

// waitPhoneFrameType waits until the broker flushed a frame of the given type
// (text deltas are coalesced and flushed on the broker's text tick).
func waitPhoneFrameType(t *testing.T, phone *recordingPhoneTransport, typ string) []tunnel.GatewayMessage {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got := phoneFramesOfType(phone.frames(), typ); len(got) > 0 {
			return got
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("phone received no %s frame; got %v", typ, typesOf(phone.frames()))
	return nil
}

// newSubagentTunnelPhone wires the projection against a real tunnel host in
// the production topology (the host mirrors its projection broker to the
// online share broker the phone is attached to); cur returns that online
// broker, which is exactly what TunnelHost.ShareBroker hands out during a
// share.
func newSubagentTunnelPhone(t *testing.T) (*subagentTunnelProjection, *recordingPhoneTransport, *tunnel.Broker) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	host := agentruntime.NewTunnelHost()
	t.Cleanup(host.Close)
	online := tunnel.NewBroker(nil)
	t.Cleanup(online.Stop)
	phone := &recordingPhoneTransport{}
	online.SetP2PTransport(phone)
	host.AttachOnlineBroker(online)
	return wireOpenTUISubagentTunnel(nil, func() *tunnel.Broker { return online }), phone, online
}

func assertNoSubagentBodies(t *testing.T, msgs []tunnel.GatewayMessage, body string) {
	t.Helper()
	for _, m := range msgs {
		if !strings.HasPrefix(m.Type, "subagent_") {
			continue
		}
		if strings.Contains(string(m.Data), body) {
			t.Fatalf("%s frame carries a result body: %s", m.Type, m.Data)
		}
		if tunnelDenylist.MatchString(string(m.Data)) {
			t.Fatalf("%s frame carries a credential key: %s", m.Type, m.Data)
		}
	}
}

func TestSubagentTunnelProjectionMirrorsSubagentLifecycle(t *testing.T) {
	proj, phone, _ := newSubagentTunnelPhone(t)

	proj.onUpdate(&subagent.SubAgent{ID: "sa-1", Name: "researcher", Status: subagent.StatusRunning})
	proj.onUpdate(&subagent.SubAgent{ID: "sa-1", Name: "researcher", Status: subagent.StatusRunning, CurrentTool: "read_file"})
	proj.onStreamText("sa-1", "reading ")
	proj.onStreamText("sa-1", "the file")
	proj.onReasoning("sa-1", "thinking about it")
	proj.onToolCall("sa-1", "tc-1", "read_file", "Read File", `{"path":"`+strings.Repeat("x", 600)+`"}`, strings.Repeat("d", 600))
	body := strings.Repeat("RESULT-BODY ", 500)
	proj.onToolResult("sa-1", "tc-1", "read_file", "Read File", "detail", body, false)
	// The share URL sits inside the bounded window on purpose: only redaction
	// (not the 240-rune cut) can keep its ticket off the wire.
	final := "Share URL: http://127.0.0.1:8090/?auth_ticket=SECRET&kx_pub=PUB\n\nDone.\n" + strings.Repeat("line of result\n", 100)
	proj.onComplete(&subagent.SubAgent{ID: "sa-1", Name: "researcher", Status: subagent.StatusCompleted, Result: final})

	// spawn, status, tool_call, tool_result, status, complete - plus the text and
	// Text deltas are coalesced and flushed on the broker's text tick, so wait
	// for that frame before taking the full frame list.
	textFrames := waitPhoneFrameType(t, phone, tunnel.EventSubagentText)
	msgs := phone.frames()
	for _, typ := range []string{tunnel.EventSubagentSpawn, tunnel.EventSubagentStatus, tunnel.EventSubagentText, tunnel.EventSubagentReasoning, tunnel.EventSubagentToolCall, tunnel.EventSubagentToolResult, tunnel.EventSubagentComplete} {
		if len(phoneFramesOfType(msgs, typ)) == 0 {
			t.Fatalf("phone received no %s frame; got %v", typ, typesOf(msgs))
		}
	}
	var spawn tunnel.SubagentSpawnData
	if err := json.Unmarshal(phoneFramesOfType(msgs, tunnel.EventSubagentSpawn)[0].Data, &spawn); err != nil {
		t.Fatal(err)
	}
	if spawn.AgentID != "sa-1" || spawn.Name != "researcher" {
		t.Fatalf("spawn = %+v", spawn)
	}
	if len(textFrames) != 1 {
		t.Fatalf("text frames = %d, want the two coalesced chunks in one frame (%v)", len(textFrames), typesOf(msgs))
	}
	var text tunnel.SubagentTextData
	if err := json.Unmarshal(textFrames[0].Data, &text); err != nil {
		t.Fatal(err)
	}
	if text.AgentID != "sa-1" || text.Chunk != "reading the file" {
		t.Fatalf("text frame = %+v, want the verbatim progress deltas", text)
	}
	var statuses []string
	for _, m := range phoneFramesOfType(msgs, tunnel.EventSubagentStatus) {
		var sd tunnel.SubagentStatusData
		if err := json.Unmarshal(m.Data, &sd); err != nil {
			t.Fatal(err)
		}
		statuses = append(statuses, sd.Status+":"+sd.Message)
	}
	if strings.Join(statuses, ",") != "running:read_file,running:read_file done" {
		t.Fatalf("status frames = %q, want the tool change then the done line", statuses)
	}
	var call tunnel.SubagentToolCallData
	if err := json.Unmarshal(phoneFramesOfType(msgs, tunnel.EventSubagentToolCall)[0].Data, &call); err != nil {
		t.Fatal(err)
	}
	if len([]rune(call.Args)) > tunnelToolArgsMaxRunes || len([]rune(call.Detail)) > tunnelToolArgsMaxRunes || call.ToolID != "tc-1" {
		t.Fatalf("tool_call args/detail not bounded: %+v", call)
	}
	var result tunnel.SubagentToolResultData
	if err := json.Unmarshal(phoneFramesOfType(msgs, tunnel.EventSubagentToolResult)[0].Data, &result); err != nil {
		t.Fatal(err)
	}
	if result.ToolID != "tc-1" || result.Result != "" || result.Summary != "" || result.Payload != "" {
		t.Fatalf("tool_result carries a body: %+v", result)
	}
	var complete tunnel.SubagentCompleteData
	if err := json.Unmarshal(phoneFramesOfType(msgs, tunnel.EventSubagentComplete)[0].Data, &complete); err != nil {
		t.Fatal(err)
	}
	summary := []rune(complete.Summary)
	if !complete.Success || complete.Name != "researcher" || len(summary) == 0 || len(summary) > tunnelSummaryMaxRunes {
		t.Fatalf("complete = %+v, want a successful bounded summary (%d runes)", complete, len(summary))
	}
	if strings.Contains(complete.Summary, "\n") || !strings.HasPrefix(complete.Summary, "Share URL: http://127.0.0.1:8090/?<redacted> Done. line of result") {
		t.Fatalf("summary is not the redacted, whitespace-collapsed head of the result: %q", complete.Summary)
	}
	assertNoSubagentBodies(t, msgs, "RESULT-BODY")
	if strings.Contains(complete.Summary, "SECRET") {
		t.Fatalf("summary leaked the share ticket: %q", complete.Summary)
	}
}

func TestSubagentTunnelProjectionCompleteSummaryIsNeverEmpty(t *testing.T) {
	cases := []struct {
		name    string
		sa      *subagent.SubAgent
		summary string
		success bool
	}{
		{"completed without a final text", &subagent.SubAgent{ID: "sa-1", Name: "a", Status: subagent.StatusCompleted}, "finished without a final message", true},
		{"failed without an error text", &subagent.SubAgent{ID: "sa-2", Name: "b", Status: subagent.StatusFailed}, "failed", false},
		{"cancelled", &subagent.SubAgent{ID: "sa-3", Name: "c", Status: subagent.StatusCancelled}, "cancelled", false},
		{"error text wins over the fallback", &subagent.SubAgent{ID: "sa-4", Name: "d", Status: subagent.StatusFailed, Error: errors.New("boom")}, "boom", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			proj, phone, _ := newSubagentTunnelPhone(t)
			proj.onComplete(tc.sa)
			frames := waitPhoneFrameType(t, phone, tunnel.EventSubagentComplete)
			var complete tunnel.SubagentCompleteData
			if err := json.Unmarshal(frames[0].Data, &complete); err != nil {
				t.Fatal(err)
			}
			if complete.Summary != tc.summary || complete.Success != tc.success {
				t.Fatalf("complete = %+v, want summary %q success=%t (D4 decision b: never empty)", complete, tc.summary, tc.success)
			}
		})
	}
}

func TestSubagentTunnelProjectionMirrorsTeammatesWithBoundedResults(t *testing.T) {
	proj, phone, _ := newSubagentTunnelPhone(t)

	proj.onSwarmEvent(swarm.Event{Type: "teammate_spawned", TeamID: "team-1", TeammateID: "tm-1", TeammateName: "writer"})
	proj.onSwarmEvent(swarm.Event{Type: "teammate_tool_call", TeamID: "team-1", TeammateID: "tm-1", ToolID: "tc-1", CurrentTool: "bash", ToolArgs: strings.Repeat("a", 500)})
	proj.onSwarmEvent(swarm.Event{Type: "teammate_tool_result", TeamID: "team-1", TeammateID: "tm-1", ToolID: "tc-1", CurrentTool: "bash", Result: strings.Repeat("TEAM-BODY ", 300)})
	proj.onSwarmEvent(swarm.Event{Type: "teammate_text", TeamID: "team-1", TeammateID: "tm-1", Result: "working on it"})
	proj.onSwarmEvent(swarm.Event{Type: "teammate_idle", TeamID: "team-1", TeammateID: "tm-1", TeammateName: "writer", Result: "All done, see renew_token=SECRET " + strings.Repeat("x", 1000)})

	// spawn, tool_call + status, tool_result, text(done: the streamed delta),
	// complete
	msgs := waitPhoneFrames(t, phone, 6)
	for _, typ := range []string{tunnel.EventSubagentSpawn, tunnel.EventSubagentToolCall, tunnel.EventSubagentToolResult, tunnel.EventSubagentComplete} {
		if len(phoneFramesOfType(msgs, typ)) == 0 {
			t.Fatalf("phone received no %s frame; got %v", typ, typesOf(msgs))
		}
	}
	var call tunnel.SubagentToolCallData
	if err := json.Unmarshal(phoneFramesOfType(msgs, tunnel.EventSubagentToolCall)[0].Data, &call); err != nil {
		t.Fatal(err)
	}
	if len([]rune(call.Args)) > tunnelToolArgsMaxRunes {
		t.Fatalf("teammate tool_call args not bounded: %d runes", len([]rune(call.Args)))
	}
	var result tunnel.SubagentToolResultData
	if err := json.Unmarshal(phoneFramesOfType(msgs, tunnel.EventSubagentToolResult)[0].Data, &result); err != nil {
		t.Fatal(err)
	}
	if result.Result != "" || result.Summary != "" || result.Payload != "" {
		t.Fatalf("teammate tool_result carries a body: %+v", result)
	}
	var complete tunnel.SubagentCompleteData
	if err := json.Unmarshal(phoneFramesOfType(msgs, tunnel.EventSubagentComplete)[0].Data, &complete); err != nil {
		t.Fatal(err)
	}
	summary := []rune(complete.Summary)
	if !complete.Success || len(summary) == 0 || len(summary) > tunnelSummaryMaxRunes || strings.Contains(complete.Summary, "\n") {
		t.Fatalf("teammate complete = %+v (%d runes), want a bounded single-line summary", complete, len(summary))
	}
	var done tunnel.SubagentTextData
	if err := json.Unmarshal(waitPhoneFrameType(t, phone, tunnel.EventSubagentText)[0].Data, &done); err != nil {
		t.Fatal(err)
	}
	// Streamed progress passes through verbatim (the broker flushes it on the
	// idle boundary); the final result only lives in the bounded complete
	// summary.
	if done.Chunk != "working on it" {
		t.Fatalf("teammate done chunk = %+v, want the streamed delta flushed", done)
	}
	if !strings.HasPrefix(complete.Summary, "All done, see <redacted> xxx") {
		t.Fatalf("teammate summary did not redact the in-window credential: %q", complete.Summary)
	}
	assertNoSubagentBodies(t, msgs, "TEAM-BODY")
	if strings.Contains(complete.Summary, "SECRET") {
		t.Fatalf("teammate summary leaked a credential: %q", complete.Summary)
	}
}

// Without a share every hook is a no-op, and nothing is marked as seen, so
// the first update after a share starts is still announced as a spawn.
func TestSubagentTunnelProjectionWithoutShareIsSilent(t *testing.T) {
	proj, phone, online := newSubagentTunnelPhone(t)
	proj.mu.Lock()
	proj.cur = func() *tunnel.Broker { return nil }
	proj.mu.Unlock()
	proj.onUpdate(&subagent.SubAgent{ID: "sa-1", Name: "researcher", Status: subagent.StatusRunning, CurrentTool: "bash"})
	proj.onStreamText("sa-1", "text")
	proj.onReasoning("sa-1", "thinking")
	proj.onToolCall("sa-1", "tc-1", "bash", "Bash", "ls", "")
	proj.onToolResult("sa-1", "tc-1", "bash", "Bash", "", "body", false)
	proj.onComplete(&subagent.SubAgent{ID: "sa-1", Name: "researcher", Status: subagent.StatusCompleted, Result: "done"})
	proj.onSwarmEvent(swarm.Event{Type: "teammate_idle", TeammateID: "tm-1", Result: "done"})
	time.Sleep(50 * time.Millisecond)
	if got := phone.frames(); len(got) != 0 {
		t.Fatalf("frames sent without a share: %v", typesOf(got))
	}

	// A share starts: the next update is still announced as a spawn.
	proj.mu.Lock()
	proj.cur = func() *tunnel.Broker { return online }
	proj.mu.Unlock()
	proj.onUpdate(&subagent.SubAgent{ID: "sa-1", Name: "researcher", Status: subagent.StatusRunning, CurrentTool: "bash"})
	msgs := waitPhoneFrames(t, phone, 1)
	spawns := phoneFramesOfType(msgs, tunnel.EventSubagentSpawn)
	if len(spawns) != 1 || len(msgs) != 1 {
		t.Fatalf("first update after a share started = %v, want exactly one spawn", typesOf(msgs))
	}
	var spawn tunnel.SubagentSpawnData
	if err := json.Unmarshal(spawns[0].Data, &spawn); err != nil {
		t.Fatal(err)
	}
	if spawn.AgentID != "sa-1" || spawn.Name != "researcher" {
		t.Fatalf("spawn after share start = %+v", spawn)
	}
}

// The runtime wiring must install the projection and delegate every manager
// callback to it; runOpenTUI must hand the share broker getter over through
// the runtime deps. (Source-level check in the style of
// TestOpenTUIWiresToolProgressAndVerify: the callbacks are closures.)
func TestWireOpenTUIRuntimeDelegatesToSubagentTunnel(t *testing.T) {
	src, err := os.ReadFile("tui2_open.go")
	if err != nil {
		t.Fatalf("read tui2_open.go: %v", err)
	}
	text := string(src)
	if !strings.Contains(text, "deps.shareBroker = shareHost.ShareBroker") {
		t.Fatal("runOpenTUI must fill deps.shareBroker from the tunnel host")
	}
	wire := strings.Index(text, "func wireOpenTUIRuntime(")
	if wire < 0 {
		t.Fatal("wireOpenTUIRuntime not found")
	}
	for _, want := range []string{
		"subagentTunnel := wireOpenTUISubagentTunnel(nil, deps.shareBroker)",
		"subagentTunnel.setSwarmMgr(swarmMgr)",
		"subagentTunnel.onUpdate(sa)",
		"subagentTunnel.onComplete(sa)",
		"subagentTunnel.onStreamText(id, text)",
		"subagentTunnel.onReasoning(id, text)",
		"subagentTunnel.onToolCall(id, toolID, toolName, displayName, args, detail)",
		"subagentTunnel.onToolResult(id, toolID, toolName, displayName, detail, result, isError)",
		"subagentTunnel.onSwarmEvent(ev)",
	} {
		if idx := strings.Index(text, want); idx < wire {
			t.Fatalf("wireOpenTUIRuntime must contain %q", want)
		}
	}
}

func typesOf(msgs []tunnel.GatewayMessage) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.Type)
	}
	return out
}

// Decision b holds for teammates too (review survivor of #6233): a teammate
// that goes idle without a final result - or errors without a message - still
// completes with a one-line status, never an empty summary.
func TestSubagentTunnelTeammateCompleteSummaryIsNeverEmpty(t *testing.T) {
	cases := []struct {
		name    string
		ev      swarm.Event
		summary string
	}{
		{"idle without a final result", swarm.Event{Type: "teammate_idle", TeammateID: "tm-1", TeammateName: "writer"}, "finished without a final message"},
		{"idle with an error and no text", swarm.Event{Type: "teammate_idle", TeammateID: "tm-1", TeammateName: "writer", Error: errors.New("boom")}, "boom"},
		{"error without a message", swarm.Event{Type: "teammate_error", TeammateID: "tm-1", TeammateName: "writer"}, "failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			proj, phone, _ := newSubagentTunnelPhone(t)
			proj.onSwarmEvent(tc.ev)
			frames := waitPhoneFrameType(t, phone, tunnel.EventSubagentComplete)
			var complete tunnel.SubagentCompleteData
			if err := json.Unmarshal(frames[0].Data, &complete); err != nil {
				t.Fatal(err)
			}
			if complete.Summary != tc.summary {
				t.Fatalf("complete = %+v, want summary %q (never empty)", complete, tc.summary)
			}
		})
	}
}

// A finished agent's first-sight memory is dropped, so a long session does
// not grow the projection's seen map forever.
func TestSubagentTunnelForgetsFinishedAgents(t *testing.T) {
	proj, _, _ := newSubagentTunnelPhone(t)
	proj.onUpdate(&subagent.SubAgent{ID: "sa-1", Name: "researcher", Status: subagent.StatusRunning})
	proj.onUpdate(&subagent.SubAgent{ID: "sa-1", Name: "researcher", Status: subagent.StatusRunning, CurrentTool: "read_file"})
	if len(proj.seen) != 1 {
		t.Fatalf("seen = %v, want the running agent", proj.seen)
	}
	proj.onComplete(&subagent.SubAgent{ID: "sa-1", Name: "researcher", Status: subagent.StatusCompleted, Result: "done"})
	if len(proj.seen) != 0 {
		t.Fatalf("seen = %v after completion, want it forgotten", proj.seen)
	}
}

// Manager.Complete runs onComplete and then notifyUpdate for the same
// terminal agent (internal/subagent/manager.go Complete). The second call
// used to find the first-sight memory gone and announce a second spawn right
// after the complete frame; a terminal update must never spawn, while a later
// run of the same ID is still announced because nothing was recorded for it.
func TestSubagentTunnelTerminalUpdateAfterCompleteDoesNotRespawn(t *testing.T) {
	proj, phone, _ := newSubagentTunnelPhone(t)
	proj.onUpdate(&subagent.SubAgent{ID: "sa-1", Name: "researcher", Status: subagent.StatusRunning})
	proj.onComplete(&subagent.SubAgent{ID: "sa-1", Name: "researcher", Status: subagent.StatusCompleted, Result: "done"})
	// What Manager.Complete does right after onComplete: notifyUpdate(sa).
	proj.onUpdate(&subagent.SubAgent{ID: "sa-1", Name: "researcher", Status: subagent.StatusCompleted})
	// A cancelled agent first seen in its terminal state is not announced
	// either (cancelAgent -> notifyUpdate with StatusCancelled).
	proj.onUpdate(&subagent.SubAgent{ID: "sa-2", Name: "cancelled one", Status: subagent.StatusCancelled})

	waitPhoneFrameType(t, phone, tunnel.EventSubagentComplete)
	// Let the broker flush anything the terminal updates might have pushed.
	time.Sleep(150 * time.Millisecond)
	msgs := phone.frames()
	if got := len(phoneFramesOfType(msgs, tunnel.EventSubagentSpawn)); got != 1 {
		t.Fatalf("spawn frames = %d, want exactly the first-sight spawn; got %v", got, typesOf(msgs))
	}
	for _, m := range msgs {
		if strings.Contains(string(m.Data), "sa-2") {
			t.Fatalf("a cancelled-at-first-sight agent reached the phone: %s %s", m.Type, m.Data)
		}
	}

	before := len(msgs)
	proj.onUpdate(&subagent.SubAgent{ID: "sa-1", Name: "researcher", Status: subagent.StatusRunning})
	waitPhoneFrames(t, phone, before+1)
	if got := len(phoneFramesOfType(phone.frames(), tunnel.EventSubagentSpawn)); got != 2 {
		t.Fatalf("spawn frames after a re-run of the same ID = %d, want 2", got)
	}
}

// onUpdate runs from the stream batcher goroutine and onComplete from the
// runner goroutine, so both touch p.seen at the same time around a
// completion. Every access has to be under p.mu (-race pins it).
func TestSubagentTunnelConcurrentUpdatesAndCompletesAreRaceFree(t *testing.T) {
	proj, _, _ := newSubagentTunnelPhone(t)
	const agents = 24
	var wg sync.WaitGroup
	for i := 0; i < agents; i++ {
		id := fmt.Sprintf("sa-%d", i)
		wg.Add(2)
		go func() {
			defer wg.Done()
			for k := 0; k < 50; k++ {
				proj.onUpdate(&subagent.SubAgent{ID: id, Name: "worker", Status: subagent.StatusRunning, CurrentTool: fmt.Sprintf("tool-%d", k)})
			}
		}()
		go func() {
			defer wg.Done()
			for k := 0; k < 50; k++ {
				proj.onComplete(&subagent.SubAgent{ID: id, Name: "worker", Status: subagent.StatusCompleted, Result: "done"})
				proj.onUpdate(&subagent.SubAgent{ID: id, Name: "worker", Status: subagent.StatusCompleted})
			}
		}()
	}
	wg.Wait()
	proj.mu.Lock()
	defer proj.mu.Unlock()
	if len(proj.seen) > agents {
		t.Fatalf("seen holds %d entries for %d agents", len(proj.seen), agents)
	}
}
