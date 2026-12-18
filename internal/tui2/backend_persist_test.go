package tui2

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tool"
)

// blockingProvider starts a stream and then waits until the test releases it,
// so the turn is still running while the test inspects the session file. This
// reproduces a restart in the middle of a turn.
type blockingProvider struct {
	started chan struct{}
	release chan struct{}
}

func (p *blockingProvider) Name() string { return "blocking" }

func (p *blockingProvider) Chat(ctx context.Context, messages []provider.Message, tools []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{Message: provider.Message{
		Role:    "assistant",
		Content: []provider.ContentBlock{provider.TextBlock("done")},
	}}, nil
}

func (p *blockingProvider) ChatStream(ctx context.Context, messages []provider.Message, tools []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	ch := make(chan provider.StreamEvent, 2)
	go func() {
		close(p.started)
		<-p.release
		ch <- provider.StreamEvent{Type: provider.StreamEventText, Text: "done"}
		ch <- provider.StreamEvent{Type: provider.StreamEventDone}
		close(ch)
	}()
	return ch, nil
}

func (p *blockingProvider) CountTokens(ctx context.Context, messages []provider.Message) (int, error) {
	return 0, nil
}

func persistedMessageTexts(t *testing.T, st *session.JSONLStore, id string) []string {
	t.Helper()
	loaded, err := st.Load(id)
	if err != nil {
		t.Fatalf("Load %s: %v", id, err)
	}
	var out []string
	for _, msg := range loaded.Messages {
		var texts []string
		for _, block := range msg.Content {
			if block.Type == "text" {
				texts = append(texts, block.Text)
			}
		}
		out = append(out, msg.Role+":"+strings.Join(texts, " "))
	}
	return out
}

// A restart in the middle of a turn used to lose every message the turn had
// produced: tui2 only snapshotted the session after RunStream returned, while
// the legacy TUI persists each message as the agent adds it. The user message
// must already be on disk while the model is still streaming.
func TestAgentBackendPersistsUserMessageBeforeTurnCompletes(t *testing.T) {
	st, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	ag := agent.NewAgent(p, tool.NewRegistry(), "", 5)
	pol := permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.ParsePermissionMode("bypass"))
	ag.SetPermissionPolicy(pol)
	backend := NewAgentBackend(ag, pol)
	ses := &session.Session{
		ID:        "tui2-persist-midturn",
		Title:     "Mid-turn",
		Workspace: "/tmp",
		Vendor:    "zai",
		Endpoint:  "default",
		Model:     "glm",
		CreatedAt: time.Now(),
	}
	backend.AttachSession(st, ses)

	done := make(chan error, 1)
	go func() { done <- backend.RunTurn(context.Background(), "hello", TurnRequest{}) }()

	select {
	case <-p.started:
	case <-time.After(5 * time.Second):
		t.Fatal("provider stream never started")
	}

	got := persistedMessageTexts(t, st, ses.ID)
	foundPrompt := false
	for _, msg := range got {
		if msg == "user:hello" {
			foundPrompt = true
		}
	}
	if !foundPrompt {
		t.Fatalf("messages on disk while turn is running = %q, want the user prompt already persisted", got)
	}
	backend.mu.Lock()
	inMemory := len(ses.Messages)
	backend.mu.Unlock()
	if inMemory == 0 {
		t.Fatal("in-memory session transcript stayed empty while the turn was running; index message count would be zero")
	}

	close(p.release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunTurn: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RunTurn did not finish after release")
	}

	got = persistedMessageTexts(t, st, ses.ID)
	prompts, replies := 0, 0
	for _, msg := range got {
		switch msg {
		case "user:hello":
			prompts++
		case "assistant:done":
			replies++
		}
	}
	if prompts != 1 || replies != 1 {
		t.Fatalf("messages on disk after turn = %q, want one user prompt and one assistant reply (prompts=%d replies=%d)", got, prompts, replies)
	}
}

// After compaction the live context is shorter than the stored transcript.
// AttachSession seeds the persisted offset from the full transcript, so the
// old batch path saw offset > len(context) and returned without appending the
// new turn. Per-message persistence writes the new message regardless.
func TestAgentBackendPersistsMessagesAfterCompactionShrink(t *testing.T) {
	st, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	summary := provider.Message{Role: "system", Content: []provider.ContentBlock{provider.TextBlock("summary")}}
	old := []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("old one")}},
		{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("old reply")}},
		{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("old two")}},
	}
	ses := &session.Session{
		ID:              "tui2-persist-compacted",
		Title:           "Compacted",
		Workspace:       "/tmp",
		CreatedAt:       time.Now(),
		Messages:        append([]provider.Message(nil), old...),
		ContextMessages: []provider.Message{summary},
	}
	if err := st.AppendMessagesBatchToDisk(ses, ses.Messages); err != nil {
		t.Fatal(err)
	}

	ag := agent.NewAgent(&blockingProvider{}, tool.NewRegistry(), "", 5)
	ag.AddMessage(summary)
	backend := NewAgentBackend(ag, nil)
	backend.AttachSession(st, ses)

	newMsg := provider.Message{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("new turn")}}
	ag.AddMessage(newMsg)
	backend.SyncSession()

	got := persistedMessageTexts(t, st, ses.ID)
	if len(got) != len(old)+1 || got[len(got)-1] != "user:new turn" {
		t.Fatalf("messages on disk after compaction = %q, want the old transcript plus the new turn", got)
	}
}

// Switching sessions replays the stored history through AddMessage. That
// replay must not be persisted into the previously attached session's file.
func TestAgentBackendDetachStopsPersistDuringRestore(t *testing.T) {
	st, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ag := agent.NewAgent(&blockingProvider{}, tool.NewRegistry(), "", 5)
	backend := NewAgentBackend(ag, nil)

	oldSes := &session.Session{ID: "tui2-persist-old", Title: "Old", Workspace: "/tmp", CreatedAt: time.Now()}
	backend.AttachSession(st, oldSes)
	ag.AddMessage(provider.Message{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("old message")}})
	if got := persistedMessageTexts(t, st, oldSes.ID); len(got) != 1 || got[0] != "user:old message" {
		t.Fatalf("old session messages = %q", got)
	}

	backend.DetachSession()
	if backend.Session() != nil {
		t.Fatal("DetachSession left a session attached")
	}
	// RestoreSessionIntoAgent replays messages through this same path.
	ag.AddMessage(provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("restored reply")}})
	if got := persistedMessageTexts(t, st, oldSes.ID); len(got) != 1 {
		t.Fatalf("restore replay wrote into the old session: %q", got)
	}

	newSes := &session.Session{ID: "tui2-persist-new", Title: "New", Workspace: "/tmp", CreatedAt: time.Now()}
	backend.AttachSession(st, newSes)
	ag.AddMessage(provider.Message{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("new message")}})
	if got := persistedMessageTexts(t, st, newSes.ID); len(got) != 1 || got[0] != "user:new message" {
		t.Fatalf("new session messages = %q", got)
	}
	if got := persistedMessageTexts(t, st, oldSes.ID); len(got) != 1 {
		t.Fatalf("old session changed after switching: %q", got)
	}
}
