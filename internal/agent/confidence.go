package agent

const (
	confidenceWarnThreshold = 30

	confidenceMinCalls = 5

	momentumWindowSize = 5
)

type confidenceState struct {
	totalCalls   int
	successCount int
	failureCount int

	editAttempts int
	editSuccess  int

	uniqueTools map[string]bool
	uniqueFiles map[string]bool

	recentResults []bool

	consecutiveErrors int
	maxErrorCluster   int
	lastWasError      bool

	// lastLogprob: language-model turn confidence (avg token logprob) fed
	// in from the stream done event; previously a debug-only orphan
	// (#uncertainty-loop P1). nil = provider did not report.
	lastLogprob *float64
}

func newConfidenceState() *confidenceState {
	return &confidenceState{
		uniqueTools: make(map[string]bool),
		uniqueFiles: make(map[string]bool),
	}
}

func (c *confidenceState) reset() {
	c.totalCalls = 0
	c.successCount = 0
	c.failureCount = 0
	c.editAttempts = 0
	c.editSuccess = 0
	c.uniqueTools = make(map[string]bool)
	c.uniqueFiles = make(map[string]bool)
	c.recentResults = c.recentResults[:0]
	c.consecutiveErrors = 0
	c.maxErrorCluster = 0
	c.lastWasError = false
	c.lastLogprob = nil
}

func (c *confidenceState) recordResult(toolName string, isError bool, fileHint string) {
	c.totalCalls++

	if isError {
		c.failureCount++
		c.consecutiveErrors++
		if c.consecutiveErrors > c.maxErrorCluster {
			c.maxErrorCluster = c.consecutiveErrors
		}
		c.lastWasError = true
	} else {
		c.successCount++
		c.consecutiveErrors = 0
		c.lastWasError = false
	}

	c.uniqueTools[toolName] = true

	if fileHint != "" {
		c.uniqueFiles[fileHint] = true
	}

	if isEditTool(toolName) {
		c.editAttempts++
		if !isError {
			c.editSuccess++
		}
	}

	c.recentResults = append(c.recentResults, !isError)
	if len(c.recentResults) > momentumWindowSize {
		c.recentResults = c.recentResults[1:]
	}
}

// maybeIntervene (the "[trajectory confidence: N/100] ... N consecutive
// errors detected" steering message) was removed as dead code: it had no
// caller left, and it was a counter-driven "step back" nudge - the model
// decides when an approach is not working. score() is kept: it feeds the
// confidence statistics.

func isEditTool(toolName string) bool {
	return sourceMutatingTools[toolName]
}
