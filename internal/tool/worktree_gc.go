package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
)

const (
	worktreeGCDefaultOlderThanHours = 72
	agentWorktreeDirPrefix          = "agent-"
)

// WorktreeGCTool garbage-collects stale agent isolation worktrees under
// <repo>/.ggcode/worktrees/agent-*. It is deliberately conservative: a
// worktree is removable only when it is old enough, clean, and its branch is
// already merged into the main tree's HEAD. The default is a dry run, so a
// model (or user) must explicitly opt in to deletion.
type WorktreeGCTool struct {
	WorkingDir string
}

func (t WorktreeGCTool) Name() string { return "worktree_gc" }

func (t WorktreeGCTool) Description() string {
	return "Garbage-collect stale agent isolation worktrees under <repo>/.ggcode/worktrees/agent-*. " +
		"Only worktrees older than older_than_hours (default 72) that are clean AND whose branch is already merged into the main tree's HEAD are removable; " +
		"the current worktree, dirty worktrees, unmerged branches, non-agent paths, and worktrees whose state cannot be determined are skipped and reported. " +
		"dry_run defaults to true and only reports. With dry_run=false each removable worktree is removed with 'git worktree remove' and, when include_branches is true (default), its branch is deleted with 'git branch -d'. " +
		"Per-item failures are reported and do not abort the batch."
}

func (t WorktreeGCTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"older_than_hours": {
			"type": "integer",
			"default": 72,
			"description": "Only worktrees whose last activity (latest of worktree dir mtime and branch HEAD commit time) is older than this many hours are considered. Default 72. Values <= 0 use the default."
		},
		"dry_run": {
			"type": "boolean",
			"default": true,
			"description": "When true (default) only report what would be removed. Set false to actually remove worktrees/branches."
		},
		"include_branches": {
			"type": "boolean",
			"default": true,
			"description": "When true (default) also delete the merged branch with 'git branch -d' after removing its worktree."
		},
		"description": {
			"type": "string",
			"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
		}
	},
	"required": ["description"]
}`)
}

type worktreeGCOptions struct {
	olderThan       time.Duration
	dryRun          bool
	includeBranches bool
}

// worktreeGCOutcome is one worktree's verdict. action is one of
// "removed", "would-remove", "skipped", "error".
type worktreeGCOutcome struct {
	path   string
	branch string
	age    time.Duration
	ageOK  bool
	action string
	reason string
}

func (t WorktreeGCTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	var args struct {
		OlderThanHours  *int  `json:"older_than_hours"`
		DryRun          *bool `json:"dry_run"`
		IncludeBranches *bool `json:"include_branches"`
	}
	if raw := strings.TrimSpace(string(input)); raw != "" && raw != "null" {
		if err := json.Unmarshal(input, &args); err != nil {
			return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
		}
	}

	hours := worktreeGCDefaultOlderThanHours
	if args.OlderThanHours != nil {
		if *args.OlderThanHours < 0 {
			return Result{IsError: true, Content: "older_than_hours must be >= 0 (0 uses the default 72)"}, nil
		}
		if *args.OlderThanHours > 0 {
			hours = *args.OlderThanHours
		}
	}
	opts := worktreeGCOptions{
		olderThan:       time.Duration(hours) * time.Hour,
		dryRun:          args.DryRun == nil || *args.DryRun,
		includeBranches: args.IncludeBranches == nil || *args.IncludeBranches,
	}

	gitRoot, err := resolveMainTreeRoot(ctx, t.WorkingDir)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("not a git repository: %v", err)}, nil
	}
	callerRoot := ""
	if r, err := findGitRoot(ctx, t.WorkingDir); err == nil {
		callerRoot = r
	}
	worktreesDir := filepath.Join(gitRoot, ".ggcode", "worktrees")

	entries, err := parseWorktreeList(ctx, gitRoot)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("error listing worktrees: %v", err)}, nil
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })

	outcomes := make([]worktreeGCOutcome, 0, len(entries))
	for _, entry := range entries {
		outcome := classifyWorktreeForGC(ctx, gitRoot, worktreesDir, callerRoot, entry, opts)
		if outcome.action == "would-remove" && !opts.dryRun {
			outcome = removeWorktreeForGC(ctx, gitRoot, entry, outcome, opts)
		}
		if outcome.action == "skipped" && !isAgentWorktreePath(entry.Path, worktreesDir) {
			// Non-agent worktrees are not part of the GC universe at all;
			// do not pad the report with every unrelated worktree.
			continue
		}
		outcomes = append(outcomes, outcome)
	}

	return Result{Content: formatWorktreeGCReport(worktreesDir, opts, outcomes)}, nil
}

func classifyWorktreeForGC(ctx context.Context, gitRoot, worktreesDir, callerRoot string, entry worktreeEntry, opts worktreeGCOptions) worktreeGCOutcome {
	outcome := worktreeGCOutcome{path: entry.Path, branch: entry.Branch}

	if !isAgentWorktreePath(entry.Path, worktreesDir) {
		outcome.action = "skipped"
		outcome.reason = "not an agent worktree (outside <repo>/.ggcode/worktrees/agent-*)"
		return outcome
	}
	if sameCleanPath(entry.Path, gitRoot) || sameCleanPath(entry.Path, callerRoot) {
		outcome.action = "skipped"
		outcome.reason = "current worktree"
		return outcome
	}

	lastActivity, ok := worktreeLastActivity(ctx, entry)
	if !ok {
		outcome.action = "skipped"
		outcome.reason = "unknown: path missing or git metadata unreadable"
		return outcome
	}
	outcome.age = time.Since(lastActivity)
	outcome.ageOK = true
	if outcome.age < opts.olderThan {
		outcome.action = "skipped"
		outcome.reason = fmt.Sprintf("recent (last activity %s < %s)", formatWorktreeAge(outcome.age), formatWorktreeAge(opts.olderThan))
		return outcome
	}

	dirty, dirtyErr := worktreeDirtyState(ctx, entry.Path)
	if dirtyErr != nil {
		outcome.action = "skipped"
		outcome.reason = fmt.Sprintf("unknown: dirty probe failed (%v)", dirtyErr)
		return outcome
	}
	if dirty {
		outcome.action = "skipped"
		outcome.reason = "dirty (uncommitted changes)"
		return outcome
	}

	if entry.Branch == "" {
		outcome.action = "skipped"
		outcome.reason = "detached HEAD (no branch to merge or delete)"
		return outcome
	}

	merged, err := branchMergedIntoHEAD(ctx, gitRoot, entry.Branch)
	if err != nil {
		outcome.action = "skipped"
		outcome.reason = fmt.Sprintf("unknown: merge check failed (%v)", err)
		return outcome
	}
	if !merged {
		outcome.action = "skipped"
		outcome.reason = fmt.Sprintf("branch %s is not merged into HEAD", entry.Branch)
		return outcome
	}

	outcome.action = "would-remove"
	outcome.reason = "clean and merged"
	return outcome
}

func removeWorktreeForGC(ctx context.Context, gitRoot string, entry worktreeEntry, outcome worktreeGCOutcome, opts worktreeGCOptions) worktreeGCOutcome {
	removeCmd := exec.CommandContext(ctx, "git", "worktree", "remove", entry.Path)
	removeCmd.Dir = gitRoot
	removeCmd.Env = append(os.Environ(), "GIT_PAGER=cat")
	if out, err := removeCmd.CombinedOutput(); err != nil {
		outcome.action = "error"
		outcome.reason = fmt.Sprintf("worktree remove failed: %s", strings.TrimSpace(string(out)))
		debug.Log("tool.worktree", "worktree_gc remove failed for %s: %v %s", entry.Path, err, strings.TrimSpace(string(out)))
		return outcome
	}
	outcome.action = "removed"
	outcome.reason = "clean and merged"

	if !opts.includeBranches || entry.Branch == "" {
		outcome.reason += "; branch kept (include_branches=false)"
		return outcome
	}
	delCmd := exec.CommandContext(ctx, "git", "branch", "-d", entry.Branch)
	delCmd.Dir = gitRoot
	delCmd.Env = append(os.Environ(), "GIT_PAGER=cat")
	if out, err := delCmd.CombinedOutput(); err != nil {
		// The worktree is gone; the branch is merely a leftover. Report it
		// as a partial success instead of aborting the batch.
		outcome.reason += fmt.Sprintf("; branch kept (git branch -d failed: %s)", strings.TrimSpace(string(out)))
		debug.Log("tool.worktree", "worktree_gc branch delete failed for %s: %v %s", entry.Branch, err, strings.TrimSpace(string(out)))
		return outcome
	}
	outcome.reason += fmt.Sprintf("; branch %s deleted", entry.Branch)
	debug.Log("tool.worktree", "worktree_gc removed %s (branch %s)", entry.Path, entry.Branch)
	return outcome
}

// isAgentWorktreePath reports whether path is a direct child of worktreesDir
// named agent-* (the spawn_agent isolation namespace).
func isAgentWorktreePath(path, worktreesDir string) bool {
	if path == "" || worktreesDir == "" {
		return false
	}
	if !strings.HasPrefix(filepath.Base(filepath.Clean(path)), agentWorktreeDirPrefix) {
		return false
	}
	return sameCleanPath(filepath.Dir(filepath.Clean(path)), worktreesDir)
}

// sameCleanPath compares two paths, resolving symlinks when both exist (git
// canonicalizes worktree paths while t.TempDir() on darwin does not, #5616).
func sameCleanPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && filepath.Clean(ra) == filepath.Clean(rb)
}

// worktreeLastActivity returns the latest of the worktree directory's mtime
// and its branch HEAD commit time. The directory mtime protects a worktree
// created recently from an old base commit; the commit time protects work
// committed recently in an older directory.
func worktreeLastActivity(ctx context.Context, entry worktreeEntry) (time.Time, bool) {
	var latest time.Time
	if fi, err := os.Stat(entry.Path); err == nil {
		latest = fi.ModTime()
	}

	cmd := exec.CommandContext(ctx, "git", "-C", entry.Path, "log", "-1", "--format=%ct", "HEAD")
	cmd.Env = append(os.Environ(), "GIT_PAGER=cat")
	if out, err := cmd.Output(); err == nil {
		if sec, perr := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64); perr == nil {
			if t := time.Unix(sec, 0); t.After(latest) {
				latest = t
			}
		}
	}
	return latest, !latest.IsZero()
}

// worktreeDirtyState is fail-closed: a probe error is returned so the caller
// skips the worktree instead of assuming it is clean.
func worktreeDirtyState(ctx context.Context, path string) (bool, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", path, "status", "--porcelain")
	cmd.Env = append(os.Environ(), "GIT_PAGER=cat")
	out, err := cmd.Output()
	if err != nil {
		return false, err
	}
	return len(strings.TrimSpace(string(out))) > 0, nil
}

// branchMergedIntoHEAD treats only the definite "not an ancestor" exit code
// as unmerged; any other git failure is unknown and the caller skips.
func branchMergedIntoHEAD(ctx context.Context, gitRoot, branch string) (bool, error) {
	cmd := exec.CommandContext(ctx, "git", "merge-base", "--is-ancestor", branch, "HEAD")
	cmd.Dir = gitRoot
	cmd.Env = append(os.Environ(), "GIT_PAGER=cat")
	err := cmd.Run()
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

func formatWorktreeAge(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	hours := d.Hours()
	if hours >= 48 {
		return fmt.Sprintf("%.0fh", hours)
	}
	return fmt.Sprintf("%.1fh", hours)
}

func formatWorktreeGCReport(worktreesDir string, opts worktreeGCOptions, outcomes []worktreeGCOutcome) string {
	removed, wouldRemove, skipped, errored := 0, 0, 0, 0
	for _, o := range outcomes {
		switch o.action {
		case "removed":
			removed++
		case "would-remove":
			wouldRemove++
		case "error":
			errored++
		default:
			skipped++
		}
	}

	mode := "dry run"
	if !opts.dryRun {
		mode = "live run"
	}
	verb := "would remove"
	if !opts.dryRun {
		verb = "removed"
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("worktree_gc (%s): %d agent worktree(s) scanned under %s, %d %s, %d skipped, %d error(s) (older_than_hours=%d, include_branches=%t).\n",
		mode, len(outcomes), worktreesDir, removed+wouldRemove, verb, skipped, errored,
		int(opts.olderThan.Hours()), opts.includeBranches))
	for _, o := range outcomes {
		branch := o.branch
		if branch == "" {
			branch = "(detached)"
		}
		age := "unknown age"
		if o.ageOK {
			age = formatWorktreeAge(o.age)
		}
		action := o.action
		if action == "would-remove" {
			action = "would remove"
		}
		sb.WriteString(fmt.Sprintf("- %s %s [%s, %s]: %s\n", action, o.path, branch, age, o.reason))
	}
	if len(outcomes) == 0 {
		sb.WriteString("No agent worktrees found.\n")
	}
	if opts.dryRun && wouldRemove > 0 {
		sb.WriteString("Dry run only: re-run with dry_run=false to remove the listed worktrees.\n")
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (t WorktreeGCTool) Clone() Tool {
	return &WorktreeGCTool{WorkingDir: t.WorkingDir}
}
