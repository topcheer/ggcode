package tool

import "strings"

// ToolCategory classifies a tool call for transcript presentation. It is a
// display-only concept: permissions, execution and results never depend on it.
//
// The zero value is ToolCategoryGeneric so any unknown, plugin or MCP tool
// falls back to the generic renderer without an explicit mapping.
type ToolCategory uint8

const (
	ToolCategoryGeneric ToolCategory = iota
	ToolCategoryRead
	ToolCategoryEdit
	ToolCategorySearch
	ToolCategoryCommand
	ToolCategoryWeb
	ToolCategoryAgent
)

// categoryByToolName maps the built-in tool names to their presentation
// category. New tools that fit an existing family should be added here (or to
// one of the family prefix rules below) instead of being special-cased in the
// transcript renderers.
var categoryByToolName = map[string]ToolCategory{
	// Reading files/directories.
	"read_file":       ToolCategoryRead,
	"multi_file_read": ToolCategoryRead,
	"list_directory":  ToolCategoryRead,

	// Creating or mutating files.
	"edit_file":        ToolCategoryEdit,
	"write_file":       ToolCategoryEdit,
	"multi_edit":       ToolCategoryEdit,
	"multi_edit_file":  ToolCategoryEdit,
	"multi_file_edit":  ToolCategoryEdit,
	"multi_file_write": ToolCategoryEdit,
	"apply_patch":      ToolCategoryEdit,
	"batch_replace":    ToolCategoryEdit,
	"notebook_edit":    ToolCategoryEdit,

	// Locating files or matches.
	"glob":         ToolCategorySearch,
	"grep":         ToolCategorySearch,
	"search_files": ToolCategorySearch,
	"code_search":  ToolCategorySearch,

	// Running shell commands.
	"run_command":         ToolCategoryCommand,
	"bash":                ToolCategoryCommand,
	"powershell":          ToolCategoryCommand,
	"start_command":       ToolCategoryCommand,
	"stop_command":        ToolCategoryCommand,
	"write_command_input": ToolCategoryCommand,
	"read_command_output": ToolCategoryCommand,
	"wait_command":        ToolCategoryCommand,

	// Network/web access.
	"browser":    ToolCategoryWeb,
	"web_fetch":  ToolCategoryWeb,
	"web_search": ToolCategoryWeb,

	// Agent, team and schedule orchestration.
	"spawn_agent":        ToolCategoryAgent,
	"teammate_spawn":     ToolCategoryAgent,
	"teammate_list":      ToolCategoryAgent,
	"teammate_results":   ToolCategoryAgent,
	"teammate_shutdown":  ToolCategoryAgent,
	"team_create":        ToolCategoryAgent,
	"team_delete":        ToolCategoryAgent,
	"team_list":          ToolCategoryAgent,
	"team_restore":       ToolCategoryAgent,
	"team_review_decide": ToolCategoryAgent,
	"team_review_digest": ToolCategoryAgent,
	"delegate":           ToolCategoryAgent,
	"cancel_agent":       ToolCategoryAgent,
	"wait_agent":         ToolCategoryAgent,
	"list_agents":        ToolCategoryAgent,
	"report_to_leader":   ToolCategoryAgent,
	"subagent_context":   ToolCategoryAgent,
}

// CategoryOf returns the presentation category for a tool name. It is a pure
// function: names are matched case-insensitively after trimming, unknown names
// (including MCP/plugin tools) fall back to ToolCategoryGeneric.
func CategoryOf(toolName string) ToolCategory {
	name := strings.ToLower(strings.TrimSpace(toolName))
	if name == "" {
		return ToolCategoryGeneric
	}
	if category, ok := categoryByToolName[name]; ok {
		return category
	}
	switch {
	case strings.HasPrefix(name, "task_"),
		strings.HasPrefix(name, "swarm_"),
		strings.HasPrefix(name, "cron_"),
		strings.HasSuffix(name, "_namedagent"):
		return ToolCategoryAgent
	}
	return ToolCategoryGeneric
}
