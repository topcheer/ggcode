package acp

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/tool"
)

// Tool output is forwarded twice on session/update: as a display preview in
// `content` and as a verbatim copy in `rawOutput`. Both are capped so a single
// huge result cannot produce a megabyte-sized notification. The full output is
// unaffected - it stays in the session file.
const (
	toolOutputPreviewCap   = 16 * 1024
	toolOutputRawOutputCap = 256 * 1024
	toolCallDiffTextCap    = 64 * 1024
)

// acpContentBlockTypes are the `type` values the ACP ContentBlock union
// defines. Anything else found in stored history is skipped rather than
// replayed, because a standard client drops a whole session/update whose
// content it cannot validate (#6009).
var acpContentBlockTypes = map[string]bool{
	"text":          true,
	"image":         true,
	"audio":         true,
	"resource":      true,
	"resource_link": true,
}

// toolKindTable maps ggcode's built-in tools onto the ToolKind values the ACP
// schema defines. A value outside that union (the old "write") makes standard
// clients reject the whole tool_call update, so the call never shows up.
// Tools absent from the table fall back to "execute".
var toolKindTable = map[string]string{
	// read: inspect files, code or repository state without changing it
	"read_file":       "read",
	"multi_file_read": "read",
	"list_directory":  "read",
	"git_status":      "read",
	"git_diff":        "read",
	"git_log":         "read",
	"git_show":        "read",
	"git_blame":       "read",
	"git_remote":      "read",
	"git_branch_list": "read",
	"git_stash_list":  "read",
	"pr_delta":        "read",
	"merge_preflight": "read",
	"review_changes":  "read",
	"code_health":     "read",
	"scan_todos":      "read",
	"why":             "read",
	"dep_graph":       "read",
	"symbols":         "read",

	// search: look things up
	"search_files": "search",
	"glob":         "search",
	"grep":         "search",
	"code_search":  "search",
	"web_search":   "search",

	// edit: create or change files
	"write_file":       "edit",
	"multi_file_write": "edit",
	"edit_file":        "edit",
	"multi_edit_file":  "edit",
	"multi_file_edit":  "edit",
	"batch_replace":    "edit",
	"notebook_edit":    "edit",
	"apply_patch":      "edit",
	"file_ops":         "edit",
	"undo_edit":        "edit",
	"scaffold_project": "edit",
	"diff_apply":       "edit",
	"lsp_rename":       "edit",

	// fetch: retrieve something from outside the workspace
	"web_fetch":         "fetch",
	"read_mcp_resource": "fetch",
	"get_mcp_prompt":    "fetch",

	// switch_mode: change the session's permission mode
	"switch_mode": "switch_mode",
}

// toolKind classifies a tool for IDE rendering. It must only return values of
// the ACP ToolKind union. The lsp_* tools inspect code (lsp_rename is the one
// exception and is listed in the table).
func toolKind(toolName string) string {
	if kind, ok := toolKindTable[toolName]; ok {
		return kind
	}
	if strings.HasPrefix(toolName, "lsp_") {
		return "read"
	}
	return "execute"
}

// ggcodeToolCallMeta is the `_meta` ggcode puts on a tool_call update. Its
// `title` is a human label for IDEs ("Read /src/main.go"), so the raw tool
// name travels beside it: ggcode's own client needs the name to render a call
// the way the TUI does.
type ggcodeToolCallMeta struct {
	GGCode struct {
		ToolName string `json:"toolName"`
	} `json:"ggcode"`
}

// newToolCallUpdate is the session/update that announces a tool call. The
// title is the same human-readable label the TUI shows (and the one the
// matching tool_call_update carries); `name` is the tool's own name, as the
// schema's tool-call name field.
func newToolCallUpdate(toolName, toolCallID string, rawInput json.RawMessage) SessionUpdate {
	meta := ggcodeToolCallMeta{}
	meta.GGCode.ToolName = toolName
	rawMeta, err := json.Marshal(meta)
	if err != nil {
		debug.Log("acp", "tool_call meta: %v", err)
	}
	return SessionUpdate{
		Type:       UpdateToolCall,
		Meta:       rawMeta,
		ToolCallID: toolCallID,
		Title:      toolCallTitle(toolName, rawInput),
		Name:       toolName,
		Kind:       ToolKind(toolKind(toolName)),
		Status:     ToolCallStatusPending,
		RawInput:   rawInput,
		Locations:  toolCallLocations(toolName, rawInput),
	}
}

// newToolCallResultUpdate is the session/update that reports how a tool call
// ended. File edits carry the diff the agent asked for; everything else
// carries a preview of the output.
func newToolCallResultUpdate(toolName, toolCallID string, rawInput json.RawMessage, output string, isError bool) SessionUpdate {
	status := ToolCallStatusCompleted
	if isError {
		status = ToolCallStatusFailed
	}
	update := SessionUpdate{
		Type:       UpdateToolCallUpdate,
		ToolCallID: toolCallID,
		Title:      toolCallTitle(toolName, rawInput),
		Name:       toolName,
		Status:     status,
		Locations:  toolCallLocations(toolName, rawInput),
	}
	if entries := toolCallResultContent(toolName, rawInput, output); len(entries) > 0 {
		update.Content = entries
	}
	if output != "" && len(output) <= toolOutputRawOutputCap {
		if raw, err := json.Marshal(output); err == nil {
			update.RawOutput = raw
		}
	}
	return update
}

func toolCallTitle(toolName string, rawInput json.RawMessage) string {
	present := tool.DescribeTool(toolName, string(rawInput))
	return tool.FormatToolInline(present.DisplayName, present.Detail)
}

func toolCallLocations(toolName string, rawInput json.RawMessage) []ToolCallLocation {
	if path := tool.ToolArgsPath(toolName, string(rawInput)); path != "" {
		return []ToolCallLocation{{Path: path}}
	}
	return nil
}

func toolCallResultContent(toolName string, rawInput json.RawMessage, output string) []ToolCallContentEntry {
	entries := editDiffEntries(toolName, rawInput)
	if text := truncateToolOutput(output); text != "" {
		entries = append(entries, ToolCallContentEntry{
			Type:    "content",
			Content: &ContentBlock{Type: "text", Text: text},
		})
	}
	return entries
}

type diffTextPair struct {
	oldText string
	newText string
}

// editDiffEntries derives diff content from a file-editing tool call. The text
// pair comes straight from the call's arguments, so it shows what the agent
// asked to change rather than a re-read of the file.
func editDiffEntries(toolName string, rawInput json.RawMessage) []ToolCallContentEntry {
	path, pairs := editDiffArgs(toolName, rawInput)
	if path == "" || len(pairs) == 0 {
		return nil
	}
	entries := make([]ToolCallContentEntry, 0, len(pairs))
	for _, p := range pairs {
		entries = append(entries, ToolCallContentEntry{Type: "diff", Path: path, OldText: p.oldText, NewText: p.newText})
	}
	return entries
}

// editDiffArgs returns the file a file-editing tool call changes and the
// old/new text pairs it asked for. A tool that is not a file edit yields
// nothing; pairs too large to be worth forwarding are dropped.
func editDiffArgs(toolName string, rawInput json.RawMessage) (string, []diffTextPair) {
	if len(rawInput) == 0 {
		return "", nil
	}
	// #6195: edit key aliases (oldText / old_string ...) diff as old_text / new_text.
	rawInput = tool.NormalizeEditKeyAliases(rawInput)
	var args struct {
		FilePath string `json:"file_path"`
		Path     string `json:"path"`
		OldText  string `json:"old_text"`
		NewText  string `json:"new_text"`
		Content  string `json:"content"`
		Edits    []struct {
			OldText string `json:"old_text"`
			NewText string `json:"new_text"`
		} `json:"edits"`
	}
	if err := json.Unmarshal(rawInput, &args); err != nil {
		return "", nil
	}
	var pairs []diffTextPair
	switch toolName {
	case "edit_file":
		pairs = append(pairs, diffTextPair{oldText: args.OldText, newText: args.NewText})
	case "write_file":
		pairs = append(pairs, diffTextPair{newText: args.Content})
	case "multi_edit_file":
		pairs = make([]diffTextPair, 0, len(args.Edits))
		for _, e := range args.Edits {
			pairs = append(pairs, diffTextPair{oldText: e.OldText, newText: e.NewText})
		}
	default:
		return "", nil
	}
	path := args.FilePath
	if path == "" {
		path = args.Path
	}
	if path == "" {
		return "", nil
	}
	kept := pairs[:0]
	for _, p := range pairs {
		if len(p.oldText)+len(p.newText) <= toolCallDiffTextCap {
			kept = append(kept, p)
		}
	}
	return path, kept
}

// truncateToolOutput shortens a tool output to the preview cap on a rune
// boundary and says how much was left out.
func truncateToolOutput(output string) string {
	if len(output) <= toolOutputPreviewCap {
		return output
	}
	cut := toolOutputPreviewCap
	for cut > 0 && !utf8.RuneStart(output[cut]) {
		cut--
	}
	return fmt.Sprintf("%s\n[... %d more bytes truncated]", output[:cut], len(output)-cut)
}

// replaySessionHistory re-emits a stored conversation as the session/update
// stream a live turn would have produced, so a client that loads a session
// renders the same history it would have seen online (#6009). Chunks travel
// on the reliable write path: a dropped notification would silently truncate
// the restored conversation.
func (h *Handler) replaySessionHistory(session *Session) {
	// A stored tool result does not carry the call's input, which is needed
	// for the title and the diff, so remember each tool_use until its result.
	calls := make(map[string]*ContentBlock)
	for _, msg := range session.Messages() {
		for i := range msg.Content {
			block := &msg.Content[i]
			var update *SessionUpdate
			switch block.Type {
			case "tool_use":
				if block.ToolID == "" {
					continue
				}
				calls[block.ToolID] = block
				next := newToolCallUpdate(block.ToolName, block.ToolID, block.Input)
				next.Status = ToolCallStatusCompleted
				update = &next
			case "tool_result":
				if block.ToolID == "" {
					continue
				}
				var toolName string
				var rawInput json.RawMessage
				if call, ok := calls[block.ToolID]; ok {
					toolName, rawInput = call.ToolName, call.Input
				} else {
					toolName = block.ToolName
				}
				next := newToolCallResultUpdate(toolName, block.ToolID, rawInput, block.Output, block.IsError)
				update = &next
			default:
				update = replayContentChunk(msg.Role, block)
			}
			if update == nil {
				continue
			}
			if err := h.transport.WriteNotificationReliable("session/update", SessionUpdateParams{
				SessionID: session.ID,
				Update:    *update,
			}); err != nil {
				debug.Log("acp", "session %s history replay stopped: %v", session.ID, err)
				return
			}
		}
	}
}

// replayContentChunk turns a stored text or media block into the message chunk
// a client renders in place. Unknown block types yield nil.
func replayContentChunk(role string, block *ContentBlock) *SessionUpdate {
	if !acpContentBlockTypes[block.Type] {
		debug.Log("acp", "history replay: skipping block of unknown type %q", block.Type)
		return nil
	}
	if block.Type == "text" && block.Text == "" {
		return nil
	}
	updateType := UpdateAgentMessageChunk
	if role == "user" {
		updateType = UpdateUserMessageChunk
	}
	return &SessionUpdate{Type: updateType, Content: block}
}
