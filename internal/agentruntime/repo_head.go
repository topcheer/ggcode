package agentruntime

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/vcs"
)

// lastLoggedRepoHead suppresses repeated repo-head log lines when the
// periodic collector refreshes without a change (ring-noise control). The
// collector and the prompt builders render from several goroutines, so it is
// guarded by its own mutex rather than read and written in the open.
var (
	lastLoggedRepoHeadMu sync.Mutex
	lastLoggedRepoHead   string
)

// noteRepoHeadLogged reports whether ref is a change from the last logged
// head and records it; only the first caller to present a new ref gets true.
func noteRepoHeadLogged(ref string) bool {
	lastLoggedRepoHeadMu.Lock()
	defer lastLoggedRepoHeadMu.Unlock()
	if ref == lastLoggedRepoHead {
		return false
	}
	lastLoggedRepoHead = ref
	return true
}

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
