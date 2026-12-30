// snapshot regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/subagent"
)

// ---- from zz_5589_liveness_test.go ----

// Pins issue #5589 (stuck-vs-progressing): a registered agent's live snapshot
// must carry a non-zero LastActivity after activity updates reach snapshot().
func TestLivenessManagerSnapshotLastActivity(t *testing.T) {
	mgr := subagent.NewManager(config.SubAgentConfig{})
	id := mgr.Spawn("liveness", "check liveness", "check liveness", nil, context.Background())
	if id == "" {
		t.Fatal("Spawn returned empty id")
	}
	mgr.UpdateActivity(id, "tool", "read_file", "{}")
	snap, ok := mgr.Snapshot(id)
	if !ok {
		t.Fatalf("Snapshot(%q) not found", id)
	}
	if snap.LastActivity.IsZero() {
		t.Fatal("live snapshot LastActivity is zero after UpdateActivity, want non-zero")
	}
	if snap.CurrentTool != "read_file" {
		t.Fatalf("live snapshot CurrentTool = %q, want read_file", snap.CurrentTool)
	}
}

func TestLivenessFormatSubAgentSnapshotExecuting(t *testing.T) {
	snap := subagent.Snapshot{
		ID:            "sa-1",
		Name:          "worker",
		Status:        subagent.StatusRunning,
		CurrentTool:   "read_file",
		ToolExecuting: true,
		LastActivity:  time.Now().Add(-3 * time.Second),
	}
	out := formatSubAgentSnapshot(snap)
	if !strings.Contains(out, "Executing") {
		t.Fatalf("executing snapshot must render Executing line, got %q", out)
	}
	if !strings.Contains(out, "read_file") {
		t.Fatalf("executing snapshot must name the tool, got %q", out)
	}
	if !strings.Contains(out, "for 3s") {
		t.Fatalf("executing line must include rounded duration, got %q", out)
	}
}

func TestLivenessFormatSubAgentSnapshotIdle(t *testing.T) {
	snap := subagent.Snapshot{
		ID:           "sa-2",
		Name:         "idle-worker",
		Status:       subagent.StatusRunning,
		LastActivity: time.Now().Add(-90 * time.Second),
	}
	out := formatSubAgentSnapshot(snap)
	if !strings.Contains(out, "Last activity") {
		t.Fatalf("idle snapshot must render Last activity line, got %q", out)
	}
	if !strings.Contains(out, "ago") {
		t.Fatalf("Last activity line must include age, got %q", out)
	}
}

func TestLivenessFormatSubAgentSnapshotZeroLastActivity(t *testing.T) {
	snap := subagent.Snapshot{ID: "sa-3", Name: "fresh", Status: subagent.StatusPending}
	out := formatSubAgentSnapshot(snap)
	if strings.Contains(out, "Executing") {
		t.Fatalf("zero LastActivity snapshot must not render Executing line, got %q", out)
	}
	if strings.Contains(out, "Last activity") {
		t.Fatalf("zero LastActivity snapshot must not render Last activity line, got %q", out)
	}
}

// ---- from zz_issue1644_snippet_test.go ----

func TestIssue1644LoadReturnsSnapshotNotSharedCache(t *testing.T) {
	dir := t.TempDir()
	tool := &CmdSnippetTool{WorkingDir: dir, filePath: filepath.Join(dir, "snippets.json")}
	if _, err := tool.doSave("alpha", "echo hi", "", nil); err != nil {
		t.Fatal(err)
	}
	a, _ := tool.load()
	b, _ := tool.load()
	if a == b || a.Entries == nil {
		t.Fatal("load() must return independent snapshots")
	}

	a.Entries[0].Name = "mutated"
	b2, _ := tool.load()
	if b2.Entries[0].Name != "alpha" {
		t.Fatalf("snapshot mutation leaked into cache: %q", b2.Entries[0].Name)
	}
}

func TestIssue1644DoGetPersistsErrorSurfaced(t *testing.T) {
	dir := t.TempDir()
	tool := &CmdSnippetTool{WorkingDir: dir, filePath: filepath.Join(dir, "snippets.json")}
	if _, err := tool.doSave("alpha", "echo hi", "", nil); err != nil {
		t.Fatal(err)
	}

	tool.filePath = filepath.Join(dir, "blocker", "snippets.json")
	if err := os.WriteFile(filepath.Join(dir, "blocker"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}

	if _, err := tool.load(); err != nil {
		t.Fatal(err)
	}
	res, err := tool.doGet("alpha")
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatalf("persist failure must surface as IsError, got: %s", res.Content)
	}
	if !strings.Contains(res.Content, "failed to persist") {
		t.Fatalf("unexpected error content: %s", res.Content)
	}
}

func TestIssue1644TagTruncationNoted(t *testing.T) {
	dir := t.TempDir()
	tool := &CmdSnippetTool{WorkingDir: dir, filePath: filepath.Join(dir, "snippets.json")}
	tags := make([]string, cmdSnippetMaxTags+3)
	for i := range tags {
		tags[i] = fmt.Sprintf("t%d", i)
	}
	res, err := tool.doSave("tagged", "echo hi", "", tags)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "tags truncated") {
		t.Fatalf("silent truncation: %s", res.Content)
	}
}

func TestIssue1644ConcurrentMixedActionsNoLostUpdate(t *testing.T) {
	dir := t.TempDir()
	tool := &CmdSnippetTool{WorkingDir: dir, filePath: filepath.Join(dir, "snippets.json")}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _ = tool.doSave(fmt.Sprintf("snip-%d", i), fmt.Sprintf("echo %d", i), "", nil)
		}(i)
	}
	wg.Wait()
	store, err := tool.load()
	if err != nil {
		t.Fatal(err)
	}
	if len(store.Entries) != 8 {
		t.Fatalf("lost updates under concurrency: want 8 entries, got %d", len(store.Entries))
	}
}

func TestIssue1644MutateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	tool := &CmdSnippetTool{WorkingDir: dir, filePath: filepath.Join(dir, "snippets.json")}
	if _, err := tool.doSave("alpha", "echo hi", "", nil); err != nil {
		t.Fatal(err)
	}
	res, err := tool.doGet("alpha")
	if err != nil || res.IsError {
		t.Fatalf("get failed: %v %s", err, res.Content)
	}
	if !strings.Contains(res.Content, "echo hi") {
		t.Fatalf("get lost command: %s", res.Content)
	}
	res, err = tool.doDelete("alpha")
	if err != nil || res.IsError {
		t.Fatalf("delete failed: %v %s", err, res.Content)
	}
	data, err := os.ReadFile(tool.filePath)
	if err != nil {
		t.Fatal(err)
	}
	var store cmdSnippetStore
	if err := json.Unmarshal(data, &store); err != nil {
		t.Fatal(err)
	}
	if len(store.Entries) != 0 {
		t.Fatalf("delete not persisted: %d entries", len(store.Entries))
	}
}

// ---- from zz_issue4139_test.go ----

func TestIssue4139_RunningRunStillReturnsSnapshot(t *testing.T) {
	mgr := subagent.NewManager(config.SubAgentConfig{MaxConcurrent: 2})
	defer mgr.Shutdown()
	id := mgr.Spawn("busy", "task", "", nil, context.Background())
	mgr.UpdateProgress(id, "still working")

	wa := WaitAgentTool{Manager: mgr}
	input, _ := json.Marshal(map[string]interface{}{
		"agent_id":     id,
		"wait_seconds": 1,
		"description":  "waiting for busy",
	})
	res, err := wa.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("wait_agent execute: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error result: %s", res.Content)
	}
	if !strings.Contains(res.Content, "still working") {
		t.Fatalf("running run must keep the progress-snapshot output; got: %.200s", res.Content)
	}
}

func TestIssue4139_CompletedRunWithResidualProgressReturnsFullResult(t *testing.T) {
	mgr := subagent.NewManager(config.SubAgentConfig{MaxConcurrent: 2})
	defer mgr.Shutdown()
	id := mgr.Spawn("tester", "run tests and report", "", nil, context.Background())

	mgr.UpdateProgress(id, "wait_command finished")
	long := strings.Repeat("E", 260) + "-REPORT-TAIL"
	mgr.Complete(id, long, nil)

	wa := WaitAgentTool{Manager: mgr}
	input, _ := json.Marshal(map[string]interface{}{
		"agent_id":     id,
		"wait_seconds": 1,
		"description":  "waiting for tester",
	})
	res, err := wa.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("wait_agent execute: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error result: %s", res.Content)
	}
	if !strings.Contains(res.Content, "-REPORT-TAIL") {
		t.Fatalf("full result must survive past the 200-char truncation point (#4138-style silent cut); got %d chars: %.300s", len(res.Content), res.Content)
	}
}

func TestIssue4139_CleanCompletedRunKeepsFullResult(t *testing.T) {
	mgr := subagent.NewManager(config.SubAgentConfig{MaxConcurrent: 2})
	defer mgr.Shutdown()
	id := mgr.Spawn("clean", "task", "", nil, context.Background())
	long := strings.Repeat("F", 260) + "-CLEAN-TAIL"
	mgr.Complete(id, long, nil)

	wa := WaitAgentTool{Manager: mgr}
	input, _ := json.Marshal(map[string]interface{}{
		"agent_id":     id,
		"wait_seconds": 1,
		"description":  "waiting for clean",
	})
	res, err := wa.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("wait_agent execute: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected error result: %s", res.Content)
	}
	if !strings.Contains(res.Content, "-CLEAN-TAIL") {
		t.Fatalf("clean-completion fast path must keep returning the full result; got %d chars", len(res.Content))
	}
}
