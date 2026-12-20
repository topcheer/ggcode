package tool

import "testing"

func TestCategoryOf(t *testing.T) {
	cases := []struct {
		name string
		tool string
		want ToolCategory
	}{
		// Reading.
		{"read_file", "read_file", ToolCategoryRead},
		{"multi_file_read", "multi_file_read", ToolCategoryRead},
		{"list_directory", "list_directory", ToolCategoryRead},

		// Editing.
		{"edit_file", "edit_file", ToolCategoryEdit},
		{"write_file", "write_file", ToolCategoryEdit},
		{"multi_edit", "multi_edit", ToolCategoryEdit},
		{"multi_edit_file", "multi_edit_file", ToolCategoryEdit},
		{"multi_file_edit", "multi_file_edit", ToolCategoryEdit},
		{"multi_file_write", "multi_file_write", ToolCategoryEdit},
		{"apply_patch", "apply_patch", ToolCategoryEdit},
		{"batch_replace", "batch_replace", ToolCategoryEdit},

		// Searching.
		{"glob", "glob", ToolCategorySearch},
		{"grep", "grep", ToolCategorySearch},
		{"search_files", "search_files", ToolCategorySearch},

		// Commands.
		{"run_command", "run_command", ToolCategoryCommand},
		{"bash", "bash", ToolCategoryCommand},
		{"powershell", "powershell", ToolCategoryCommand},
		{"start_command", "start_command", ToolCategoryCommand},
		{"stop_command", "stop_command", ToolCategoryCommand},
		{"write_command_input", "write_command_input", ToolCategoryCommand},
		{"read_command_output", "read_command_output", ToolCategoryCommand},
		{"wait_command", "wait_command", ToolCategoryCommand},

		// Web.
		{"browser", "browser", ToolCategoryWeb},
		{"web_fetch", "web_fetch", ToolCategoryWeb},
		{"web_search", "web_search", ToolCategoryWeb},

		// Agents: explicit names, prefix families and suffix family.
		{"spawn_agent", "spawn_agent", ToolCategoryAgent},
		{"teammate_spawn", "teammate_spawn", ToolCategoryAgent},
		{"task_create prefix", "task_create", ToolCategoryAgent},
		{"task_output prefix", "task_output", ToolCategoryAgent},
		{"swarm_task_claim prefix", "swarm_task_claim", ToolCategoryAgent},
		{"cron_update prefix", "cron_update", ToolCategoryAgent},
		{"create_namedagent suffix", "create_namedagent", ToolCategoryAgent},
		{"use_namedagent suffix", "use_namedagent", ToolCategoryAgent},
		{"wait_agent", "wait_agent", ToolCategoryAgent},

		// Generic fallback: unknown plugin/MCP tools and the empty name.
		{"mcp tool", "mcp__github__create_issue", ToolCategoryGeneric},
		{"plugin tool", "my_plugin_tool", ToolCategoryGeneric},
		{"empty name", "", ToolCategoryGeneric},
		{"whitespace name", "   ", ToolCategoryGeneric},

		// Normalization: surrounding whitespace and mixed case.
		{"padded name", "  read_file  ", ToolCategoryRead},
		{"mixed case", "Read_File", ToolCategoryRead},
	}
	for _, tc := range cases {
		if got := CategoryOf(tc.tool); got != tc.want {
			t.Fatalf("%s: CategoryOf(%q) = %v, want %v", tc.name, tc.tool, got, tc.want)
		}
	}
}

func TestToolCategoryValuesAreDistinct(t *testing.T) {
	categories := []ToolCategory{
		ToolCategoryGeneric,
		ToolCategoryRead,
		ToolCategoryEdit,
		ToolCategorySearch,
		ToolCategoryCommand,
		ToolCategoryWeb,
		ToolCategoryAgent,
	}
	seen := make(map[ToolCategory]bool, len(categories))
	for _, c := range categories {
		if seen[c] {
			t.Fatalf("duplicate ToolCategory value %d", c)
		}
		seen[c] = true
	}
	if ToolCategoryGeneric != 0 {
		t.Fatalf("zero ToolCategory = %d, want ToolCategoryGeneric for safe fallback", ToolCategoryGeneric)
	}
}
