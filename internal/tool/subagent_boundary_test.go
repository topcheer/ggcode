package tool

import (
	"context"
	"encoding/json"
	"sort"
	"testing"
)

// childAllowedToolNames is the explicit child-safe half of the sub-agent tool
// boundary. Every tool RegisterBuiltinTools can produce is listed here unless
// it is denied by the static list or the SubAgentBlocked marker. A new builtin
// tool that lands in neither half fails TestSubAgentToolBoundaryAudit, which
// is the point: the default for a new tool is "unclassified", not "allowed".
var childAllowedToolNames = map[string]bool{
	"apply_patch":                        true,
	"batch_replace":                      true,
	"browser":                            true,
	"ci_status":                          true,
	"clipboard":                          true,
	"cmd_snippet":                        true,
	"code_execution":                     true,
	"code_health":                        true,
	"code_search":                        true,
	"current_time":                       true,
	"debug_log":                          true,
	"define_tool":                        true,
	"dep_graph":                          true,
	"desktop_control":                    true,
	"edit_file":                          true,
	"file_ops":                           true,
	"ghostty":                            true,
	"git_add":                            true,
	"git_blame":                          true,
	"git_branch_list":                    true,
	"git_checkout":                       true,
	"git_commit":                         true,
	"git_diff":                           true,
	"git_log":                            true,
	"git_remote":                         true,
	"git_reset":                          true,
	"git_revert":                         true,
	"git_show":                           true,
	"git_stash":                          true,
	"git_stash_list":                     true,
	"git_status":                         true,
	"git_tag":                            true,
	"glob":                               true,
	"goal_graph":                         true,
	"grep":                               true,
	"iterm2":                             true,
	"kitty":                              true,
	"knowledge_graph":                    true,
	"list_commands":                      true,
	"list_directory":                     true,
	"list_worktree":                      true,
	"lsp_code_actions":                   true,
	"lsp_definition":                     true,
	"lsp_diagnostics":                    true,
	"lsp_document_highlights":            true,
	"lsp_hover":                          true,
	"lsp_implementation":                 true,
	"lsp_incoming_calls":                 true,
	"lsp_outgoing_calls":                 true,
	"lsp_prepare_call_hierarchy":         true,
	"lsp_references":                     true,
	"lsp_rename":                         true,
	"lsp_symbols":                        true,
	"lsp_workspace_symbols":              true,
	"macro":                              true,
	"mobile_device":                      true,
	"multi_edit_file":                    true,
	"multi_file_edit":                    true,
	"multi_file_read":                    true,
	"multi_file_write":                   true,
	"notebook_edit":                      true,
	"open_editor":                        true,
	"pr_delta":                           true,
	"read_command_output":                true,
	"read_file":                          true,
	"review_changes":                     true,
	"run_command":                        true,
	"runtime":                            true,
	"scaffold_project":                   true,
	"scan_todos":                         true,
	"screenshot":                         true,
	"search_files":                       true,
	"send_file_to_mobile":                true,
	"session_recall":                     true,
	"sleep":                              true,
	"start_command":                      true,
	"start_share":                        true,
	"stop_command":                       true,
	"stop_share":                         true,
	"tmux":                               true,
	"todo_write":                         true,
	"undo_edit":                          true,
	"wait_command":                       true,
	"warp":                               true,
	"web_fetch":                          true,
	"web_search":                         true,
	"why":                                true,
	"write_command_input":                true,
	"write_file":                         true,
	"zz_dump_names_test.go:15: NAMES=92": true,
}

func childBoundaryBlockedSet(reg *Registry) map[string]bool {
	blocked := make(map[string]bool)
	for _, name := range subAgentBlockedNames(reg) {
		blocked[name] = true
	}
	return blocked
}

func childUnclassifiedTools(reg *Registry) []string {
	blocked := childBoundaryBlockedSet(reg)
	var missing []string
	for _, name := range reg.ToolNames() {
		if blocked[name] || childAllowedToolNames[name] {
			continue
		}
		missing = append(missing, name)
	}
	sort.Strings(missing)
	return missing
}

func TestSubAgentToolBoundaryAudit(t *testing.T) {
	reg := NewRegistry()
	if err := RegisterBuiltinTools(reg, nil, t.TempDir(), nil, nil); err != nil {
		t.Fatalf("register builtins: %v", err)
	}
	if missing := childUnclassifiedTools(reg); len(missing) > 0 {
		t.Fatalf("tools neither SubAgentBlocked nor classified child-safe: %v (add a marker in subagent_boundary.go or an entry in childAllowedToolNames)", missing)
	}
	blocked := childBoundaryBlockedSet(reg)
	for name := range childAllowedToolNames {
		if blocked[name] {
			t.Errorf("tool %q is both child-allowed and child-blocked", name)
		}
	}
}

// The audit must catch a tool nobody classified - otherwise a new session
// control tool would silently reach children.
func TestSubAgentBoundaryAuditFlagsUnclassifiedTool(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(boundaryStubTool{name: "brand_new_session_tool"}); err != nil {
		t.Fatal(err)
	}
	missing := childUnclassifiedTools(reg)
	if len(missing) != 1 || missing[0] != "brand_new_session_tool" {
		t.Fatalf("unclassified tools = %v, want [brand_new_session_tool]", missing)
	}
}

// sensitiveChildTools is every FR-005 tool type that is not part of the
// always-registered builtin set, plus the builtin ones, so the marker contract
// is checked on the real types rather than on names alone.
func sensitiveChildTools() []Tool {
	return []Tool{
		&SwitchModeTool{},
		&RestartTool{},
		ConfigTool{},
		IMTool{},
		DelegateTool{},
		UseNamedAgentTool{},
		CreateNamedAgentTool{},
		ListNamedAgentTool{},
		DeleteNamedAgentTool{},
		TeamRestoreTool{},
		TeamListTool{},
		TeamReviewDigestTool{},
		TeamReviewDecideTool{},
		&TrialForkTool{},
		EnterWorktree{},
		ExitWorktree{},
		&WorktreeGCTool{},
		MergeWorktree{},
		SubagentContextTool{},
		TaskOutputTool{},
		EnterPlanModeTool{},
		ExitPlanModeTool{},
		LeaderInboxTool{},

		// Room / fleet / Board tools of the main agents (peer-agents design 3.4,
		// tasks #14 / #15); the names are also in TeammateDeniedTools, so both
		// audits stay in sync.
		&RoomSayTool{},
		&RoomHistoryTool{},
		&RoomSubscribeTool{},
		&AgentSpawnTool{},
		&AgentCloseTool{},
		&FleetSummaryTool{},
		&SessionSearchTool{},
		&PlanCreateTool{},
		&PlanListTool{},
		&TaskAssignTool{},
		&TaskTakeTool{},
		&TaskStartTool{},
		&TaskDeclineTool{},
		&TaskDoneTool{},
		&BoardTaskUpdateTool{},
		&TaskAcceptTool{},
		&PeerAskTool{},
		&ClaimFilesTool{},
		&ReleaseFilesTool{},
		&FileClaimsTool{},
		&PeerContextTool{},
	}
}

func TestSensitiveToolsCarrySubAgentBlockedMarker(t *testing.T) {
	reg := NewRegistry()
	sensitive := sensitiveChildTools()
	for _, tl := range sensitive {
		if err := reg.Register(tl); err != nil {
			t.Fatalf("register %s: %v", tl.Name(), err)
		}
	}
	blocked := childBoundaryBlockedSet(reg)
	for _, tl := range sensitive {
		if !blocked[tl.Name()] {
			t.Errorf("sensitive tool %q is not denied to sub-agents", tl.Name())
		}
	}

	clone := reg.Clone()
	BlockSubAgentTools(clone)
	for _, tl := range sensitive {
		if _, ok := clone.Get(tl.Name()); ok {
			t.Errorf("BlockSubAgentTools left %q on the child registry", tl.Name())
		}
		if _, ok := reg.Get(tl.Name()); !ok {
			t.Errorf("BlockSubAgentTools mutated the parent registry (lost %q)", tl.Name())
		}
	}
}

type boundaryStubTool struct{ name string }

func (s boundaryStubTool) Name() string                { return s.name }
func (s boundaryStubTool) Description() string         { return "boundary audit stub" }
func (s boundaryStubTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (s boundaryStubTool) Execute(context.Context, json.RawMessage) (Result, error) {
	return Result{}, nil
}

type markerOnlyTool struct{ boundaryStubTool }

func (m markerOnlyTool) SubAgentBlocked() bool { return true }

// A tool carrying the marker is denied even when nobody added its name to the
// static list; a child-safe tool survives the same filtering.
func TestBlockSubAgentToolsHonoursMarkerAndKeepsSafeTools(t *testing.T) {
	reg := NewRegistry()
	safe := boundaryStubTool{name: "read_file"}
	if err := reg.Register(safe); err != nil {
		t.Fatal(err)
	}
	marked := markerOnlyTool{boundaryStubTool{name: "future_session_control"}}
	if err := reg.Register(marked); err != nil {
		t.Fatal(err)
	}

	clone := reg.Clone()
	BlockSubAgentTools(clone)
	if _, ok := clone.Get("future_session_control"); ok {
		t.Fatal("marker-only tool survived BlockSubAgentTools")
	}
	if _, ok := clone.Get("read_file"); !ok {
		t.Fatal("child-safe tool was dropped from the child registry")
	}
}
