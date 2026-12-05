package agent

import (
	"strings"
	"testing"
)

func TestZZLeaveAloneAnchorSurface(t *testing.T) {
	if got := refusalTargets("leave config.yaml alone, please"); !strings.Contains(strings.Join(got, ","), "config.yaml") {
		t.Fatalf("file object must anchor config.yaml, got %v", got)
	}
	if got := refusalTargets("leave main.go alone, please"); !strings.Contains(strings.Join(got, ","), "main.go") {
		t.Fatalf("go file object must anchor main.go, got %v", got)
	}
	if got := refusalTargets("leave them alone, please"); len(got) != 0 {
		t.Fatalf("pronoun object must anchor nothing, got %v", got)
	}
	if got := refusalTargets("leave that alone, please"); len(got) != 0 {
		t.Fatalf("'that' must anchor nothing, got %v", got)
	}
}

func TestZZLeaveAloneBlocksLikeDontTouch(t *testing.T) {
	l := newRefusalLedger(t.TempDir())
	l.record("leave config.yaml alone, please", "nl", refusalKindDirect)
	if msg := l.checkBlocked("edit_file", `{"file_path":"/repo/config.yaml"}`); msg == "" {
		t.Fatal("leave-alone refusal must block edit of the named file")
	}
}
