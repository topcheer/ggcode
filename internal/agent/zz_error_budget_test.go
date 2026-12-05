package agent

import ()

// alwaysFailTool fails every call; the provider keeps issuing one call per turn.
type alwaysFailTool struct{ calls int32 }

// errorStormProvider emits one always_fail tool call per turn for the first
// `calls` turns, then a plain text turn (the model's own end of run).
type errorStormProvider struct {
	mockProvider
	calls int32
	turns int32
}

// The SLO error budget is a statistic, not a gate: a run where nearly every
// tool call fails must never receive "[error-budget]" steering (fast-burn
// warning or "BUDGET EXHAUSTED ... ask the user") and must never be stopped
// by it. The model decides when to stop retrying.

// TestErrorStormRunIsNeverSteeredByBudget drives a real run with 25
// consecutive failing tool calls: the old breaker fired after ~10 and told
// the model to stop and ask the user; now nothing is injected and the run
// ends on the model's own final text turn.

// The SLO error budget is a statistic, not a gate: a run where nearly every
// tool call fails must never receive "[error-budget]" steering (fast-burn
// warning or "BUDGET EXHAUSTED ... ask the user") and must never be stopped
// by it. The model decides when to stop retrying.

// TestErrorStormRunIsNeverSteeredByBudget drives a real run with 25
// consecutive failing tool calls: the old breaker fired after ~10 and told
// the model to stop and ask the user; now nothing is injected and the run
// ends on the model's own final text turn.
