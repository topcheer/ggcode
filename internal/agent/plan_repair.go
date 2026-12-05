package agent

// Plan-repair verdicts (#plan-repair-verdict, P1). Plan monitoring used to be
// fire-once prose: a single unaddressed-items warning per run, then silence,
// even when drift persisted or deepened. Frontier practice (ContextFlow
// arXiv:2605.19314 scoped updates; PhyAgentOS arXiv:2607.16636 three-value
// verdicts) models monitoring as a state machine: keep watching, and
// escalate when drift persists across consecutive checks.
type planVerdict int

const (
	verdictContinue planVerdict = iota // first stall: plain re-nudge
	verdictRepair                      // persistent drift: demand a revised plan
	verdictAbandon                     // deep stall: hand the decision to the user
)

const (
	// pdMaxVerdicts caps total emitted verdicts per run so a doomed loop
	// cannot spam (continue -> repair -> abandon, then silence).
	pdMaxVerdicts = 3

	// pdStallThreshold: unaddressed ratio at or above this counts as a
	// stalled check.
	pdStallThreshold = 0.5
)
