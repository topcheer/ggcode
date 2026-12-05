package agent

const (
	docDriftMinGoFiles = 3
)

type docDriftState struct {
	fired bool
}

func newDocDriftState() *docDriftState { return &docDriftState{} }

func (s *docDriftState) reset() { s.fired = false }
