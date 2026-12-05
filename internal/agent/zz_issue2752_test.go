package agent

import (
	"testing"
)

func TestIssue2752LsEchoDoNotDischarge(t *testing.T) {
	s := newReproducerLifecycleState()

	s.observeText(1, "Let me build a reproducer for this.", false, "")
	s.observeToolCalls(1, []string{"run_command"}, []string{"node crash.js"})
	s.observeToolCalls(2, []string{"write_file"}, []string{"internal/foo.go"})
	for _, cmd := range []string{"ls -la", "echo done", "cat internal/foo.go"} {
		s.observeToolCalls(3, []string{"run_command"}, []string{cmd})
		if s.reranAfterEdit {
			t.Fatalf("%q must NOT count as reproducer re-run", cmd)
		}
	}
}

func TestIssue2752StartCommandValidatedToo(t *testing.T) {
	s := newReproducerLifecycleState()

	s.observeText(1, "Let me build a reproducer for this.", false, "")
	s.observeToolCalls(1, []string{"run_command"}, []string{"python3 repro.py"})
	s.observeToolCalls(2, []string{"edit_file"}, []string{"src/main.go"})

	s.observeToolCalls(3, []string{"start_command"}, []string{"watch ls"})
	if s.reranAfterEdit {
		t.Fatal("unrelated start_command must NOT count as re-run")
	}

	s.observeToolCalls(4, []string{"start_command"}, []string{"python3 repro.py"})
	if !s.reranAfterEdit {
		t.Fatal("start_command re-running the reproducer must discharge")
	}
}

func TestIssue2752SnippetOverlapFallback(t *testing.T) {
	s := newReproducerLifecycleState()

	s.observeText(1, "Let me build a reproducer for this.", false, "")

	s.observeToolCalls(1, []string{"run_command"}, []string{"go run ./cmd/reprogo/main.go"})
	s.observeToolCalls(2, []string{"edit_file"}, []string{"main.go"})

	s.observeToolCalls(3, []string{"run_command"}, []string{"go run ./cmd/reprogo"})
	if !s.reranAfterEdit {
		t.Fatal("snippet token overlap should discharge the obligation")
	}
}
