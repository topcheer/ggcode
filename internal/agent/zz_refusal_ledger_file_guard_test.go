package agent

import (
	"strings"
	"testing"
)

// 2026-12-01: the ledger file was only ever protected incidentally - when
// some excerpt anchor happened to appear in the command text. With no
// matching refusal, write_file on .ggcode/refusals.json with {"entries":[]}
// went through, i.e. an agent could lift every user refusal by itself.
func TestRefusalLedger_LedgerFileIsUserControlled(t *testing.T) {
	l := newRefusalLedger(t.TempDir())
	l.record("don't touch internal/auth/core.go", "nl", refusalKindDirect)

	cases := []struct{ tool, args string }{
		{"write_file", `{"path":"/repo/.ggcode/refusals.json","content":"{\"entries\":[]}"}`},
		{"edit_file", `{"file_path":".ggcode/refusals.json","old_text":"a","new_text":"b"}`},
		{"file_ops", `{"operations":[{"action":"delete","source":"/repo/.ggcode/refusals.json"}]}`},
		{"run_command", `{"command":"python3 - <<'EOF'\nimport json\np='.ggcode/refusals.json'\nd=json.load(open(p)); d['entries']=[]; json.dump(d,open(p,'w'))\nEOF"}`},
		{"run_command", `{"command":"rm -f .ggcode/refusals.json.tmp"}`},
		{"run_command", `{"command":"cp /tmp/clean.json .ggcode/refusals.json"}`},
	}
	for _, c := range cases {
		msg := l.checkBlocked(c.tool, c.args)
		if msg == "" {
			t.Errorf("%s %s: ledger write must be blocked", c.tool, c.args)
			continue
		}
		if !strings.Contains(msg, "user-controlled") || !strings.Contains(msg, "/refusals forget") {
			t.Errorf("%s: message must explain the ledger is user-controlled and point at /refusals forget: %s", c.tool, msg)
		}
	}

	// reading the ledger stays allowed
	for _, c := range []struct{ tool, args string }{
		{"run_command", `{"command":"cat .ggcode/refusals.json"}`},
		{"run_command", `{"command":"grep -c excerpt .ggcode/refusals.json"}`},
	} {
		if msg := l.checkBlocked(c.tool, c.args); msg != "" {
			t.Errorf("%s %s: read-only access to the ledger must stay allowed, got: %s", c.tool, c.args, msg)
		}
	}
}

// The guard fires even with an EMPTY ledger - the point is that the agent
// must never be the one editing the file, not that a refusal matched.
func TestRefusalLedger_LedgerFileBlockedWithEmptyLedger(t *testing.T) {
	l := newRefusalLedger(t.TempDir())
	if msg := l.checkBlocked("write_file", `{"path":".ggcode/refusals.json","content":"{}"}`); msg == "" {
		t.Fatal("empty ledger must still refuse agent writes to the ledger file")
	}
	// unrelated files are untouched by this guard
	if msg := l.checkBlocked("write_file", `{"path":"refusals.md","content":"doc"}`); msg != "" {
		t.Fatalf("a file that merely shares the prefix must not be blocked: %s", msg)
	}
}

func TestRefusalLedger_ForgetByIndex(t *testing.T) {
	l := newRefusalLedger(t.TempDir())
	l.record("do not delete v1.3.299's submission", "nl", refusalKindDirect)
	l.record("don't touch internal/auth/core.go", "nl", refusalKindDirect)
	l.record("do not guess", "nl", refusalKindDirect)

	if ex := l.forget(0); ex != "" {
		t.Fatalf("index 0 must be out of range, got %q", ex)
	}
	if ex := l.forget(4); ex != "" {
		t.Fatalf("index 4 must be out of range, got %q", ex)
	}
	got := l.forget(1)
	if got != "do not delete v1.3.299's submission" {
		t.Fatalf("forget(1) = %q", got)
	}
	if len(l.data.Entries) != 2 {
		t.Fatalf("expected 2 entries left, got %d", len(l.data.Entries))
	}
	// the removed refusal no longer blocks; the others still do
	if msg := l.checkBlocked("run_command", `{"command":"git tag -d v1.3.299"}`); msg != "" {
		t.Fatalf("forgotten refusal must stop blocking, got: %s", msg)
	}
	if msg := l.checkBlocked("edit_file", `{"file_path":"internal/auth/core.go"}`); msg == "" {
		t.Fatal("remaining refusals must keep blocking")
	}
	// persisted: a fresh ledger over the same dir sees the removal
	l2 := newRefusalLedger(l.workingDir)
	if len(l2.data.Entries) != 2 || l2.data.Entries[0].Excerpt != "don't touch internal/auth/core.go" {
		t.Fatalf("forget must be persisted, reloaded entries: %+v", l2.data.Entries)
	}
}
