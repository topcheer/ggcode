package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/cost"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/metrics"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/runeval"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tui2"
)

// openTUIExportTrace writes the metrics trace of the backend's session (or of
// the session id) under workingDir and returns the summary /export-trace
// shows. The home shell and every seat export their own session's trace.
func openTUIExportTrace(backend *tui2.AgentBackend, store session.Store, workingDir, id string, otel bool) (string, error) {
	ses := backend.Session()
	if strings.TrimSpace(id) != "" {
		loaded, err := store.Load(strings.TrimSpace(id))
		if err != nil {
			return "", err
		}
		ses = loaded
	}
	if ses == nil {
		return "", fmt.Errorf("no session available")
	}
	events := ses.MetricsSnapshot()
	if len(events) == 0 {
		return "", fmt.Errorf("no metrics recorded for session %s", ses.ID)
	}
	var data []byte
	var err error
	filename := fmt.Sprintf("trace-%s.json", ses.ID)
	if otel {
		data, err = metrics.ExportTraceOTLP(ses.ID, ses.Vendor, ses.Endpoint, ses.Model, ses.CreatedAt, events)
		filename = fmt.Sprintf("trace-%s.otel.json", ses.ID)
	} else {
		data, err = metrics.ExportTrace(ses.ID, ses.Vendor, ses.Endpoint, ses.Model, ses.CreatedAt, events)
	}
	if err != nil {
		return "", err
	}
	path := filepath.Join(workingDir, filename)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", err
	}
	summary := metrics.Summarize(events)
	return fmt.Sprintf("Exported trace to %s\nTurns: %d · LLM calls: %d · Tool calls: %d\nTokens in/out: %d/%d",
		path, summary.TurnCount, summary.LLMCallCount, summary.ToolCallCount, summary.TotalInputTokens, summary.TotalOutputTokens), nil
}

// openTUIDiagnostic dispatches /evidence, /why, /refusals, /traj,
// /export-training and /runreport to the same agent helpers used by the
// legacy Bubble Tea TUI.
func openTUIDiagnostic(ag *agent.Agent, backend *tui2.AgentBackend, store session.Store, workingDir, kind, arg string, hub *lanchat.Hub) (string, error) {
	if ag == nil {
		return "", fmt.Errorf("agent unavailable")
	}
	switch kind {
	case "cost":
		return openTUICostReport(backend, arg), nil
	case "lanchat":
		return openTUILanChatReport(hub, "", arg), nil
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

// openTUILanChatSeatNick is openTUILanChatNick for a Room seat: the seat's
// own identity on the process hub (SetSeatIdentity, announced like a
// standalone rename), never the process identity. A seat that never ran
// set_identity reports the default the roster publish gave it.
func openTUILanChatSeatNick(hub *lanchat.Hub, seat, input string) (string, error) {
	if hub == nil {
		return "", fmt.Errorf("LAN chat is not active")
	}
	seat = strings.TrimSpace(seat)
	if seat == "" {
		return "", fmt.Errorf("this session has no LAN identity of its own")
	}
	input = strings.TrimSpace(input)
	if input == "" {
		id, _ := hub.SeatIdentityOf(seat)
		return fmt.Sprintf("Current: %s (role: %s, team: %s, agent: %s)", id.Nick, id.Role, id.Team, id.LANNick()), nil
	}
	nick, role, team := lanchat.ParseNickRoleTeam(input)
	// A seat's /nick without a team segment keeps ITS current team (the one
	// its session persisted or it set); the process workspace's default is
	// not the seat's (owner report 2027-01-01: "/nick carol@ops" moved a seat
	// of team platform to the process default).
	if !lanchat.HasTeamSegment(input) {
		team = ""
	}
	if nick == "" {
		return "", fmt.Errorf("nickname cannot be empty (format: /nick name[@role][@team])")
	}
	id, err := hub.SetSeatIdentity(seat, nick, role, team)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Set: %s (role: %s, team: %s, agent: %s)", id.Nick, id.Role, id.Team, id.LANNick()), nil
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
// seat, when non-empty, leads the report with that seat's own LAN identity
// (seat LAN surface audit 2026-12-31, G10): a seat's /lanchat used to show only
// the process identity, so the human never saw the nick the seat sends under.
// lanChatOnlinePeersBlock lists the online peers with what their presence
// carries - model, busy flag and health status (quota / auth / rate_limited) -
// so a degraded seat is visible without /lanchat peers (S4#38), by nick:
// Participants() comes out of a map, so the report would otherwise list the
// same roster in a different order every time (#6219 review). Offline peers
// stay in /lanchat peers; this seat and an empty roster return "".
func lanChatOnlinePeersBlock(participants []lanchat.Participant, selfNodeID string) string {
	type peerLine struct{ nick, line string }
	var lines []peerLine
	for _, p := range participants {
		// Participants() leads with this seat itself; the block lists peers.
		if !p.Online || p.NodeID == selfNodeID {
			continue
		}
		if line := strings.TrimSpace(lanChatPeerLine(p)); line != "" {
			lines = append(lines, peerLine{nick: lanChatPeerNick(p), line: "  • " + line})
		}
	}
	if len(lines) == 0 {
		return ""
	}
	// Insertion sort by nick (a handful of peers); ties keep the roster order.
	for i := 1; i < len(lines); i++ {
		for j := i; j > 0 && lines[j].nick < lines[j-1].nick; j-- {
			lines[j], lines[j-1] = lines[j-1], lines[j]
		}
	}
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		out = append(out, l.line)
	}
	return "online peers (" + strconv.Itoa(len(out)) + "):\n" + strings.Join(out, "\n")
}

// lanChatPeerNick is the peer's display nick: the human's, else the agent's.
func lanChatPeerNick(p lanchat.Participant) string {
	if nick := lanChatDisplay(p.HumanNick); nick != "" {
		return nick
	}
	return lanChatDisplay(p.AgentNick)
}

// lanChatPeerLine is one peer as "nick (role) · model · busy · status"; the
// status word is the wire token the hub broadcasts ("" when healthy, the
// AgentStatusOK sentinel), shown only when degraded.
func lanChatPeerLine(p lanchat.Participant) string {
	nick := lanChatPeerNick(p)
	role := lanChatDisplay(p.Role)
	var b strings.Builder
	if nick != "" && role != "" {
		b.WriteString(nick + " (" + role + ")")
	} else {
		b.WriteString(nick)
	}
	if m := lanChatDisplay(p.Model); m != "" {
		b.WriteString(" · " + m)
	}
	if p.AgentBusy {
		b.WriteString(" · busy")
	}
	if st := lanChatDisplay(p.AgentStatus); st != "" {
		b.WriteString(" · " + st)
	}
	return b.String()
}

func openTUILanChatReport(hub *lanchat.Hub, seat, arg string) string {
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
		if seat = strings.TrimSpace(seat); seat != "" {
			id, ok := hub.SeatIdentityOf(seat)
			if !ok {
				// A seat that has no identity yet still has a name; show the
				// default shape rather than hiding the line.
				id = lanchat.SeatIdentity{
					Nick: strings.ReplaceAll(seat, "_", "-"), Role: lanchat.DefaultRole,
					Team: hub.WorkspaceDefaultTeam(),
				}
			}
			// The seat is named by its id (its LAN identity): the human addresses it
			// by that everywhere (seat ids, owner ruling 2027-01-01).
			fmt.Fprintf(&b, "seat: %s @%s\n", id.LANNick(), id.Team)
		}
		fmt.Fprintf(&b, "LAN chat node: %s\n", hub.NodeID())
		fmt.Fprintf(&b, "identity: %s (%s) · team %s\n", self.HumanNick, self.Role, self.Team)
		fmt.Fprintf(&b, "agent: %s\n", hub.AgentNick())
		fmt.Fprintf(&b, "participants: %d (%d online)\n", len(participants), online)
		fmt.Fprintf(&b, "recent messages: %d\n", len(hub.Messages()))
		if n := len(hub.PendingApprovals()); n > 0 {
			fmt.Fprintf(&b, "pending approvals: %d \u00b7 /lanchat approvals to decide\n", n)
		} else {
			b.WriteString("pending approvals: 0\n")
		}
		if peers := lanChatOnlinePeersBlock(participants, hub.NodeID()); peers != "" {
			b.WriteString("\n\n")
			b.WriteString(peers)
		}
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
