package main

import (
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/cron"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/metrics"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/tui2"
)

// openTUIBranchSession forks (or rewinds) the active session, saves it and
// switches the agent/backend to it. Returns the summary and transcript rows so
// the opentui shell can update in place.
func openTUIBranchSession(ag *agent.Agent, backend *tui2.AgentBackend, cfg *config.Config, imMgr *im.Manager, lanchatHub *lanchat.Hub, store session.Store, workingDir string, dropRounds int, rewind bool, locks *tui2SessionLocks, subMgr *subagent.Manager, cronScheduler *cron.Scheduler) (tui2.BranchResult, error) {
	var result tui2.BranchResult
	if backend == nil {
		return result, fmt.Errorf("agent backend unavailable")
	}
	old := backend.Session()
	if old == nil {
		return result, fmt.Errorf("no active session")
	}
	if store == nil {
		return result, fmt.Errorf("session store unavailable")
	}
	if len(old.Messages) == 0 {
		return result, fmt.Errorf("session has no messages to branch")
	}
	cutoff, ok := session.ComputeBranchCutoff(old.Messages, dropRounds)
	if !ok {
		return result, fmt.Errorf("cannot drop %d turn(s): conversation is too short", dropRounds)
	}
	if rewind && ag != nil {
		if cp := ag.CheckpointManager(); cp != nil {
			if _, err := cp.RevertRecentRuns(dropRounds); err != nil {
				return result, fmt.Errorf("revert file checkpoints: %w", err)
			}
		}
	}
	if js, ok := store.(*session.JSONLStore); ok {
		_ = js.AppendMetaToDisk(old)
	}
	branched := session.NewSession(old.Vendor, old.Endpoint, old.Model)
	branched.Workspace = old.Workspace
	branched.TokenUsage = old.TokenUsage
	branched.CostJSON = append([]byte(nil), old.CostJSON...)
	branched.PermissionMode = old.PermissionMode
	branched.TasksJSON = append([]byte(nil), old.TasksJSON...)
	branched.TasksEnvJSON = append([]byte(nil), old.TasksEnvJSON...)
	if old.SidebarVisible != nil {
		v := *old.SidebarVisible
		branched.SidebarVisible = &v
	}
	branched.Messages = make([]provider.Message, cutoff)
	copy(branched.Messages, old.Messages[:cutoff])
	branched.ParentSessionID = old.ID
	branched.ForkPoint = cutoff
	if len(old.UsageHistory) > 0 {
		branched.UsageHistory = make([]session.UsageEntry, len(old.UsageHistory))
		copy(branched.UsageHistory, old.UsageHistory)
	}
	if len(old.Metrics) > 0 {
		branched.Metrics = make([]metrics.MetricEvent, len(old.Metrics))
		copy(branched.Metrics, old.Metrics)
	}
	branched.EndpointUsage = make(map[string]provider.TokenUsage, len(old.EndpointUsage))
	for k, v := range old.EndpointUsage {
		branched.EndpointUsage[k] = v
	}
	branched.EndpointMetrics = make(map[string][]metrics.MetricEvent, len(old.EndpointMetrics))
	for k, v := range old.EndpointMetrics {
		cp := make([]metrics.MetricEvent, len(v))
		copy(cp, v)
		branched.EndpointMetrics[k] = cp
	}
	origTitle := old.Title
	if strings.TrimSpace(origTitle) == "" {
		origTitle = old.ID
	}
	if rewind {
		branched.Title = fmt.Sprintf("Rewind (-%d turns): %s", dropRounds, origTitle)
		branched.Messages = append(branched.Messages, provider.Message{
			Role: "user",
			Content: []provider.ContentBlock{{
				Type: "text",
				Text: fmt.Sprintf("Rewind: removed %d turn(s); recent file checkpoints were reverted. Continue from the remaining conversation.", dropRounds),
			}},
		})
	} else {
		branched.Title = "Branch: " + origTitle
		if dropRounds > 0 {
			branched.Title = fmt.Sprintf("Branch (-%d turns): %s", dropRounds, origTitle)
		}
	}
	if js, ok := store.(*session.JSONLStore); ok {
		if err := js.Save(branched); err != nil {
			return result, fmt.Errorf("save branch: %w", err)
		}
		if err := js.AppendMetaToDisk(branched); err != nil {
			return result, fmt.Errorf("save branch metadata: %w", err)
		}
		if err := js.AppendMessagesBatchToDisk(branched, branched.Messages); err != nil {
			return result, fmt.Errorf("save branch messages: %w", err)
		}
	} else if err := store.Save(branched); err != nil {
		return result, fmt.Errorf("save branch: %w", err)
	}
	if locks != nil {
		if err := locks.switchTo(branched.ID); err != nil {
			return result, fmt.Errorf("lock branch session: %w", err)
		}
	}
	activateTUISession(ag, backend, store, branched, imMgr, lanchatHub, cfg, subMgr, cronScheduler)
	applySessionProvider(ag, cfg, branched, lanchatHub)
	summaries := loadSessionSummaries(store, workingDir, branched.ID, branched.Title)
	summary := tui2.SessionSummary{
		ID: branched.ID, Title: branched.Title,
		Detail: branched.Model + " \u00b7 current", Preview: branched.Preview,
		Tags: append([]string(nil), branched.Tags...),
	}
	for _, s := range summaries {
		if s.ID == branched.ID {
			summary = s
			break
		}
	}
	result.Summary = summary
	result.Messages = messagesFromSession(branched)
	return result, nil
}

// openTUIBranchList returns parent, sibling and child sessions related to the
// active session for the /branches panel.
func openTUIBranchList(backend *tui2.AgentBackend, store session.Store) []tui2.BranchInfo {
	if backend == nil || store == nil {
		return nil
	}
	cur := backend.Session()
	if cur == nil {
		return nil
	}
	js, ok := store.(*session.JSONLStore)
	if !ok {
		return nil
	}
	var out []tui2.BranchInfo
	seen := map[string]bool{}
	add := func(ses *session.Session, relation string) {
		if ses == nil || ses.ID == "" || seen[ses.ID] {
			return
		}
		seen[ses.ID] = true
		detail := fmt.Sprintf("forked at msg %d", ses.ForkPoint)
		if ses.Model != "" {
			detail += " \u00b7 " + ses.Model
		}
		if ses.UpdatedAt.IsZero() == false {
			detail += " \u00b7 " + shortSessionLabel(ses.UpdatedAt)
		}
		title := ses.Title
		if strings.TrimSpace(title) == "" {
			title = ses.ID
		}
		out = append(out, tui2.BranchInfo{
			ID: ses.ID, Title: title, Detail: detail,
			Current: ses.ID == cur.ID, Relation: relation,
		})
	}
	if cur.ParentSessionID != "" {
		if parent, err := js.Load(cur.ParentSessionID); err == nil && parent != nil {
			add(parent, "parent")
		}
		if siblings, err := js.ListChildren(cur.ParentSessionID); err == nil {
			for _, sib := range siblings {
				add(sib, "sibling")
			}
		}
	}
	if own, err := js.ListChildren(cur.ID); err == nil {
		for _, ch := range own {
			add(ch, "child")
		}
	}
	return out
}
