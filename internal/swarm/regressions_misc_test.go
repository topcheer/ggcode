// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package swarm

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from issue1012_test.go ----

func TestIssue1012ToolResultCarriesResultField(t *testing.T) {
	var got []Event
	collect := func(ev Event) { got = append(got, ev) }

	ev := Event{
		Type:        "teammate_tool_result",
		TeammateID:  "tm-1",
		CurrentTool: "read_file",
		ToolID:      "tool-9",
		Result:      "file contents here",
		IsError:     false,
	}
	collect(ev)

	if len(got) != 1 {
		t.Fatalf("expected 1 event, got %d", len(got))
	}
	e := got[0]
	if e.Result == "" || !strings.Contains(e.Result, "file contents") {
		t.Errorf("tool output must be in Result, got Result=%q", e.Result)
	}
	if e.ToolArgs != "" {
		t.Errorf("ToolArgs must stay empty for tool_result events, got %q", e.ToolArgs)
	}
}

// ---- from zz_attribution_test.go ----

func newAttributionTestTeammate() *Teammate {
	return &Teammate{
		ID:     "tm-attr",
		Name:   "coder",
		Status: TeammateIdle,
		Inbox:  make(chan MailMessage, 16),
	}
}

func TestBuildFailureAttribution_ExtractsLastToolAndTarget(t *testing.T) {
	tm := newAttributionTestTeammate()
	tm.appendEvent(TeammateEvent{Type: TeammateEventToolCall, ToolName: "grep", ToolArgs: `{"pattern":"foo"}`})
	tm.appendEvent(TeammateEvent{Type: TeammateEventToolResult, ToolName: "grep", Result: "3 matches"})
	tm.appendEvent(TeammateEvent{Type: TeammateEventToolCall, ToolName: "edit_file", ToolArgs: `{"file_path":"/src/a.go","old_text":"x"}`})
	tm.appendEvent(TeammateEvent{Type: TeammateEventToolResult, ToolName: "edit_file", Result: "ok"})

	fa := buildFailureAttribution(tm, "task-9", errors.New("quota exhausted: 429"))
	if fa == nil {
		t.Fatal("expected attribution, got nil")
	}
	if fa.AgentID != "tm-attr" || fa.AgentName != "coder" || fa.TaskID != "task-9" {
		t.Fatalf("identity fields wrong: %+v", fa)
	}
	if fa.Step != 2 {
		t.Fatalf("step = %d, want 2 (two tool calls)", fa.Step)
	}
	if fa.LastTool != "edit_file" {
		t.Fatalf("lastTool = %q, want edit_file", fa.LastTool)
	}
	if fa.LastTarget != "/src/a.go" {
		t.Fatalf("lastTarget = %q, want /src/a.go (file_path key)", fa.LastTarget)
	}
	if !strings.Contains(fa.ErrorDigest, "429") {
		t.Fatalf("errorDigest missing message: %q", fa.ErrorDigest)
	}
	if fa.ParkedAt.IsZero() {
		t.Fatal("ParkedAt not set")
	}
}

func TestBuildFailureAttribution_NoToolEventsReturnsNil(t *testing.T) {
	tm := newAttributionTestTeammate()
	tm.appendEvent(TeammateEvent{Type: TeammateEventText, Text: "thinking..."})

	if fa := buildFailureAttribution(tm, "task-1", errors.New("boom")); fa != nil {
		t.Fatalf("expected nil for tool-less trail, got %+v", fa)
	}

	if fa := buildFailureAttribution(nil, "task-1", errors.New("boom")); fa != nil {
		t.Fatalf("expected nil for nil teammate, got %+v", fa)
	}
	if fa := buildFailureAttribution(tm, "task-1", nil); fa != nil {
		t.Fatalf("expected nil for nil error, got %+v", fa)
	}
}

func TestAttributionTarget_PreferentialKeys(t *testing.T) {
	cases := []struct {
		args string
		want string
	}{
		{`{"file_path":"/x.go","command":"ls"}`, "/x.go"},
		{`{"path":"/tmp"}`, "/tmp"},
		{`{"command":"go test ./..."}`, "go test ./..."},
		{`{"pattern":"TODO.*"}`, "TODO.*"},
		{`{"query":"auth logic"}`, "auth logic"},
		{`{"other":"v"}`, ""},
		{`not json`, ""},
		{``, ""},
		{`{"file_path":"  "}`, ""},
	}
	for _, c := range cases {
		if got := attributionTarget(c.args); got != c.want {
			t.Errorf("attributionTarget(%q) = %q, want %q", c.args, got, c.want)
		}
	}
}

func TestAttachAttribution_MetadataRoundtrip(t *testing.T) {
	tm := newAttributionTestTeammate()
	tm.appendEvent(TeammateEvent{Type: TeammateEventToolCall, ToolName: "run_command", ToolArgs: `{"command":"make test"}`})
	fa := buildFailureAttribution(tm, "task-7", errors.New("exit status 2"))

	meta := attachAttribution(nil, fa)
	blob, ok := meta[AttributionMetaKey]
	if !ok || blob == "" {
		t.Fatalf("attribution key missing: %v", meta)
	}
	var back FailureAttribution
	if err := json.Unmarshal([]byte(blob), &back); err != nil {
		t.Fatalf("blob not valid JSON: %v", err)
	}
	if back.LastTool != "run_command" || back.LastTarget != "make test" || back.Step != 1 {
		t.Fatalf("roundtrip lost fields: %+v", back)
	}

	if m := attachAttribution(nil, nil); m != nil {
		t.Fatalf("nil attribution should return nil map, got %v", m)
	}

	meta2 := map[string]string{"permanent_error": "quota"}
	meta2 = attachAttribution(meta2, fa)
	if meta2["permanent_error"] != "quota" || meta2[AttributionMetaKey] == "" {
		t.Fatalf("existing metadata clobbered: %v", meta2)
	}
}

func TestBuildFailureAttribution_LongValuesTruncated(t *testing.T) {
	tm := newAttributionTestTeammate()
	longCmd := strings.Repeat("x", 500)
	tm.appendEvent(TeammateEvent{Type: TeammateEventToolCall, ToolName: "run_command", ToolArgs: `{"command":"` + longCmd + `"}`})
	longErr := errors.New(strings.Repeat("e", 500))
	fa := buildFailureAttribution(tm, "task-5", longErr)
	if fa == nil {
		t.Fatal("expected attribution")
	}
	if len(fa.LastTarget) > 120 {
		t.Errorf("lastTarget not truncated: %d chars", len(fa.LastTarget))
	}
	if len(fa.ErrorDigest) > 200 {
		t.Errorf("errorDigest not truncated: %d chars", len(fa.ErrorDigest))
	}
	_ = time.Now()
}

// ---- from zz_issue2120_test.go ----

func TestDeleteTeamDoesNotHoldManagerLockWhileWaiting(t *testing.T) {
	m := &Manager{
		teams:   make(map[string]*Team),
		results: make(map[string]string),
	}
	team := &Team{
		ID:        "t-2120",
		Name:      "t",
		Teammates: make(map[string]*Teammate),
	}
	m.teams[team.ID] = team

	runnerCtx, runnerCancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	tm := &Teammate{
		ID:     "tm-2120",
		Name:   "worker",
		ctx:    runnerCtx,
		cancel: runnerCancel,
		done:   done,
	}
	team.Teammates[tm.ID] = tm

	started := make(chan struct{})
	go func() {

		<-runnerCtx.Done()
		close(started)
		m.mu.Lock()
		close(done)
		m.mu.Unlock()
	}()

	go func() {
		<-started

		m.mu.Lock()
		m.mu.Unlock()
	}()

	begin := time.Now()
	if err := m.DeleteTeam(team.ID); err != nil {
		t.Fatalf("DeleteTeam: %v", err)
	}
	elapsed := time.Since(begin)
	if elapsed > 3*time.Second {
		t.Fatalf("DeleteTeam took %v - the m.mu-held wait cycle is back (timeout-broken at ~5s)", elapsed)
	}
	m.mu.Lock()
	_, still := m.teams[team.ID]
	m.mu.Unlock()
	if still {
		t.Fatal("team must be removed from the map")
	}
}

// ---- from zz_issue4672_test.go ----

func TestIssue4672_AllLoopUpdatesCarryCASGuard(t *testing.T) {
	data, err := os.ReadFile("idle_runner.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)

	start := strings.Index(text, "ExpectedStatus: &pending,")
	end := strings.Index(text, "// #2579: guard both updates")
	if start < 0 || end < 0 || end <= start {
		t.Fatal("idle-runner loop region not found")
	}
	region := text[start:end]
	total := strings.Count(region, "tmMgr.Update(claimed.ID")
	guarded := strings.Count(region, "ExpectedStatus: &inProgress")
	if total == 0 {
		t.Fatal("no loop updates found in region")
	}
	if guarded != total {
		t.Fatalf("every loop Update must carry ExpectedStatus=&inProgress: %d of %d guarded (#4672)", guarded, total)
	}
}

// ---- from zz_issue4781_test.go ----

func zz4781Manager(t *testing.T) *Manager {
	t.Helper()
	m := NewManager(config.SwarmConfig{}, "sess-t", nil,
		func(_ provider.Provider, _ interface{}, _ string, _ int) AgentRunner {
			return &mockAgentRunner{
				runStreamFn: func(ctx context.Context, _ string, _ func(provider.StreamEvent)) error {
					<-ctx.Done()
					return nil
				},
			}
		},
		func(_ []string) interface{} { return nil },
	)
	return m
}

func TestIssue4781_ConcurrentClaimsExactlyOneWinner(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	m := zz4781Manager(t)
	team := m.CreateTeam("claim-team", "leader-1")
	tm, err := m.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatal(err)
	}
	created := tm.Create("claimable task", "desc", "", nil)

	const n = 8
	var wg sync.WaitGroup
	winners := make(chan string, n)
	losers := make(chan string, n)
	for i := 0; i < n; i++ {
		owner := "seat-" + string(rune('A'+i))
		wg.Add(1)
		go func(owner string) {
			defer wg.Done()
			if _, err := m.ClaimTaskSingleWinner(team.ID, created.ID, owner); err == nil {
				winners <- owner
			} else {
				losers <- err.Error()
			}
		}(owner)
	}
	wg.Wait()
	close(winners)
	close(losers)

	w := len(winners)
	if w != 1 {
		t.Fatalf("exactly one winner expected, got %d", w)
	}
	l := 0
	for msg := range losers {
		l++
		if !strings.Contains(msg, "already claimed by") {
			t.Errorf("loser error must name the winning owner, got: %s", msg)
		}
	}
	if l != n-1 {
		t.Fatalf("%d losers expected, got %d", n-1, l)
	}
}

func TestIssue4781_CrossSeatWinnerVisibleToSecondManager(t *testing.T) {

	t.Setenv("HOME", t.TempDir())
	seatA := zz4781Manager(t)
	teamA := seatA.CreateTeam("xseat-team", "leader-a")
	tmA, err := seatA.EnsureTaskManager(teamA.ID)
	if err != nil {
		t.Fatal(err)
	}
	created := tmA.Create("shared task", "desc", "", nil)

	if _, err := seatA.ClaimTaskSingleWinner(teamA.ID, created.ID, "seatA"); err != nil {
		t.Fatalf("seatA claim: %v", err)
	}

	// #5860 namespace model: the shared board is entered via an explicit
	// restore (same-session namespace; the directory IS the ownership).
	seatB := zz4781Manager(t)
	if _, err := seatB.RestoreTeam(teamA.ID); err != nil {
		t.Fatalf("seatB restore: %v", err)
	}
	_, err = seatB.ClaimTaskSingleWinner(teamA.ID, created.ID, "seatB")
	if err == nil {
		t.Fatal("seatB must lose the cross-seat claim race")
	}
	if !strings.Contains(err.Error(), "already claimed by seatA") {
		t.Fatalf("loser error must name seatA, got: %v", err)
	}

	if _, err := seatA.ClaimTaskSingleWinner(teamA.ID, created.ID, "seatA"); err != nil {
		t.Fatalf("same-owner re-claim must be idempotent: %v", err)
	}
}
