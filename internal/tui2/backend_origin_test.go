package tui2

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tool"
)

// userTurnOrigin reads the origin recorded on the last user message of a
// provider request ("" when the field is absent).
func userTurnOrigin(t *testing.T, call recordedCall) string {
	t.Helper()
	var m struct {
		Role   string `json:"role"`
		Origin string `json:"origin"`
	}
	if err := json.Unmarshal(call.messages[len(call.messages)-1], &m); err != nil {
		t.Fatal(err)
	}
	if m.Role != "user" {
		t.Fatalf("last message role = %q, want user", m.Role)
	}
	return m.Origin
}

// contextUserTurns lists every user message stored in the agent's context as
// (text, origin), in order. The agent also injects user-role notes around a
// turn, so assertions match on text rather than position.
func contextUserTurns(backend *AgentBackend) []struct{ text, origin string } {
	var out []struct{ text, origin string }
	for _, m := range backend.ag.ContextManager().Messages() {
		if m.Role != "user" {
			continue
		}
		text := ""
		for _, b := range m.Content {
			if b.Type == "text" {
				text += b.Text
			}
		}
		out = append(out, struct{ text, origin string }{text, m.Origin})
	}
	return out
}

// countUserTurns counts the user messages whose text contains want in a
// loaded session's provider context.
func countUserTurns(msgs []provider.Message, want string) int {
	n := 0
	for _, m := range msgs {
		if m.Role != "user" {
			continue
		}
		for _, b := range m.Content {
			if b.Type == "text" && strings.Contains(b.Text, want) {
				n++
				break
			}
		}
	}
	return n
}

// The legacy TUI tags every user turn with agent.OriginHuman, and two
// mechanisms depend on it: the session store keeps repeated identical human
// prompts on reload (session.dedupeUserMsgs only collapses machine-written
// duplicates) and the agent only records session rules from the user's own
// words. tui2 used to pass no origin at all, so a reloaded session lost every
// repeated "continue" and no rule was ever recorded.
func TestShellUserTurnsCarryHumanOriginAndSurviveReload(t *testing.T) {
	rp := &recordingProvider{streams: [][]provider.StreamEvent{
		{{Type: provider.StreamEventText, Text: "SENTINEL-ONE"}, {Type: provider.StreamEventDone}},
		{{Type: provider.StreamEventText, Text: "SENTINEL-TWO"}, {Type: provider.StreamEventDone}},
		{{Type: provider.StreamEventText, Text: "SENTINEL-DIGEST"}, {Type: provider.StreamEventDone}},
	}}
	sh, app, sim := newPrefixShell(t, rp)

	turnAndWait(t, sh, sim, rp, 1, "continue", "SENTINEL-ONE")
	turnAndWait(t, sh, sim, rp, 2, "continue", "SENTINEL-TWO")
	// A machine-written idle digest (leader inbox / sub-agent wake) is not the
	// user's own words and must stay untagged.
	uiEval(t, app, func() bool { sh.startTurnAs("digest: sub-agent finished", nil, ""); return true })
	waitForUI(t, app, "digest turn reaches the provider", func() bool { return len(rp.snapshot()) >= 3 })
	waitText(t, app, sim, "SENTINEL-DIGEST")
	waitIdle(t, sh)

	calls := rp.snapshot()
	if len(calls) != 3 {
		t.Fatalf("model requests = %d, want 3", len(calls))
	}
	assertPrefixStable(t, calls)
	// Origin is internal metadata: the outbound copy never carries it, so the
	// model payload stays byte-identical either way.
	if got := userTurnOrigin(t, calls[0]); got != "" {
		t.Fatalf("provider payload carries origin %q, want none", got)
	}
	backend, ok := sh.backend.(*AgentBackend)
	if !ok {
		t.Fatalf("backend is %T, want *AgentBackend", sh.backend)
	}
	turns := contextUserTurns(backend)
	human, digests := 0, 0
	for _, turn := range turns {
		switch {
		case strings.Contains(turn.text, "continue"):
			if turn.origin != agent.OriginHuman {
				t.Fatalf("typed prompt stored with origin %q, want %q", turn.origin, agent.OriginHuman)
			}
			human++
		case strings.Contains(turn.text, "digest: sub-agent finished"):
			if turn.origin != "" {
				t.Fatalf("machine-written digest stored with origin %q, want empty", turn.origin)
			}
			digests++
		}
	}
	if human != 2 || digests != 1 {
		t.Fatalf("stored %d typed prompts and %d digests, want 2 and 1: %+v", human, digests, turns)
	}

	// Reload path: write the live context the way the persist handler does
	// and load it back through the JSONL store.
	store, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ses := session.NewSession("recording", "local", "recording")
	if err := store.Save(ses); err != nil {
		t.Fatal(err)
	}
	for _, m := range backend.ag.ContextManager().Messages() {
		// The system head is rebuilt on startup and never written to the file.
		if m.Role == "system" {
			continue
		}
		if err := store.AppendMessageToDisk(ses, m); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := store.Load(ses.ID)
	if err != nil {
		t.Fatal(err)
	}
	if n := countUserTurns(loaded.ContextMessages, "continue"); n != 2 {
		t.Fatalf("reloaded context keeps %d of the 2 identical human prompts (dedupeUserMsgs collapsed them)", n)
	}
	if n := countUserTurns(loaded.ContextMessages, "digest: sub-agent finished"); n != 1 {
		t.Fatalf("reloaded context has %d digest turns, want 1", n)
	}
}

// When the endpoint rejects native image blocks, the backend retries the turn
// text-only. The rejected image turn used to stay in the live context: its
// image was re-sent (and rejected) on every later request, and the retry left
// two user turns for one prompt.
func TestShellImageFallbackDropsRejectedTurn(t *testing.T) {
	rp := &recordingProvider{
		rejectImages: true,
		streams: [][]provider.StreamEvent{
			{{Type: provider.StreamEventText, Text: "SENTINEL-BEFORE"}, {Type: provider.StreamEventDone}},
			// index 1 is consumed by the rejected image request (no stream)
			{{Type: provider.StreamEventText, Text: "SENTINEL-UNUSED"}, {Type: provider.StreamEventDone}},
			{{Type: provider.StreamEventText, Text: "SENTINEL-RETRY"}, {Type: provider.StreamEventDone}},
			{{Type: provider.StreamEventText, Text: "SENTINEL-AFTER"}, {Type: provider.StreamEventDone}},
		},
	}
	sh, app, sim := newPrefixShell(t, rp)

	turnAndWait(t, sh, sim, rp, 1, "before the image", "SENTINEL-BEFORE")
	path := writeTestPNG(t)
	typeAndEnter(sim, "/image "+path)
	waitForUI(t, app, "image pending", func() bool { return len(sh.pendingImages) == 1 })
	typeAndEnter(sim, "describe this")
	waitForUI(t, app, "rejected image turn was retried text-only", func() bool { return len(rp.snapshot()) >= 3 })
	waitText(t, app, sim, "SENTINEL-RETRY")
	waitIdle(t, sh)
	turnAndWait(t, sh, sim, rp, 4, "after the image", "SENTINEL-AFTER")

	calls := rp.snapshot()
	if len(calls) != 4 {
		t.Fatalf("model requests = %d, want 4 (turn, rejected image turn, text retry, turn)", len(calls))
	}
	rejected := calls[1].messages[len(calls[1].messages)-1]
	if !bytes.Contains(rejected, []byte(`"type":"image"`)) {
		t.Fatalf("the rejected request should have carried the image: %s", describeMessage(rejected))
	}
	for _, idx := range []int{2, 3} {
		call := calls[idx]
		if n := countUserTurns(decodeMessages(t, call), "describe this"); n != 1 {
			t.Fatalf("request %d carries %d user turns for the retried prompt, want exactly 1", idx, n)
		}
		for _, raw := range call.messages {
			if bytes.Contains(raw, []byte(`"type":"image"`)) {
				t.Fatalf("request %d still carries the rejected image block: %s", idx, describeMessage(raw))
			}
		}
	}
	// The retry and the turn after it share the pre-image prefix and keep
	// growing append-only.
	assertPrefixStable(t, []recordedCall{calls[0], calls[2], calls[3]})
}

func decodeMessages(t *testing.T, call recordedCall) []provider.Message {
	t.Helper()
	out := make([]provider.Message, 0, len(call.messages))
	for _, raw := range call.messages {
		var m provider.Message
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

// A compaction must reach the disk as a cut point: tui2 did not wire the
// agent's checkpoint handler, and the manual /compact summary was never
// persisted, so a reloaded session came back as the whole uncompacted
// transcript (a different, much larger prefix than the live one had cached,
// and large enough to compact again on its first turn).
func TestBackendCompactRecordsCheckpointAndRestoresCompactedContext(t *testing.T) {
	store, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ses := session.NewSession("recording", "local", "recording")
	if err := store.Save(ses); err != nil {
		t.Fatal(err)
	}
	registry := tool.NewRegistry()
	if err := registry.Register(echoTool{}); err != nil {
		t.Fatal(err)
	}
	rp := &recordingProvider{chatText: "SUMMARY: the earlier turns discussed topic X."}
	for i := 0; i < 8; i++ {
		rp.streams = append(rp.streams, []provider.StreamEvent{{Type: provider.StreamEventText, Text: fmt.Sprintf("SENTINEL-%d", i)}, {Type: provider.StreamEventDone}})
	}
	// The ninth request is the compaction summary itself.
	rp.streams = append(rp.streams, []provider.StreamEvent{{Type: provider.StreamEventText, Text: "SUMMARY: the earlier turns discussed topic X."}, {Type: provider.StreamEventDone}})
	ag := agent.NewAgent(rp, registry, "You are a coding assistant.", 5)
	pol := permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.ParsePermissionMode("bypass"))
	ag.SetPermissionPolicy(pol)
	backend := NewAgentBackend(ag, pol)
	backend.AttachSession(store, ses)

	ctx := context.Background()
	for i := 0; i < 8; i++ {
		if err := backend.RunTurn(ctx, fmt.Sprintf("turn %d marker-%d", i, i), TurnRequest{Origin: humanTurnOrigin}); err != nil {
			t.Fatalf("turn %d: %v", i, err)
		}
	}
	before, after, err := backend.CompactContext(ctx)
	if err != nil {
		t.Fatalf("compact: %v", err)
	}
	if after >= before {
		t.Fatalf("compaction did not shrink the context: %d -> %d", before, after)
	}

	loaded, err := store.Load(ses.ID)
	if err != nil {
		t.Fatal(err)
	}
	msgs := loaded.ContextMessages
	if len(msgs) == 0 {
		t.Fatalf("reloaded session has no compacted context (checkpoint or summary missing on disk); transcript messages = %d", len(loaded.Messages))
	}
	if !strings.Contains(msgs[0].Content[0].Text, "Previous conversation summary") {
		t.Fatalf("reloaded context does not start with the compaction summary: %q", msgs[0].Content[0].Text)
	}
	if n := countUserTurns(msgs, "marker-0"); n != 0 {
		t.Fatalf("reloaded compacted context still carries the summarized turn 0 (%d)", n)
	}
	// The checkpoint carries the token count the live context had after the
	// compaction, so the restored session starts from the compacted baseline.
	if loaded.CheckpointTokens != after {
		t.Fatalf("reloaded checkpoint tokens = %d, want the post-compaction count %d", loaded.CheckpointTokens, after)
	}
	if loaded.CheckpointMessageCount != len(msgs) {
		t.Fatalf("reloaded checkpoint message count = %d, want %d", loaded.CheckpointMessageCount, len(msgs))
	}
}
