package agent

type draftPRHintState struct {
	fired bool
}

func newDraftPRHintState() *draftPRHintState {
	return &draftPRHintState{}
}

func (d *draftPRHintState) reset() {
	d.fired = false
}
