package agentruntime

import (
	"context"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/vcs"
)

// lastLoggedRepoHead suppresses repeated repo-head log lines when the
// periodic collector refreshes without a change (ring-noise control).
var lastLoggedRepoHead string

const repoHeadSectionTimeout = 2 * time.Second

func repoHeadSection(workingDir string) string {
	return computeRepoHeadSection(workingDir)
}

// computeRepoHeadSection renders the single-line repo HEAD marker.
//
// Deliberately NOT a commit-message list: the old "Recent commits" block was
// volatile, frozen-at-build content that was routinely misread as current
// main state (shared-checkout-context-snapshot-trap) and invalidated the
// system-prompt cache tail on every merge. One stable-format line keeps the
// change-detection signal (branch@sha + upstream behind-count) while commit
// context stays on-demand via the git_log tool (#5370).
//
// It is frozen at build time, so only one-shot prompts carry it (sub-agent
// prompts). The interactive system head leaves it out: the head is rebuilt
// and byte-compared at every run start, and a commit or checkout in an open
// session would rewrite the cached prefix. There the live state rides the
// per-turn tail instead - see VolatileRepoState.
func computeRepoHeadSection(workingDir string) string {
	if strings.TrimSpace(workingDir) == "" {
		return ""
	}

	v := vcs.Detect(workingDir)
	if v == nil {
		return ""
	}

	ctx, cancel := context.WithTimeout(context.Background(), repoHeadSectionTimeout)
	defer cancel()

	rs := repoState{}
	rs.ref, rs.behind = repoHeadRef(ctx, v, workingDir)
	return renderRepoHeadSection(rs)
}
