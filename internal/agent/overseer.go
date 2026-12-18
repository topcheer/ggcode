package agent

import (
	"encoding/json"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
)

const (
	overseerInterval      = 12
	spamThreshold         = 6
	stallThreshold        = 15
	fileStuckThreshold    = 4
	driftThreshold        = 20
	errorEscalationFactor = 2.0

	researchStallThreshold = 40
	researchSpamThreshold  = 15
	researchDriftThreshold = 50

	fileStuckResearchThreshold = 8
)

type overseerState struct {
	mu sync.Mutex

	trajectory []trajectoryEntry

	fileReadsSinceEdit map[string]int

	itersSinceProductive int
	lastUnitIter         int

	fired map[string]bool

	driftLevel int

	lastAnalysisIter int

	researchMode bool

	searchCalls     int
	fetchCalls      int
	reportGateFired bool
}

type trajectoryEntry struct {
	toolName   string
	isError    bool
	fileHint   string
	productive bool
	iter       int
}

var productiveTools = map[string]bool{
	"edit_file":           true,
	"write_file":          true,
	"multi_edit_file":     true,
	"multi_file_edit":     true,
	"run_command":         true,
	"start_command":       true,
	"git_commit":          true,
	"git_add":             true,
	"notebook_edit":       true,
	"enter_worktree":      true,
	"write_command_input": true,
}

var researchProductiveTools = map[string]bool{
	"web_search":            true,
	"web_fetch":             true,
	"code_search":           true,
	"code_execution":        true,
	"lsp_symbols":           true,
	"lsp_workspace_symbols": true,
}

var readOnlyTools = map[string]bool{
	"read_file":               true,
	"multi_file_read":         true,
	"list_directory":          true,
	"search_files":            true,
	"glob":                    true,
	"grep":                    true,
	"web_fetch":               true,
	"web_search":              true,
	"git_status":              true,
	"git_diff":                true,
	"git_log":                 true,
	"git_blame":               true,
	"git_show":                true,
	"git_branch_list":         true,
	"git_remote":              true,
	"lsp_definition":          true,
	"lsp_references":          true,
	"lsp_hover":               true,
	"lsp_symbols":             true,
	"lsp_diagnostics":         true,
	"lsp_document_highlights": true,

	"code_search":                true,
	"git_stash_list":             true,
	"lsp_workspace_symbols":      true,
	"lsp_implementation":         true,
	"lsp_code_actions":           true,
	"lsp_prepare_call_hierarchy": true,
	"lsp_incoming_calls":         true,
	"lsp_outgoing_calls":         true,
	"dep_graph":                  true,
	"scan_todos":                 true,
	"code_health":                true,
}

func newOverseerState() *overseerState {

	return &overseerState{
		fileReadsSinceEdit: make(map[string]int),
		fired:              make(map[string]bool),
		lastUnitIter:       -1,
	}
}

var fixIntentRe = regexp.MustCompile(
	`(?:^|[.!?:\n]\s+)(?:please\s+|now\s+|first\s+|go\s+)?(?:fix|repair|patch|resolve|implement)\b` +
		`|(?:,\s*|\b(?:and|then)\s+)(?:please\s+)?(?:then\s+)?(?:fix|repair|patch|resolve|implement)\b(?:\s+(?:it|them|that|this|the|a|an|our|my|all)\b|$)`)

var fixIntentStripRe = regexp.MustCompile(`\b(?:fix|repair|patch|resolve|implement)[_-][a-z0-9]+(?:-[a-z0-9]+)*`)

func stripFixIntentTokens(lower string) string {
	return fixIntentStripRe.ReplaceAllString(lower, "ref")
}

func detectResearchMode(taskText string) bool {
	p := strings.ToLower(taskText)
	if fixIntentRe.MatchString(stripFixIntentTokens(p)) {
		return false
	}
	keywords := []string{
		"research", "analyze", "analysis", "audit", "investigate",
		"explore", "evaluate", "assess", "examine", "compare",
		"benchmark", "survey", "study", "gap analysis", "trend",
		"review", "inspect", "identify",
	}
	for _, kw := range keywords {
		if strings.Contains(p, kw) {
			return true
		}
	}
	return false
}

func (o *overseerState) reset() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.trajectory = nil
	o.fileReadsSinceEdit = make(map[string]int)
	o.itersSinceProductive = 0
	o.lastUnitIter = -1
	o.driftLevel = 0
	o.fired = make(map[string]bool)
	o.lastAnalysisIter = 0

	o.searchCalls = 0
	o.fetchCalls = 0
	o.reportGateFired = false
}

// noteRetrievalCall counts the successful retrieval tool calls (web_search /
// web_fetch) of the current run. researchReportGate fires once per run when
// retrievalCalls reaches researchReportGateMinCalls; the counter lost its only
// writer when the dead-code sweep (c6cd35d84) removed recordToolCall, so the
// research-synthesis gate could never trigger. Errors are not counted (same
// semantics as the original writer).
func (o *overseerState) noteRetrievalCall(toolName string, isError bool) {
	if isError {
		return
	}
	switch toolName {
	case "web_search", "web_fetch":
	default:
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if toolName == "web_search" {
		o.searchCalls++
	} else {
		o.fetchCalls++
	}
}

// retrievalCalls reports the successful search + fetch calls of this run.
func (o *overseerState) retrievalCalls() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.searchCalls + o.fetchCalls
}

func (a *Agent) resetOverseer(runTask string) {
	if a.overseer == nil {
		return
	}

	taskText := a.getAutopilotGoal()
	if taskText == "" {
		taskText = runTask
	}
	if taskText == "" {

		msgs := a.Messages()
		for i := len(msgs) - 1; i >= 0 && taskText == ""; i-- {
			if msgs[i].Role != "user" {
				continue
			}
			for _, block := range msgs[i].Content {
				if block.Type == "text" {
					taskText = block.Text
					break
				}
			}
		}
	}
	a.overseer.researchMode = detectResearchMode(taskText)
	if a.overseer.researchMode {
		debug.Log("overseer", "research mode detected — thresholds raised")
	}
	a.overseer.reset()
}

func extractWrittenPaths(resultContent string) []string {
	if resultContent == "" || !strings.Contains(resultContent, "written_paths") {
		return nil
	}
	var payload struct {
		WrittenPaths []string `json:"written_paths"`
	}

	dec := json.NewDecoder(strings.NewReader(resultContent))
	for {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			break
		}
		if json.Unmarshal(raw, &payload) == nil && len(payload.WrittenPaths) > 0 {
			return payload.WrittenPaths
		}
	}
	return nil
}

func extractFileHint(toolName string, args []byte) string {
	hints := extractFileHints(toolName, args)
	if len(hints) > 0 {
		return hints[0]
	}
	return ""
}

func extractFileHints(toolName string, args []byte) []string {
	if toolName == "multi_file_read" {
		var parsed struct {
			Files []struct {
				Path string `json:"path"`
			} `json:"files"`
		}
		if err := json.Unmarshal(args, &parsed); err == nil && len(parsed.Files) > 0 {
			out := make([]string, 0, len(parsed.Files))
			for _, f := range parsed.Files {
				if p := strings.TrimSpace(f.Path); p != "" {
					out = append(out, p)
				}
			}
			return out
		}
		return nil
	}

	s := string(args)
	for _, key := range []string{`"path"`, `"file_path"`, `"filePath"`} {
		idx := strings.Index(s, key)
		if idx < 0 {
			continue
		}

		rest := s[idx+len(key):]

		rest = strings.TrimLeft(rest, " :\"")

		end := strings.IndexByte(rest, '"')
		if end > 0 {
			hint := rest[:end]
			if len([]rune(hint)) > 80 {
				hint = string([]rune(hint)[:77]) + "..."
			}
			return []string{hint}
		}
	}
	return nil
}

var _ = time.Second
