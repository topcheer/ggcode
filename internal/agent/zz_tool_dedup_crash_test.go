package agent

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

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
