package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/provider"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/util"
)

// imSink is the slice of *im.IMEmitter the run mirror drives. Tests substitute
// a recorder; production passes the real emitter.
type imSink interface {
	EmitText(text string) error
	EmitUserTextExcept(text, excludeAdapter string)
	EmitToolStatus(toolName, rawArgs string)
	EmitEvent(event im.OutboundEvent)
	EmitRoundSummary(text string, toolCalls, toolSuccesses, toolFailures int)
	EmitAskUser(text string)
	EmitAskUserInteractive(title string, q toolpkg.AskUserQuestion, fallbackText string) map[string]string
	FormatAskUserPrompt(rawArgs string) string
}

// tui2IMMirror pushes agent run activity to the bound IM channels with the same
// contract as the legacy bubbletea TUI: tool status, tool results (by output
// mode), per-round summaries, user prompt echo, run errors, cron firings and
// ask_user prompts/answers. Stream events arrive from the backend goroutine
// while turn-complete hooks arrive on the UI thread, so the round state is
// guarded. Without this mirror the adapters are online and inbound works, but
// nothing the agent says ever reaches the remote channels.
type tui2IMMirror struct {
	sink imSink
	lang im.ToolLanguage

	mu    sync.Mutex
	round im.SummaryRoundState
}

func newTUI2IMMirror(sink imSink, lang string) *tui2IMMirror {
	return &tui2IMMirror{sink: sink, lang: tui2IMLanguage(lang)}
}

// isSubAgentLifecycleTool reports tools whose calls are sub-agent bookkeeping
// rather than work a remote user should see counted or echoed.
func isSubAgentLifecycleTool(name string) bool {
	switch name {
	case "spawn_agent", "wait_agent", "list_agents":
		return true
	}
	return false
}

// HandleEvent consumes one provider stream event for the active turn.
func (m *tui2IMMirror) HandleEvent(ev provider.StreamEvent) {
	if m == nil || m.sink == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	switch ev.Type {
	case provider.StreamEventText:
		m.round.AppendText(ev.Text)
	case provider.StreamEventToolCallDone:
		m.sink.EmitToolStatus(ev.Tool.Name, string(ev.Tool.Arguments))
		if isSubAgentLifecycleTool(ev.Tool.Name) {
			return
		}
		m.round.NoteToolCall()
	case provider.StreamEventToolResult:
		if isSubAgentLifecycleTool(ev.Tool.Name) {
			return
		}
		m.round.NoteToolResult(ev.IsError)
		toolInfo := im.ToolResultInfo{
			ToolName:     ev.Tool.Name,
			Args:         string(ev.Tool.Arguments),
			Result:       ev.Result,
			IsError:      ev.IsError,
			Detail:       im.DescribeTool(m.lang, ev.Tool.Name, string(ev.Tool.Arguments)).Detail,
			CallNotified: im.IsLongRunningTool(ev.Tool.Name),
		}
		// One event with the modes that want it (legacy per-mode semantics);
		// the manager filters per adapter at delivery (tui2-retirement S4#18).
		m.round.PendingTools = append(m.round.PendingTools, toolInfo)
		mask := uint8(im.ModeVerbose)
		if ev.IsError {
			mask |= im.ModeQuiet
		}
		m.sink.EmitEvent(im.OutboundEvent{Kind: im.OutboundEventToolResult, ToolRes: &toolInfo, ModeMask: mask})
	case provider.StreamEventDone:
		m.flushRoundLocked()
	}
}

func (m *tui2IMMirror) flushRoundLocked() {
	// The compact tool summary for the quiet / summary channels, exactly as
	// the daemon bridge emits it (the legacy TUI never flushed its pending
	// tools, so those modes saw neither results nor a summary from it).
	for _, ev := range im.ToolSummaryEvents(m.lang, m.round.PendingTools, m.round.ToolCalls, m.round.ToolSuccesses, m.round.ToolFailures) {
		m.sink.EmitEvent(ev)
	}
	if m.round.HasVisibleOutput() {
		m.sink.EmitRoundSummary(m.round.Text(), m.round.ToolCalls, m.round.ToolSuccesses, m.round.ToolFailures)
	}
	m.round.Reset()
}

// FlushTurn emits any text streamed after the last round boundary (a run that
// ended without a final StreamEventDone) so it is not lost.
func (m *tui2IMMirror) FlushTurn() {
	if m == nil || m.sink == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.flushRoundLocked()
}

// UserPrompt echoes a submitted prompt to IM channels, skipping the adapter the
// prompt arrived from so a remote user never sees their own message reflected.
func (m *tui2IMMirror) UserPrompt(text, sourceAdapter string) {
	if m == nil || m.sink == nil || strings.TrimSpace(text) == "" {
		return
	}
	m.sink.EmitUserTextExcept(text, sourceAdapter)
}

// TurnError pushes a user-facing error line (never for cancellations).
func (m *tui2IMMirror) TurnError(err error) {
	if m == nil || m.sink == nil || err == nil {
		return
	}
	_ = m.sink.EmitText(tui2UserFacingError(m.lang, err))
}

// CronFiring mirrors the "[cron] firing" system row.
func (m *tui2IMMirror) CronFiring(text string) {
	if m == nil || m.sink == nil {
		return
	}
	_ = m.sink.EmitText(text)
}

// AskUserQuestion pushes one questionnaire question: an interactive card when
// it has choices, otherwise the formatted text fallback.
func (m *tui2IMMirror) AskUserQuestion(req toolpkg.AskUserRequest, idx int) {
	if m == nil || m.sink == nil || idx < 0 || idx >= len(req.Questions) {
		return
	}
	q := req.Questions[idx]
	fallback := m.formatAskUserQuestion(req.Title, q)
	if len(q.Choices) > 0 {
		m.sink.EmitAskUserInteractive(req.Title, q, fallback)
		return
	}
	m.sink.EmitAskUser(fallback)
}

func (m *tui2IMMirror) formatAskUserQuestion(title string, q toolpkg.AskUserQuestion) string {
	req := toolpkg.AskUserRequest{
		Title:     strings.TrimSpace(title),
		Questions: []toolpkg.AskUserQuestion{q},
	}
	data, err := json.Marshal(req)
	if err != nil {
		return strings.TrimSpace(util.FirstNonEmpty(q.Prompt, q.Title))
	}
	return m.sink.FormatAskUserPrompt(string(data))
}

// AskUserResolved echoes the submitted answers back so remote users see what
// was chosen on their behalf. A cancelled questionnaire still needs a terminal
// message, otherwise its card on the remote channel looks actionable forever.
func (m *tui2IMMirror) AskUserResolved(req toolpkg.AskUserRequest, resp toolpkg.AskUserResponse) {
	if m == nil || m.sink == nil {
		return
	}
	if resp.Status == toolpkg.AskUserStatusCancelled {
		title := strings.TrimSpace(req.Title)
		if title == "" {
			if m.lang == im.ToolLangZhCN {
				title = "问卷"
			} else {
				title = "Questionnaire"
			}
		}
		if m.lang == im.ToolLangZhCN {
			m.sink.EmitAskUser("❌ **" + title + "** 已取消")
		} else {
			m.sink.EmitAskUser("❌ **" + title + "** cancelled")
		}
		return
	}
	var sb strings.Builder
	if title := strings.TrimSpace(req.Title); title != "" {
		sb.WriteString("📋 **")
		sb.WriteString(title)
		sb.WriteString("**\n\n")
	}
	unanswered := "_Unanswered_"
	if m.lang == im.ToolLangZhCN {
		unanswered = "_未回答_"
	}
	for i, q := range req.Questions {
		answer := ""
		if i < len(resp.Answers) && resp.Answers[i].Answered {
			a := resp.Answers[i]
			switch {
			case len(a.SelectedChoices) > 0 && a.FreeformText != "":
				answer = strings.Join(a.SelectedChoices, ", ") + " + " + a.FreeformText
			case len(a.SelectedChoices) > 0:
				answer = strings.Join(a.SelectedChoices, ", ")
			case a.FreeformText != "":
				answer = a.FreeformText
			}
		}
		sb.WriteString(fmt.Sprintf("**%d. %s**\n", i+1, util.FirstNonEmpty(q.Prompt, q.Title)))
		if answer != "" {
			sb.WriteString(fmt.Sprintf("  → %s\n", answer))
		} else {
			sb.WriteString("  → " + unanswered + "\n")
		}
	}
	m.sink.EmitAskUser(strings.TrimSpace(sb.String()))
}

// tui2UserFacingError formats a run failure the way the legacy TUI does.
func tui2UserFacingError(lang im.ToolLanguage, err error) string {
	if err == nil {
		if lang == im.ToolLangZhCN {
			return "错误"
		}
		return "Error"
	}
	langStr := "en"
	if lang == im.ToolLangZhCN {
		langStr = "zh-CN"
	}
	msg := provider.UserFacingErrorLang(err, langStr)
	if msg == "" {
		if lang == im.ToolLangZhCN {
			return "错误"
		}
		return "Error"
	}
	if lang == im.ToolLangZhCN {
		return "错误: " + msg
	}
	return "Error: " + msg
}
