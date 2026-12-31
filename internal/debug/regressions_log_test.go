// log regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package debug

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// ---- from zz_enabled_test.go ----

// setGate swaps the package's logging gate for a test and returns the
// restore func. The vars are only touched under mu; the probes run unlocked
// because Enabled/CategoryForTag take mu themselves.
func setGate(on bool, filter map[string]bool) (restore func()) {
	mu.Lock()
	savedEnabled, savedFilter := enabled, tagFilter
	enabled, tagFilter = on, filter
	mu.Unlock()
	return func() {
		mu.Lock()
		enabled, tagFilter = savedEnabled, savedFilter
		mu.Unlock()
	}
}

// Enabled is the guard callers use to skip building a log line that Log
// would drop: off -> false for every tag; on without a filter -> true for a
// registered tag; on with GGCODE_DEBUG=<other> -> false for a tag outside
// the filter; an unregistered tag ("" category) is never enabled, which is
// exactly how Log drops it (#6332 review: the session tag was unregistered).
func TestEnabledMirrorsLogGate(t *testing.T) {
	restore := setGate(false, nil)
	defer restore()
	if Enabled("session") || Enabled("no-such-tag") {
		t.Fatal("logging off: Enabled must be false for every tag")
	}

	restore()
	restore = setGate(true, nil)
	if !Enabled("session") {
		t.Fatal("no filter: a registered tag must be enabled")
	}
	if Enabled("no-such-tag") {
		t.Fatal("no filter: an unregistered tag must not be enabled (Log drops it)")
	}

	restore()
	restore = setGate(true, map[string]bool{"cron": true})
	if Enabled("session") {
		t.Fatal("filter selects another category: session must not be enabled")
	}
	if !Enabled("cron") {
		t.Fatal("filter selects cron: the cron tag must be enabled")
	}
	if CategoryForTag("no-such-tag") != "" {
		t.Fatal("CategoryForTag must return an empty category for an unregistered tag")
	}
	if CategoryForTag("session") != "session" {
		t.Fatalf(`CategoryForTag("session") = %q, want "session"`, CategoryForTag("session"))
	}
}

// ---- from zz_issue537_fix_test.go ----

func TestTruncateMessageRuneSafe(t *testing.T) {

	pad := strings.Repeat("中", 1361)
	msg := "[agent] " + pad + strings.Repeat("中", 5)

	got := truncateMessage(msg)
	if !utf8.ValidString(got) {
		t.Fatalf("truncated message is not valid UTF-8 (rune split mid-sequence): tail=%q", got[len(got)-12:])
	}
	if got == msg {
		t.Fatal("expected message to be truncated")
	}
	if !strings.HasSuffix(got, "...") {
		t.Fatalf("expected \"...\" truncation marker, got tail=%q", got[len(got)-12:])
	}

	if len(got) > maxMessageLen {
		t.Fatalf("truncated message %d bytes exceeds cap %d", len(got), maxMessageLen)
	}
}

func TestTruncateMessageShortUnchanged(t *testing.T) {
	msg := "[wechat] 收到用户消息：你好世界"
	if got := truncateMessage(msg); got != msg {
		t.Fatalf("short message was modified: %q -> %q", msg, got)
	}
}

func TestLogRingTruncationRuneSafe(t *testing.T) {

	const marker = "ZZ537-CJK"
	long := strings.Repeat("界", maxMessageLen/3+10)
	Log("agent", "%s %s", marker, long)

	var mine *RingEntry
	for _, e := range RingHistoryMax(2000, "agent") {
		if strings.Contains(e.Message, marker) {
			mine = &e
			break
		}
	}
	if mine == nil {
		t.Fatal("could not find this test's ring entry")
	}
	msg := mine.Message
	if !utf8.ValidString(msg) {
		t.Fatalf("ring message invalid UTF-8 after truncation: tail=%q", msg[len(msg)-12:])
	}
	if !strings.HasSuffix(msg, "...") {
		t.Fatalf("expected \"...\" marker on truncated ring message, got tail=%q", msg[len(msg)-12:])
	}
}

func TestRingHistoryCategoryFilterExact(t *testing.T) {

	Log("unknown_tag", "discussing [agent] loop behavior")

	Log("agent", "real agent message")

	agentEntries := RingHistory(100, "agent")
	for _, e := range agentEntries {
		if e.Category != "agent" {
			t.Fatalf("filter \"agent\" returned entry with category %q: %+v", e.Category, e)
		}
	}
	found := false
	for _, e := range agentEntries {
		if strings.Contains(e.Message, "real agent message") {
			found = true
		}
	}
	if !found {
		t.Fatal("expected the real agent entry to be returned by the agent filter")
	}

	Log("ctx", "context tagged message")
	ctxEntries := RingHistory(100, "ctx")
	if len(ctxEntries) == 0 {
		t.Fatal("expected tag filter \"ctx\" to route to category \"context\" and match")
	}
	for _, e := range ctxEntries {
		if e.Category != "context" {
			t.Fatalf("ctx filter returned category %q, want \"context\"", e.Category)
		}
	}
}

// ---- from zz_sa244_stale_pid_test.go ----

func TestExtractPidFromLogName(t *testing.T) {
	cases := []struct {
		name string
		want int
	}{
		{"ggcode-agent-12345.log", 12345},
		{"ggcode-agent-12345.log.1", 12345},
		{"ggcode-agent-12345.log.10", 12345},
		{"ggcode-openai-99999.log.2", 99999},
		{"ggcode-agent-a1b2.log", 0},
		{"other-agent-12345.log", 0},
		{"ggcode-agent.log", 0},
		{"ggcode-agent-12345", 12345},
		{"notes.txt", 0},
	}
	for _, c := range cases {
		if got := extractPidFromLogName(c.name); got != c.want {
			t.Errorf("extractPidFromLogName(%q) = %d, want %d", c.name, got, c.want)
		}
	}
}

func withSweepDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	old := defaultLogDir
	defaultLogDir = dir
	t.Cleanup(func() { defaultLogDir = old })
	return dir
}

func TestCleanupStaleLogsRemovesDeadPidFiles(t *testing.T) {
	dir := withSweepDir(t)

	dead := 1 << 22
	main := filepath.Join(dir, "ggcode-agent-"+itoa(dead)+".log")
	rot := main + ".7"
	for _, p := range []string{main, rot} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cleanupStaleLogs()

	for _, p := range []string{main, rot} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("dead-PID file %s must be removed, stat err=%v", p, err)
		}
	}
}

func TestCleanupStaleLogsKeepsSelfFiles(t *testing.T) {
	dir := withSweepDir(t)
	self := filepath.Join(dir, "ggcode-agent-"+itoa(os.Getpid())+".log")
	if err := os.WriteFile(self, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	cleanupStaleLogs()

	if _, err := os.Stat(self); err != nil {
		t.Fatalf("own log must survive the sweep: %v", err)
	}
}

func TestCleanupStaleLogsAgeCapsPidCollisionSurvivors(t *testing.T) {
	dir := withSweepDir(t)

	cmd := exec.Command("sleep", "5")
	if err := cmd.Start(); err != nil {
		t.Skip("cannot spawn child process: ", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	live := cmd.Process.Pid

	fresh := filepath.Join(dir, "ggcode-agent-"+itoa(live)+".log")
	if err := os.WriteFile(fresh, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	aged := fresh + ".3"
	if err := os.WriteFile(aged, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-15 * 24 * time.Hour)
	if err := os.Chtimes(aged, old, old); err != nil {
		t.Fatal(err)
	}

	cleanupStaleLogs()

	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("fresh live-PID file must survive: %v", err)
	}
	if _, err := os.Stat(aged); !os.IsNotExist(err) {
		t.Errorf("aged collision-survivor file must be removed by age backstop, stat err=%v", err)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
