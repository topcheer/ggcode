// removed regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package runfile

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// ---- from zz_issue1624_c_test.go ----

// isolateRunDir points the run-file directory at a temporary HOME and creates
// it: these tests write port files directly instead of through Write, so they
// must not depend on an earlier test having created ~/.ggcode/run (or touch
// the real one).
func isolateRunDir(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Dir(path("probe")), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestIssue1624CRecycledPIDRemoved(t *testing.T) {
	isolateRunDir(t)
	self := procStartTime(os.Getpid())
	if self == "" {
		t.Skip("no /proc on this platform - identity check degrades to liveness")
	}
	p := path("sess-1624c")
	pf := PortFile{
		Addr: "127.0.0.1:1", Token: "t", PID: os.Getpid(),
		SessionID: "sess-1624c", Workspace: "/w", Mode: "auto",
		StartTime: "999999",
	}
	if err := os.WriteFile(p, mustMarshal1624c(pf), 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(p)
	got, err := Read("sess-1624c")
	if err == nil && got != nil {
		t.Fatalf("recycled-PID ghost must be removed, got %+v", got)
	}
	if _, statErr := os.Stat(p); !os.IsNotExist(statErr) {
		t.Fatal("ghost port file must be deleted")
	}
}

func TestIssue1624CRealIdentityKept(t *testing.T) {
	isolateRunDir(t)
	self := procStartTime(os.Getpid())
	if self == "" {
		t.Skip("no /proc on this platform")
	}
	p := path("sess-1624c2")
	pf := PortFile{
		Addr: "127.0.0.1:2", Token: "t", PID: os.Getpid(),
		SessionID: "sess-1624c2", Workspace: "/w", Mode: "auto",
		StartTime: self,
	}
	if err := os.WriteFile(p, mustMarshal1624c(pf), 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(p)
	if got, err := Read("sess-1624c2"); err != nil || got == nil {
		t.Fatalf("true owner must pass the identity check: %v", err)
	}
}

func mustMarshal1624c(pf PortFile) []byte {
	b, err := json.Marshal(pf)
	if err != nil {
		panic(err)
	}
	return b
}

// ---- from zz_issue549_test.go ----

func deadChildPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	if err := cmd.Run(); err != nil {
		return 0
	}
	return cmd.ProcessState.Pid()
}

func writeTestPortFile(t *testing.T, dir string, pid int, age time.Duration) string {
	t.Helper()
	p := filepath.Join(dir, "session-test.json")
	pf := PortFile{
		Addr:      "127.0.0.1:19999",
		Token:     "tok",
		PID:       pid,
		SessionID: "session-test",
		Workspace: dir,
		Mode:      "auto",
	}
	data, err := json.Marshal(pf)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if age > 0 {
		old := time.Now().Add(-age)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatalf("chtimes: %v", err)
		}
	}
	return p
}

func TestIssue549BugF_PIDReuseStaleFileExpires(t *testing.T) {
	dir := t.TempDir()

	p := writeTestPortFile(t, dir, os.Getpid(), 25*time.Hour)

	if _, err := readAtPath(p); err != nil {
		t.Fatalf("long-running live daemon's port file must stay readable: %v", err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("stale-mtime but live-pid port file must NOT be removed: %v", err)
	}
}

func TestIssue549BugF_FreshFileWithLivePIDStillValid(t *testing.T) {
	dir := t.TempDir()
	p := writeTestPortFile(t, dir, os.Getpid(), 0)

	pf, err := readAtPath(p)
	if err != nil {
		t.Fatalf("fresh port file with live PID must remain valid: %v", err)
	}
	if pf.PID != os.Getpid() || pf.SessionID != "session-test" {
		t.Fatalf("unexpected port file content: %+v", pf)
	}
}

func TestIssue549BugF_DeadPIDStillRemoved(t *testing.T) {
	dir := t.TempDir()

	dead := deadChildPID(t)
	if dead == 0 {
		t.Skip("could not obtain a dead PID on this platform")
	}
	p := writeTestPortFile(t, dir, dead, 0)
	if _, err := readAtPath(p); err == nil {
		t.Fatal("expected stale error for dead PID")
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("stale port file for dead PID should have been removed")
	}
}
