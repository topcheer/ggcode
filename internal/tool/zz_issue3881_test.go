//go:build linux

package tool

import (
	"strings"
	"testing"
)

func TestIssue3881X11DragArgsChainedWithSync(t *testing.T) {
	args := x11DragArgs(10, 20, 30, 40)

	joined := strings.Join(args, " ")
	want := "mousemove --sync 10 20 mousedown 1 mousemove --sync 30 40 mouseup 1"
	if joined != want {
		t.Fatalf("x11DragArgs = %q, want %q", joined, want)
	}

	if got := strings.Count(joined, "--sync"); got != 2 {
		t.Fatalf("expected exactly 2 --sync flags (one per move), got %d in %q", got, joined)
	}

	if !strings.HasSuffix(joined, "mouseup 1") {
		t.Fatalf("drag must end with mouseup, got %q", joined)
	}
}
