package main

import (
	"fmt"
	"strconv"
	"strings"

	"context"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/cost"
	"github.com/topcheer/ggcode/internal/knight"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/runeval"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tui2"
)

// openTUIDiagnostic dispatches /evidence, /why, /refusals, /traj,
// /export-training and /runreport to the same agent helpers used by the
// legacy Bubble Tea TUI.
func openTUIDiagnostic(ag *agent.Agent, backend *tui2.AgentBackend, store session.Store, workingDir, kind, arg string, k *knight.Knight, hub *lanchat.Hub, cfg *config.Config) (string, error) {
	if ag == nil {
		return "", fmt.Errorf("agent unavailable")
	}
	switch kind {
	case "cost":
		return openTUICostReport(backend, arg), nil
	case "knight":
		return openTUIKnightReport(k, cfg, arg), nil
	case "lanchat":
		return openTUILanChatReport(hub, arg), nil
	case "evidence":
		out := agent.FormatCitations(agent.EvidenceCitations(ag.Messages()))
		if out == "" {
			return "No evidence citations found in the last answer.", nil
		}
		return out, nil
	case "why":
		parts := []string{"/why"}
		if f := strings.Fields(arg); len(f) > 0 {
			parts = append(parts, f...)
		}
		out := agent.ExplainDecisions(ag.Messages(), agent.WhyCountArg(parts))
		if out == "" {
			return "No recent decisions to explain yet.", nil
		}
		return out, nil
	case "refusals":
		fields := strings.Fields(arg)
		if len(fields) > 0 {
			switch strings.ToLower(fields[0]) {
			case "clear":
				ag.ClearRefusals()
				return "Refusal ledger cleared.", nil
			case "forget", "remove", "delete", "rm":
				if len(fields) < 2 {
					return "", fmt.Errorf("usage: /refusals forget <n> (n = index from /refusals)")
				}
				n, err := strconv.Atoi(fields[1])
				if err != nil {
					return "", fmt.Errorf("usage: /refusals forget <n> (n must be a number from /refusals)")
				}
				if ex := ag.ForgetRefusal(n); ex != "" {
					return fmt.Sprintf("Forgot refusal #%d: %q", n, ex), nil
				}
				return fmt.Sprintf("No refusal #%d - run /refusals to list entries.", n), nil
			}
		}
		return ag.RefusalSummary(), nil
	case "traj":
		fields := strings.Fields(arg)
		sub := "list"
		if len(fields) > 0 {
			sub = strings.ToLower(fields[0])
		}
		switch sub {
		case "clear", "purge":
			if len(fields) >= 2 && strings.EqualFold(fields[1], "global") {
				if err := agent.TrajClearGlobalLearnings(); err != nil {
					return "", err
				}
				return "Global trajectory learnings cleared.", nil
			}
			if err := agent.TrajClearLearnings(workingDir); err != nil {
				return "", err
			}
			out := "Workspace trajectory learnings cleared."
			if n, err := agent.TrajGlobalRemaining(); err == nil && n > 0 {
				out += fmt.Sprintf(" (%d global learning(s) remain; use /traj clear global to remove them)", n)
			}
			return out, nil
		case "list", "":
			views := agent.TrajListLearnings(workingDir)
			if len(views) == 0 {
				return "No trajectory learnings yet.", nil
			}
			var b strings.Builder
			fmt.Fprintf(&b, "Trajectory learnings (%d):\n", len(views))
			for i, v := range views {
				marker := " "
				if v.General {
					marker = "g"
				}
				insight := []rune(v.Insight)
				if len(insight) > 80 {
					insight = append(insight[:80], []rune("...")...)
				}
				fmt.Fprintf(&b, "%s %2d. [%s] %s (conf %.2f, x%d)\n", marker, i+1, v.Type, string(insight), v.Confidence, v.Reinforced+1)
			}
			return strings.TrimRight(b.String(), "\n"), nil
		case "export":
			out := agent.TrajGlobalStorePath()
			if len(fields) >= 2 {
				out = strings.TrimSpace(fields[1])
			}
			if out == "" {
				return "", fmt.Errorf("no export path available")
			}
			n, err := agent.TrajExportLearnings(workingDir, out)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("Exported %d trajectory learning(s) to %s", n, out), nil
		case "import":
			in := agent.TrajGlobalStorePath()
			if len(fields) >= 2 {
				in = strings.TrimSpace(fields[1])
			}
			if in == "" {
				return "", fmt.Errorf("no import path available")
			}
			n, err := agent.TrajMergeInto(workingDir, in)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("Imported %d trajectory learning(s) from %s", n, in), nil
		default:
			return "Usage: /traj [list | clear [global] | export [path] | import [path]]", nil
		}
	case "export-training":
		msgs := ag.Messages()
		if len(msgs) == 0 {
			return "No messages to export.", nil
		}
		n, err := agent.ExportSessionTrainingSample(workingDir, "(tui manual export)", msgs)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Exported %d training sample(s).", n), nil
	case "runreport":
		fields := strings.Fields(arg)
		if len(fields) > 0 && (fields[0] == "all" || fields[0] == "-a" || fields[0] == "--all") {
			return openTUIRunReportAll(store), nil
		}
		var msgs []provider.Message
		if ag != nil {
			msgs = ag.Messages()
		}
		if len(msgs) == 0 && backend != nil {
			if ses := backend.Session(); ses != nil {
				msgs = ses.Messages
			}
		}
		if len(msgs) == 0 {
			return "No messages to evaluate yet.", nil
		}
		var usage []runeval.UsageSample
		if backend != nil {
			if ses := backend.Session(); ses != nil {
				for _, e := range ses.UsageHistory {
					usage = append(usage, runeval.UsageSample{Source: e.Source, Usage: e.Usage})
				}
			}
		}
		return runeval.Render(runeval.EvaluateWithCoordination(msgs, usage, runeval.CoordEventsFromMessages(msgs))), nil
	}
	return "", fmt.Errorf("unknown diagnostic %q", kind)
}

func openTUIRunReportAll(store session.Store) string {
	js, ok := store.(*session.JSONLStore)
	if !ok {
		return "Cross-session report requires a JSONL session store."
	}
	list, err := js.List()
	if err != nil {
		return fmt.Sprintf("Failed to list sessions: %v", err)
	}
	if len(list) > 50 {
		list = list[:50]
	}
	reports := make([]runeval.SessionReport, 0, len(list))
	for _, meta := range list {
		full, err := js.Load(meta.ID)
		if err != nil || full == nil || len(full.Messages) == 0 {
			reports = append(reports, runeval.SessionReport{ID: meta.ID, Title: meta.Title})
			continue
		}
		usage := make([]runeval.UsageSample, 0, len(full.UsageHistory))
		for _, e := range full.UsageHistory {
			usage = append(usage, runeval.UsageSample{Source: e.Source, Usage: e.Usage})
		}
		reports = append(reports, runeval.SessionReport{
			ID: meta.ID, Title: meta.Title,
			Report: runeval.EvaluateWithCoordination(full.Messages, usage, runeval.CoordEventsFromMessages(full.Messages)),
		})
	}
	return runeval.RenderAggregate(runeval.Aggregate(reports))
}

// openTUICostReport renders the same per-model token cost breakdown as the
// legacy /cost command using the shared pricing table.
func openTUICostReport(backend *tui2.AgentBackend, arg string) string {
	if backend == nil {
		return "No active session."
	}
	fields := strings.Fields(arg)
	if len(fields) > 0 && (fields[0] == "all" || fields[0] == "-a" || fields[0] == "--all") {
		return "Cross-session cost totals are not available yet; /cost shows the current session."
	}
	ses := backend.Session()
	if ses == nil {
		return "No active session."
	}
	usage := ses.TokenUsage
	history := append([]session.UsageEntry(nil), ses.UsageHistory...)
	if usage.Total() == 0 && len(history) == 0 {
		return "No token usage recorded yet for this session."
	}
	type modelGroup struct {
		model, vendor, endpoint string
		usage                   provider.TokenUsage
	}
	groups := map[string]*modelGroup{}
	var order []string
	for _, entry := range history {
		key := entry.Vendor + "/" + entry.Model
		g, ok := groups[key]
		if !ok {
			g = &modelGroup{model: entry.Model, vendor: entry.Vendor, endpoint: entry.Endpoint}
			groups[key] = g
			order = append(order, key)
		}
		g.usage = g.usage.Add(entry.Usage)
	}
	if len(groups) == 0 {
		groups[""] = &modelGroup{model: ses.Model, vendor: ses.Vendor, usage: usage}
		order = []string{""}
	}
	var b strings.Builder
	b.WriteString("Session Cost Breakdown:\n\n")
	grand := 0.0
	metered := false
	for _, key := range order {
		g := groups[key]
		gu := g.usage
		if gu.Total() == 0 {
			continue
		}
		fmt.Fprintf(&b, "  %s (%s)\n", g.model, g.vendor)
		fmt.Fprintf(&b, "    Input tokens:       %s\n", humanTokens(gu.DisplayInputTokens()))
		fmt.Fprintf(&b, "    Output tokens:      %s\n", humanTokens(gu.OutputTokens))
		if gu.CacheRead > 0 {
			fmt.Fprintf(&b, "    Cache read:         %s\n", humanTokens(gu.CacheRead))
		}
		if gu.CacheWrite > 0 {
			fmt.Fprintf(&b, "    Cache write:        %s\n", humanTokens(gu.CacheWrite))
		}
		rate := cost.ResolveRate(g.vendor, g.endpoint, g.model)
		if rate.IsKnown() {
			if !rate.IsMetered() {
				plan := rate.Plan
				if plan == "" {
					plan = string(rate.Type)
				}
				fmt.Fprintf(&b, "    Cost:               included in %s\n\n", plan)
			} else {
				metered = true
				usd, _ := rate.CostUSD(gu.DisplayInputTokens(), gu.OutputTokens, gu.CacheRead, gu.CacheWrite)
				grand += usd
				fmt.Fprintf(&b, "    Cost:               $%.4f\n", usd)
				fmt.Fprintf(&b, "    (rate: $%.2f/M in, $%.2f/M out)\n\n", rate.InputPerM, rate.OutputPerM)
			}
		} else {
			b.WriteString("    Cost:               (no pricing data)\n\n")
		}
	}
	b.WriteString("  ─────────────────────────────────\n")
	fmt.Fprintf(&b, "  Total tokens:       %s\n", humanTokens(usage.Total()))
	if metered && grand > 0 {
		fmt.Fprintf(&b, "  Total estimated:    $%.4f\n", grand)
	}
	return strings.TrimRight(b.String(), "\n")
}

func humanTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// openTUIKnightReport renders Knight guardian status/subcommands for /knight.
func openTUIKnightReport(k *knight.Knight, cfg *config.Config, arg string) string {
	fields := strings.Fields(arg)
	sub := "status"
	if len(fields) > 0 {
		sub = strings.ToLower(fields[0])
	}
	if sub == "on" || sub == "off" {
		enable := sub == "on"
		if cfg == nil {
			return "Config is not available."
		}
		if err := cfg.SaveKnightEnabled(enable); err != nil {
			return fmt.Sprintf("Failed to update Knight setting: %v", err)
		}
		if k == nil {
			if enable {
				return "Knight enabled. Restart to apply."
			}
			return "Knight disabled. Restart to apply."
		}
		if enable {
			if err := k.Enable(context.Background()); err != nil {
				return fmt.Sprintf("Knight config saved, but failed to start: %v", err)
			}
			return "Knight enabled and started."
		}
		k.Disable()
		return "Knight disabled and stopped."
	}
	if k == nil {
		return "Knight is not available in this session."
	}
	switch sub {
	case "status", "":
		lines := []string{"Knight status: " + k.Status()}
		if k.Running() {
			lines = append(lines, "running: yes")
		} else {
			lines = append(lines, "running: no")
		}
		used, remaining, limit := k.BudgetStatus()
		if limit == 0 {
			lines = append(lines, fmt.Sprintf("budget: %d tokens used / unlimited", used))
		} else {
			lines = append(lines, fmt.Sprintf("budget: %d used / %d remaining / %d total", used, remaining, limit))
		}
		if q := k.Queue(); q != nil {
			if items, err := q.List(); err == nil {
				lines = append(lines, fmt.Sprintf("queued candidates: %d", len(items)))
			}
		}
		if idx := k.Index(); idx != nil {
			if active, err := idx.ActiveSkills(); err == nil {
				lines = append(lines, fmt.Sprintf("active skills: %d", len(active)))
			}
			if staging, err := idx.StagingSkills(); err == nil {
				lines = append(lines, fmt.Sprintf("staging skills: %d", len(staging)))
			}
		}
		return strings.Join(lines, "\n")
	case "budget":
		used, remaining, limit := k.BudgetStatus()
		if limit == 0 {
			return fmt.Sprintf("Knight budget: %d tokens used / unlimited", used)
		}
		return fmt.Sprintf("Knight budget: %d used / %d remaining / %d total", used, remaining, limit)
	case "queue":
		q := k.Queue()
		if q == nil {
			return "No Knight queue available."
		}
		items, err := q.List()
		if err != nil {
			return fmt.Sprintf("Error: %v", err)
		}
		if len(items) == 0 {
			return "No deferred Knight candidates."
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Deferred Knight candidates (%d):\n", len(items))
		for _, item := range items {
			age := "new"
			if !item.FirstQueuedAt.IsZero() {
				age = fmt.Sprintf("%dd", int(time.Since(item.FirstQueuedAt).Hours()/24))
			}
			fmt.Fprintf(&b, "  • %s:%s [priority=%.1f, touches=%d, age=%s, category=%s, evidence=%d]\n", item.Scope, item.Name, item.QueuePriority, item.QueueTouchCount, age, item.Category, item.EvidenceCount)
		}
		return strings.TrimRight(b.String(), "\n")
	case "skills":
		idx := k.Index()
		if idx == nil {
			return "Knight skill index unavailable."
		}
		active, _ := idx.ActiveSkills()
		if len(active) == 0 {
			return "No active Knight skills."
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Active Knight skills (%d):\n", len(active))
		for _, s := range active {
			status := "✓"
			if s.Meta.Frozen {
				status = "🔒"
			}
			ref := knight.FormatSkillRefForDisplay(s.Scope, s.Name)
			used, _, _ := k.SkillUsage(ref)
			exposed, _ := k.SkillPromptExposure(ref)
			okN, failN := k.SkillPromptOutcome(ref)
			fmt.Fprintf(&b, "  %s %s (%s): %s [shown=%d, runs=+%d/-%d, used=%d]\n", status, s.Name, s.Scope, s.Meta.Description, exposed, okN, failN, used)
		}
		return strings.TrimRight(b.String(), "\n")
	case "staging":
		idx := k.Index()
		if idx == nil {
			return "Knight skill index unavailable."
		}
		staging, _ := idx.StagingSkills()
		if len(staging) == 0 {
			return "No staging Knight skills."
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Staging Knight skills (%d):\n", len(staging))
		for _, s := range staging {
			fmt.Fprintf(&b, "  • %s (%s): %s\n", s.Name, s.Scope, s.Meta.Description)
		}
		return strings.TrimRight(b.String(), "\n")
	case "policies":
		policies := k.AutoPolicies()
		if len(policies) == 0 {
			return "No Knight auto policies configured."
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Knight auto policies (%d):\n", len(policies))
		for _, p := range policies {
			eff := "active"
			if !p.Effective {
				eff = "inactive"
				if p.Reason != "" {
					eff += ": " + p.Reason
				}
			}
			fmt.Fprintf(&b, "  • %s [%s] (%s): %s Guardrail: %s\n", p.Name, p.Mode, eff, p.Description, p.Guardrail)
		}
		return strings.TrimRight(b.String(), "\n")
	case "memory":
		entries, err := k.RecentSemanticMemory(20)
		if err != nil {
			return fmt.Sprintf("Error: %v", err)
		}
		if len(entries) == 0 {
			return "No Knight semantic memory yet."
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Knight semantic memory (%d):\n", len(entries))
		for _, e := range entries {
			when := ""
			if !e.Time.IsZero() {
				when = e.Time.Format("2006-01-02 15:04") + " "
			}
			fmt.Fprintf(&b, "  • %s[%s] %s\n", when, e.Kind, e.Summary)
		}
		return strings.TrimRight(b.String(), "\n")
	case "audit":
		report, err := k.RunGovernanceAudit(30 * 24 * time.Hour)
		if err != nil {
			return fmt.Sprintf("Error: %v", err)
		}
		return report.FormatHuman()
	case "reflect":
		report, err := k.RunSelfReflection(context.Background(), 7*24*time.Hour)
		if err != nil {
			return fmt.Sprintf("Error: %v", err)
		}
		return report.FormatHuman()
	default:
		return "Knight commands: status, budget, queue, skills, staging, policies, memory, audit, reflect, on, off"
	}
}

// openTUILanChatNick implements /nick for the opentui frontend. With no
// argument it reports the current identity; otherwise it parses
// name[@role][@team], defaults the team from the workspace, and applies it.
func openTUILanChatNick(hub *lanchat.Hub, input string) (string, error) {
	if hub == nil {
		return "", fmt.Errorf("LAN chat is not active")
	}
	input = strings.TrimSpace(input)
	if input == "" {
		return fmt.Sprintf("Current: %s (role: %s, team: %s, agent: %s)",
			hub.HumanNick(), hub.Role(), hub.Team(), hub.AgentNick()), nil
	}
	nick, role, team := lanchat.ParseNickRoleTeam(input)
	if !lanchat.HasTeamSegment(input) {
		team = hub.WorkspaceDefaultTeam()
	}
	if nick == "" {
		return "", fmt.Errorf("nickname cannot be empty (format: /nick name[@role][@team])")
	}
	if err := hub.SetNickRoleTeam(nick, role, team); err != nil {
		return "", err
	}
	return fmt.Sprintf("Set: %s (role: %s, team: %s, agent: %s)",
		hub.HumanNick(), role, team, hub.AgentNick()), nil
}

// openTUILanChatReport renders LAN chat node status, peers and messages.
func openTUILanChatReport(hub *lanchat.Hub, arg string) string {
	if hub == nil {
		return "LAN chat is not running in this session."
	}
	sub := "status"
	if f := strings.Fields(arg); len(f) > 0 {
		sub = strings.ToLower(f[0])
	}
	switch sub {
	case "status", "":
		self := hub.SelfParticipant()
		participants := hub.Participants()
		online := 0
		for _, p := range participants {
			if p.Online {
				online++
			}
		}
		var b strings.Builder
		fmt.Fprintf(&b, "LAN chat node: %s\n", hub.NodeID())
		fmt.Fprintf(&b, "identity: %s (%s) · team %s\n", self.HumanNick, self.Role, self.Team)
		fmt.Fprintf(&b, "agent: %s\n", hub.AgentNick())
		fmt.Fprintf(&b, "participants: %d (%d online)\n", len(participants), online)
		fmt.Fprintf(&b, "recent messages: %d\n", len(hub.Messages()))
		fmt.Fprintf(&b, "pending approvals: %d\n", len(hub.PendingApprovals()))
		return strings.TrimRight(b.String(), "\n")
	case "peers":
		participants := hub.Participants()
		if len(participants) == 0 {
			return "No LAN chat peers discovered yet."
		}
		var b strings.Builder
		fmt.Fprintf(&b, "LAN chat peers (%d):\n", len(participants))
		for _, p := range participants {
			state := "offline"
			if p.Online {
				state = "online"
			}
			busy := ""
			if p.AgentBusy {
				busy = " busy"
			}
			role := p.Role
			if role == "" {
				role = "agent"
			}
			fmt.Fprintf(&b, "  • %s (%s · %s%s) team=%s model=%s", p.HumanNick, role, state, busy, p.Team, p.Model)
			if p.AgentStatus != "" {
				fmt.Fprintf(&b, " status=%q", p.AgentStatus)
			}
			b.WriteString("\n")
		}
		return strings.TrimRight(b.String(), "\n")
	case "messages":
		msgs := hub.Messages()
		if len(msgs) == 0 {
			return "No LAN chat messages yet."
		}
		if len(msgs) > 20 {
			msgs = msgs[len(msgs)-20:]
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Recent LAN chat messages (%d):\n", len(msgs))
		for _, m := range msgs {
			when := ""
			if m.Timestamp > 0 {
				when = time.Unix(m.Timestamp, 0).Format("15:04") + " "
			}
			from := m.FromNick
			if from == "" {
				from = m.FromRole
			}
			target := "@all"
			if !m.IsBroadcast() {
				target = m.ToRole
				if m.ToNodeID != "" {
					target = m.ToNodeID
				}
			}
			content := strings.ReplaceAll(m.Content, "\n", " ")
			if r := []rune(content); len(r) > 140 {
				content = string(r[:140]) + "…"
			}
			fmt.Fprintf(&b, "  %s%s → %s: %s\n", when, from, target, content)
		}
		return strings.TrimRight(b.String(), "\n")
	default:
		return "Usage: /lanchat [status | peers | messages]"
	}
}
