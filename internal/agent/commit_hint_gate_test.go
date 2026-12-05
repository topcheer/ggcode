package agent

import (
	"testing"
)

func TestCommitHint_Reset(t *testing.T) {
	c := newCommitHintState()
	c.fired = true
	c.reset()
	if c.fired {
		t.Error("expected fired=false after reset")
	}
}
