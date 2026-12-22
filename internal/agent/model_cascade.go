package agent

import (
	"github.com/topcheer/ggcode/internal/debug"
)

const cascadeMinLowBatches = 2

// cascadeReadOnlyTools lists the tools an "exploratory" batch may consist of
// for the model cascade to route it to the aux model. (It used to live in the
// adaptive effort switcher, which was removed: the effort is the user's.)
var cascadeReadOnlyTools = map[string]bool{
	"read_file":       true,
	"read_file_range": true,
	"multi_file_read": true,
	"search_files":    true,
	"grep":            true,
	"glob":            true,
	"list_directory":  true,
	"list_dir":        true,
	"git_status":      true,
	"git_diff":        true,
	"git_log":         true,
	"git_show":        true,
	"git_blame":       true,
	"git_branch_list": true,
	"git_remote":      true,
	"git_stash_list":  true,
	"lsp_symbols":     true,
	"lsp_hover":       true,
	"lsp_references":  true,
	"lsp_definition":  true,
	"lsp_diagnostics": true,
	"code_search":     true,
	"code_health":     true,
	"web_search":      true,
	"web_fetch":       true,
	"runtime":         true,

	"task_list":                  true,
	"task_get":                   true,
	"debug_log":                  true,
	"lsp_workspace_symbols":      true,
	"lsp_implementation":         true,
	"lsp_code_actions":           true,
	"lsp_prepare_call_hierarchy": true,
	"lsp_incoming_calls":         true,
	"lsp_outgoing_calls":         true,
	"lsp_document_highlights":    true,

	"dep_graph":  true,
	"scan_todos": true,
	"screenshot": true,
}

type modelCascadeState struct {
	consecLowBatches int
	batchTools       []string
	batchHasErr      bool
	batchOpen        bool
}

func (s *modelCascadeState) beginBatch() {
	if s.batchOpen {
		s.sealBatch()
	}
	s.batchTools = s.batchTools[:0]
	s.batchHasErr = false
	s.batchOpen = true
}

func (s *modelCascadeState) notePlanned(name string) {
	if !s.batchOpen {
		return
	}
	s.batchTools = append(s.batchTools, name)
}

func (s *modelCascadeState) noteError(isError bool) {
	if !s.batchOpen || !isError {
		return
	}
	s.batchHasErr = true
}

func (s *modelCascadeState) sealBatch() {
	s.batchOpen = false
	if len(s.batchTools) == 0 {
		return
	}
	if s.batchHasErr {
		s.consecLowBatches = 0
		return
	}
	for _, n := range s.batchTools {
		if !cascadeReadOnlyTools[n] {
			s.consecLowBatches = 0
			return
		}
	}
	s.consecLowBatches++
}

func (s *modelCascadeState) resetBatches() {
	s.consecLowBatches = 0
	s.batchTools = nil
	s.batchHasErr = false
	s.batchOpen = false
}

func (s *modelCascadeState) shouldCascade() bool {
	return s.consecLowBatches >= cascadeMinLowBatches
}

func (a *Agent) applyModelCascade() bool {
	if a.auxResolved == nil {
		return false
	}
	if !a.cascade.shouldCascade() {
		return false
	}
	aux := a.auxProviderFor()
	// a.provider is read concurrently by the stream loop / async verify and
	// reflection paths (all under a.mu); swap it under the write lock.
	a.mu.Lock()
	defer a.mu.Unlock()
	if aux == nil || aux == a.provider {
		return false
	}
	a.cascadeSavedProvider = a.provider
	a.provider = aux
	debug.Log("model-cascade", "exploratory turn routed to aux model %q (streak=%d)",
		a.auxModelName, a.cascade.consecLowBatches)
	return true
}

func (a *Agent) restoreModelCascade() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cascadeSavedProvider == nil {
		return
	}
	a.provider = a.cascadeSavedProvider
	a.cascadeSavedProvider = nil
	debug.Log("model-cascade", "restored main model provider")
}
