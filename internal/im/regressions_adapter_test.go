// adapter regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package im

import (
	"os"
	"strings"
	"testing"
)

// ---- from zz_issue2731_test.go ----

func TestIssue2731ClosedAdapterRefusesNewRelay(t *testing.T) {
	a := &nostrAdapter{name: "probe"}
	a.Close()

	err := a.connectRelay(t.Context(), "wss://relay.invalid.invalid")
	if err == nil {
		t.Fatalf("closed adapter accepted a new relay")
	}
	if !strings.Contains(err.Error(), "closed") {
		t.Fatalf("error should name the closed state, got: %v", err)
	}
	a.mu.Lock()
	conns := len(a.relayConns)
	connected := a.connected
	a.mu.Unlock()
	if conns != 0 || connected != 0 {
		t.Fatalf("closed adapter recorded state: conns=%d connected=%d", conns, connected)
	}
}

// ---- from zz_issue556_test.go ----

func TestIssue556BindAdapterContractNote(t *testing.T) {
	src := readFileString556(t, "runtime_bindings.go")
	for _, marker := range []string{
		"#556 contract note",
		"desktop/wailskit/im.go",
		"BindAdapterToWorkspace",
	} {
		if !strings.Contains(src, marker) {
			t.Fatalf("contract note missing marker %q in runtime_bindings.go", marker)
		}
	}
}

func readFileString556(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Skipf("cannot read %s: %v", name, err)
	}
	return string(data)
}
