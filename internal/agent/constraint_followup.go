package agent

import (
	"regexp"
	"sync"
)

const constraintFollowupMaxRounds = 2

type constraintFollowupState struct {
	mu          sync.Mutex
	round       int
	finalNotice bool
}

func newConstraintFollowupState() *constraintFollowupState {
	return &constraintFollowupState{}
}

func (c *constraintFollowupState) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.round = 0
	c.finalNotice = false
}

var verdictLineRe = regexp.MustCompile(`(?m)^\s*(?:\d{1,3}[.)、]\s*)?\**\[(not done|done)\]\**\s*(.*)$`)

type unmetItem struct {
	Num  int
	Text string
}
