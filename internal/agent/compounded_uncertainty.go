package agent

const (
	perStepReliability = 0.85

	uncertaintyAlertThreshold = 5.5

	weightHedging        = 1.0
	weightUnverifiedSucc = 1.5
	weightFalsePremise   = 2.0
)

type compoundedUncertaintyState struct {
	totalWeight float64
	fired       bool
}

func newCompoundedUncertaintyState() *compoundedUncertaintyState {
	return &compoundedUncertaintyState{}
}

func (s *compoundedUncertaintyState) reset() {
	s.totalWeight = 0
	s.fired = false
}

func (a *Agent) recordUncertainty(_ string, weight float64) {
	if a.compoundedUncert == nil {
		return
	}
	a.compoundedUncert.totalWeight += weight
}
