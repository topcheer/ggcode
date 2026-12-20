package tui2

import (
	"fmt"
	"strings"
	"time"
)

// transcriptMarkdown renders the visible transcript as portable Markdown for
// clipboard export.
func (s *Shell) transcriptMarkdown() string {
	var b strings.Builder
	title := strings.TrimSpace(s.activeSession().Title)
	if title == "" {
		title = "Session"
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	for _, e := range s.entries {
		switch e.Kind {
		case EntryUser:
			b.WriteString("## You\n\n")
			b.WriteString(strings.TrimSpace(e.Text))
			b.WriteString("\n\n")
		case EntryAssistant:
			b.WriteString("## Assistant\n\n")
			b.WriteString(strings.TrimSpace(e.Text))
			b.WriteString("\n\n")
		case EntryReasoning:
			text := strings.TrimSpace(e.Text)
			if text == "" {
				continue
			}
			b.WriteString("## Thinking\n\n")
			for _, line := range strings.Split(text, "\n") {
				if line == "" {
					b.WriteString(">\n")
				} else {
					b.WriteString("> " + line + "\n")
				}
			}
			b.WriteString("\n")
		case EntryTool:
			name := e.Tool.Name
			if name == "" {
				name = "tool"
			}
			fmt.Fprintf(&b, "### Tool \u00b7 %s\n\n", name)
			if args := toolArgsText(e.Tool.Args); args != "" {
				b.WriteString("```json\n")
				b.WriteString(args)
				b.WriteString("\n```\n\n")
			}
			if res := truncateToolText(e.Tool.Result); res != "" {
				b.WriteString("```\n")
				b.WriteString(res)
				b.WriteString("\n```\n\n")
			}
		case EntrySubagent:
			writeAgentExport(&b, e)
		case EntrySystem:
			text := strings.TrimSpace(e.Text)
			if text != "" {
				b.WriteString("> " + strings.ReplaceAll(text, "\n", "\n> ") + "\n\n")
			}
		case EntryShell:
			fmt.Fprintf(&b, "### Shell \u00b7 $ %s\n\n", e.ShellCommand)
			if out := strings.TrimSpace(e.ShellOutput); out != "" {
				b.WriteString("```\n")
				b.WriteString(out)
				b.WriteString("\n```\n\n")
			}
		case EntryChat:
			if e.ChatKind == "dm" {
				fmt.Fprintf(&b, "### LAN Chat \u00b7 DM \u2192 %s\n\n", e.ChatTarget)
			} else {
				b.WriteString("### LAN Chat \u00b7 Broadcast\n\n")
			}
			b.WriteString(strings.TrimSpace(e.Text))
			b.WriteString("\n\n")
		case EntryError:
			text := strings.TrimSpace(e.Text)
			if text != "" {
				b.WriteString("### Error\n\n")
				b.WriteString(text)
				b.WriteString("\n\n")
			}
		}
	}
	// Agent progress is no longer a main-transcript row (it is shown in the
	// sidebar SubAgents section and the full-screen view), but exports keep
	// including every tracked agent's output in first-seen order.
	for _, id := range s.agentOrder {
		if e := s.agentEntries[id]; e != nil {
			writeAgentExport(&b, e)
		}
	}
	return strings.TrimSpace(b.String())
}

// writeAgentExport renders one agent's identity and streamed body.
func writeAgentExport(b *strings.Builder, e *Entry) {
	kind := e.Agent.Kind
	if kind == "" {
		kind = "agent"
	}
	name := e.Agent.Name
	if name == "" {
		name = e.Agent.ID
	}
	status := statusWord(&e.Agent)
	fmt.Fprintf(b, "### Agent \u00b7 %s %s \u00b7 %s\n\n", kind, name, status)
	if body := strings.TrimSpace(subagentBodyText(e.Agent)); body != "" {
		b.WriteString(body)
		b.WriteString("\n\n")
	}
}

// copyTranscriptMarkdown copies the transcript as Markdown to the clipboard.
func (s *Shell) copyTranscriptMarkdown() {
	text := s.transcriptMarkdown()
	if strings.TrimSpace(text) == "" {
		s.toast("Nothing to export yet", s.theme.Warning)
		return
	}
	if !s.app.CopyText(text) {
		s.toast("Could not copy transcript", s.theme.Danger)
		return
	}
	n := len([]rune(text))
	s.SetStatus(fmt.Sprintf("Copied transcript as Markdown (%d chars)", n))
	s.toast("Transcript copied as Markdown", s.theme.Success)
}

// TranscriptMarkdown returns the visible transcript as portable Markdown.
// Exported for hosts that need a stream view without reaching into shell
// internals. UI-thread only: it walks s.entries and reads Entry.Text while
// the UI thread appends streamed text.
func (s *Shell) TranscriptMarkdown() string { return s.transcriptMarkdown() }

// transcriptSyncTimeout bounds how long an off-UI caller waits for the UI
// thread to render a snapshot before giving up, so the stream frame loop
// never stalls on a busy or shutting-down UI thread.
const transcriptSyncTimeout = 2 * time.Second

// TranscriptMarkdownSync is the off-UI-thread variant of TranscriptMarkdown
// for goroutines such as the stream frame loop. The snapshot is rendered on
// the UI thread via s.ui and handed back over a channel; a caller that is
// answered within transcriptSyncTimeout gets a consistent view, otherwise ""
// is returned and the caller is expected to keep its previous snapshot.
func (s *Shell) TranscriptMarkdownSync() string {
	if s == nil {
		return ""
	}
	done := make(chan string, 1)
	// s.ui drops the callback once the shell is closing; closed is assigned
	// once in New and a nil channel never fires in the select below.
	s.ui(func() { done <- s.transcriptMarkdown() })
	select {
	case md := <-done:
		return md
	case <-s.closed:
		return ""
	case <-time.After(transcriptSyncTimeout):
		return ""
	}
}
