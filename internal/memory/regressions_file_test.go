// file regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package memory

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// ---- from zz_issue3602_test.go ----

func TestIssue3602_ForgetUsageDropsGhostOnDisk(t *testing.T) {
	dir := t.TempDir()
	am := &AutoMemory{dir: dir}
	forceUses(t, am, "ghost-impl", 3)

	am.ForgetUsage("ghost-impl")

	if _, ok := am.UsageOf("ghost-impl"); ok {
		t.Fatal("ghost entry still served after ForgetUsage")
	}

	fresh := &AutoMemory{dir: dir}
	if _, ok := fresh.UsageOf("ghost-impl"); ok {
		t.Fatal("ghost entry resurrected from disk after ForgetUsage")
	}
}

func TestIssue3602_ForgetUsageHoldsFileLockContract(t *testing.T) {
	src, err := os.ReadFile("usage.go")
	if err != nil {
		t.Fatal(err)
	}
	code := string(src)
	start := strings.Index(code, "func (am *AutoMemory) ForgetUsage(")
	if start < 0 {
		t.Fatal("ForgetUsage not found - probe anchor drifted")
	}
	end := strings.Index(code[start:], "\n}\n")
	body := code[start : start+end]

	lockAt := strings.Index(body, "util.FileLock(am.dir")
	muAt := strings.Index(body, "am.mu.Lock()")
	if lockAt < 0 {
		t.Fatal("ForgetUsage does not take the #3120 cross-process FileLock (#3602)")
	}
	if muAt >= 0 && muAt < lockAt {
		t.Fatal("ForgetUsage takes am.mu BEFORE the FileLock - wrong lock order (deadlock-prone inversion)")
	}
}

// ---- from zz_issue3699_test.go ----

func TestIssue3699_AnalyzeDoesNotRetainFileText(t *testing.T) {
	dir := t.TempDir()

	var sb strings.Builder
	for i := 0; i < 120_000; i++ {
		name := "run_command"
		if i%2 == 1 {
			name = "grep"
		}
		sb.WriteString(`{"type":"tool","tool_name":"` + name + `","args":"echo filler-filler-filler-filler #`)
		sb.WriteString(strings.Repeat("x", 340))
		sb.WriteString(`"}`)
		sb.WriteString("\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "s1.jsonl"), []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	fileSize := int64(len(sb.String()))
	if fileSize < 40*1024*1024 {
		t.Fatalf("fixture too small to prove streaming: %d bytes", fileSize)
	}

	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	pats, err := AnalyzeToolFlows(dir, 5)
	if err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)

	if len(pats) == 0 {
		t.Fatal("fixture must yield at least one pattern (self-loops excluded; add a second tool)")
	}

	delta := int64(after.HeapInuse) - int64(before.HeapInuse)
	if delta > 8*1024*1024 {
		t.Fatalf("AnalyzeToolFlows retained %d bytes on the heap for a %d-byte file - not streaming", delta, fileSize)
	}
}

// ---- from zz_spread_test.go ----

func spreadStore(t *testing.T) (*ExperienceStore, string, string) {
	t.Helper()
	es := NewExperienceStore(spreadTempDir(t))

	aID, _, err := es.Record("fix flaky cron retry", "restart with backoff", "success", []string{"internal/cron/runner.go"})
	if err != nil {
		t.Fatal(err)
	}
	bID, _, err := es.Record("harden scheduler backoff", "jitter the cadence", "success", []string{"internal/cron/runner.go"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := es.Record("rewrite docs landing copy", "tone pass", "success", nil); err != nil {
		t.Fatal(err)
	}
	return es, aID, bID
}

func spreadTempDir(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

func TestSpreadActivationSharedFileRecall(t *testing.T) {
	es, aID, bID := spreadStore(t)
	res, err := es.Retrieve("fix flaky cron retry", 5)
	if err != nil {
		t.Fatal(err)
	}
	var a, b *ScoredExperience
	for i := range res {
		switch res[i].ID {
		case aID:
			a = &res[i]
		case bID:
			b = &res[i]
		}
	}
	if a == nil {
		t.Fatal("direct hit A must be recalled")
	}
	if a.Via != "" {
		t.Fatalf("direct hit must have empty Via, got %q", a.Via)
	}
	if b == nil {
		t.Fatalf("shared-file case B must be recalled via spread: %+v", res)
	}
	if !strings.HasPrefix(b.Via, "spread:") {
		t.Fatalf("spread admit must carry Via marker, got %q", b.Via)
	}
	if b.Score >= a.Score {
		t.Fatalf("spread admit must rank below its linker: b=%v a=%v", b.Score, a.Score)
	}
}

func TestSpreadRequiresDirectHit(t *testing.T) {
	es, _, _ := spreadStore(t)
	res, err := es.Retrieve("completely unrelated quantum tokens", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 0 {
		t.Fatalf("query with no direct hit must return nothing, got %d", len(res))
	}
}

func TestSpreadExcludesIDs(t *testing.T) {
	es, aID, _ := spreadStore(t)
	res, err := es.RetrieveExcluding("fix flaky cron retry", 5, map[string]bool{aID: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.Via != "" {
			t.Fatalf("with the linker excluded, no spread admits may appear: %+v", r)
		}
	}
}
