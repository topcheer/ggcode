package agent

import "testing"

// #5130: three detector-rot faces.
// Face 1 - verifyHint: "go test -race" is a real test runner; the table
// carried a malformed dead key ("go test-race": false) that nobody types.
// Face 2 (user sentiment) was removed with the sentiment escalation.
// Face 3 lives in internal/tool/edit_file.go (declaration-line matcher).

func TestIssue5130GoTestRaceIsVerifyCommand(t *testing.T) {
	if !isVerifyCommandSegment("go test -race ./internal/agent/") {
		t.Error("go test -race must be recognized as a verify command (#5130 Face 1)")
	}
	if isVerifyCommandSegment("go test-race ./x/") {
		t.Error("malformed dead key go test-race must no longer match anything")
	}
}

// Table sweep guard (hardening suggested in #5130 thread by fixer + QA):
// verifyCommands' bool values are never read (the only consumer iterates
// keys), so a behavior test cannot catch a false dead key re-entering the
// table. Assert the invariant directly: every entry is true.
func TestIssue5130VerifyTableNoDeadEntries(t *testing.T) {
	for cmd, ok := range verifyCommands {
		if !ok {
			t.Errorf("verifyCommands entry %q is false: dead key (values are never read; #5130 Face 1 rot class)", cmd)
		}
	}
}
