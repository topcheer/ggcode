package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/subagent"
)

type ACPAgentRegistry interface {
	Available() []string
	AgentInfo(name string) (title, description string, ok bool)
	SetWorkingDir(dir string)
	Get(ctx context.Context, name string) (ACPAgentClient, error)
}

type ACPPromptEventType string

const (
	ACPPromptEventText       ACPPromptEventType = "text"
	ACPPromptEventToolCall   ACPPromptEventType = "tool_call"
	ACPPromptEventToolResult ACPPromptEventType = "tool_result"
)

type ACPPromptEvent struct {
	Type      ACPPromptEventType
	Text      string
	ToolID    string
	ToolName  string
	ToolTitle string
	ToolArgs  string
	Result    string
	IsError   bool
}

type pendingToolEventMeta struct {
	DisplayName string
	Detail      string
	RawArgs     string
}

type pendingToolEventStore struct {
	byID   map[string]pendingToolEventMeta
	byName map[string][]pendingToolEventMeta
}

func newPendingToolEventStore() *pendingToolEventStore {
	return &pendingToolEventStore{
		byID:   make(map[string]pendingToolEventMeta),
		byName: make(map[string][]pendingToolEventMeta),
	}
}

func (s *pendingToolEventStore) put(toolID, toolName string, meta pendingToolEventMeta) {
	if toolID != "" {
		s.byID[toolID] = meta
	}
	toolName = strings.TrimSpace(toolName)
	if toolName != "" {
		s.byName[toolName] = append(s.byName[toolName], meta)
	}
}

func (s *pendingToolEventStore) take(toolID, toolName string) (pendingToolEventMeta, bool) {
	if toolID != "" {
		meta, ok := s.byID[toolID]
		if !ok {
			return pendingToolEventMeta{}, false
		}
		delete(s.byID, toolID)
		toolName = strings.TrimSpace(toolName)
		if toolName != "" {
			queue := s.byName[toolName]
			for i, candidate := range queue {
				if candidate == meta {
					s.byName[toolName] = append(queue[:i], queue[i+1:]...)
					if len(s.byName[toolName]) == 0 {
						delete(s.byName, toolName)
					}
					break
				}
			}
		}
		return meta, true
	}
	toolName = strings.TrimSpace(toolName)
	queue := s.byName[toolName]
	if len(queue) != 1 {
		return pendingToolEventMeta{}, false
	}
	delete(s.byName, toolName)
	return queue[0], true
}

type ACPAgentClient interface {
	Prompt(ctx context.Context, prompt string) (*ACPPromptResult, error)
	PromptStream(ctx context.Context, prompt string, onEvent func(ACPPromptEvent)) (*ACPPromptResult, error)
	Close() error
}

type ACPPromptResult struct {
	Text       string
	StopReason string
	ToolCalls  []ACPToolCallSummary
}

type ACPToolCallSummary struct {
	Name   string
	Title  string
	Status string
}

type DelegateTool struct {
	Manager           ACPAgentRegistry
	SubAgentManager   *subagent.Manager
	SubAgentManagerFn func() *subagent.Manager
	WorkingDir        string
	WorkingDirFn      func() string
}

func (t DelegateTool) Name() string { return "delegate" }

func (t DelegateTool) Description() string {
	agents := t.Manager.Available()
	if len(agents) == 0 {
		return "Delegate a task to an external AI coding agent. No agents currently available."
	}
	// The description is part of the cached tools array: list the agents in
	// a stable order (the registry may hand back map order) so the prefix
	// bytes do not flip between runs.
	sort.Strings(agents)

	var descs []string
	for _, name := range agents {
		title, desc, _ := t.Manager.AgentInfo(name)
		if desc != "" {
			descs = append(descs, fmt.Sprintf("- **%s** (%s): %s", name, title, desc))
		} else {
			descs = append(descs, fmt.Sprintf("- **%s** (%s)", name, title))
		}
	}

	return fmt.Sprintf(`Delegate a task to an external AI coding agent.

Available agents (auto-detected from your system):
%s

The agent executes autonomously in the current working directory. It may run asynchronously as a delegated sub-agent; use wait_agent or list_agents to follow an async run when the result says one was started.
Each agent uses its own API key and billing — no additional configuration needed.

Use this when:
- The user explicitly asks a specific agent to do something (e.g. "let copilot analyze this")
- You want a second opinion from a different AI model
- You want to leverage agent-specific capabilities

Avoid this for quick shell commands, direct file edits, or simple repository inspection that the current agent can do with local tools - external delegation typically costs 3-5x the tokens and latency of doing it locally. Include all context the delegate needs in the prompt.`, strings.Join(descs, "\n"))
}

func (t DelegateTool) Parameters() json.RawMessage {
	agents := t.Manager.Available()
	sort.Strings(agents)

	enumBytes, _ := json.Marshal(agents)

	return json.RawMessage(fmt.Sprintf(`{
		"type": "object",
		"properties": {
			"agent": {
				"type": "string",
				"enum": %s,
				"description": "The agent to delegate to"
			},
			"prompt": {
				"type": "string",
				"description": "The task description to send to the agent. Be specific and include all necessary context; the agent may not accept follow-up instructions reliably. The agent has access to the current working directory."
			},
			"description": {
				"type": "string",
				"description": "Optional short label for the live delegate panel"
			}
		},
		"required": ["agent", "prompt"]
	}`, string(enumBytes)))
}

func (t DelegateTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	var params struct {
		Agent       string `json:"agent"`
		Prompt      string `json:"prompt"`
		Description string `json:"description,omitempty"`
	}
	if err := json.Unmarshal(input, &params); err != nil {
		return Result{}, fmt.Errorf("parsing delegate params: %w", err)
	}

	if params.Agent == "" {
		return Result{Content: "delegate: 'agent' parameter is required", IsError: true}, nil
	}
	if params.Prompt == "" {
		return Result{Content: "delegate: 'prompt' parameter is required", IsError: true}, nil
	}

	workingDir := t.WorkingDir
	if t.WorkingDirFn != nil {
		if dir := t.WorkingDirFn(); dir != "" {
			workingDir = dir
		}
	}
	if workingDir != "" {
		t.Manager.SetWorkingDir(workingDir)
	}

	client, err := t.Manager.Get(ctx, params.Agent)
	if err != nil {
		return Result{Content: fmt.Sprintf("Agent %q is not available: %v", params.Agent, err), IsError: true}, nil
	}

	title, _, _ := t.Manager.AgentInfo(params.Agent)
	if title == "" {
		title = params.Agent
	}

	if mgr := t.subAgentManager(); mgr != nil {
		return t.executeAsync(ctx, mgr, client, title, params), nil
	}
	defer client.Close()

	result, err := client.Prompt(ctx, params.Prompt)
	if err != nil {
		return Result{Content: fmt.Sprintf("Agent %q error: %v", params.Agent, err), IsError: true}, nil
	}

	return Result{Content: formatDelegateOutput(title, result)}, nil
}

func (t DelegateTool) subAgentManager() *subagent.Manager {
	if t.SubAgentManagerFn != nil {
		return t.SubAgentManagerFn()
	}
	return t.SubAgentManager
}

func (t DelegateTool) executeAsync(
	ctx context.Context,
	mgr *subagent.Manager,
	client ACPAgentClient,
	title string,
	params struct {
		Agent       string `json:"agent"`
		Prompt      string `json:"prompt"`
		Description string `json:"description,omitempty"`
	},
) Result {
	task := strings.TrimSpace(params.Description)
	if task == "" {
		task = strings.TrimSpace(params.Prompt)
	}
	id := mgr.Spawn(title, task, params.Prompt, nil, ctx)

	// Synthetic ID = the manager rejected the spawn (limit/budget/shutdown).
	// Close the client acquired for this call and report the reason instead
	// of starting the delegation goroutine.
	if err := syntheticSpawnError(mgr, id); err != nil {
		_ = client.Close()
		return Result{Content: err.Error(), IsError: true}
	}
	mgr.Notify(id)

	safego.Go("delegate-tool", func() {
		defer client.Close()

		// Declared before the recover defer so a panic can still preserve the
		// text the external agent already streamed.
		var streamedText strings.Builder

		defer func() {
			if r := recover(); r != nil {
				err := fmt.Errorf("delegate panic: %v", r)
				if sa, ok := mgr.Get(id); ok {
					sa.AppendEvent(subagent.AgentEvent{
						Type:    subagent.AgentEventError,
						Text:    err.Error(),
						IsError: true,
					})
				}
				mgr.Notify(id)
				mgr.Complete(id, streamedText.String(), err)
			}
		}()

		// The manager timeout bounds the external run: without it a wedged
		// external agent (or one that never answers) would only stop when the
		// whole session unwinds. SetCancel registers this cancel func so
		// CancelAll (TUI2 cancel cascade) can stop the delegation too.
		runCtx, cancel := context.WithTimeout(mgr.RootContext(), mgr.Timeout())

		defer cancel()
		if !mgr.SetCancel(id, cancel) {
			cancel()
			return
		}
		mgr.UpdateActivity(id, "delegating", "", "")

		var latestResult *ACPPromptResult
		pendingTools := newPendingToolEventStore()
		var textBuf strings.Builder
		// Activity refresh is throttled to 1s: ACP text arrives per token, and
		// every UpdateActivity takes the manager/agent locks and notifies the
		// UI. One refresh per second is far below the 5-minute inactivity
		// watchdog and keeps a chatty agent from looking stalled.
		lastActivityRefresh := time.Time{}
		flushText := func() {
			if textBuf.Len() == 0 {
				return
			}
			if sa, ok := mgr.Get(id); ok {
				sa.AppendEvent(subagent.AgentEvent{
					Type: subagent.AgentEventText,
					Text: textBuf.String(),
				})
			}
			textBuf.Reset()
		}

		res, err := client.PromptStream(runCtx, params.Prompt, func(ev ACPPromptEvent) {
			switch ev.Type {
			case ACPPromptEventText:
				streamedText.WriteString(ev.Text)
				textBuf.WriteString(ev.Text)
				// Text output is real progress from the external agent: refresh
				// the activity timestamp so the inactivity watchdog does not
				// reap a delegate that is actively producing text.
				if now := time.Now(); now.Sub(lastActivityRefresh) >= time.Second {
					lastActivityRefresh = now
					mgr.UpdateActivity(id, "streaming", "", "")
				}
				mgr.NotifyStreamText(id, ev.Text)
				if textBuf.Len() >= 800 {
					flushText()
					mgr.Notify(id)
				}
			case ACPPromptEventToolCall:
				flushText()
				present := DescribeExternalToolCall(ev.ToolName, ev.ToolTitle, ev.ToolArgs)
				pendingTools.put(ev.ToolID, ev.ToolName, pendingToolEventMeta{
					DisplayName: present.DisplayName,
					Detail:      present.Detail,
					RawArgs:     ev.ToolArgs,
				})
				if sa, ok := mgr.Get(id); ok {
					sa.IncrementToolCalls()
					sa.AppendEvent(subagent.AgentEvent{
						Type:            subagent.AgentEventToolCall,
						ToolID:          ev.ToolID,
						ToolName:        ev.ToolName,
						ToolArgs:        ev.ToolArgs,
						ToolDisplayName: present.DisplayName,
						ToolDetail:      present.Detail,
					})
				}
				mgr.UpdateActivity(id, "tool", present.DisplayName, present.Detail)
				mgr.Notify(id)
				mgr.NotifyToolCall(id, ev.ToolID, ev.ToolName, present.DisplayName, ev.ToolArgs, present.Detail)
			case ACPPromptEventToolResult:
				flushText()
				meta, _ := pendingTools.take(ev.ToolID, ev.ToolName)
				if meta.DisplayName == "" && meta.Detail == "" && meta.RawArgs == "" {
					present := DescribeExternalToolCall(ev.ToolName, ev.ToolTitle, ev.ToolArgs)
					meta = pendingToolEventMeta{
						DisplayName: present.DisplayName,
						Detail:      present.Detail,
						RawArgs:     ev.ToolArgs,
					}
				}
				if sa, ok := mgr.Get(id); ok {
					sa.AppendEvent(subagent.AgentEvent{
						Type:            subagent.AgentEventToolResult,
						ToolID:          ev.ToolID,
						ToolName:        ev.ToolName,
						ToolArgs:        meta.RawArgs,
						ToolDisplayName: meta.DisplayName,
						ToolDetail:      meta.Detail,
						Result:          ev.Result,
						IsError:         ev.IsError,
					})
				}
				mgr.Notify(id)
				mgr.NotifyToolResult(id, ev.ToolID, ev.ToolName, meta.DisplayName, meta.Detail, ev.Result, ev.IsError)
			}
		})
		latestResult = res
		flushText()
		if err != nil {
			// Preserve what the external agent already produced: the partial
			// text becomes the run result (readable with task_output) and is
			// echoed, bounded, in the error so the failure is never silent.
			partial := strings.TrimSpace(streamedText.String())
			if partial == "" && latestResult != nil {
				partial = strings.TrimSpace(latestResult.Text)
			}
			if sa, ok := mgr.Get(id); ok {
				sa.AppendEvent(subagent.AgentEvent{
					Type:    subagent.AgentEventError,
					Text:    err.Error(),
					IsError: true,
				})
			}
			mgr.Notify(id)
			mgr.Complete(id, partial, delegatePartialError(err, partial, id))
			return
		}
		if latestResult == nil {
			latestResult = &ACPPromptResult{Text: streamedText.String()}
		} else if strings.TrimSpace(latestResult.Text) == "" {
			latestResult.Text = streamedText.String()
		}
		mgr.Complete(id, formatDelegateOutput(title, latestResult), nil)
	})

	return Result{Content: fmt.Sprintf(
		"Started delegated agent %q as %s. Follow the live panel and use wait_agent with agent_id %q when you need the final result.",
		title,
		id,
		id,
	)}
}

// delegatePartialErrorRunes bounds the partial output echoed inside a failed
// delegate's error. The full text is kept as the run result.
const delegatePartialErrorRunes = 800

// delegatePartialError annotates a failed external-agent run with the text it
// already streamed: an external agent that dies mid-answer must not look like
// it produced nothing. The full partial output is stored as the sub-agent
// result (task_output), and a bounded excerpt rides in the error itself.
func delegatePartialError(err error, partial, id string) error {
	partial = strings.TrimSpace(partial)
	if partial == "" {
		return err
	}
	excerpt := partial
	if runes := []rune(excerpt); len(runes) > delegatePartialErrorRunes {
		excerpt = string(runes[:delegatePartialErrorRunes]) + "\u2026 (truncated)"
	}
	return fmt.Errorf("%w\n[partial output received before the failure (full text kept as the run result; read it with task_output %q)]:\n%s", err, id, excerpt)
}

func formatDelegateOutput(title string, result *ACPPromptResult) string {
	if result == nil {
		return fmt.Sprintf("[Response from %s]", title)
	}
	output := fmt.Sprintf("[Response from %s]\n\n%s", title, result.Text)
	if len(result.ToolCalls) > 0 {
		output += "\n\nTools used:"
		for _, tc := range result.ToolCalls {
			name := strings.TrimSpace(tc.Title)
			if name == "" {
				name = strings.TrimSpace(tc.Name)
			}
			if name == "" {
				name = "tool"
			}
			status := strings.TrimSpace(tc.Status)
			if status == "" {
				status = "completed"
			}
			output += fmt.Sprintf("\n  - %s (%s)", name, status)
		}
	}
	return output
}
