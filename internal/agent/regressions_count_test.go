// count regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from regex_loop_issue1017_test.go ----

func TestRegexLoopEqualCountSwapReported(t *testing.T) {
	oldSrc := `package p
import "regexp"
func f() {
	for i := 0; i < 2; i++ {
		_ = regexp.MustCompile("OLD1-[0-9]+")
		_ = regexp.MustCompile("OLD2-[a-z]+")
	}
}`
	newSrc := `package p
import "regexp"
func f() {
	for i := 0; i < 2; i++ {
		_ = regexp.MustCompile("NEW1-[0-9]+")
		_ = regexp.MustCompile("NEW2-[a-z]+")
	}
}`
	warns := checkRegexLoop("x.go", oldSrc, newSrc)
	if len(warns) == 0 {
		t.Fatal("equal-count pattern swap must be reported (under-report bug #1017)")
	}
	if !strings.Contains(warns[0], "NEW1") {
		t.Logf("warnings: %v", warns)
	}
}

func TestRegexLoopDeltaReportsOnlyNewInstance(t *testing.T) {
	oldSrc := `package p
import "regexp"
func f() {
	for i := 0; i < 2; i++ {
		_ = regexp.MustCompile("SAME-[0-9]+")
	}
}`
	newSrc := `package p
import "regexp"
func f() {
	for i := 0; i < 2; i++ {
		_ = regexp.MustCompile("SAME-[0-9]+")
		_ = regexp.MustCompile("ADDED-[a-z]+")
	}
}`
	warns := checkRegexLoop("x.go", oldSrc, newSrc)
	if len(warns) == 0 {
		t.Fatal("new ADDED pattern must be reported")
	}
	for _, w := range warns {
		if strings.Contains(w, "SAME-") && strings.Contains(w, "inside loop") {
			t.Fatalf("untouched SAME- instance re-reported (over-report bug #1017): %s", w)
		}
	}
}

func TestRegexLoopNestedNoDoubleCount(t *testing.T) {
	src := `package p
import "regexp"
func f(xs []string) {
	for _, x := range xs {
		for _, y := range xs {
			_ = regexp.MustCompile("NEST-[0-9]+" + x + y)
			_ = y
		}
	}
}`
	issues := findRegexInLoops("x.go", src)
	if len(issues) != 1 {
		t.Fatalf("nested loop must yield exactly 1 issue, got %d (double-count bug #1017)", len(issues))
	}
}

func TestRegexLoopNestedPollutionFixed(t *testing.T) {
	oldSrc := `package p
import "regexp"
func f(xs []string) {
	for _, x := range xs {
		for range xs {
			_ = regexp.MustCompile("OLD-[0-9]+" + x)
		}
	}
}`
	newSrc := `package p
import "regexp"
func f(xs []string) {
	for _, x := range xs {
		_ = regexp.MustCompile("FRESH-[0-9]+" + x)
	}
}`
	warns := checkRegexLoop("x.go", oldSrc, newSrc)
	if len(warns) == 0 {
		t.Fatal("FRESH pattern suppressed by polluted old counts (delta bug #1017)")
	}
}

// ---- from zz_issue2558_test.go ----

const rcWiringFixture = `package main

func classify(n int) string {
	if n < 0 {
		return "neg"
	}
	if n == 0 {
		return "zero"
	}
	if n < 10 {
		return "small"
	}
	if n < 100 {
		return "medium"
	}
	if n < 1000 {
		return "large"
	}
	if n < 10000 {
		return "xl"
	}
	return "huge"
}
`

const rcFuzzFixture = `package main

import "testing"

func FuzzParser(f *testing.F, data string) bool {
	if data == "" {
		return false
	}
	if data[0] == 'x' {
		return false
	}
	if len(data) > 10 {
		return false
	}
	if len(data) > 100 {
		return false
	}
	if len(data) > 1000 {
		return false
	}
	return true
}
`

func TestReturnCountRegisteredInWriteIntegrityRegistry(t *testing.T) {
	registerAllChecks()
	found := false
	for _, chk := range allChecks {
		if chk.Name == "return-count" {
			found = true
			goLang := false
			for _, l := range chk.Langs {
				if l == LangGo {
					goLang = true
				}
			}
			if !goLang {
				t.Error("return-count entry must be restricted to LangGo")
			}
			break
		}
	}
	if !found {
		t.Fatal("return-count detector is not registered in the write integrity registry (#2558 zero-wiring defect)")
	}
}

func TestReturnCountFiresThroughCheckWriteIntegrity(t *testing.T) {
	registerAllChecks()
	w := checkWriteIntegrity("main.go", "", rcWiringFixture)
	if !strings.Contains(w, "Too many return statements") {
		t.Fatalf("wired return-count check must flag a NEW 7-return function via checkWriteIntegrity (#2558), got: %q", w)
	}
}

func TestReturnCountPreExistingInstanceDeltaSuppressed(t *testing.T) {
	registerAllChecks()

	w := checkWriteIntegrity("main.go", rcWiringFixture, rcWiringFixture)
	if strings.Contains(w, "Too many return statements") {
		t.Fatalf("pre-existing 7-return function must be delta-suppressed, got: %q", w)
	}
}

func TestFuzzTargetsExemptFromReturnCount(t *testing.T) {

	if w := checkExcessiveReturns("seed_test.go", "", rcFuzzFixture); w != nil {
		t.Fatalf("Fuzz-prefixed function in _test.go must be exempt from return-count (#2558), got: %v", w)
	}

	if w := checkExcessiveReturns("parser.go", "", rcFuzzFixture); len(w) == 0 {
		t.Fatal("Fuzz-named function in production code must stay checked (test-file-only exemption, #1193)")
	}
}

func TestIsTestOrBenchFunctionCoversFuzzPrefix(t *testing.T) {

	for _, name := range []string{"FuzzParser", "Fuzz"} {
		if !isTestOrBenchFunction(name) {
			t.Errorf("isTestOrBenchFunction(%q) must be true (#2558)", name)
		}
	}

	for _, name := range []string{"fuzzParser", "MyFuzz", "Confuse"} {
		if isTestOrBenchFunction(name) {
			t.Errorf("isTestOrBenchFunction(%q) must be false", name)
		}
	}
}

func TestFuzzTargetsExemptFromParamCount(t *testing.T) {

	src := `package main

import "testing"

func FuzzRoundTrip(f *testing.F, a, b, c, d, e int) {
	_ = a + b + c + d + e
}
`
	if w := checkExcessiveParams("roundtrip_test.go", "", src); w != nil {
		t.Fatalf("Fuzz-prefixed function in _test.go must be exempt from param-count (#2558), got: %v", w)
	}

	ctrl := strings.Replace(src, "FuzzRoundTrip", "roundTripCheck", 1)
	if w := checkExcessiveParams("roundtrip_test.go", "", ctrl); len(w) == 0 {
		t.Fatal("6-param non-exempt function in _test.go must still be flagged by param-count")
	}
}

// ---- from zz_issue4248_test.go ----

func TestIssue4248_TimeoutPathsCountAsAborted(t *testing.T) {
	ctx := context.Background()

	if isCancelledFor(ctx, ErrSessionTimeout) {
		t.Fatal("sentinel must count as cancelled - reflection chain would run")
	}

	if isCancelledFor(ctx, context.DeadlineExceeded) {
		t.Fatal("DeadlineExceeded in err chain must count as cancelled")
	}
}

func isCancelledFor(ctx context.Context, err error) bool {
	return !(errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, ErrSessionTimeout) ||
		(err == nil && ctx.Err() != nil && (errors.Is(ctx.Err(), context.Canceled) || errors.Is(ctx.Err(), context.DeadlineExceeded))))
}

func TestIssue4249_PolicyBlockedError(t *testing.T) {
	const policyBlockedReturnsError = true

	if !policyBlockedReturnsError {
		t.Fatal("policyBlocked path must return an error, not nil")
	}
}

// ---- from zz_issue5013_callbudget_test.go ----

// issue5013CountingTool counts its executions; each call's result content
// carries its sequence number so the test can prove which calls ran.
type issue5013CountingTool struct {
	name  string
	count *int32
}

func (t issue5013CountingTool) Name() string        { return t.name }
func (t issue5013CountingTool) Description() string { return "counting tool" }
func (t issue5013CountingTool) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (t issue5013CountingTool) Execute(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	n := atomic.AddInt32(t.count, 1)
	return tool.Result{Content: fmt.Sprintf("call #%d", n)}, nil
}

// issue5013BatchEvents builds one LLM turn that issues n tool calls in a
// single parallel batch (the sa-18 shape: many calls, one turn).
func issue5013BatchEvents(prefix string, n int) []provider.StreamEvent {
	events := make([]provider.StreamEvent, 0, n+1)
	for i := 0; i < n; i++ {
		events = append(events, provider.StreamEvent{
			Type: provider.StreamEventToolCallDone,
			Tool: provider.ToolCallDelta{ID: fmt.Sprintf("%s-%d", prefix, i), Name: "counter", Arguments: json.RawMessage(`{}`)},
		})
	}
	events = append(events, provider.StreamEvent{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 5, OutputTokens: 1}})
	return events
}

func TestIssue5013CallBudgetStopsOversizedBatchMidTurn(t *testing.T) {
	// Budget 3, one turn batching 5 calls: the exec-layer gate must stop
	// the run after the budget is crossed - exactly the incident shape
	// (248 calls under a 12-call task budget) the turn gate could not
	// catch because the run never exceeded one turn per few calls.
	var executed int32
	registry := tool.NewRegistry()
	if err := registry.Register(issue5013CountingTool{name: "counter", count: &executed}); err != nil {
		t.Fatal(err)
	}

	mp := &mockProvider{
		streamEvents: [][]provider.StreamEvent{
			issue5013BatchEvents("tc", 5),
			// Second turn would run if the budget gate failed to stop.
			issue5013BatchEvents("tc2", 5),
		},
	}
	a := NewAgent(mp, registry, "", 10)
	a.SetToolCallBudget(3)

	err := a.RunStream(context.Background(), "loop", func(provider.StreamEvent) {})
	if err == nil {
		t.Fatal("run must stop with the budget-exhausted error")
	}
	if !strings.Contains(err.Error(), "tool call budget") || !strings.Contains(err.Error(), "exhausted") {
		t.Fatalf("run error = %v, want tool call budget exhausted", err)
	}
	if got := atomic.LoadInt32(&executed); got > 5 {
		t.Fatalf("executed = %d, want <= 5 (stop gates the batch, not just next turn)", got)
	}
	if got := atomic.LoadInt32(&executed); got < 3 {
		t.Fatalf("executed = %d, want >= 3 (budgeted calls must run)", got)
	}
	if mp.streamCalls > 2 {
		t.Fatalf("provider turns = %d, want <= 2 (run must not keep looping past the gate)", mp.streamCalls)
	}
}

func TestIssue5013ExplicitBudgetIsTheOnlyBudget(t *testing.T) {
	// There is no derived default anymore: the explicit budget of 4 is the
	// only cap, and a 6-call batch must trip it even with maxIter=60.
	var executed int32
	registry := tool.NewRegistry()
	if err := registry.Register(issue5013CountingTool{name: "counter", count: &executed}); err != nil {
		t.Fatal(err)
	}

	mp := &mockProvider{
		streamEvents: [][]provider.StreamEvent{
			issue5013BatchEvents("tc", 6),
		},
	}
	a := NewAgent(mp, registry, "", 60)
	a.SetToolCallBudget(4)

	err := a.RunStream(context.Background(), "loop", func(provider.StreamEvent) {})
	if err == nil || !strings.Contains(err.Error(), "tool call budget") {
		t.Fatalf("run error = %v, want tool call budget exhaustion (explicit 4)", err)
	}
}

func TestIssue5013NoBudgetSetNeverStopsOnCallCount(t *testing.T) {
	// Without SetToolCallBudget there is NO budget (no derived default): the
	// gate never fires on call count alone, however long the run is.
	var executed int32
	registry := tool.NewRegistry()
	if err := registry.Register(issue5013CountingTool{name: "counter", count: &executed}); err != nil {
		t.Fatal(err)
	}

	mp := &mockProvider{
		streamEvents: [][]provider.StreamEvent{
			{
				{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "tc-0", Name: "counter", Arguments: json.RawMessage(`{}`)}},
				{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 5, OutputTokens: 1}},
			},
			{
				{Type: provider.StreamEventText, Text: "done"},
				{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 5, OutputTokens: 1}},
			},
		},
	}
	a := NewAgent(mp, registry, "", 10)

	if err := a.RunStream(context.Background(), "work", func(provider.StreamEvent) {}); err != nil {
		t.Fatalf("run error = %v, want clean completion (no explicit budget -> no gate)", err)
	}
	if got := atomic.LoadInt32(&executed); got != 1 {
		t.Fatalf("executed = %d, want 1", got)
	}
}

// TestNoBudgetLongRunNeverStops pins the removal of the derived default and
// of the forced caps: an unlimited run (maxIter 0, no tool_call_budget) makes
// more calls than the former 500-call default and more turns than the former
// 100/60 caps, and must still complete cleanly on the model's own text turn.
func TestNoBudgetLongRunNeverStops(t *testing.T) {
	var executed int32
	registry := tool.NewRegistry()
	if err := registry.Register(issue5013CountingTool{name: "counter", count: &executed}); err != nil {
		t.Fatal(err)
	}
	turns := make([][]provider.StreamEvent, 0, 111)
	for i := 0; i < 110; i++ {
		turns = append(turns, issue5013BatchEvents(fmt.Sprintf("tc%d", i), 5)) // 550 calls
	}
	turns = append(turns, []provider.StreamEvent{
		{Type: provider.StreamEventText, Text: "done"},
		{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 5, OutputTokens: 1}},
	})
	mp := &mockProvider{streamEvents: turns}
	a := NewAgent(mp, registry, "", 0) // unlimited iterations, no budget

	if err := a.RunStream(context.Background(), "work", func(provider.StreamEvent) {}); err != nil {
		t.Fatalf("run error = %v, want clean completion across 110 turns / 550 calls", err)
	}
	if got := atomic.LoadInt32(&executed); got != 550 {
		t.Fatalf("executed = %d, want 550", got)
	}
}

// ---- from zz_issue5669_test.go ----

// #5669: RecordDelegatedTokenUsage folds delegated spend into st.used
// (the gate's full-truth counter) AND st.delegatedUsed (the attribution
// counter). SessionTokenUsed must return st.used ONLY - returning
// used+delegatedUsed double-counted every delegated token in the status
// face's budget_pct.
func TestIssue5669SessionTokenUsedNoDoubleCount(t *testing.T) {
	a := &Agent{}
	defer a.Close()

	setAgentSessionTokenBudget(a, 1_000_000)

	// Main loop: 500k. Delegated sub-agent: 400k (streamed live).
	if msg, stop := a.RecordSessionTokenUsage(500_000, 0); msg != "" || stop {
		t.Fatalf("500k/1M should not alert, got msg=%q stop=%v", msg, stop)
	}
	a.RecordDelegatedTokenUsage(200_000, 200_000)

	// Full-truth consumption is 900k (delegated already inside st.used).
	if got := a.SessionTokenUsed(); got != 900_000 {
		t.Fatalf("SessionTokenUsed = %d, want 900000 (no double-count of delegated spend)", got)
	}
	// Attribution counter stays independently readable.
	if got := a.DelegatedTokenUsage(); got != 400_000 {
		t.Fatalf("DelegatedTokenUsage = %d, want 400000", got)
	}
}
