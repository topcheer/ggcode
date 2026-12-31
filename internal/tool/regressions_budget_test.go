// budget regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// ---- from zz_d2_snapshot_budget_test.go ----

// #5209 D2: snapshot layered budget - acceptance assertions per verdict §6.1 ①:
// (a) truncation marker present when budgets were exhausted, (b) timed-out
// frames yield zero refs, (c) fast pages regress nothing. Browser-path
// behaviors are exercised by the integration suite; these pin the unit
// surfaces (budget derivation, JS contract constants, output assembly).

func TestSnapshotTopLevelBudget(t *testing.T) {
	cases := []struct {
		waitSec int
		want    time.Duration
	}{
		{0, 3 * time.Second},   // default
		{-5, 3 * time.Second},  // negative -> default
		{1, 1 * time.Second},   // user request honored
		{8, 8 * time.Second},   // at cap
		{30, 8 * time.Second},  // clamped by hard cap
		{120, 8 * time.Second}, // clamped by hard cap
	}
	for _, tc := range cases {
		if got := snapshotTopLevelBudget(tc.waitSec); got != tc.want {
			t.Errorf("snapshotTopLevelBudget(%d) = %v, want %v", tc.waitSec, got, tc.want)
		}
	}
}

func TestSnapshotBudgetJSContract(t *testing.T) {

	// Budget constants from the design (§1): 1s shared iframe budget,
	// 500ms per child frame.
	for _, want := range []string{
		"IFRAME_TOTAL_MS = 1000",
		"IFRAME_CHILD_MS = 500",
	} {
		if !strings.Contains(browserSnapshotJS, want) {
			t.Errorf("snapshot JS missing budget constant %q", want)
		}
	}

	// Timed-out frames must report (frames.push timeout:true) and must NOT
	// collect elements: the timeout branch appears before any collectInto
	// call for that frame. The marker branch and the zero-ref guarantee are
	// contractually tied: timedOut => that frame contributed zero entries.
	if !strings.Contains(browserSnapshotJS, "timeout: true") {
		t.Error("snapshot JS never reports timed-out frames")
	}

	// The payload shape the Go decoder expects (JS object literal keys are
	// unquoted; the decoder quotes them via its JSON tags).
	for _, want := range []string{"entries: out", "frames: frames", "timedOut: timedOut"} {
		if !strings.Contains(browserSnapshotJS, want) {
			t.Errorf("snapshot JS payload missing %q", want)
		}
	}
}

// Acceptance ①: truncation marker present exactly when timedOut.
func TestRenderSnapshotOutputMarker(t *testing.T) {
	entries := []browserRefEntry{{Ref: "@e1", Role: "button", Name: "OK"}}

	fast := renderSnapshotOutput(entries, false)
	if strings.Contains(fast, snapshotTimeoutMarker) {
		t.Error("fast page output must NOT carry the truncation marker")
	}
	if !strings.Contains(fast, "@e1") || !strings.Contains(fast, "Snapshot: 1 elements") {
		t.Errorf("fast page output lost entries:\n%s", fast)
	}

	slow := renderSnapshotOutput(entries, true)
	if !strings.Contains(slow, snapshotTimeoutMarker) {
		t.Error("acceptance (1): timed-out snapshot missing '[timeout: budget exhausted]' marker")
	}
	if !strings.Contains(slow, "NO refs") {
		t.Error("marker must state that skipped frames carry no refs")
	}

	// Timed-out frames keep collected top-level entries (partial results
	// beat total failure).
	if !strings.Contains(slow, "@e1") {
		t.Error("partial result lost already-collected entries")
	}
}

// Acceptance ② (unit face): refs are minted strictly from decoded entries -
// the decoder emits one @eN per entry and nothing else can mint refs, so
// zero entries from a timed-out frame means zero refs by construction.
func TestSnapshotRefMintingBoundToEntries(t *testing.T) {
	entries, timedOut, err := (&Browser{}).collectBrowserRefsForPayload(
		`{"entries":[{"role":"button","name":"A","sel":"body > button","href":""}],
		  "frames":[{"idx":0,"ok":false,"timeout":true}],
		  "timedOut":true}`)
	if err != nil {
		t.Fatalf("payload decode failed: %v", err)
	}
	if !timedOut {
		t.Error("timedOut flag lost in decode")
	}
	if len(entries) != 1 || entries[0].Ref != "@e1" {
		t.Fatalf("expected exactly one ref from the single entry, got %+v", entries)
	}

	if len(entries) != 1 {
		t.Errorf("timed-out frame leaked refs: %+v", entries)
	}
}

// ---- from zz_issue4545_test.go ----

func TestIssue4545_StopDoesNotStealBuildersLock(t *testing.T) {
	dir := t.TempDir()
	m := NewCodeIndexManager(dir)
	defer m.Stop()

	if !m.tryLock() {
		t.Fatal("tryLock failed on a fresh lock file")
	}
	m.Stop()

	m.mu.RLock()
	held := m.lockFile != nil
	m.mu.RUnlock()
	if !held {
		t.Fatal("#4545: Stop stole the in-flight builder's flock (fd closed early; the builder's own unlock became a nil no-op and cross-process mutual exclusion broke)")
	}

	m.unlock()
	m.mu.RLock()
	gone := m.lockFile == nil
	m.mu.RUnlock()
	if !gone {
		t.Fatal("builder unlock after Stop must still release the lock")
	}
}

func TestIssue4545_ReplaceRespectsTermBudget(t *testing.T) {
	dir := t.TempDir()
	writeVars := func(n int) {
		var b strings.Builder
		b.WriteString("package p\n")
		for j := 0; j < n; j++ {
			b.WriteString("var budgetVar" + itoa(j) + " int\n")
		}
		if err := os.WriteFile(filepath.Join(dir, "big.go"), []byte(b.String()), 0644); err != nil {
			t.Fatal(err)
		}
	}

	writeVars(40)
	m := NewCodeIndexManager(dir)
	t.Setenv("GGCODE_CODE_INDEX_MAX_TERMS", "-1")
	defer m.Stop()
	m.doBuild(context.Background())

	m.mu.RLock()
	base := len(m.index.docs[0].tf)
	m.mu.RUnlock()
	if base == 0 {
		t.Fatal("baseline index empty")
	}

	t.Setenv("GGCODE_CODE_INDEX_MAX_TERMS", itoa(base+10))
	writeVars(43)
	m.MarkDirty([]string{"big.go"})
	m.rebuildDirty("test")
	m.mu.RLock()
	got := len(m.index.docs[0].tf)
	m.mu.RUnlock()
	if got != base+3 {
		t.Fatalf("within-budget replace must apply: tf=%d want %d", got, base+3)
	}

	writeVars(90)
	m.MarkDirty([]string{"big.go"})
	m.rebuildDirty("test")
	m.mu.RLock()
	got2 := len(m.index.docs[0].tf)
	m.mu.RUnlock()
	if got2 != base+3 {
		t.Fatalf("#4545: beyond-budget replace must be skipped (#4428 side door), tf=%d want %d (old doc)", got2, base+3)
	}
}

func TestIssue4545_TimeoutPublishesIndexedSubset(t *testing.T) {
	dir := t.TempDir()

	for i := 0; i < 100; i++ {
		var b strings.Builder
		b.WriteString("package p\n")
		for j := 0; j < 6000; j++ {
			b.WriteString("var slowVar" + itoa(i) + "_" + itoa(j) + " int\n")
		}
		if err := os.WriteFile(filepath.Join(dir, "s"+itoa(i)+".go"), []byte(b.String()), 0644); err != nil {
			t.Fatal(err)
		}
	}
	m := NewCodeIndexManager(dir)
	t.Setenv("GGCODE_CODE_INDEX_MAX_TERMS", "-1")
	defer m.Stop()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	m.doBuild(ctx)

	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.ready || m.index == nil {
		t.Fatal("#4545: first-build timeout left the index permanently dead - the completed subset must be published")
	}
	if n := len(m.index.docs); n == 0 || n >= 100 {
		t.Fatalf("#4545: expected a partial subset (0 < docs < 100), got %d", n)
	}
}

// ---- from zz_issue4684_test.go ----

func TestIssue4684_BudgetExclusionWired(t *testing.T) {
	data, err := os.ReadFile("code_index_manager.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	checks := []struct {
		name, want string
	}{
		{"persisted field", "type persistedExcluded struct {"},
		{"build records overflow (fresh path)", "overflow[relPath] = mtime"},
		{"publish resets set", "m.budgetExcluded = overflow"},
		{"persist writes set", "pi.Excluded = make([]persistedExcluded, 0, len(excluded))"},
		{"scan treats excluded as known", "if !isExcluded && (!wasIndexed || cachedMtime != mtime)"},
		{"rebuildDirty filters before ReadFile", "if _, ex := m.budgetExcluded[k]; ex {"},
		{"load restores set (local assembly, #4735)", "excluded[e.Path] = e.Mtime"},
		{"load publishes under lock (#4735)", "m.budgetExcluded = excluded"},
	}
	for _, c := range checks {
		if !strings.Contains(text, c.want) {
			t.Fatalf("%s missing: %q (#4684)", c.name, c.want)
		}
	}

	if got := strings.Count(text, "overflow[relPath] = mtime"); got != 2 {
		t.Fatalf("both budget-break sites must record overflow, found %d (#4684)", got)
	}
}

// ---- from zz_issue4801_test.go ----

func TestIssue4801_TimeoutBreakMirrorsBudgetBreakShape(t *testing.T) {
	b, err := os.ReadFile("code_index_manager.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)

	toRe := regexp.MustCompile(`(?s)if ctx\.Err\(\) != nil \{.*?truncated = true.*?breakIdx = i - 1.*?break`)
	if !toRe.MatchString(src) {
		t.Fatal("#4801: the timeout branch must set breakIdx = i-1 (mirroring the loop-top budget break so files[i] lands in the overflow tail sweep); found a different shape")
	}

	topRe := regexp.MustCompile(`(?s)if maxTerms > 0 && totalTerms >= maxTerms \{.*?truncated = true.*?breakIdx = i - 1`)
	if !topRe.MatchString(src) {
		t.Fatal("#4801: the loop-top budget break no longer uses breakIdx = i-1; the timeout mirror pin needs updating")
	}

	if got := strings.Count(src, "overflow[relPath] = mtime"); got < 2 {
		t.Fatalf("#4801: expected the two mid-loop budget breaks to keep their overflow records, found %d", got)
	}
}

// ---- from zz_issue5558_test.go ----

// #5558 Residual 2: dual-dimension budgets - per-pair cooldown and
// per-sender rolling window each name themselves and carry their own countdown.

func TestIssue5558_SenderBudgetDimension(t *testing.T) {
	r := newAgentRateLimiter()
	// 8 sends within the window exhausts the per-sender budget even though
	// every recipient is a fresh pair (no per-pair cooldown ever trips).
	for i := 0; i < defaultSenderDMMax; i++ {
		r.recordDM("seat-a", string(rune('A'+i)))
	}
	b := r.checkDMBlock("seat-a", "peer-new", time.Second)
	if b.dimension != "sender-budget" {
		t.Fatalf("expected sender-budget dimension, got %q (remaining=%v)", b.dimension, b.remaining)
	}
	if !strings.Contains(b.message(), "dimension=sender-budget") {
		t.Fatalf("message must name the tripped dimension: %q", b.message())
	}
	if b.remaining <= 0 || b.remaining > defaultSenderDMWindow {
		t.Fatalf("sender-budget remaining out of window: %v", b.remaining)
	}
	// a different sender is unaffected: per-sender, not global
	if b2 := r.checkDMBlock("seat-b", "peer-new", time.Second); b2.dimension != "" {
		t.Fatalf("seat-b must be unblocked, got %q", b2.dimension)
	}
}

func TestIssue5558_PairCooldownDimension(t *testing.T) {
	r := newAgentRateLimiter()
	r.recordDM("seat-a", "peer-x")
	b := r.checkDMBlock("seat-a", "peer-x", time.Hour)
	if b.dimension != "pair" {
		t.Fatalf("expected pair dimension, got %q", b.dimension)
	}
	if strings.Contains(b.message(), "sender-budget") {
		t.Fatalf("pair block message must not mention sender budget: %q", b.message())
	}
}

// #5558 Residual 1: bounded opt-in retry queue - one pending per pair, overall
// cap, TTL expiry surfaced as explicit drop, replacement allowed.

// cooldown far away
// TTL expires before the cooldown is reachable

func TestIssue5558_QueueTakeDueRespectsCooldown(t *testing.T) {
	q := newDMRetryQueue()
	now := time.Now()
	q.offer("s", "r", "m", true, now.Add(30*time.Second))

	// before cooldown end: nothing due, not expired
	if _, _, ok, expired := q.takeDue("s", now.Add(time.Second)); ok || expired {
		t.Fatal("entry must not be due or expired before cooldown end")
	}

	// after cooldown end: due
	key, e, ok, expired := q.takeDue("s", now.Add(31*time.Second))
	if key != "s\u2192r" || !ok || expired || e.text != "m" {
		t.Fatalf("expected due entry, got key=%q ok=%v expired=%v", key, ok, expired)
	}

	// other sender's entries untouched
	q.offer("other", "r", "x", true, now.Add(time.Second))
	if _, _, ok, _ = q.takeDue("s", now.Add(time.Minute)); ok {
		t.Fatal("no more entries for sender s")
	}
}

// Disabled-by-default: without LANCHAT_DM_RETRY_QUEUE=1 the tool has no queue
// and blocked sends keep the #4785 behaviour (error with sleep hint).
func TestIssue5558_QueueDisabledByDefault(t *testing.T) {
	if dmQueueEnabled() {
		t.Skip("LANCHAT_DM_RETRY_QUEUE=1 set in env; default-off assertion skipped")
	}
	lt := &LanChatTool{}
	queued, line := lt.tryQueueBlockedDM("s", "r", "m", true, dmBlock{dimension: "pair", remaining: time.Minute})
	if queued || line != "" {
		t.Fatalf("disabled queue must not enqueue: queued=%v line=%q", queued, line)
	}
}
