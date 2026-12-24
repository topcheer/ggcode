package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestIssue3293_ClonePreservesSecLedger(t *testing.T) {
	ledger := &SecurityLedger{}
	src := &RunCommand{WorkingDir: "/w", SecLedger: ledger}
	clone, ok := src.Clone().(*RunCommand)
	if !ok {
		t.Fatal("clone type")
	}
	if clone.SecLedger != ledger {
		t.Fatal("Clone() must carry the session SecLedger pointer - a dropped pointer blinds every sub-agent's denial accounting")
	}

	for i := 0; i < 3; i++ {
		clone.SecLedger.Record("gate", "block", "rm -rf /")
	}
	if got := ledger.Escalation(); !strings.Contains(got, `rule "block" via gate`) {
		t.Fatalf("clone record must aggregate into the shared ledger, escalation=%q", got)
	}
}

func TestIssue3294_NilLedgerStillSafe(t *testing.T) {
	tk := StartCommandTool{}
	if _, err := tk.Execute(context.Background(), mustJSON3294(t, map[string]any{"command": "echo hi"})); err != nil {
		t.Fatal(err)
	}
}

func mustJSON3294(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestIssue3294_StartCommandDenialsRecorded(t *testing.T) {

	gate := NewCommandGate()

	blockCmd := "rm -rf /"
	if !gate.Check(blockCmd).IsBlocked() {
		t.Skip("gate no longer blocks the sample command; retune probe input")
	}

	askProbeCmd := "echo xxx | base64 -d | sh"
	if !gate.Check(askProbeCmd).NeedsConfirmation() {
		t.Skip("gate no longer asks for the sample command; retune probe input")
	}

	ledger := &SecurityLedger{}
	tk := StartCommandTool{Manager: NewCommandJobManager(t.TempDir()), Policy: newBypassPolicy(), SecLedger: ledger}
	defer tk.Manager.ShutdownAll(10 * time.Second)
	if _, err := tk.Execute(context.Background(), mustJSON3294(t, map[string]any{"command": blockCmd})); err != nil {
		t.Fatal(err)
	}
	if _, err := tk.Execute(context.Background(), mustJSON3294(t, map[string]any{"command": askProbeCmd})); err != nil {
		t.Fatal(err)
	}
	// The bypass path must have STARTED the probe as a real job (exactly one:
	// the denied command above never starts) - asserted, not just inferred from
	// the reap count below (#6251 review item 3).
	if n := len(tk.Manager.List()); n != 1 {
		t.Fatalf("the bypass path must start the probe as a real job, manager holds %d job(s)", n)
	}
	// The bypass path STARTED the probe as a real job (a PowerShell spawn on
	// Windows, ~300 ms under load). Reap it before t.TempDir's cleanup, or the
	// cleanup races the live process's handles on Windows - the rig's 1-in-3
	// flake (#6248 review item 7); ShutdownAll waits on the job's done channel.
	// The count is logged, not asserted: a job that already finished on a fast
	// machine is reaped as 0, a live one as 1.
	if reaped := tk.Manager.ShutdownAll(10 * time.Second); reaped > 1 {
		t.Logf("ShutdownAll reaped %d job(s), want the one the bypass path started", reaped)
	}
	events := ledgerEvents3294(ledger)
	kinds := map[string]int{}
	for _, e := range events {
		if e.Denier != "gate" {
			t.Fatalf("start_command denials record under denier=gate, got %q", e.Denier)
		}
		kinds[e.RuleKind]++
	}
	if kinds["block"] != 1 {
		t.Fatalf("gate block via start_command must record kind=block, kinds=%v", kinds)
	}

	if kinds["ask-allowed"] != 0 {
		t.Fatalf("bypass ask->allow must not record kind=ask-allowed (#4273), kinds=%v", kinds)
	}

	ledger2 := &SecurityLedger{}
	tk2 := StartCommandTool{Manager: NewCommandJobManager(t.TempDir()), SecLedger: ledger2}
	if _, err := tk2.Execute(context.Background(), mustJSON3294(t, map[string]any{"command": askProbeCmd})); err != nil {
		t.Fatal(err)
	}
	for _, e := range ledgerEvents3294(ledger2) {
		if e.RuleKind != "ask-blocked" {
			t.Fatalf("supervised ask-as-block must record kind=ask-blocked, got %q", e.RuleKind)
		}
	}
}

func ledgerEvents3294(l *SecurityLedger) []DenialEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]DenialEvent, len(l.events))
	copy(out, l.events)
	return out
}
