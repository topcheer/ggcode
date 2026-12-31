package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// openTUIResumeRecap is the startup row for a resumed session (the legacy
// REPL's session recap, tui2 retirement S2#89): title, size, token figure,
// touched files, last activity and the last assistant reply's first line, so a
// human who comes back knows where the conversation stood without scrolling.
// One row: the file list is capped at recapMaxFiles names.
func openTUIResumeRecap(ses *session.Session) string {
	if ses == nil {
		return ""
	}
	title := strings.TrimSpace(ses.Title)
	if title == "" {
		title = ses.ID
	}
	recap := fmt.Sprintf("Resumed session %q · %d messages", title, len(ses.Messages))
	if tokens := sessionTokenSummary(ses); tokens != "" {
		recap += " · " + tokens
	}
	if files := touchedFiles(ses); len(files) > 0 {
		recap += " · " + touchedFilesSummary(files, ses.Workspace)
	}
	if !ses.UpdatedAt.IsZero() {
		recap += fmt.Sprintf(" · last activity %s", ses.UpdatedAt.Local().Format("2006-01-02 15:04"))
	}
	if line := lastAssistantLine(ses.Messages); line != "" {
		recap += fmt.Sprintf(" · last reply: %s", line)
	}
	return recap + "."
}

// recapMaxFiles caps the touched-file names in the recap; the rest is "… and
// N more" (the legacy recap showed the first five).
const recapMaxFiles = 5

// sessionTokenSummary is the recap's token figure. The session records the
// usage its provider reported (session.Session.TokenUsage, the legacy recap's
// source); without one - a store that predates the counter - the text and tool
// payloads are estimated at about four characters per token and the figure says
// "about". "" when there is nothing to count.
func sessionTokenSummary(ses *session.Session) string {
	if u := ses.TokenUsage; u.InputTokens > 0 || u.OutputTokens > 0 {
		return fmt.Sprintf("%s tokens (in %s, out %s)", formatK(u.InputTokens+u.OutputTokens), formatK(u.InputTokens), formatK(u.OutputTokens))
	}
	chars := 0
	for _, m := range ses.Messages {
		for _, blk := range m.Content {
			chars += len([]rune(blk.Text)) + len(blk.Input) + len([]rune(blk.Output))
		}
	}
	if chars == 0 {
		return ""
	}
	return "about " + formatK(chars/4) + " tokens"
}

// formatK renders a token count the way the legacy recap did: 1.2K / 3.4M.
func formatK(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// touchedFiles lists, in first-use order, the files the session's editing tool
// calls named (edit_file, write_file, apply_patch, multi_edit, ... - the
// tool layer's edit category); reads and searches do not count. The path
// fields are the ones the legacy recap read.
func touchedFiles(ses *session.Session) []string {
	var files []string
	seen := map[string]bool{}
	// A call whose tool_result is an error (refused, failed) touched nothing.
	failed := map[string]bool{}
	for _, m := range ses.Messages {
		for _, blk := range m.Content {
			if blk.Type == "tool_result" && blk.IsError && blk.ToolID != "" {
				failed[blk.ToolID] = true
			}
		}
	}
	for _, m := range ses.Messages {
		for _, blk := range m.Content {
			if blk.Type != "tool_use" || toolpkg.CategoryOf(blk.ToolName) != toolpkg.ToolCategoryEdit || failed[blk.ToolID] {
				continue
			}
			for _, f := range filePathsFromToolInput(blk.Input) {
				if !seen[f] {
					seen[f] = true
					files = append(files, f)
				}
			}
		}
	}
	return files
}

// filePathsFromToolInput returns the path-like arguments of a tool call:
// the single-path fields and a "files" array (batch_replace names paths as
// strings; a {path} object form is read too). old_text is a snippet, never a
// path: an anchor like sh.AppendSystemNote("x") looks like one.
func filePathsFromToolInput(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var args map[string]any
	if json.Unmarshal(raw, &args) != nil {
		return nil
	}
	var paths []string
	for _, field := range []string{"file_path", "path", "filepath", "src", "dest", "destination", "target"} {
		if s, ok := args[field].(string); ok && looksLikeFilePath(s) {
			paths = append(paths, s)
		}
	}
	if files, ok := args["files"].([]any); ok {
		for _, item := range files {
			switch v := item.(type) {
			case string:
				if looksLikeFilePath(v) {
					paths = append(paths, v)
				}
			case map[string]any:
				if p, ok := v["path"].(string); ok && looksLikeFilePath(p) {
					paths = append(paths, p)
				}
			}
		}
	}
	return paths
}

// looksLikeFilePath filters argument values down to file paths: non-empty,
// bounded, not a URL, no bare glob.
func looksLikeFilePath(s string) bool {
	if s == "" || len(s) > 1024 || strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		return false
	}
	if strings.ContainsAny(s, "*?") && !strings.Contains(s, "/") {
		return false
	}
	return strings.Contains(s, "/") || strings.Contains(s, ".")
}

// touchedFilesSummary renders the list: up to recapMaxFiles names relative to
// the workspace when they sit under it, then "… and N more".
func touchedFilesSummary(files []string, workspace string) string {
	shown := files
	more := 0
	if len(files) > recapMaxFiles {
		shown, more = files[:recapMaxFiles], len(files)-recapMaxFiles
	}
	names := make([]string, 0, len(shown))
	for _, f := range shown {
		names = append(names, shortenRecapPath(f, workspace))
	}
	summary := fmt.Sprintf("%d files touched: %s", len(files), strings.Join(names, ", "))
	if more > 0 {
		summary += fmt.Sprintf(" … and %d more", more)
	}
	return summary
}

// shortenRecapPath makes a path relative to the workspace when it is inside
// it; otherwise it is shown as given.
func shortenRecapPath(p, workspace string) string {
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return p
	}
	if rel, err := filepath.Rel(workspace, p); err == nil && !strings.HasPrefix(rel, "..") && rel != "." {
		return rel
	}
	return p
}

// lastAssistantLine is the first line (capped at 120 runes) of the last
// assistant reply with text; "" when there is none.
func lastAssistantLine(msgs []provider.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Role != "assistant" {
			continue
		}
		var b strings.Builder
		for _, blk := range m.Content {
			if blk.Type == "text" {
				b.WriteString(blk.Text)
				b.WriteByte('\n')
			}
		}
		line := strings.SplitN(strings.TrimSpace(b.String()), "\n", 2)[0]
		line = strings.TrimSpace(line)
		if line == "" {
			return ""
		}
		runes := []rune(line)
		if len(runes) > 120 {
			return string(runes[:120]) + "…"
		}
		return line
	}
	return ""
}
