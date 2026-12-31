package tui2

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tool"
)

// Daemon parity (daemon.go daemonModeSwitcher.SetMode): a permission mode
// switch reaches the session file at once, so a switch followed by quit
// comes back in the new mode after a restart instead of the previous one -
// the TUI backend used to write the mode with the next message persist.
func newModePersistBackend(t *testing.T) (*AgentBackend, *session.JSONLStore, permission.PermissionPolicy, *session.Session) {
	t.Helper()
	st, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pol := permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.SupervisedMode)
	backend := NewAgentBackend(agent.NewAgent(nil, tool.NewRegistry(), "", 0), pol)
	ses := &session.Session{ID: "mode-persist", Vendor: "v1", Endpoint: "e1", Model: "m1", CreatedAt: time.Now(), PermissionMode: "supervised"}
	ses.Messages = []provider.Message{{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("hello")}}}
	if err := st.Save(ses); err != nil {
		t.Fatal(err)
	}
	if err := st.AppendMetaToDisk(ses); err != nil {
		t.Fatal(err)
	}
	backend.AttachSession(st, ses)
	return backend, st, pol, ses
}

func persistedPermissionMode(t *testing.T, st *session.JSONLStore, id string) string {
	t.Helper()
	fresh, err := session.NewJSONLStore(st.Dir())
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := fresh.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	return loaded.PermissionMode
}

func TestAgentBackendSetPermissionModePersistsImmediately(t *testing.T) {
	backend, st, pol, ses := newModePersistBackend(t)
	if got := persistedPermissionMode(t, st, ses.ID); got != "supervised" {
		t.Fatalf("precondition: mode on disk = %q, want supervised", got)
	}
	if _, err := backend.SetPermissionMode("bypass"); err != nil {
		t.Fatalf("SetPermissionMode: %v", err)
	}
	if pol.Mode() != permission.BypassMode {
		t.Fatalf("policy mode = %v, want bypass", pol.Mode())
	}
	if got := persistedPermissionMode(t, st, ses.ID); got != "bypass" {
		t.Fatalf("mode on disk right after SetPermissionMode = %q, want bypass without a message persist", got)
	}
	// The aliases normalise the same way and persist too.
	if _, err := backend.SetPermissionMode("auto"); err != nil {
		t.Fatalf("SetPermissionMode(auto): %v", err)
	}
	if got := persistedPermissionMode(t, st, ses.ID); got != "supervised" {
		t.Fatalf("mode on disk after auto = %q, want supervised", got)
	}
}

func TestAgentBackendCyclePermissionModePersistsImmediately(t *testing.T) {
	backend, st, _, ses := newModePersistBackend(t)
	if _, err := backend.CyclePermissionMode(); err != nil {
		t.Fatalf("CyclePermissionMode: %v", err)
	}
	if got := persistedPermissionMode(t, st, ses.ID); got != "bypass" {
		t.Fatalf("mode on disk right after CyclePermissionMode = %q, want bypass", got)
	}
}

// RecordPermissionMode is the tool-driven switch path (the host's plan-mode
// switcher): it records on the session and persists at once; a backend
// without an attached session has nothing to write and must not panic.
func TestAgentBackendRecordPermissionModePersistsImmediately(t *testing.T) {
	backend, st, _, ses := newModePersistBackend(t)
	backend.RecordPermissionMode(permission.BypassMode)
	if got := persistedPermissionMode(t, st, ses.ID); got != "bypass" {
		t.Fatalf("mode on disk right after RecordPermissionMode = %q, want bypass", got)
	}
	(*AgentBackend)(nil).RecordPermissionMode(permission.SupervisedMode)
	detached := NewAgentBackend(nil, nil)
	detached.RecordPermissionMode(permission.BypassMode)
}

// Without a persist-eligible session (never interacted) the meta write is
// skipped by the store, as for every other meta persist.
func TestAgentBackendSetPermissionModeWithoutInteractionWritesNothing(t *testing.T) {
	dir := t.TempDir()
	st, err := session.NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	pol := permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.SupervisedMode)
	backend := NewAgentBackend(agent.NewAgent(nil, tool.NewRegistry(), "", 0), pol)
	backend.AttachSession(st, &session.Session{ID: "fresh-session", Vendor: "v1", Endpoint: "e1", Model: "m1"})
	if _, err := backend.SetPermissionMode("bypass"); err != nil {
		t.Fatalf("SetPermissionMode: %v", err)
	}
	content, err := os.ReadFile(filepath.Join(dir, "fresh-session.jsonl"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if strings.Contains(string(content), "bypass") {
		t.Fatalf("a session without interaction must not be written, got %q", content)
	}
}

// AfterTurn runs the one-shot hook when the turn in flight ends - after the
// session was saved - and only then: the IM bridge restores the user's model
// there after a one-turn vision switch.
func TestAgentBackendAfterTurnRunsQueuedHooksWhenTheTurnEnds(t *testing.T) {
	p := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	ag := agent.NewAgent(p, tool.NewRegistry(), "", 5)
	pol := permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.ParsePermissionMode("bypass"))
	ag.SetPermissionPolicy(pol)
	backend := NewAgentBackend(ag, pol)
	var mu sync.Mutex
	var ran []string
	backend.AfterTurn(func() { mu.Lock(); ran = append(ran, "first"); mu.Unlock() })
	backend.AfterTurn(func() { mu.Lock(); ran = append(ran, "second"); mu.Unlock() })
	backend.AfterTurn(nil)

	done := make(chan error, 1)
	go func() { done <- backend.RunTurn(context.Background(), "hello", TurnRequest{}) }()
	select {
	case <-p.started:
	case <-time.After(5 * time.Second):
		t.Fatal("provider stream never started")
	}
	mu.Lock()
	midTurn := len(ran)
	mu.Unlock()
	if midTurn != 0 {
		t.Fatalf("hooks ran mid-turn: %q", ran)
	}
	close(p.release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunTurn: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RunTurn did not finish")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(ran) != 2 || ran[0] != "first" || ran[1] != "second" {
		t.Fatalf("hooks after the turn = %q, want first, second in order", ran)
	}
}
