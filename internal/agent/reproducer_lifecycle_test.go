package agent

import (
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

func TestReproducerLifecycleReset(t *testing.T) {
	s := newReproducerLifecycleState()
	s.hasReproducer = true
	s.editedAfterReproducer = true
	s.warned = true
	s.reset()
	if s.hasReproducer || s.editedAfterReproducer || s.warned {
		t.Fatal("reset did not clear state")
	}
}

func TestReproducerLifecycleTextIntent(t *testing.T) {
	s := newReproducerLifecycleState()

	s.observeText(1, "Let me write a script to reproduce the error", true, "")
	if !s.hasReproducer {
		t.Fatal("expected hasReproducer=true from text intent")
	}
}

func TestReproducerLifecycleNoFalseTriggerOnReadTools(t *testing.T) {
	s := newReproducerLifecycleState()

	s.observeToolCalls(1, []string{"read_file"}, []string{`{"path":"src/main.go"}`})
	if s.hasReproducer {
		t.Fatal("read_file should not establish reproducer")
	}
	if s.editedAfterReproducer {
		t.Fatal("read_file should not count as edit")
	}
}

func TestReproducerLifecycleNodeReproducer(t *testing.T) {
	s := newReproducerLifecycleState()
	s.observeText(1, "Reproducing the crash now.", true, "")
	s.observeText(1, "Reproducing the crash now.", false, "")
	s.observeToolCalls(1, []string{"run_command"}, []string{`{"command":"node test_bug.js"}`})
	if !s.hasReproducer {
		t.Fatal("node script should establish reproducer")
	}
}

func TestReproducerLifecycleGoRunReproducer(t *testing.T) {
	s := newReproducerLifecycleState()
	s.observeText(1, "Reproducing the bug now.", true, "")
	s.observeText(1, "Reproducing the bug now.", false, "")
	s.observeToolCalls(1, []string{"run_command"}, []string{`{"command":"go run repro.go"}`})
	if !s.hasReproducer {
		t.Fatal("go run script should establish reproducer")
	}
}

func TestExtractToolNamesAndInputs(t *testing.T) {
	calls := []provider.ToolCallDelta{
		{Name: "run_command", Arguments: []byte(`{"command":"echo hi"}`)},
		{Name: "edit_file", Arguments: []byte(`{"file_path":"x.go"}`)},
	}
	names, inputs := extractToolNamesAndInputs(calls)
	if len(names) != 2 || names[0] != "run_command" || names[1] != "edit_file" {
		t.Fatalf("unexpected names: %v", names)
	}
	if len(inputs) != 2 || inputs[0] != `{"command":"echo hi"}` {
		t.Fatalf("unexpected inputs: %v", inputs)
	}
}

func TestObserveTextRequiresRunTool(t *testing.T) {
	s := newReproducerLifecycleState()
	s.observeText(1, "let me reproduce this bug", false, "")
	if s.hasReproducer {
		t.Fatal("text path must not establish REPRO without a run tool")
	}
	s.observeText(2, "let me reproduce this bug", true, "")
	if !s.hasReproducer {
		t.Fatal("text path with run tool must establish REPRO")
	}
}

func TestReproducerRerunMatchesContract(t *testing.T) {
	cases := []struct {
		name         string
		inp, snippet string
		want         bool
	}{
		{"empty input", "", "python3 repro.py", false},
		{"unrelated script vs command snippet", "node test/unit/foo.test.js", "python3 repro_bug.py", false},
		{"same script", "python3 repro_bug.py", "python3 repro_bug.py", true},
		{"same script path variant", "cd /tmp && python3 repro_bug.py", "python3 repro_bug.py", true},
		{"non-script command vs snippet", "git diff", "python3 repro_bug.py", false},
		{"loose shape on empty snippet", "bash anything.sh", "", true},
		{"non-script on empty snippet", "git diff", "", false},
	}
	for _, tc := range cases {
		if got := reproducerRerunMatches(tc.inp, tc.snippet); got != tc.want {
			t.Errorf("%s: reproducerRerunMatches(%q, %q) = %v, want %v", tc.name, tc.inp, tc.snippet, got, tc.want)
		}
	}
}
