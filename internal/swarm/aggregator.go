package swarm

import (
	"regexp"
)

var resultFilePathRe = regexp.MustCompile(`[\w./-]+\.(?:go|ts|tsx|js|py|md|json|yaml|yml|toml|rs|java|rb|c|cpp|h|sh)`)

type AggregateReport struct {
	Fused             string
	Files             []string            // sorted union of referenced files
	Conflicts         []AggregateConflict // same path, multiple teammates
	TeammateCount     int
	NeedsAdjudication bool
}

type AggregateConflict struct {
	Path      string
	Teammates []string
}
