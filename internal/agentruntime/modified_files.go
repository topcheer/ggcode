package agentruntime

import (
	"context"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/vcs"
)

const (
	modifiedFilesMax     = 20
	modifiedFilesTimeout = 2 * time.Second
)

// modifiedFilesSection renders "## Modified files" for one-shot prompts
// (sub-agent prompts): frozen at build time. The interactive system head
// leaves it out - the uncommitted set changes on every edit and would rewrite
// the cached prefix - and carries the live state in the per-turn tail
// instead (see VolatileRepoState).
func modifiedFilesSection(workingDir string) string {
	return computeModifiedFilesSection(workingDir)
}

func computeModifiedFilesSection(workingDir string) string {
	if strings.TrimSpace(workingDir) == "" {
		return ""
	}

	v := vcs.Detect(workingDir)
	if v == nil {
		return ""
	}

	ctx, cancel := context.WithTimeout(context.Background(), modifiedFilesTimeout)
	defer cancel()

	lines, _ := modifiedStatusLines(ctx, v, workingDir)
	return renderModifiedFilesSection(lines)
}
