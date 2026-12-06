package tui

import (
	stdctx "context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/atotto/clipboard"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/context"
	"github.com/topcheer/ggcode/internal/cost"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/metrics"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/runeval"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/util"
	"github.com/topcheer/ggcode/internal/version"
)

type sessionLister interface {
	List() ([]*session.Session, error)
}

func resolveSessionID(store sessionLister, query string) (string, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return "", fmt.Errorf("empty session id")
	}
	sessions, err := store.List()
	if err != nil {
		return "", err
	}
	for _, s := range sessions {
		if s.ID == query {
			return s.ID, nil
		}
	}
	lowerQuery := strings.ToLower(query)
	stages := []struct {
		name string
		fn   func(*session.Session) bool
	}{
		{"id prefix", func(s *session.Session) bool { return strings.HasPrefix(s.ID, query) }},
		{"id substring", func(s *session.Session) bool { return strings.Contains(s.ID, query) }},
		{"title substring", func(s *session.Session) bool {
			return s.Title != "" && strings.Contains(strings.ToLower(s.Title), lowerQuery)
		}},
	}
	for _, st := range stages {
		var matches []*session.Session
		for _, s := range sessions {
			if st.fn(s) {
				matches = append(matches, s)
			}
		}
		if len(matches) == 1 {
			return matches[0].ID, nil
		}
		if len(matches) > 1 {
			var b strings.Builder
			fmt.Fprintf(&b, "ambiguous session reference %q (%d matches by %s):", query, len(matches), st.name)
			const maxList = 5
			for i, s := range matches {
				if i >= maxList {
					fmt.Fprintf(&b, "\n  ... and %d more", len(matches)-maxList)
					break
				}
				ts := s.CreatedAt.Format("2006-01-02 15:04")
				fmt.Fprintf(&b, "\n  %s  %s  (%s)", s.ID, s.Title, ts)
			}
			return "", fmt.Errorf("%s", b.String())
		}
	}
	return "", fmt.Errorf("no session matching %q", query)
}

func (m *Model) resumeSession(id string) tea.Cmd {

	m.pendingResumeID = id
	return func() tea.Msg {
		if m.sessionStore == nil {
			return streamMsg(m.t("session.store_missing"))
		}
		resolved, err := resolveSessionID(m.sessionStore, id)
		if err != nil {
			return sessionResumeLoadedMsg{requestedID: id, err: err}
		}
		ses, err := m.sessionStore.Load(resolved)
		return sessionResumeLoadedMsg{
			requestedID: id,
			session:     ses,
			err:         err,
		}
	}
}

func (m *Model) applyResumedSession(ses *session.Session) {
	if ses == nil {
		return
	}

	if m.loading {
		m.chatWriteSystem(nextSystemID(), m.t("session.switch_blocked_running"))
		return
	}

	if m.session != nil && m.session.ID != ses.ID && m.sessionStore != nil {
		oldSes := m.session
		oldStore := m.sessionStore

		m.snapshotTasksInto(oldSes)
		safego.Go("tui.applyResumedSession.metaFlush", func() {
			if jsonlStore, ok := oldStore.(*session.JSONLStore); ok {
				if err := jsonlStore.AppendMetaToDisk(oldSes); err != nil {
					debug.Log("tui", "applyResumedSession metaFlush: %v", err)
				}
			}
		})
	}

	m.switchToSession(ses, false)
}

func publishCurrentSessionCmd(reset bool) tea.Cmd {
	return func() tea.Msg {
		return tunnelPublishCurrentSessionMsg{reset: reset}
	}
}

func (m *Model) snapshotDisplayNameResolver() func(vendor, endpoint string) (string, string) {
	if m.config == nil {
		return func(vendor, endpoint string) (string, string) { return vendor, endpoint }
	}
	vendors := make(map[string]config.VendorConfig, len(m.config.Vendors))
	for k, vc := range m.config.Vendors {
		eps := make(map[string]config.EndpointConfig, len(vc.Endpoints))
		for ek, ev := range vc.Endpoints {
			eps[ek] = ev
		}
		vc.Endpoints = eps
		vendors[k] = vc
	}
	lang := m.config.Language
	return func(vendor, endpoint string) (string, string) {
		vd, ed := vendor, endpoint
		if vc, ok := vendors[vendor]; ok {
			if vc.DisplayName != "" {
				vd = config.LocalizedVendorDisplay(vendor, vc.DisplayName, lang)
			}
			if ep, ok := vc.Endpoints[endpoint]; ok {
				epName := ep.DisplayName
				if epName == "" {
					epName = endpoint
				}
				ed = config.LocalizedEndpointDisplay(vendor, endpoint, epName, lang)
			}
		}
		return vd, ed
	}
}

func (m *Model) exportSession(id string) tea.Cmd {

	displayResolve := m.snapshotDisplayNameResolver()
	store := m.sessionStore
	tr := m.t
	return func() tea.Msg {
		if store == nil {
			return streamMsg(tr("session.store_missing"))
		}

		resolved, err := resolveSessionID(store, id)
		if err != nil {
			return streamMsg(tr("session.export_failed", err))
		}

		ses, err := store.LoadWithOptions(resolved, true)
		if err != nil {
			return streamMsg(tr("session.export_failed", err))
		}
		vendorDisplay, endpointDisplay := displayResolve(ses.Vendor, ses.Endpoint)
		md := session.ExportSessionMarkdownWithDisplay(ses, vendorDisplay, endpointDisplay)
		filename := fmt.Sprintf("session-%s.md", resolved)
		if err := os.WriteFile(filename, []byte(md), 0644); err != nil {
			return streamMsg(m.t("session.write_failed", err))
		}
		return streamMsg(m.t("session.exported", resolved, filename))
	}
}

func (m *Model) exportTraceSession(id string, otelFormat bool) tea.Cmd {

	var events []metrics.MetricEvent
	var sessionID, vendor, endpoint, model string
	var createdAt time.Time
	hasCurrent := false
	if id == "" && m.session != nil {
		hasCurrent = true
		sessionID = m.session.ID
		vendor = m.session.Vendor
		endpoint = m.session.Endpoint
		model = m.session.Model
		createdAt = m.session.CreatedAt

		events = m.session.MetricsSnapshot()
	}
	store := m.sessionStore
	tr := m.t
	return func() tea.Msg {
		if id == "" {

			if !hasCurrent {
				return streamMsg(tr("trace.no_session"))
			}
		} else {

			if store == nil {
				return streamMsg(tr("session.store_missing"))
			}
			resolved, err := resolveSessionID(store, id)
			if err != nil {
				return streamMsg(tr("trace.export_failed", err))
			}
			ses, err := store.LoadWithOptions(resolved, true)
			if err != nil {
				return streamMsg(tr("trace.export_failed", err))
			}
			sessionID = resolved
			vendor = ses.Vendor
			endpoint = ses.Endpoint
			model = ses.Model
			createdAt = ses.CreatedAt
			events = ses.Metrics
		}

		if len(events) == 0 {
			return streamMsg(tr("trace.no_metrics"))
		}

		var data []byte
		var err error
		filename := fmt.Sprintf("trace-%s.json", sessionID)
		msgKey := "trace.exported"
		if otelFormat {
			data, err = metrics.ExportTraceOTLP(sessionID, vendor, endpoint, model, createdAt, events)
			filename = fmt.Sprintf("trace-%s.otel.json", sessionID)
			msgKey = "trace.exported_otel"
		} else {
			data, err = metrics.ExportTrace(sessionID, vendor, endpoint, model, createdAt, events)
		}
		if err != nil {
			return streamMsg(tr("trace.export_failed", err))
		}

		if err := os.WriteFile(filename, data, 0644); err != nil {
			return streamMsg(tr("trace.write_failed", err))
		}

		summary := metrics.Summarize(events)
		return streamMsg(tr(msgKey,
			sessionID, filename,
			summary.TurnCount, summary.LLMCallCount, summary.ToolCallCount,
			summary.TotalInputTokens, summary.TotalOutputTokens))
	}
}

func (m *Model) handleToolsCommand() tea.Cmd {
	if m.agent == nil {
		return func() tea.Msg {
			return streamMsg("Agent not initialized.")
		}
	}
	reg := m.agent.ToolRegistry()
	if reg == nil {
		return func() tea.Msg {
			return streamMsg("Tool registry not available.")
		}
	}
	tools := reg.List()
	if len(tools) == 0 {
		return func() tea.Msg {
			return streamMsg("No tools registered.")
		}
	}

	sort.Slice(tools, func(i, j int) bool {
		return tools[i].Name() < tools[j].Name()
	})
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Available tools (%d):\n\n", len(tools)))
	b.WriteString(toolSearchListing(m.agent.ToolSearchStatus()))
	for _, t := range tools {
		name := t.Name()
		desc := t.Description()

		if len(desc) > 120 {
			desc = desc[:117] + "..."
		}
		b.WriteString(fmt.Sprintf("  %-20s %s\n", name, desc))
	}
	return func() tea.Msg {
		return streamMsg(b.String())
	}
}

// toolSearchListing renders the tool_search section of /tools. tool_search is a
// per-agent meta-tool dispatched by name, not a registry entry, so the registry
// listing below never shows it; without this section a user checking /tools
// would conclude the feature is not registered at all. Returns "" when
// deferred disclosure is off.
func toolSearchListing(enabled bool, deferred, activated int, servers string) string {
	if !enabled {
		return ""
	}
	return fmt.Sprintf("  %-20s %s\n"+
		"  Dynamic tool search is on: %d MCP tool schemas are hidden from the model until searched for.\n"+
		"  Deferred servers: %s\n"+
		"  Activated so far: %d. Set GGCODE_TOOL_SEARCH=off to always send the full list.\n\n",
		"tool_search", "Search and activate deferred MCP tool schemas (meta-tool, dispatched by name).",
		deferred, servers, activated)
}

func (m *Model) handleFilesCommand() tea.Cmd {
	if m.agent == nil {
		return func() tea.Msg {
			return streamMsg(m.t("files.disabled"))
		}
	}
	cpMgr := m.agent.CheckpointManager()
	if cpMgr == nil {
		return func() tea.Msg {
			return streamMsg(m.t("files.disabled"))
		}
	}
	files := cpMgr.ModifiedFiles()
	if len(files) == 0 {
		return func() tea.Msg {
			return streamMsg(m.t("files.none"))
		}
	}
	totalEdits := 0
	for _, f := range files {
		totalEdits += f.Edits
	}
	var b strings.Builder
	b.WriteString(m.t("files.title", len(files), totalEdits))
	for _, f := range files {
		newFlag := ""
		if f.IsNew {
			newFlag = " (new)"
		}
		b.WriteString(m.t("files.item", f.Path, f.Edits, f.LastTool, newFlag))
	}
	b.WriteString(m.t("files.hint"))
	return func() tea.Msg {
		return streamMsg(b.String())
	}
}

func (m *Model) handleCheckpointsCommand() tea.Cmd {
	m.openInspectorPanel(inspectorPanelCheckpoints)
	return nil
}

func (m *Model) handleMemoryCommand(parts []string) tea.Cmd {
	sub := ""
	if len(parts) > 1 {
		sub = strings.ToLower(parts[1])
	}
	switch sub {
	case "list":
		m.openInspectorPanel(inspectorPanelMemory)
	case "clear":
		if m.autoMem == nil {
			m.chatWriteSystem(nextSystemID(), m.t("memory.auto_unavailable"))
			return nil
		}
		if err := m.autoMem.Clear(); err != nil {
			m.chatWriteSystem(nextSystemID(), m.t("memory.clear_failed", err))
			return nil
		}
		m.chatWriteSystem(nextSystemID(), m.t("memory.cleared"))
	case "forget", "restore":

		if m.autoMem == nil {
			m.chatWriteSystem(nextSystemID(), m.t("memory.auto_unavailable"))
			return nil
		}
		if len(parts) < 3 {
			m.chatWriteSystem(nextSystemID(), m.t("memory.forget_usage"))
			return nil
		}
		if sub == "forget" {
			if err := m.autoMem.ForgetKey(parts[2]); err != nil {
				m.chatWriteSystem(nextSystemID(), m.t("memory.forget_failed", err))
				return nil
			}
			m.chatWriteSystem(nextSystemID(), m.t("memory.forgot", parts[2]))
			return nil
		}
		if err := m.autoMem.RestoreKey(parts[2]); err != nil {
			m.chatWriteSystem(nextSystemID(), m.t("memory.restore_failed", err))
			return nil
		}
		m.chatWriteSystem(nextSystemID(), m.t("memory.restored", parts[2]))
	case "forgotten":
		if m.autoMem == nil {
			m.chatWriteSystem(nextSystemID(), m.t("memory.auto_unavailable"))
			return nil
		}
		items := m.autoMem.ListForgotten()
		if len(items) == 0 {
			m.chatWriteSystem(nextSystemID(), m.t("memory.forgotten_empty"))
			return nil
		}
		var b strings.Builder
		b.WriteString(m.t("memory.forgotten_title"))
		for _, it := range items {
			b.WriteString("  " + it + "\n")
		}
		b.WriteString("\n")
		m.chatWriteSystem(nextSystemID(), b.String())
	default:
		m.openInspectorPanel(inspectorPanelMemory)
	}
	return nil
}

func (m *Model) handleBugCommand() tea.Cmd {

	cfgVendor, cfgModel := "", ""
	hasCfg := m.config != nil
	if hasCfg {
		cfgVendor, cfgModel = m.config.Vendor, m.config.Model
	}
	sesID, sesMsgs := "", 0
	hasSes := m.session != nil
	if hasSes {
		sesID, sesMsgs = m.session.ID, len(m.session.Messages)
	}
	nServers := len(m.mcpServers)
	chatList := m.chatList
	trFn := m.t
	return func() tea.Msg {
		var b strings.Builder
		b.WriteString(trFn("bug.title"))

		b.WriteString(trFn("bug.version", version.Display()))
		b.WriteString(trFn("bug.os", runtime.GOOS, runtime.GOARCH))
		b.WriteString(trFn("bug.go", runtime.Version()))

		if hasCfg {
			b.WriteString(trFn("bug.provider", cfgVendor))
			b.WriteString(trFn("bug.model", cfgModel))
		}

		if hasSes {
			b.WriteString(trFn("bug.session", sesID, sesMsgs))
		}

		if nServers > 0 {
			b.WriteString(trFn("bug.mcp", nServers))
		}

		if chatList != nil {
			for i := chatList.Len() - 1; i >= 0; i-- {
				item := chatList.ItemAt(i)
				text := stripAnsiForChat(item.Render(200))
				if idx := strings.LastIndex(text, "Error:"); idx >= 0 {
					end := idx + 500
					if end > len(text) {
						end = len(text)
					}
					b.WriteString(trFn("bug.last_error", text[idx:end]))
					break
				}
			}
		}

		b.WriteString(trFn("bug.hint"))
		return streamMsg(b.String())
	}
}

func (m *Model) handleStatusCommand() tea.Cmd {
	m.openInspectorPanel(inspectorPanelStatus)
	return nil
}

func (m *Model) handlePluginsCommand() tea.Cmd {
	m.openInspectorPanel(inspectorPanelPlugins)
	return nil
}

func (m *Model) handleInspectorCommand(parts []string) tea.Cmd {
	kind := inspectorPanelStatus
	if len(parts) > 1 {
		switch strings.ToLower(parts[1]) {
		case "sessions", "session", "s":
			kind = inspectorPanelSessions
		case "checkpoints", "checkpoint", "c":
			kind = inspectorPanelCheckpoints
		case "memory", "mem":
			kind = inspectorPanelMemory
		case "todos", "todo", "t":
			kind = inspectorPanelTodos
		case "plugins", "plugin", "p":
			kind = inspectorPanelPlugins
		case "config", "cfg":
			kind = inspectorPanelConfig
		case "status", "stat":
			kind = inspectorPanelStatus
		}
	}
	m.openInspectorPanel(kind)
	return nil
}

func (m *Model) handleMCPCommand(parts []string) tea.Cmd {
	// #5699: /mcp answers|answer|discard manage the deferred-answer queue.
	if len(parts) >= 2 {
		switch parts[1] {
		case "answers", "pending":
			return m.handleMCPAnswersListCommand()
		case "answer":
			return m.handleMCPAnswerCommand(parts[2:])
		case "discard", "cancel":
			return m.handleMCPDiscardCommand(parts[2:])
		}
	}
	if len(m.mcpServers) == 0 {
		m.chatWriteSystem(nextSystemID(), m.t("mcp.none"))
		return nil
	}
	m.openMCPPanel()
	return nil
}

func (m *Model) handleDiffCommand(parts []string) tea.Cmd {
	args := []string{"diff"}
	if len(parts) > 1 {
		args = append(args, parts[1:]...)
	}
	workDir := workingDirFromModel(m)

	return func() tea.Msg {
		ctx, cancel := stdctx.WithTimeout(stdctx.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = workDir
		output, err := cmd.CombinedOutput()
		if err != nil {
			return streamMsg(fmt.Sprintf("git diff error: %v", err))
		}

		result := strings.TrimSpace(string(output))
		if result == "" {
			return streamMsg("No changes detected (working tree clean).")
		}

		maxLines := 200
		lines := strings.Split(result, "\n")
		if len(lines) > maxLines {

			statArgs := []string{"diff", "--stat"}

			for _, p := range parts[1:] {
				if p != "diff" && p != "--stat" {
					statArgs = append(statArgs, p)
				}
			}
			statCmd := exec.CommandContext(ctx, "git", statArgs...)
			statCmd.Dir = workDir
			statOutput, statErr := statCmd.CombinedOutput()

			var sb strings.Builder
			if statErr == nil && strings.TrimSpace(string(statOutput)) != "" {
				sb.WriteString(strings.TrimSpace(string(statOutput)))
				sb.WriteString("\n\n")
			}
			sb.WriteString(strings.Join(lines[:maxLines], "\n"))
			sb.WriteString(fmt.Sprintf("\n\n... (%d more lines, run /diff <file> to narrow)", len(lines)-maxLines))
			result = sb.String()
		}

		return streamMsg("```\n" + result + "\n```")
	}
}

func (m *Model) handleHooksCommand() tea.Cmd {
	m.openHooksPanel()
	return nil
}

func (m *Model) handleTitleCommand(title string) tea.Cmd {
	if m.session == nil {
		return func() tea.Msg { return streamMsg("No active session.") }
	}
	if title == "" {
		current := m.session.Title
		if current == "" {
			current = "(untitled)"
		}
		msg := fmt.Sprintf("Current title: %s\n\nUsage: /title <new title> to rename this session.\n", current)
		return func() tea.Msg { return streamMsg(msg) }
	}

	if len([]rune(title)) > 120 {
		title = string([]rune(title)[:117]) + "..."
	}
	oldTitle := m.session.Title
	m.session.Title = title
	m.session.UpdatedAt = time.Now()

	store := m.sessionStore
	if store != nil {
		successMsg := fmt.Sprintf("Session renamed: %s → %s\n", oldTitle, title)
		ses := m.session
		return func() tea.Msg {
			if err := store.AppendMetaToDisk(ses); err != nil {
				return streamMsg(fmt.Sprintf("Failed to save title: %v\n", err))
			}
			return streamMsg(successMsg)
		}
	}
	msg := fmt.Sprintf("Session renamed: %s → %s\n", oldTitle, title)
	return func() tea.Msg { return streamMsg(msg) }
}

func sessionLabel(ses *session.Session) string {
	if t := strings.TrimSpace(ses.Title); t != "" {
		return t
	}
	return ses.ID
}

func (m *Model) handleSessionPinCommand() tea.Cmd {
	return m.handleSessionPinStateCommand(true)
}

func (m *Model) handleSessionUnpinCommand() tea.Cmd {
	return m.handleSessionPinStateCommand(false)
}

func (m *Model) handleSessionPinStateCommand(pinned bool) tea.Cmd {
	if m.session == nil {
		return func() tea.Msg { return streamMsg("No active session.") }
	}
	store := m.sessionStore
	if store == nil {
		return func() tea.Msg { return streamMsg("No session store available.") }
	}
	ses := m.session
	verb := "pinned"
	if !pinned {
		verb = "unpinned"
	}
	return func() tea.Msg {
		if err := store.SetPinned(ses, pinned); err != nil {
			return streamMsg(fmt.Sprintf("Failed to save pin state: %v\n", err))
		}
		hint := ""
		if pinned {
			hint = "\nPinned sessions are never removed by cleanup and appear first in /sessions.\n"
		}
		return streamMsg(fmt.Sprintf("Session %s: %s%s\n", verb, sessionLabel(ses), hint))
	}
}

func (m *Model) handleTagCommand(args []string) tea.Cmd {
	if m.session == nil {
		return func() tea.Msg { return streamMsg("No active session.") }
	}
	if len(args) == 0 {
		return m.handleTagsCommand()
	}
	store := m.sessionStore
	if store == nil {
		return func() tea.Msg { return streamMsg("No session store available.") }
	}
	ses := m.session
	merged := make([]string, 0, len(ses.Tags)+len(args))
	merged = append(merged, ses.Tags...)
	merged = append(merged, args...)
	return func() tea.Msg {
		if err := store.SetTags(ses, merged); err != nil {
			return streamMsg(fmt.Sprintf("Failed to save tags: %v\n", err))
		}
		if len(ses.Tags) == 0 {
			return streamMsg("No tags to add.\n")
		}
		return streamMsg(fmt.Sprintf("Session tags: %s\n", strings.Join(ses.Tags, ", ")))
	}
}

func (m *Model) handleUntagCommand(args []string) tea.Cmd {
	if m.session == nil {
		return func() tea.Msg { return streamMsg("No active session.") }
	}
	if len(args) == 0 {
		return func() tea.Msg { return streamMsg("Usage: /untag <tag>...\n") }
	}
	store := m.sessionStore
	if store == nil {
		return func() tea.Msg { return streamMsg("No session store available.") }
	}
	ses := m.session
	remove := make(map[string]bool, len(args))
	for _, a := range args {
		remove[strings.ToLower(strings.TrimSpace(a))] = true
	}
	kept := make([]string, 0, len(ses.Tags))
	for _, t := range ses.Tags {
		if !remove[strings.ToLower(t)] {
			kept = append(kept, t)
		}
	}
	return func() tea.Msg {
		if err := store.SetTags(ses, kept); err != nil {
			return streamMsg(fmt.Sprintf("Failed to save tags: %v\n", err))
		}
		if len(ses.Tags) == 0 {
			return streamMsg("Session tags cleared.\n")
		}
		return streamMsg(fmt.Sprintf("Session tags: %s\n", strings.Join(ses.Tags, ", ")))
	}
}

func (m *Model) handleTagsCommand() tea.Cmd {
	if m.session == nil {
		return func() tea.Msg { return streamMsg("No active session.") }
	}
	if len(m.session.Tags) == 0 {
		return func() tea.Msg { return streamMsg("No tags. Add some with /tag <tag>...\n") }
	}
	return func() tea.Msg {
		return streamMsg(fmt.Sprintf("Session tags: %s\n", strings.Join(m.session.Tags, ", ")))
	}
}

func (m *Model) handleRunReportCommand(args []string) tea.Cmd {

	if len(args) > 0 && (args[0] == "all" || args[0] == "-a" || args[0] == "--all") {
		return m.handleRunReportAllCommand()
	}
	msgs := m.currentSessionMessages()
	if len(msgs) == 0 {
		m.chatWriteSystem(nextSystemID(), "No messages to evaluate yet.")
		return nil
	}
	var usage []runeval.UsageSample
	if m.session != nil {
		mu := m.sessionMutex()
		mu.Lock()
		history := append([]session.UsageEntry(nil), m.session.UsageHistory...)
		mu.Unlock()
		usage = make([]runeval.UsageSample, 0, len(history))
		for _, e := range history {
			usage = append(usage, runeval.UsageSample{Source: e.Source, Usage: e.Usage})
		}
	}
	m.chatWriteSystem(nextSystemID(), runeval.Render(runeval.EvaluateWithCoordination(
		msgs, usage, runeval.CoordEventsFromMessages(msgs))))
	return nil
}

func (m *Model) handleRunReportAllCommand() tea.Cmd {
	jsonlStore, ok := m.sessionStore.(*session.JSONLStore)
	if !ok {
		m.chatWriteSystem(nextSystemID(), "Cross-session report requires a JSONL session store.")
		m.chatListScrollToBottom()
		return nil
	}
	list, err := jsonlStore.List()
	if err != nil {
		m.chatWriteSystem(nextSystemID(), fmt.Sprintf("Failed to list sessions: %v", err))
		m.chatListScrollToBottom()
		return nil
	}

	if len(list) > 50 {
		list = list[:50]
	}
	sessionReports := make([]runeval.SessionReport, 0, len(list))
	for _, meta := range list {

		full, err := jsonlStore.Load(meta.ID)
		if err != nil || full == nil || len(full.Messages) == 0 {
			sessionReports = append(sessionReports, runeval.SessionReport{ID: meta.ID, Title: meta.Title})
			continue
		}
		usage := make([]runeval.UsageSample, 0, len(full.UsageHistory))
		for _, e := range full.UsageHistory {
			usage = append(usage, runeval.UsageSample{Source: e.Source, Usage: e.Usage})
		}
		sessionReports = append(sessionReports, runeval.SessionReport{
			ID:     meta.ID,
			Title:  meta.Title,
			Report: runeval.EvaluateWithCoordination(full.Messages, usage, runeval.CoordEventsFromMessages(full.Messages)),
		})
	}
	m.chatWriteSystem(nextSystemID(), runeval.RenderAggregate(runeval.Aggregate(sessionReports)))
	return nil
}

func (m *Model) handleCostCommand(args []string) tea.Cmd {

	if len(args) > 0 && (args[0] == "all" || args[0] == "-a" || args[0] == "--all") {
		return m.handleCostAllCommand()
	}

	if m.session == nil {
		m.chatWriteSystem(nextSystemID(), "No active session.")
		return nil
	}

	mu := m.sessionMutex()
	mu.Lock()
	usage := m.session.TokenUsage
	history := append([]session.UsageEntry(nil), m.session.UsageHistory...)
	mu.Unlock()
	if usage.Total() == 0 {
		usage = m.sidebarSessionUsage()
	}

	if usage.Total() == 0 {
		m.chatWriteSystem(nextSystemID(), "No token usage recorded yet for this session.")
		return nil
	}

	type modelGroup struct {
		model    string
		vendor   string
		endpoint string
		usage    provider.TokenUsage
	}
	groups := map[string]*modelGroup{}
	var groupOrder []string

	for _, entry := range history {
		key := entry.Vendor + "/" + entry.Model
		g, ok := groups[key]
		if !ok {
			g = &modelGroup{
				model:    entry.Model,
				vendor:   entry.Vendor,
				endpoint: entry.Endpoint,
			}
			groups[key] = g
			groupOrder = append(groupOrder, key)
		}
		g.usage = g.usage.Add(entry.Usage)
	}

	if len(groups) == 0 {
		groups[""] = &modelGroup{
			model:  m.session.Model,
			vendor: m.session.Vendor,
			usage:  usage,
		}
		groupOrder = []string{""}
	}

	var sb strings.Builder
	sb.WriteString("Session Cost Breakdown:\n\n")

	var grandCost float64
	var hasMeteredRate bool

	for _, key := range groupOrder {
		g := groups[key]
		gu := g.usage
		if gu.Total() == 0 {
			continue
		}

		sb.WriteString(fmt.Sprintf("  %s (%s)\n", g.model, g.vendor))
		sb.WriteString(fmt.Sprintf("    Input tokens:       %s\n", humanizeTokenCount(gu.InputTokens)))
		sb.WriteString(fmt.Sprintf("    Output tokens:      %s\n", humanizeTokenCount(gu.OutputTokens)))
		if gu.CacheRead > 0 {
			sb.WriteString(fmt.Sprintf("    Cache read:         %s\n", humanizeTokenCount(gu.CacheRead)))
		}
		if gu.CacheWrite > 0 {
			sb.WriteString(fmt.Sprintf("    Cache write:        %s\n", humanizeTokenCount(gu.CacheWrite)))
		}

		rate := resolveRate(g.vendor, g.endpoint, g.model)
		if rate.IsKnown() {
			if !rate.IsMetered() {
				planLabel := rate.Plan
				if planLabel == "" {
					planLabel = string(rate.Type)
				}
				sb.WriteString(fmt.Sprintf("    Cost:               included in %s\n\n", planLabel))
			} else {
				hasMeteredRate = true

				modelCost := float64(gu.DisplayInputTokens())*rate.InputPerM/1e6 +
					float64(gu.OutputTokens)*rate.OutputPerM/1e6 +
					float64(gu.CacheRead)*rate.CacheReadPerM/1e6 +
					float64(gu.CacheWrite)*rate.CacheWritePerM/1e6
				grandCost += modelCost
				sb.WriteString(fmt.Sprintf("    Cost:               $%.4f\n", modelCost))
				sb.WriteString(fmt.Sprintf("    (rate: $%.2f/M in, $%.2f/M out)\n\n", rate.InputPerM, rate.OutputPerM))
			}
		} else {
			sb.WriteString("    Cost:               (no pricing data)\n\n")
		}
	}

	sb.WriteString("  \u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\n")
	sb.WriteString(fmt.Sprintf("  Total tokens:       %s\n", humanizeTokenCount(usage.Total())))
	if hasMeteredRate && grandCost > 0 {
		sb.WriteString(fmt.Sprintf("  Total estimated:    $%.4f\n", grandCost))
	}

	m.chatWriteSystem(nextSystemID(), sb.String())
	return nil
}

func (m *Model) handleCostAllCommand() tea.Cmd {
	m.chatWriteSystem(nextSystemID(), "Cross-session cost totals are being rebuilt on the live usage pipeline (#2150). /cost shows the current session.")
	return nil
}

func resolveRate(vendor, endpoint, model string) cost.ModelRate {
	pt := cost.DefaultPricingTable()

	if rate, ok := pt.Get(vendor, model); ok {
		return rate
	}

	if cost.IsCodingPlanEndpoint(endpoint) {
		return cost.ModelRate{
			Type: cost.PricingSubscription,
			Plan: "Coding Plan",
		}
	}

	if plan := cost.IsSubscriptionVendor(vendor); plan != "" {
		return cost.ModelRate{
			Type: cost.PricingSubscription,
			Plan: plan,
		}
	}

	return cost.ModelRate{}
}

func (m *Model) handleForecastCommand(args []string) tea.Cmd {
	if m.sessionStore == nil {
		m.chatWriteSystem(nextSystemID(), "No session store available for forecasting.")
		return nil
	}

	prompt := strings.TrimSpace(m.input.Value())
	if prompt == "" && m.session != nil {
		for _, msg := range m.session.Messages {
			if msg.Role != "user" {
				continue
			}
			for _, b := range msg.Content {
				if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
					prompt = b.Text
					break
				}
			}
			if prompt != "" {
				break
			}
		}
	}
	if prompt == "" {
		m.chatWriteSystem(nextSystemID(), "Type a task in the composer first (or run inside a session to forecast similar past runs).")
		return nil
	}

	workspace := m.currentWorkspacePath()
	if workspace == "" {
		m.chatWriteSystem(nextSystemID(), "No workspace path available for history lookup.")
		return nil
	}
	sessions, err := m.sessionStore.ListForWorkspace(workspace)
	if err != nil {
		m.chatWriteSystem(nextSystemID(), "Failed to load session history: "+err.Error())
		return nil
	}

	var samples []cost.RunSample
	for _, ses := range sessions {
		if m.session != nil && ses.ID == m.session.ID {
			continue
		}
		total := 0
		for _, e := range ses.UsageHistory {
			total += e.Usage.Total()
		}
		if total == 0 {
			continue
		}
		fp := ""
		for _, msg := range ses.Messages {
			if msg.Role != "user" {
				continue
			}
			for _, b := range msg.Content {
				if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
					fp = b.Text
				}
			}
			if fp != "" {
				break
			}
		}
		if fp == "" {
			continue
		}
		samples = append(samples, cost.RunSample{FirstPrompt: fp, Tokens: total})
	}

	fc := cost.ForecastTokens(samples, prompt)
	if fc.Neighbors == 0 {
		m.chatWriteSystem(nextSystemID(), "No past runs with recorded usage in this workspace yet - nothing to forecast from.")
		return nil
	}

	var sb strings.Builder

	shown := util.Truncate(prompt, 60)
	if len([]rune(prompt)) > 60 {
		shown += "..."
	}
	sb.WriteString(fmt.Sprintf("Cost forecast (before running):\n"))
	sb.WriteString(fmt.Sprintf("  Task: %s\n", "\""+shown+"\""))
	if fc.Degraded {
		sb.WriteString(fmt.Sprintf("  (few similar runs - range covers all %d runs in this workspace)\n", fc.Neighbors))
	} else {
		sb.WriteString(fmt.Sprintf("  Based on %d most-similar past runs:\n", fc.Neighbors))
	}
	sb.WriteString(fmt.Sprintf("  Likely range: %s - %s tokens (median %s)\n",
		humanizeTokenCount(fc.Low), humanizeTokenCount(fc.High), humanizeTokenCount(fc.Median)))

	vendor, endpoint, model := "", "", ""
	if m.session != nil {
		m.sessionMutex().Lock()
		vendor, endpoint, model = m.session.Vendor, m.session.Endpoint, m.session.Model
		m.sessionMutex().Unlock()
	}
	rate := resolveRate(vendor, endpoint, model)
	switch rate.Type {
	case cost.PricingSubscription:
		sb.WriteString(fmt.Sprintf("  Cost: covered by %s (no per-token charge)\n", rate.Plan))
	case cost.PricingPerToken:
		blended := (rate.InputPerM + rate.OutputPerM) / 2
		if blended > 0 {
			sb.WriteString(fmt.Sprintf("  Est. cost: %s - %s (blended in/out rate, %s)\n",
				cost.FormatCost(float64(fc.Low)/1e6*blended),
				cost.FormatCost(float64(fc.High)/1e6*blended), model))
		}
	default:
		sb.WriteString("  Cost: unknown rate for current model - tokens above, price not estimated\n")
	}
	sb.WriteString("  Forecast only - actual usage varies with agent behavior.")
	m.chatWriteSystem(nextSystemID(), sb.String())
	return nil
}

func (m *Model) handleReviewCommand(parts []string) tea.Cmd {
	diffArgs := []string{"diff"}
	if len(parts) > 1 {
		for _, p := range parts[1:] {
			if p == "--staged" {
				p = "--cached"
			}
			diffArgs = append(diffArgs, p)
		}
	}

	return func() tea.Msg {

		cmd := exec.Command("git", diffArgs...)
		cmd.Dir = workingDirFromModel(m)
		output, err := cmd.CombinedOutput()
		if err != nil {
			return streamMsg(fmt.Sprintf("git diff error: %v", err))
		}

		diff := strings.TrimSpace(string(output))
		if diff == "" {
			return streamMsg("No changes to review (working tree clean).")
		}

		maxLines := 500
		lines := strings.Split(diff, "\n")
		truncated := false
		if len(lines) > maxLines {
			diff = strings.Join(lines[:maxLines], "\n")
			truncated = true
		}

		var prompt strings.Builder
		prompt.WriteString("Review the following git diff. Focus on:\n")
		prompt.WriteString("1. **Bugs**: Logic errors, edge cases, nil dereferences, off-by-one\n")
		prompt.WriteString("2. **Security**: Injection, path traversal, secrets in code\n")
		prompt.WriteString("3. **Race conditions**: Concurrent access without proper locking\n")
		prompt.WriteString("4. **Resource leaks**: Unclosed files, goroutine leaks, missing defers\n")
		prompt.WriteString("5. **API consistency**: Breaking changes, missing error handling\n\n")
		prompt.WriteString("Be concise. Only mention issues that matter — skip style nits.\n")
		prompt.WriteString("Format: `<severity> <file>:<line> — <issue>` (severity: critical/high/medium/low)\n")
		prompt.WriteString("If no issues found, say \"LGTM\" and explain why the changes look correct.\n\n")
		prompt.WriteString("```diff\n")
		prompt.WriteString(diff)
		prompt.WriteString("\n```")
		if truncated {
			prompt.WriteString(fmt.Sprintf("\n\n(diff truncated: showing first %d of %d lines)", maxLines, len(lines)))
		}

		return reviewReadyMsg{text: prompt.String()}
	}
}

type reviewReadyMsg struct {
	text string
}

func (m *Model) handleCommitCommand(parts []string) tea.Cmd {
	return func() tea.Msg {
		dir := workingDirFromModel(m)

		revCmd := exec.Command("git", "rev-parse", "--is-inside-work-tree")
		revCmd.Dir = dir
		if out, err := revCmd.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "true" {
			return streamMsg("Not a git repository — nothing to commit.")
		}

		customMsg := ""
		amendFlag := false
		for _, p := range parts[1:] {
			if p == "--amend" {
				amendFlag = true
			} else {
				customMsg += p + " "
			}
		}
		customMsg = strings.TrimSpace(customMsg)

		stagedCmd := exec.Command("git", "diff", "--cached", "--stat")
		stagedCmd.Dir = dir
		stagedStat, _ := stagedCmd.CombinedOutput()
		stagedStatStr := strings.TrimSpace(string(stagedStat))

		unstagedCmd := exec.Command("git", "status", "--porcelain")
		unstagedCmd.Dir = dir
		statusOut, _ := unstagedCmd.CombinedOutput()
		statusStr := strings.TrimSpace(string(statusOut))

		if stagedStatStr == "" && statusStr == "" {
			return streamMsg("Nothing to commit — working tree clean.")
		}

		fullDiffCmd := exec.Command("git", "diff", "--cached")
		fullDiffCmd.Dir = dir
		fullDiffOut, _ := fullDiffCmd.CombinedOutput()
		fullDiff := strings.TrimSpace(string(fullDiffOut))

		var prompt strings.Builder
		prompt.WriteString("Create a git commit for the current changes. Follow these steps:\n\n")
		prompt.WriteString("1. Review the staged and unstaged changes below\n")
		if stagedStatStr == "" && statusStr != "" {
			prompt.WriteString("2. Nothing is staged yet — use git_add to stage the appropriate files\n")
		} else {
			prompt.WriteString("2. Files are already staged — proceed to commit\n")
		}
		prompt.WriteString("3. Generate a conventional commit message:\n")
		prompt.WriteString("   - Format: type(scope): description\n")
		prompt.WriteString("   - Types: feat, fix, refactor, docs, test, chore, perf, ci, style, build\n")
		prompt.WriteString("   - First line under 72 chars\n")
		prompt.WriteString("   - Add a body paragraph if the change is complex or touches multiple areas\n")
		prompt.WriteString("4. Use git_commit with the generated message\n")
		if amendFlag {
			prompt.WriteString("5. This is an --amend: update the previous commit instead of creating a new one\n")
		}

		if customMsg != "" {
			prompt.WriteString("\n\n**User-specified commit message (use this as the commit message):**\n")
			prompt.WriteString(customMsg)
			prompt.WriteString("\n")
		}

		prompt.WriteString("\n**Current status (git status --porcelain):**\n```\n")
		prompt.WriteString(statusStr)
		prompt.WriteString("\n```\n")

		if stagedStatStr != "" {
			prompt.WriteString("\n**Staged changes (--stat):**\n```\n")
			prompt.WriteString(stagedStatStr)
			prompt.WriteString("\n```\n")
		}

		if fullDiff != "" {

			maxLines := 500
			lines := strings.Split(fullDiff, "\n")
			truncated := false
			if len(lines) > maxLines {
				fullDiff = strings.Join(lines[:maxLines], "\n")
				truncated = true
			}
			prompt.WriteString("\n**Full staged diff:**\n```diff\n")
			prompt.WriteString(fullDiff)
			prompt.WriteString("\n```")
			if truncated {
				prompt.WriteString(fmt.Sprintf("\n\n(diff truncated: showing first %d of %d lines)", maxLines, len(lines)))
			}
		}

		return commitReadyMsg{text: prompt.String()}
	}
}

type commitReadyMsg struct {
	text string
}

func (m *Model) handleCopyCommand() tea.Cmd {
	return func() tea.Msg {
		if m.chatList == nil {
			return streamMsg("Chat not initialized.")
		}
		text := m.chatList.LastAssistantText()
		if strings.TrimSpace(text) == "" {
			return streamMsg("No assistant response to copy.")
		}
		if err := clipboard.WriteAll(text); err != nil {
			return streamMsg(fmt.Sprintf("Clipboard error: %v", err))
		}
		preview := util.Truncate(strings.TrimSpace(text), 60)
		return streamMsg(fmt.Sprintf("Copied %d chars to clipboard: %s", len(text), preview))
	}
}

func (m *Model) handleContextCommand() tea.Cmd {
	if m.agent == nil {
		m.chatWriteSystem(nextSystemID(), "Agent not initialized.")
		return nil
	}

	cm := m.agent.ContextManager()
	if cm == nil {
		m.chatWriteSystem(nextSystemID(), "Context manager not available.")
		return nil
	}

	ctxWindow := cm.ContextWindow()
	if ctxWindow <= 0 {
		m.chatWriteSystem(nextSystemID(), "Context window size unknown.")
		return nil
	}

	messages := cm.Messages()
	totalTokens := cm.TokenCount()
	usageRatio := cm.UsageRatio()
	compactThreshold := cm.AutoCompactThreshold()

	sysPrompt := m.agent.SystemPrompt()
	sysTokens := context.EstimateTokens(sysPrompt)

	var userMsgs, asstMsgs, toolMsgs int
	var userTokens, asstTokens, toolTokens int
	provExtMsgs, provExtTokens, provFlagged := contextProvenance(messages)
	for _, msg := range messages {
		msgTokens := estimateMessageTokens(msg)
		switch msg.Role {
		case "user":
			userMsgs++
			userTokens += msgTokens
		case "assistant":
			asstMsgs++
			asstTokens += msgTokens
		case "tool":
			toolMsgs++
			toolTokens += msgTokens
		}
	}

	conversationTokens := userTokens + asstTokens + toolTokens
	remaining := ctxWindow - totalTokens
	if remaining < 0 {
		remaining = 0
	}

	pct := usageRatio * 100
	barWidth := 20
	filled := int(usageRatio * float64(barWidth))
	if filled > barWidth {
		filled = barWidth
	}
	var bar string
	for i := 0; i < barWidth; i++ {
		if i < filled {
			bar += "█"
		} else {
			bar += "░"
		}
	}

	var sb strings.Builder
	sb.WriteString("Context Window Usage\n\n")
	sb.WriteString(fmt.Sprintf("  %s %.1f%%\n", bar, pct))
	sb.WriteString(fmt.Sprintf("  %s / %s tokens\n\n", humanizeTokenCount(totalTokens), humanizeTokenCount(ctxWindow)))

	sb.WriteString("Breakdown:\n")
	sb.WriteString(fmt.Sprintf("  System prompt:   %s (%d chars)\n", humanizeTokenCount(sysTokens), len(sysPrompt)))
	sb.WriteString(fmt.Sprintf("  User messages:   %d msgs, %s tokens\n", userMsgs, humanizeTokenCount(userTokens)))
	sb.WriteString(fmt.Sprintf("  Assistant msgs:  %d msgs, %s tokens\n", asstMsgs, humanizeTokenCount(asstTokens)))
	if toolMsgs > 0 {
		sb.WriteString(fmt.Sprintf("  Tool results:    %d msgs, %s tokens\n", toolMsgs, humanizeTokenCount(toolTokens)))
	}
	sb.WriteString(fmt.Sprintf("  Conversation:    %s tokens\n\n", humanizeTokenCount(conversationTokens)))

	if toolMsgs > 0 {
		sb.WriteString("Provenance:\n")
		extPct := float64(provExtTokens) / float64(toolTokens) * 100
		sb.WriteString(fmt.Sprintf("  External sources: %d msgs, %s tokens (%.0f%% of tool results)\n", provExtMsgs, humanizeTokenCount(provExtTokens), extPct))
		sb.WriteString(fmt.Sprintf("  Injection-flagged: %d msgs\n\n", provFlagged))
	}

	sb.WriteString("Capacity:\n")
	sb.WriteString(fmt.Sprintf("  Remaining:       %s tokens\n", humanizeTokenCount(remaining)))
	compactPct := float64(compactThreshold) / float64(ctxWindow) * 100
	sb.WriteString(fmt.Sprintf("  Auto-compact at: %s tokens (%.0f%%)\n", humanizeTokenCount(compactThreshold), compactPct))
	tokensUntilCompact := compactThreshold - totalTokens
	if tokensUntilCompact > 0 {
		sb.WriteString(fmt.Sprintf("  Until compact:   %s tokens\n", humanizeTokenCount(tokensUntilCompact)))
	} else {
		sb.WriteString("  ! Compaction threshold exceeded - will compact on next turn\n")
	}

	m.chatWriteSystem(nextSystemID(), sb.String())
	return nil
}

func estimateMessageTokens(msg provider.Message) int {
	var total int
	for _, block := range msg.Content {
		switch block.Type {
		case "text":
			total += context.EstimateTokens(block.Text)
		case "image":

			total += 1000
		default:

			total += context.EstimateTokens(block.Output+block.ToolName+string(block.Input)) + 6
		}
	}
	return total
}

func (m *Model) handleRegenerateCommand() tea.Cmd {
	if m.loading {
		m.chatWriteSystem(nextSystemID(), m.t("regenerate.busy"))
		return nil
	}
	if m.agent == nil {
		m.chatWriteSystem(nextSystemID(), m.t("regenerate.no_agent"))
		return nil
	}
	cm := m.agent.ContextManager()
	if cm == nil {
		m.chatWriteSystem(nextSystemID(), m.t("regenerate.no_context"))
		return nil
	}

	lastUserText := cm.RemoveLastAssistantGroup()
	if lastUserText == "" {
		m.chatWriteSystem(nextSystemID(), m.t("regenerate.no_response"))
		return nil
	}

	if m.chatList != nil {
		m.chatList.TruncateAfterLastUser()
	}

	m.sessionMutex().Lock()
	if m.session != nil && len(m.session.Messages) > 0 {

		lastUserIdx := -1
		for i := len(m.session.Messages) - 1; i >= 0; i-- {
			if m.session.Messages[i].Role == "user" {
				lastUserIdx = i
				break
			}
		}
		if lastUserIdx >= 0 {
			m.session.Messages = m.session.Messages[:lastUserIdx+1]
		}
	}
	m.sessionMutex().Unlock()

	m.streamBuffer = nil
	m.shellBuffer = nil
	m.streamPrefixWritten = false
	m.setLoading(true)
	m.loopStart = time.Now()
	m.statusActivity = m.t("status.thinking")
	m.statusToolName = ""
	m.statusToolArg = ""
	m.statusToolCount = 0

	if m.agent != nil {
		m.agent.StartRunTracking()
	}

	return tea.Batch(m.startLoadingSpinner(m.statusActivity), m.startAgentWithExpand(lastUserText))
}

func (m *Model) handleGoalCommand(parts []string) tea.Cmd {
	if m.agent == nil {
		m.chatWriteSystem(nextSystemID(), "Agent not initialized.")
		return nil
	}

	arg := strings.TrimSpace(strings.Join(parts[1:], " "))

	if arg == "" {
		goal := m.agent.GetAutopilotGoal()
		if goal == "" {
			m.chatWriteSystem(nextSystemID(), m.t("goal.none"))
		} else {
			m.chatWriteSystem(nextSystemID(), fmt.Sprintf(m.t("goal.current"), goal))
		}
		return nil
	}

	if strings.EqualFold(arg, "clear") || strings.EqualFold(arg, "off") {
		m.agent.ClearAutopilotGoal()
		m.chatWriteSystem(nextSystemID(), m.t("goal.cleared"))
		return nil
	}

	m.agent.SetAutopilotGoal(arg)
	m.chatWriteSystem(nextSystemID(), fmt.Sprintf(m.t("goal.set"), arg))
	return nil
}

func (m *Model) handleRefusalsCommand(parts []string) tea.Cmd {
	if len(parts) > 1 {
		switch strings.ToLower(parts[1]) {
		case "clear":
			if m.agent != nil {
				m.agent.ClearRefusals()
			}
			m.chatWriteSystem(nextSystemID(), "Refusal ledger cleared.")
			return nil
		case "forget", "remove", "delete", "rm":
			// Single-entry removal (user-only path): the tool gate blocks
			// any agent write to the ledger file, so this is the surgical
			// way to drop one wrong entry without clearing the real ones.
			if m.agent == nil {
				m.chatWriteSystem(nextSystemID(), "No agent session yet.")
				return nil
			}
			if len(parts) < 3 {
				m.chatWriteSystem(nextSystemID(), "Usage: /refusals forget <n>  (n = index from /refusals)")
				return nil
			}
			n, err := strconv.Atoi(strings.TrimSpace(parts[2]))
			if err != nil {
				m.chatWriteSystem(nextSystemID(), "Usage: /refusals forget <n>  (n must be a number from /refusals)")
				return nil
			}
			if ex := m.agent.ForgetRefusal(n); ex != "" {
				m.chatWriteSystem(nextSystemID(), fmt.Sprintf("Forgot refusal #%d: %q", n, ex))
			} else {
				m.chatWriteSystem(nextSystemID(), fmt.Sprintf("No refusal #%d - run /refusals to list entries.", n))
			}
			return nil
		}
	}
	if m.agent == nil {
		m.chatWriteSystem(nextSystemID(), "No agent session yet.")
		return nil
	}
	m.chatWriteSystem(nextSystemID(), m.agent.RefusalSummary())
	return nil
}
