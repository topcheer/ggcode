package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/util"
)

type ListAgentsTool struct {
	Manager      *subagent.Manager
	ParentModel  func() string
	CascadeHints *CascadeHintTracker
}

func (t ListAgentsTool) Name() string { return "list_agents" }

func (t ListAgentsTool) Description() string {
	return "List all spawned one-shot agent runs and their current status. Completed runs remain visible for review; use wait_agent to retrieve a specific run's result or progress snapshot."
}

func (t ListAgentsTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"description": {
			"type": "string",
			"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
		}
	},
	"required": [
		"description"
	]
}`)
}

func (t ListAgentsTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	if t.Manager == nil {
		return Result{IsError: true, Content: "list_agents: agent manager not available"}, nil
	}
	agents := t.Manager.List()
	if len(agents) == 0 {
		return Result{Content: "No agent runs have been spawned."}, nil
	}

	sort.Slice(agents, func(i, j int) bool {
		return agents[i].CreatedAt.Before(agents[j].CreatedAt)
	})

	var lines []string
	for _, sa := range agents {
		snap, ok := t.Manager.Snapshot(sa.ID)
		if !ok {
			continue
		}
		lines = append(lines, appendCascadeHint(t.CascadeHints, t.ParentModel, snap))
	}
	if len(lines) == 0 {
		return Result{Content: "No agent runs have been spawned."}, nil
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("%d agent run(s):\n\n", len(lines)))
	sb.WriteString(strings.Join(lines, "\n"))

	return Result{Content: sb.String()}, nil
}

func formatSubAgentSnapshot(snap subagent.Snapshot) string {
	var sb strings.Builder
	duration := formatSubAgentDuration(snap)
	name := snap.Name
	if name == "" {
		name = snap.ID
	}
	sb.WriteString(fmt.Sprintf("  %s [%s]%s\n", name, snap.Status, duration))
	sb.WriteString(fmt.Sprintf("    ID: %s\n", snap.ID))
	task := firstNonEmptyNonSpace(snap.DisplayTask, snap.Task)
	if task != "" {
		sb.WriteString(fmt.Sprintf("    Task: %s\n", truncate(task, 80)))
	}
	if snap.Model != "" {
		sb.WriteString(fmt.Sprintf("    Model: %s\n", truncate(snap.Model, 80)))
	}
	if snap.InputTokens > 0 || snap.OutputTokens > 0 {
		// Per-run observability (workstream 5a): a parent comparing two
		// finished runs can see which one burned the tokens.
		sb.WriteString(fmt.Sprintf("    Tokens: %d in / %d out\n", snap.InputTokens, snap.OutputTokens))
	}
	if snap.Worktree != "" {
		// FR-003: delivery state must be visible without a wait_agent.
		stateText := "state unknown"
		if state := probeWorktreeDelivery(snap.Worktree); state.Err == nil {
			stateText = "clean"
			if state.Dirty {
				stateText = "uncommitted changes"
			}
			if state.LastCommit != "" {
				stateText += "; last commit: " + state.LastCommit
			} else {
				stateText += "; no commits yet"
			}
		}
		sb.WriteString(fmt.Sprintf("    Worktree: %s (%s)\n", snap.Worktree, stateText))
		if note := strings.TrimSpace(snap.WorktreeNote); note != "" {
			sb.WriteString(fmt.Sprintf("    Worktree note: %s\n", truncate(note, 160)))
		}
	}
	if snap.ToolCallCount > 0 {
		sb.WriteString(fmt.Sprintf("    Tool calls: %d\n", snap.ToolCallCount))
	}
	if summary := strings.TrimSpace(snap.ProgressSummary); summary != "" {
		sb.WriteString(fmt.Sprintf("    Progress: %s\n", truncate(summary, 120)))
	} else if snap.CurrentTool != "" {
		sb.WriteString(fmt.Sprintf("    Current tool: %s\n", truncate(snap.CurrentTool, 80)))
	}
	if snap.CurrentPhase != "" {
		sb.WriteString(fmt.Sprintf("    Phase: %s\n", snap.CurrentPhase))
	}
	if snap.ToolExecuting {
		tool := snap.CurrentTool
		if tool == "" {
			tool = "tool"
		}
		if snap.LastActivity.IsZero() {
			sb.WriteString(fmt.Sprintf("    Executing %s\n", truncate(tool, 80)))
		} else {
			sb.WriteString(fmt.Sprintf("    Executing %s for %s\n", truncate(tool, 80), time.Since(snap.LastActivity).Round(time.Second)))
		}
	} else if !snap.LastActivity.IsZero() {
		sb.WriteString(fmt.Sprintf("    Last activity %s ago\n", time.Since(snap.LastActivity).Round(time.Second)))
	}
	if snap.Status == subagent.StatusCompleted && strings.TrimSpace(snap.Result) != "" {

		sb.WriteString(fmt.Sprintf("    Result: %s\n", truncate(snap.Result, 200)))
	}
	if snap.Error != "" {
		sb.WriteString(fmt.Sprintf("    Error: %s\n", truncate(snap.Error, 120)))
	}
	return strings.TrimRight(sb.String(), "\n")
}

func formatSubAgentDuration(snap subagent.Snapshot) string {
	if snap.StartedAt.IsZero() {
		return ""
	}

	if !snap.EndedAt.IsZero() {
		return fmt.Sprintf(" (%v)", snap.EndedAt.Sub(snap.StartedAt).Round(time.Second))
	}
	return fmt.Sprintf(" (%v)", time.Since(snap.StartedAt).Round(time.Second))
}

func firstNonEmptyNonSpace(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func truncate(s string, maxLen int) string {
	return util.Truncate(s, maxLen)
}
