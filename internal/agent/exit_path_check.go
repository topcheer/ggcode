package agent

const (
	exitPathMaxNesting  = 3
	exitPathMaxWarnings = 4
)

type exitPathIssue struct {
	kind    string
	line    int
	message string
}

// #5021: the Go spec lists a call to the builtin panic as a
// terminating statement; the warning text already promises it.
