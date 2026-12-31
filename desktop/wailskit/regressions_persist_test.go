// persist regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package wailskit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/topcheer/ggcode/internal/plugin"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
)

// ---- from zz_issue1181_test.go ----

func textMsg(role, text string) provider.Message {
	return provider.Message{Role: role, Content: []provider.ContentBlock{{Type: "text", Text: text}}}
}

func TestRunMessagesToPersistFirstPersistSkipsSeedUser(t *testing.T) {
	runAdded := []provider.Message{
		textMsg("user", "seed question"),
		textMsg("assistant", "partial answer"),
	}
	got := runMessagesToPersist(runAdded, 0)
	if len(got) != 1 || got[0].Role != "assistant" {
		b, _ := json.Marshal(got)
		t.Fatalf("expected only the assistant tail, got %s", b)
	}
}

func TestRunMessagesToPersistWatermarkSkipsPersistedPrefix(t *testing.T) {
	runAdded := []provider.Message{
		textMsg("user", "seed question"),
		textMsg("assistant", "partial answer"),
		textMsg("assistant", "tail produced after winner persisted"),
	}

	got := runMessagesToPersist(runAdded, 2)
	if len(got) != 1 || !strings.Contains(got[0].Content[0].Text, "tail") {
		b, _ := json.Marshal(got)
		t.Fatalf("expected only the unpersisted tail, got %s", b)
	}
}

func TestRunMessagesToPersistWatermarkCapsBeyondLen(t *testing.T) {
	runAdded := []provider.Message{{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "seed"}}}}
	got := runMessagesToPersist(runAdded, 10)
	if len(got) != 0 {
		t.Fatalf("expected no messages, got %d", len(got))
	}
}

func TestRunMessagesToPersistNoSeedUserKeepsAll(t *testing.T) {
	runAdded := []provider.Message{textMsg("assistant", "only assistant")}
	got := runMessagesToPersist(runAdded, 0)
	if len(got) != 1 {
		t.Fatalf("expected all messages kept, got %d", len(got))
	}
}

func TestFinishRunDuplicateFinisherDoesNotDoubleEmit(t *testing.T) {
	var emits int64
	b := &ChatBridge{
		finished: true,
		OnStreamEvent: func(_ string, _ json.RawMessage) {
			atomic.AddInt64(&emits, 1)
		},
	}
	b.finishRun(nil)
	if n := atomic.LoadInt64(&emits); n != 0 {
		t.Fatalf("duplicate finisher emitted %d events, want 0 (double run_done)", n)
	}
}

// ---- from zz_issue2389_test.go ----

func TestSetMCPServerEnabledDisablePathPersistWins(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, ".ggcode"), 0o755); err != nil {
		t.Fatal(err)
	}

	globalMu.Lock()
	prev := activeChatBridge

	activeChatBridge = &ChatBridge{mcpManager: plugin.NewMCPManager(nil, nil, "")}
	globalMu.Unlock()
	t.Cleanup(func() {
		globalMu.Lock()
		activeChatBridge = prev
		globalMu.Unlock()
	})

	if !SetMCPServerEnabled("ghost-server", false) {
		t.Fatal("disable path returned false with a successful persist (UI shows failed for a change that took effect)")
	}

	if !plugin.MCPDisabledIn("", "ghost-server") {
		t.Fatal("disable did not persist")
	}
}

// ---- from zz_issue2872_test.go ----

func TestSetMCPServerEnabledEnablePathPersistWins(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, ".ggcode"), 0o755); err != nil {
		t.Fatal(err)
	}

	globalMu.Lock()
	prev := activeChatBridge

	activeChatBridge = &ChatBridge{mcpManager: plugin.NewMCPManager(nil, nil, "")}
	globalMu.Unlock()
	t.Cleanup(func() {
		globalMu.Lock()
		activeChatBridge = prev
		globalMu.Unlock()
	})

	if err := plugin.SetMCPDisabledIn("", "ghost-server", true); err != nil {
		t.Fatalf("seed disabled state: %v", err)
	}

	if !SetMCPServerEnabled("ghost-server", true) {
		t.Fatal("enable path returned false with a successful persist (UI shows failed for a change that took effect)")
	}

	if plugin.MCPDisabledIn("", "ghost-server") {
		t.Fatal("enable did not persist (server still marked disabled)")
	}
}

func TestSetMCPServerEnabledEnablePathReloadIsHarmless(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, ".ggcode"), 0o755); err != nil {
		t.Fatal(err)
	}

	globalMu.Lock()
	prev := activeChatBridge
	activeChatBridge = &ChatBridge{mcpManager: plugin.NewMCPManager(nil, nil, "")}
	globalMu.Unlock()
	t.Cleanup(func() {
		globalMu.Lock()
		activeChatBridge = prev
		globalMu.Unlock()
	})

	if !SetMCPServerEnabled("phantom-server", true) {
		t.Fatal("enable of an origin-less name must report the persist result, not Reconnect's false")
	}
	if plugin.MCPDisabledIn("", "phantom-server") {
		t.Fatal("enable did not persist")
	}
}

// ---- from zz_issue4277_test.go ----

func TestRefreshPersistTargetIfOwnerRebindsWhenOwner(t *testing.T) {
	b := &ChatBridge{
		runGeneration: 7,
		activeRunGen:  7,
		runSes:        &session.Session{ID: "zz4277-owner"},
	}
	b.refreshPersistTargetIfOwner(7)
	if b.persistSession == nil || b.persistSession.ID != "zz4277-owner" {
		t.Fatalf("owner refresh must rebind persistSession to runSes, got %+v", b.persistSession)
	}
	if b.runGeneration != 7 {
		t.Fatalf("owner refresh must not bump runGeneration, got %d want 7", b.runGeneration)
	}
}

func TestRefreshPersistTargetIfOwnerSupersededRunDoesNotSteal(t *testing.T) {

	newer := &session.Session{ID: "zz4277-newer"}
	b := &ChatBridge{
		runGeneration:  9,
		activeRunGen:   9,
		runSes:         &session.Session{ID: "zz4277-legacy"},
		persistSession: newer,
	}
	b.refreshPersistTargetIfOwner(8)
	if b.persistSession != newer {
		t.Fatalf("superseded run must not steal persistSession (want newer run's binding, got %s)", b.persistSession.ID)
	}
	if b.runGeneration != 9 {
		t.Fatalf("superseded refresh must not bump runGeneration (the #4277 bug), got %d want 9", b.runGeneration)
	}
	if b.activeRunGen != 9 {
		t.Fatalf("superseded refresh must not touch activeRunGen, got %d want 9", b.activeRunGen)
	}
}
