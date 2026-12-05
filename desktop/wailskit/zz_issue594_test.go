//go:build goolm

package wailskit

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestIssue594_SaveSessionDeadMethodRemoved(t *testing.T) {
	f, err := os.ReadFile("chat.go")
	if err != nil {
		t.Fatalf("read chat.go: %v", err)
	}
	if strings.Contains(string(f), "func (b *ChatBridge) saveSession()") {
		t.Fatal("dead saveSession method still present")
	}
	_ = context.Background
}
