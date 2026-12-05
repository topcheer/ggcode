package agent

type commitHintState struct {
	fired bool
}

func newCommitHintState() *commitHintState {
	return &commitHintState{}
}

func (c *commitHintState) reset() {
	c.fired = false
}
