package agentruntime

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/util"
	"github.com/topcheer/ggcode/internal/vcs"
)

// Live repository state (branch, HEAD, uncommitted files) changes while a
// session is open. It used to ride the system head, which is rebuilt and
// byte-compared at every run start, so any commit, checkout or edit rewrote
// the cached prefix and invalidated the whole history. It now renders as a
// per-turn tail paragraph (agent.AddTurnContextSection): an append that is
// re-attached only when the text changes.
//
// Rendering must be deterministic for unchanged state - the tail mechanism
// compares the text to decide whether to re-attach.

const (
	// repoStateTimeout budgets the whole git pass. It replaces two sections
	// that each had their own budget, so it gets their sum: a slow
	// repository must not time out more often than before.
	repoStateTimeout = repoHeadSectionTimeout + modifiedFilesTimeout

	// RepoStateTailName is the AddTurnContextSection name of the live
	// repo-state paragraph.
	RepoStateTailName = "repo-state"
)

// repoState is the value-level snapshot the head sections and the tail
// paragraph are rendered from.
type repoState struct {
	ref string // branch@sha, "detached@sha", or "" when unknown

	behind int // commits behind upstream; 0 when even or unknown

	modified []string // porcelain status lines, harness state filtered

	// statusKnown is false when git status failed: "no changes" and
	// "could not read the status" must not render the same way.
	statusKnown bool
}

// collectRepoState reads the live repository state of workingDir. It returns
// the zero value outside a repository.
func collectRepoState(workingDir string) repoState {
	if strings.TrimSpace(workingDir) == "" {
		return repoState{}
	}
	v := vcs.Detect(workingDir)
	if v == nil {
		return repoState{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), repoStateTimeout)
	defer cancel()
	return collectRepoStateWith(ctx, v, workingDir)
}

// collectRepoStateWith shares one context across every git call so a slow
// repository cannot stall a caller for timeout * calls.
func collectRepoStateWith(ctx context.Context, v vcs.VCS, workingDir string) repoState {
	rs := repoState{}
	rs.ref, rs.behind = repoHeadRef(ctx, v, workingDir)
	rs.modified, rs.statusKnown = modifiedStatusLines(ctx, v, workingDir)
	return rs
}

// repoHeadRef returns the branch@sha marker and the behind-upstream count.
func repoHeadRef(ctx context.Context, v vcs.VCS, workingDir string) (ref string, behind int) {
	branch, err := v.CurrentBranch(ctx, workingDir)
	if err != nil {
		return "", 0
	}
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return "", 0
	}
	rev := ""
	if log, err := v.Log(ctx, workingDir, 1); err == nil {
		if first := strings.TrimSpace(strings.SplitN(strings.TrimSpace(log), "\n", 2)[0]); first != "" {
			if fields := strings.Fields(first); len(fields) > 0 {
				rev = fields[0]
			}
		}
	}
	if g, ok := v.(vcs.Git); ok {
		if _, b, okBehind := g.AheadBehind(ctx, workingDir); okBehind && b > 0 {
			behind = b
		}
	}
	switch {
	case rev == "":
		return branch, behind
	case branch == rev:
		return "detached@" + rev, behind
	default:
		return branch + "@" + rev, behind
	}
}

// modifiedStatusLines returns the porcelain lines of the dirty working tree.
// known is true when the status was read (clean or dirty) and false when git
// failed, so callers can tell "clean" from "unknown".
func modifiedStatusLines(ctx context.Context, v vcs.VCS, workingDir string) (lines []string, known bool) {
	status, known := dirtyStatus(ctx, v, workingDir)
	if !known || status == "" {
		return nil, true
	}
	// Harness state (.ggcode/: auto memory, checkpoints, usage stats,
	// skills) churns as a side effect of running and is often TRACKED, so it
	// shows up here as M/D on every turn. It is not the user's working-tree
	// change; with hundreds of such entries it also crowded the real changes
	// out of the 20-line window (field report 2026-11-26). Porcelain paths are
	// repo-root-relative, so this also drops the root .ggcode/ when the
	// working dir is a repository subdirectory.
	filtered := util.FilterHarnessStatePorcelainLines(strings.Split(status, "\n"))
	out := make([]string, 0, len(filtered))
	for _, line := range filtered {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		out = append(out, line)
	}
	if len(out) == 0 {
		return nil, true
	}
	return out, true
}

// dirtyStatus returns the raw porcelain status of a dirty working tree, ""
// when the tree is clean, and known=false when git failed.
func dirtyStatus(ctx context.Context, v vcs.VCS, workingDir string) (status string, known bool) {
	clean, err := v.IsClean(ctx, workingDir)
	if err != nil {
		return "", false
	}
	if clean {
		return "", true
	}
	status, err = v.Status(ctx, workingDir)
	if err != nil {
		return "", false
	}
	// Trim trailing whitespace only: porcelain lines start with a status
	// column that may be a space (" M path"), and a leading TrimSpace would
	// cut the first line's column off ("M path" -> "path" parsed wrong).
	return strings.TrimRight(status, " \t\r\n"), true
}

// renderModifiedFilesSection renders the "## Modified files" block: empty
// when the tree is clean or the status is unknown.
func renderModifiedFilesSection(lines []string) string {
	total := len(lines)
	if total == 0 {
		return ""
	}
	shown := lines
	suffix := ""
	if total > modifiedFilesMax {
		shown = lines[:modifiedFilesMax]
		suffix = fmt.Sprintf("\n... (%d more)", total-modifiedFilesMax)
	}
	var sb strings.Builder
	sb.WriteString("\n\n## Modified files\n")
	sb.WriteString("Files with uncommitted changes. Use git_status or git_diff for details.\n")
	for _, line := range shown {
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	if suffix != "" {
		sb.WriteString(suffix)
	}
	debug.Log("agentruntime", "modified files section: %d/%d files listed", len(shown), total)
	return strings.TrimRight(sb.String(), "\n")
}

// renderRepoHeadSection renders the single-line repo HEAD marker of the
// system head (sub-agent prompts; the interactive head no longer carries it).
func renderRepoHeadSection(rs repoState) string {
	if rs.ref == "" {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("\n\n## Repo HEAD\n")
	sb.WriteString("repo HEAD at session start: ")
	sb.WriteString(rs.ref)
	if rs.behind > 0 {
		sb.WriteString(" (")
		sb.WriteString(strconv.Itoa(rs.behind))
		sb.WriteString(" behind upstream)")
	}
	sb.WriteString(" — commit context: use git_log\n")
	// Ring-noise control: the collector re-fires every ~10s; log only on change.
	if rs.ref != lastLoggedRepoHead {
		lastLoggedRepoHead = rs.ref
		debug.Log("agentruntime", "repo head section: %s", rs.ref)
	}
	return strings.TrimRight(sb.String(), "\n")
}

// renderRepoState renders the live repo-state paragraph of the per-turn tail.
func renderRepoState(rs repoState) string {
	if rs.ref == "" && !rs.statusKnown {
		// Outside a repository (or git entirely unavailable): nothing to say.
		return ""
	}
	var sb strings.Builder
	sb.WriteString("## Repo state (live; re-attached only when it changes)\n")
	if rs.ref != "" {
		sb.WriteString("- HEAD: ")
		sb.WriteString(rs.ref)
		if rs.behind > 0 {
			sb.WriteString(" (")
			sb.WriteString(strconv.Itoa(rs.behind))
			sb.WriteString(" behind upstream)")
		}
		sb.WriteString(" — commit context: use git_log\n")
	}
	switch {
	case !rs.statusKnown:
		sb.WriteString("- Uncommitted changes: unknown (git status failed)\n")
	case len(rs.modified) == 0:
		sb.WriteString("- Uncommitted changes: none\n")
	default:
		sb.WriteString("- Uncommitted changes (details: git_status / git_diff; stage only files you changed yourself):\n")
		shown := rs.modified
		if len(shown) > modifiedFilesMax {
			shown = shown[:modifiedFilesMax]
		}
		for _, line := range shown {
			sb.WriteString("  ")
			sb.WriteString(line)
			sb.WriteByte('\n')
		}
		if rest := len(rs.modified) - len(shown); rest > 0 {
			fmt.Fprintf(&sb, "  ... (%d more)\n", rest)
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

// stableGitRepoMarker is the only thing the cached head says about git.
const stableGitRepoMarker = "working directory is a version-controlled repository (branch, HEAD and uncommitted changes ride the per-turn \"Repo state\" context; use git_status for details)"

// stableGitStatus replaces the live git summary ("on branch main, 3
// uncommitted file(s)") in the cached head: that summary changes on every
// commit and edit, and one changed byte in the head invalidates the cache of
// the whole history. Only the fact that this is a repository is stable.
func stableGitStatus(workingDir, gitStatus string) string {
	if gitStatus != "" || vcs.Detect(workingDir) != nil {
		return stableGitRepoMarker
	}
	return ""
}

// GitStatusSummary is the live VCS summary of workingDir (branch and
// uncommitted-file count), or "" when the directory is not under version
// control or the lookup times out. It is what the interactive app hands the
// prompt builders as gitStatus.
func GitStatusSummary(workingDir string) string {
	// vcs.Summary would say "not a version-controlled repository", which the
	// head's stable-git check takes for a repository (any non-empty status).
	if vcs.Detect(workingDir) == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return vcs.Summary(ctx, workingDir)
}

// VolatileRepoState renders the live repository-state paragraph for the
// per-turn tail. It prefers the background SectionCollector (refreshed every
// few seconds) so a turn costs no git call, and reads git directly when no
// collector serves this working directory (pipe mode, tests). It returns ""
// outside a repository.
func VolatileRepoState(workingDir string) string {
	if text, ok := globalRepoStateFor(workingDir); ok {
		return text
	}
	return renderRepoState(collectRepoState(workingDir))
}

// RepoStateTurnSection is the AddTurnContextSection provider for the live
// repo state of workingDir.
func RepoStateTurnSection(workingDir string) func() string {
	return func() string { return VolatileRepoState(workingDir) }
}

func globalRepoStateFor(workingDir string) (string, bool) {
	globalCollectorMu.Lock()
	sc := globalSectionCollector
	globalCollectorMu.Unlock()
	if sc == nil || sc.working != workingDir {
		return "", false
	}
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	if sc.repoState == "" {
		return "", false
	}
	return sc.repoState, true
}
