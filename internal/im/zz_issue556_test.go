package im

import (
	"os"
	"strings"
	"testing"
)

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
