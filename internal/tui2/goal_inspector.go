package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// OpenGoal shows the workspace goal graph in a scrollable Markdown dialog.
func (s *Shell) OpenGoal() {
	if s.goalOpen || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	if s.opts.GoalProvider == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Goal graph is unavailable in this session.")}, true)
		s.SetStatus(s.trUI("Goal graph unavailable"))
		return
	}
	report := strings.TrimSpace(s.opts.GoalProvider())
	if goal := strings.TrimSpace(s.autopilotGoal()); goal != "" {
		report = "## " + s.trUI("Active autopilot goal") + "\n\n" + goal + "\n\n---\n\n" + report
	}
	if report == "" {
		report = s.trUI("No goal graph in this workspace yet.") + "\n\n" + s.trUI("Use the `goal_graph` tool to create goals, milestones and tasks.")
	}
	s.goalOpen = true
	th := s.theme
	cleanup := func() {
		s.goalOpen = false
		s.goalDLG = nil
		s.goalMD = nil
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "goal",
		Title:       s.trUI("Goal graph"),
		Width:       88,
		ScrollBody:  true,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	md := s.newMarkdown("goal.body", s.markdownOpts(report))
	md.Node.Style.Width = core.Percent(100)
	dlg.Body.AddChild(md.Node)
	bindDialogScrollKeys(dlg)
	hint := widgets.NewText("goal.hint", widgets.TextOptions{
		Text:  "↑↓ pgup/pgdn scroll · esc close",
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)
	s.goalDLG = dlg
	s.goalMD = md
	r := route.Route{Kind: route.Dialog, ID: "goal"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: dlg.Root, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

type inspectorEntry struct {
	id, title, desc string
	open            func()
}

// OpenInspector opens a hub listing every available panel, so features remain
// discoverable even if their slash command is forgotten.
func (s *Shell) OpenInspector() {
	if s.inspectorPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	entries := []inspectorEntry{
		{"mcp", "MCP servers", "Inspect MCP connections, reconnect, enable/disable, refresh", s.OpenMCP},
		{"im", "IM adapters", "Inspect IM bridge adapters, mute and toggle", s.OpenIM},
		{"pc", "PrivateClaw", "Relay sessions: create, invite, renew, close, bind", s.OpenPC},
		{"agents", "Agents & teammates", "Live subagent and swarm streaming output", s.OpenAgents},
		{"skills", "Skills", "Browse skills and insert invocation prompts", s.OpenSkills},
		{"tools", "Tools", "Browse registered agent tools and copy names", s.OpenTools},
		{"files", "Files", "Browse workspace files and insert paths", s.OpenFiles},
		{"sessions", "Sessions", "Browse, pin, rename and switch sessions", s.OpenSessions},
		{"search", "Search sessions", "Search message text across all sessions", func() { s.OpenSessionSearch("") }},
		{"checkpoints", "Checkpoints", "Browse, revert, undo and redo file checkpoints", s.OpenCheckpoints},
		{"tasks", "Task board", "Browse tasks and update their status", s.OpenTasks},
		{"inbox", "Inbox", "Everything waiting for you: approvals, questions, LAN messages, cron results, reports", s.OpenInbox},
		{"cron", "Cron jobs", "Inspect, pause, resume and delete scheduled jobs", s.OpenCron},
		{"plugins", "Plugins", "Loaded plugins and their tools", s.OpenPlugins},
		{"hooks", "Hooks", "Configured hook events and actions", s.OpenHooks},
		{"debug", "Debug log", "In-memory debug ring viewer", s.OpenDebug},
		{"diff", "Git diff", "Scrollable working-tree diff", s.OpenGitDiff},
		{"instructions", "Instructions & memory", "System prompt, memory files and keyed instructions", s.OpenInstructions},
		{"stats", "Session stats", "Latency, token, tool and per-turn metrics", s.OpenStats},
		{"usage", "Vendor usage", "Quota and balance usage for the current endpoint", s.OpenUsage},
		{"config", "Configuration", "Browse safe configuration settings", s.OpenConfig},
		{"connect", "Connections", "Vendors, endpoints, API keys and models", s.OpenConnect},
		{"goal", "Goal graph", "Workspace goal, milestones and tasks", s.OpenGoal},
	}
	s.inspectorPanel = s.openListPanel(listPanelConfig{
		ID:          "inspector.panel",
		Title:       fmt.Sprintf("Panels (%d)", len(entries)),
		Placeholder: "Filter panels by name or description…",
		Width:       88,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			items := make([]widgets.SelectItem, 0, len(entries))
			for _, e := range entries {
				if q != "" && !strings.Contains(strings.ToLower(e.title+" "+e.desc+" "+e.id), q) {
					continue
				}
				items = append(items, widgets.SelectItem{ID: e.id, Label: e.title, Description: e.desc})
			}
			return items
		},
		Detail: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			return s.trUI("panel") + ": " + item.ID + "\n" + item.Description
		},
		Hint: func(n int) string { return fmt.Sprintf("%d panels · enter open · esc close", n) },
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) {
			s.openInspectorEntry(pl, item)
		},
		Actions: []listPanelAction{
			{
				Label: func(*listPanelState) string { return "Open" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.openInspectorEntry(pl, item)
					}
				},
			},
		},
		OnClose: func() { s.inspectorPanel = nil },
	})
	// Closures above capture the entries slice; keep it alive via the panels
	// themselves (no extra state required).
	_ = entries
}

func (s *Shell) openInspectorEntry(pl *listPanelState, item widgets.SelectItem) {
	// Rebuild the same entry table to find the opener by id.
	entries := []inspectorEntry{
		{"mcp", "", "", s.OpenMCP},
		{"im", "", "", s.OpenIM},
		{"pc", "", "", s.OpenPC},
		{"agents", "", "", s.OpenAgents},
		{"skills", "", "", s.OpenSkills},
		{"tools", "", "", s.OpenTools},
		{"files", "", "", s.OpenFiles},
		{"sessions", "", "", s.OpenSessions},
		{"search", "", "", func() { s.OpenSessionSearch("") }},
		{"checkpoints", "", "", s.OpenCheckpoints},
		{"tasks", "", "", s.OpenTasks},
		{"inbox", "", "", s.OpenInbox},
		{"cron", "", "", s.OpenCron},
		{"plugins", "", "", s.OpenPlugins},
		{"hooks", "", "", s.OpenHooks},
		{"debug", "", "", s.OpenDebug},
		{"diff", "", "", s.OpenGitDiff},
		{"instructions", "", "", s.OpenInstructions},
		{"stats", "", "", s.OpenStats},
		{"usage", "", "", s.OpenUsage},
		{"config", "", "", s.OpenConfig},
		{"connect", "", "", s.OpenConnect},
		{"goal", "", "", s.OpenGoal},
	}
	var open func()
	for _, e := range entries {
		if e.id == item.ID {
			open = e.open
			break
		}
	}
	if open == nil {
		return
	}
	pl.close()
	s.ui(func() { open() })
}

// handleGoalSlash sets, clears or displays the strategist-visible autopilot
// goal. With no argument it opens the goal graph dialog with the active
// autopilot goal shown at the top.
func (s *Shell) handleGoalSlash(arg string) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		if goal := strings.TrimSpace(s.autopilotGoal()); goal != "" {
			s.appendEntry(&Entry{Kind: EntrySystem, Text: "Active autopilot goal: " + goal}, true)
		} else {
			s.appendEntry(&Entry{Kind: EntrySystem, Text: "No autopilot goal is set. Use /goal <objective> to declare one for the strategist."}, true)
		}
		s.OpenGoal()
		return
	}
	if strings.EqualFold(arg, "clear") || strings.EqualFold(arg, "off") {
		if ctrl := s.autopilotGoalController(); ctrl != nil {
			ctrl.ClearAutopilotGoal()
			s.appendEntry(&Entry{Kind: EntrySystem, Text: "Autopilot goal cleared."}, true)
			s.SetStatus("Autopilot goal cleared")
			s.toast("Autopilot goal cleared", s.theme.Muted)
		} else {
			s.appendEntry(&Entry{Kind: EntryError, Text: "Autopilot goal control is unavailable in this session."}, true)
			s.SetStatus("Autopilot goal unavailable")
		}
		return
	}
	ctrl := s.autopilotGoalController()
	if ctrl == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Autopilot goal control is unavailable in this session."}, true)
		s.SetStatus("Autopilot goal unavailable")
		return
	}
	if len([]rune(arg)) > 500 {
		arg = string([]rune(arg)[:497]) + "..."
	}
	ctrl.SetAutopilotGoal(arg)
	s.appendEntry(&Entry{Kind: EntrySystem, Text: "Autopilot goal set: " + arg}, true)
	s.SetStatus("Autopilot goal set")
	s.toast("Autopilot goal set", s.theme.Success)
}

func (s *Shell) autopilotGoalController() AutopilotGoalController {
	if s.backend == nil {
		return nil
	}
	ctrl, _ := s.backend.(AutopilotGoalController)
	return ctrl
}

func (s *Shell) autopilotGoal() string {
	if ctrl := s.autopilotGoalController(); ctrl != nil {
		return ctrl.AutopilotGoal()
	}
	return ""
}
