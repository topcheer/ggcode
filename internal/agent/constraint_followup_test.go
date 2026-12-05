package agent

import (
	"testing"
)

func TestFollowupReset(t *testing.T) {
	f := newConstraintFollowupState()
	f.round = 2
	f.finalNotice = true
	f.reset()
	if f.round != 0 || f.finalNotice {
		t.Fatal("reset must clear round and finalNotice")
	}
}
