package memory

import (
	"regexp"
)

const conventionDriftCap = 5

var makeTargetLine = regexp.MustCompile(`^make\s+([a-zA-Z0-9_.-]+)\s*$`)

var scriptLine = regexp.MustCompile(`^(?:bash|sh)\s+(\.?/?[\w./-]+\.(?:sh|bash))`)

var makefileTargetLine = regexp.MustCompile(`^([a-zA-Z0-9_.%-]+)\s*:(?:[^=].*)?$`)
