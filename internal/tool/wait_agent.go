package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/subagent"
)

type WaitAgentTool struct {
	Manager      *subagent.Manager
	ParentModel  func() string
	CascadeHints *CascadeHintTracker
}

func (t WaitAgentTool) Name() string { return "wait_agent" }

func (t WaitAgentTool) Description() string {
	return "Wait briefly (15-60s, default 30) for an agent run, then return its status snapshot (completed runs include their result). Before calling this, finish the work that does not depend on the result; do not wait idle. Keep wait_seconds short and re-poll instead of waiting the full expected runtime: runs fail or stall early. Waiting only observes - it never sends instructions to the run. When a run completes, check the result against the original task's acceptance criteria before treating it as done."
}

func (t WaitAgentTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"agent_id": {
			"type": "string",
			"description": "The ID of the agent run to wait for (returned by spawn_agent or delegate)"
		},
		"wait_seconds": {
			"type": "integer",
			"description": "How long to wait before returning a status snapshot (default: 30). Keep short (15-60s) and re-poll."
		},
		"description": {
			"type": "string",
			"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
		}
	},
	"required": [
		"agent_id",
		"description"
	]
}`)
}

func (t WaitAgentTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	if t.Manager == nil {
		return Result{IsError: true, Content: "wait_agent: agent manager not available"}, nil
	}
	var args struct {
		AgentID     string `json:"agent_id"`
		WaitSeconds int    `json:"wait_seconds"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}

	if args.AgentID == "" {
		return Result{IsError: true, Content: "agent_id is required"}, nil
	}

	wait := 30 * time.Second
	if args.WaitSeconds > 0 {

		if args.WaitSeconds > 1800 {
			return Result{IsError: true, Content: fmt.Sprintf("wait_seconds %d exceeds maximum of 1800 (30 minutes); wait in shorter increments and re-poll instead", args.WaitSeconds)}, nil
		}
		wait = time.Duration(args.WaitSeconds) * time.Second
	}

	var progressFn subagent.SnapshotProgressFunc
	if ctx.Value(ToolProgressKey{}) != nil || ctx.Value(ProgressEmitterKey{}) != nil {
		start := time.Now()
		progressFn = func(summary string) {
			ev := ProgressEvent{ToolName: "wait_agent", Phase: PhaseWaiting, Message: summary}
			if wait > 0 {
				elapsed := time.Since(start)
				p := float64(elapsed) / float64(wait) * 100
				if p > 99 {
					p = 99
				}
				ev.Percent = ProgressPercent(p)
				if remain := wait - elapsed; remain > 0 {
					ev.ETA = ProgressETA(remain)
				}
			}
			EmitProgress(ctx, ev)
		}
	}

	snap, err := subagent.WaitForSnapshotWithProgress(ctx, t.Manager, args.AgentID, wait, progressFn)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("wait failed: %v", err)}, nil
	}

	if snap.Status == subagent.StatusCompleted && snap.Result != "" {

		task := stripReadBackNudge(snap.Task)
		return Result{Content: annotateWorktree(provenanceHeader(snap.ExternalSources)+snap.Result+formatExploreRegions(snap.Result)+readBackReminder(task, snap.Result)+acceptanceReminder(task, snap.Result), snap)}, nil
	}
	var reminder string
	if snap.Status == subagent.StatusCompleted {

		task := stripReadBackNudge(snap.Task)
		reminder = readBackReminder(task, snap.Result) + acceptanceReminder(task, snap.Result) + formatExploreRegions(snap.Result)
	}
	return Result{Content: annotateWorktree(appendCascadeHint(t.CascadeHints, t.ParentModel, snap)+reminder, snap)}, nil
}

func annotateWorktree(content string, snap subagent.Snapshot) string {
	if snap.Worktree == "" {
		return content
	}
	content += fmt.Sprintf("\n\nIsolated worktree: %s (branch: %s)", snap.Worktree, filepath.Base(snap.Worktree))
	state := probeWorktreeDelivery(snap.Worktree)
	content += "\n" + renderWorktreeState(state)
	if note := strings.TrimSpace(snap.WorktreeNote); note != "" {
		content += "\nWorktree delivery note: " + note
	}
	if snap.Status == subagent.StatusCompleted {
		if state.Err == nil && state.Dirty {
			content += "\n[Delivery hint: the worktree still has uncommitted changes after the run - auto-commit did not deliver them. " +
				"Commit them in the worktree before calling merge_worktree, or inspect with git status.]"
		}
		if n := unpushedCommitCount(snap.Worktree); n > 0 {
			branch := filepath.Base(snap.Worktree)
			content += fmt.Sprintf(
				"\n[Delivery hint: branch %q has %d unpushed commit(s). If the work is done, hand it off for review: "+
					"cd %s && git push -u origin %s && gh pr create --draft (do NOT merge it yourself unless explicitly asked).]",
				branch, n, snap.Worktree, branch)
		}
	}
	return content
}

// worktreeDeliveryState is the delivery view of an isolation worktree: the
// dirty flag, the last commit subject, and a probe error when the path is no
// longer a readable git worktree. FR-003: wait_agent/list_agents show it so a
// parent can tell delivered work from work that never got committed.
type worktreeDeliveryState struct {
	Dirty      bool
	LastCommit string
	Err        error
}

// probeWorktreeDelivery runs read-only git probes with a short deadline; the
// annotation path must never stall a wait_agent/list_agents call.
func probeWorktreeDelivery(worktreePath string) worktreeDeliveryState {
	var state worktreeDeliveryState
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	statusCmd := exec.CommandContext(ctx, "git", "-C", worktreePath, "status", "--porcelain")
	statusCmd.Env = append(os.Environ(), "GIT_PAGER=cat")
	statusOut, err := statusCmd.Output()
	if err != nil {
		state.Err = err
		return state
	}
	state.Dirty = len(strings.TrimSpace(string(statusOut))) > 0

	logCmd := exec.CommandContext(ctx, "git", "-C", worktreePath, "log", "-1", "--format=%h %s")
	logCmd.Env = append(os.Environ(), "GIT_PAGER=cat")
	if logOut, err := logCmd.Output(); err == nil {
		state.LastCommit = strings.TrimSpace(string(logOut))
	}
	return state
}

// renderWorktreeState renders the dirty/last-commit half of the annotation.
func renderWorktreeState(state worktreeDeliveryState) string {
	if state.Err != nil {
		return "Worktree state: unknown (not a readable git worktree)"
	}
	dirty := "clean"
	if state.Dirty {
		dirty = "uncommitted changes"
	}
	last := state.LastCommit
	if last == "" {
		last = "no commits yet"
	}
	return fmt.Sprintf("Worktree state: %s; last commit: %s", dirty, last)
}

func unpushedCommitCount(worktree string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", worktree,
		"rev-list", "--count", "HEAD", "--not", "--remotes").Output()
	if err != nil {
		return 0
	}
	return parseUnpushedCount(string(out))
}

func parseUnpushedCount(out string) int {
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

var exploreRegionRe = regexp.MustCompile(`(?m)^\s*(\S+?):(\d+)-(\d+)\b`)

func formatExploreRegions(result string) string {
	idx := strings.Index(result, "## Regions")
	if idx < 0 {
		return ""
	}
	matches := exploreRegionRe.FindAllStringSubmatch(result[idx:], 8)
	if len(matches) == 0 {
		return ""
	}
	lines := make([]string, 0, len(matches))
	for _, m := range matches {
		start, err1 := strconv.Atoi(m[2])
		end, err2 := strconv.Atoi(m[3])
		if err1 != nil || err2 != nil || start < 1 || end < start {
			continue
		}
		lines = append(lines, fmt.Sprintf("- read_file %s (offset %d, limit %d)", m[1], start, end-start+1))
	}
	if len(lines) == 0 {
		return ""
	}
	return "\n\nTargeted reads (structured handoff from the Explore sub-agent):\n" + strings.Join(lines, "\n")
}
