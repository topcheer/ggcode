package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/checkpoint"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/memory"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

type AgentLoop struct {
	cfg        *config.Config
	registry   *tool.Registry
	transport  *Transport
	session    *Session
	clientCaps ClientCapabilities
	agent      *agent.Agent
	cancelMu   sync.Mutex
	cancel     context.CancelFunc
	cancelGen  uint64

	modeMu sync.Mutex
	// mode is the session's permission mode in canonical-id form; policy is
	// the session's permission policy, whose mode is kept equal to it.
	mode   string
	policy *permission.ConfigPolicy

	// onModeChanged is called after the mode changed through the agent itself
	// (the switch_mode tool), so the handler can persist it and tell the
	// client. It is set once at construction and never written afterwards.
	onModeChanged func(mode string)

	// permSeq numbers permission requests that name no tool call.
	permSeq atomic.Uint64

	// How the current turn ended, as told by the stream's done event: the
	// model hit its output limit, or the provider refused. Read after the
	// turn through StopReason.
	turnTruncated     atomic.Bool
	turnPolicyBlocked atomic.Bool
}

// Permission option ids of a tool-call request. The ids travel back in the
// client's answer.
const (
	permissionOptionAllow       = "allow"
	permissionOptionAllowAlways = "allow_always"
	permissionOptionReject      = "reject"
)

func NewAgentLoop(
	cfg *config.Config,
	registry *tool.Registry,
	transport *Transport,
	session *Session,
	clientCaps ClientCapabilities,
	prov provider.Provider,
) *AgentLoop {
	systemPrompt := config.BuildSystemPrompt(cfg.ExtraPrompt, session.CWD, "", nil, "", nil, nil)
	// max_iterations 0 means unlimited, same as the main loop: no forced cap.
	a := agent.NewAgent(prov, registry, systemPrompt, cfg.MaxIterations)
	a.SetWorkingDir(session.CWD)

	resolved, resolveErr := cfg.ResolveActiveEndpoint()
	if resolveErr != nil {
		debug.Log("acp", "warning: could not resolve endpoint: %v", resolveErr)
	}
	if resolveErr == nil {
		agentruntime.ApplyResolvedLimitsToAgent(a, resolved)
		agentruntime.StartAsyncRelayModelLimitRefresh(cfg, resolved, a, nil)
		a.SetSupportsVision(resolved.SupportsVision)
	}

	a.SetHookConfig(cfg.Hooks)

	a.SetCheckpointManager(checkpoint.NewPersistentManager(50, session.CWD))

	al := &AgentLoop{
		cfg:        cfg,
		registry:   registry,
		transport:  transport,
		session:    session,
		clientCaps: clientCaps,
		agent:      a,
	}

	// One policy object serves the whole session. It comes from the
	// application's interactive builder, so an ACP session gates the same
	// calls the TUI does: configured tool rules, allowed dirs, and the
	// always-allow rules the user already persisted.
	al.policy = sessionPermissionPolicy(cfg, session.CWD)
	// The session starts in the mode chosen for it, else in the configured
	// default - the rule the interactive app applies too.
	mode := session.Mode()
	if mode == "" {
		mode = agentruntime.InteractivePermissionMode(cfg, false).String()
	}
	al.mode = permission.ParsePermissionMode(mode).String()
	al.policy.SetMode(permission.ParsePermissionMode(al.mode))
	a.SetPermissionPolicy(al.policy)

	a.SetApprovalHandler(func(ctx context.Context, toolName string, input string) permission.Decision {
		currentPolicy := al.agent.PermissionPolicy()
		if currentPolicy == nil {
			currentPolicy = al.policy
		}
		rawInput := json.RawMessage(input)
		decision, _ := currentPolicy.Check(toolName, rawInput)
		if decision == permission.Allow {
			return permission.Allow
		}
		if decision == permission.Deny {
			return permission.Deny
		}
		return al.requestToolPermission(ctx, toolName, rawInput)
	})

	// The interactive app confirms a file write with a diff preview; cruise
	// modes write without asking.
	a.SetDiffConfirm(func(ctx context.Context, filePath, diffText string) bool {
		if al.PermissionMode().IsCruiseMode() {
			return true
		}
		answer, err := al.RequestPermission(ctx, writePermissionRequest(ctx, al, filePath, diffText))
		if err != nil {
			debug.Log("acp", "diff permission error: %v", err)
			return false
		}
		return answer.approved()
	})

	a.SetUsageHandler(func(usage provider.TokenUsage) {
		debug.Log("acp", "token usage: input=%d output=%d total=%d", usage.InputTokens, usage.OutputTokens, usage.InputTokens+usage.OutputTokens)
	})

	a.SetCheckpointHandler(func(summaryMsgID, lastMsgID string, tokenCount int) {
		msgs, _ := a.ContextManager().MessagesAndTokenCount()
		acpMsgs := providerToACPMessage(msgs)
		al.session.ReplaceConversation(acpMsgs)
		if err := al.session.Save(al.session.SaveDir()); err != nil {
			debug.Log("acp", "checkpoint save failed: %v", err)
		} else {
			debug.Log("acp", "checkpoint saved: %d messages, %d tokens", len(acpMsgs), tokenCount)
		}
	})

	al.loadProjectMemory()

	al.setupAskUserHandler()

	return al
}

// sessionPermissionPolicy is the permission policy of one ACP session: the
// application's interactive policy for the session's directory.
func sessionPermissionPolicy(cfg *config.Config, cwd string) *permission.ConfigPolicy {
	policy, _ := agentruntime.BuildInteractivePermissionPolicy(cfg, cwd, false).(*permission.ConfigPolicy)
	if policy == nil {
		policy = permission.NewConfigPolicyWithMode(nil, nil, permission.SupervisedMode)
	}
	return policy
}

func (al *AgentLoop) loadProjectMemory() {
	files, err := memory.ProjectMemoryFilesForPath(al.session.CWD)
	if err != nil {
		debug.Log("acp", "project memory load failed: %v", err)
		return
	}
	if len(files) == 0 {
		return
	}
	al.agent.SetProjectMemoryFiles(files)
	hint := memory.BuildProjectMemoryHint(files, al.session.CWD)
	if hint != "" {
		// #5892 round-2: stable content rides the assembled head (see
		// Agent.AppendStableSystemSection), not a bare system message.
		al.agent.AppendStableSystemSection(hint)
	}
	debug.Log("acp", "loaded %d project memory files", len(files))
}

func (al *AgentLoop) RestoreConversation(messages []Message) {
	for _, msg := range messages {
		providerContent := acpToProviderContent(msg.Content)
		al.agent.AddMessage(provider.Message{
			Role:    msg.Role,
			Content: providerContent,
		})
	}
	debug.Log("acp", "restored %d messages to agent context", len(messages))
}

// SetMode switches the session to mode, given by canonical id or by one of
// the legacy aliases, and applies it to the session's policy. The policy
// object itself stays: a switch must keep the session's rules and its
// always-allow overrides.
func (al *AgentLoop) SetMode(mode string) error {
	if !permission.IsSwitchableModeID(mode) {
		return invalidParams("unknown mode %q; available modes: %s", mode, strings.Join(switchableModeIDs(), ", "))
	}
	canonical := permission.ParsePermissionMode(mode).String()
	al.modeMu.Lock()
	al.mode = canonical
	al.modeMu.Unlock()
	al.policy.SetMode(permission.ParsePermissionMode(canonical))
	debug.Log("acp", "session %s permission mode: %s", al.session.ID, canonical)
	return nil
}

// Mode is the session's permission mode in canonical-id form.
func (al *AgentLoop) Mode() string {
	al.modeMu.Lock()
	defer al.modeMu.Unlock()
	return al.mode
}

// PermissionMode and SetPermissionMode are the session as a
// tool.SessionModeSwitcher: the switch_mode tool and the command tools
// resolve them from the context of the call.
func (al *AgentLoop) PermissionMode() permission.PermissionMode {
	al.modeMu.Lock()
	mode := al.mode
	al.modeMu.Unlock()
	return permission.ParsePermissionMode(mode)
}

func (al *AgentLoop) SetPermissionMode(mode permission.PermissionMode) {
	canonical := mode.String()
	if err := al.SetMode(canonical); err != nil {
		debug.Log("acp", "switch_mode rejected: %v", err)
		return
	}
	if al.onModeChanged != nil {
		al.onModeChanged(canonical)
	}
}

// sessionModeSwitcher adapts a loop to tool.SessionModeSwitcher.
type sessionModeSwitcher struct {
	al *AgentLoop
}

func (s sessionModeSwitcher) Mode() permission.PermissionMode { return s.al.PermissionMode() }

func (s sessionModeSwitcher) SetMode(mode permission.PermissionMode) { s.al.SetPermissionMode(mode) }

func switchableModeIDs() []string {
	modes := permission.SwitchableModes()
	ids := make([]string, 0, len(modes))
	for _, m := range modes {
		ids = append(ids, m.ID)
	}
	return ids
}

// StopReason is why the last turn that ended without an error stopped. A
// cancelled turn is reported by the handler, not here.
func (al *AgentLoop) StopReason() StopReason {
	switch {
	case al.turnPolicyBlocked.Load():
		return StopReasonRefusal
	case al.turnTruncated.Load():
		return StopReasonMaxTokens
	default:
		return StopReasonEndTurn
	}
}

func (al *AgentLoop) ExecutePrompt(ctx context.Context, prompt []ContentBlock) error {
	ctx, cancel := context.WithCancel(ctx)
	al.cancelMu.Lock()
	al.cancelGen++
	myGen := al.cancelGen
	al.cancel = cancel
	al.cancelMu.Unlock()
	defer func() {
		al.cancelMu.Lock()
		if al.cancelGen == myGen {
			al.cancel = nil
		}
		al.cancelMu.Unlock()
		cancel()
	}()

	removePreWriteHook := tool.AddPreWriteHook(tool.CheckpointSaver(al.agent.CheckpointManager()))
	defer removePreWriteHook()

	providerContent := acpToProviderContent(prompt)

	al.session.AddMessage("user", prompt)

	// How the turn can end besides "the model stopped" (see StopReason).
	al.turnTruncated.Store(false)
	al.turnPolicyBlocked.Store(false)

	var assistantText string
	var toolCalls []ContentBlock

	onEvent := func(event provider.StreamEvent) {
		if err := al.handleStreamEvent(event); err != nil {
			debug.Log("acp", "error handling stream event: %v", err)
		}
		switch event.Type {
		case provider.StreamEventDone:
			al.turnTruncated.Store(event.Truncated)
			al.turnPolicyBlocked.Store(event.PolicyBlocked)
		case provider.StreamEventText:
			assistantText += event.Text
		case provider.StreamEventToolCallDone:
			toolCalls = append(toolCalls, ContentBlock{
				Type:     "tool_use",
				ToolName: event.Tool.Name,
				ToolID:   event.Tool.ID,
				Input:    event.Tool.Arguments,
			})
		case provider.StreamEventToolResult:
			toolCalls = append(toolCalls, ContentBlock{
				Type:     "tool_result",
				ToolID:   event.Tool.ID,
				ToolName: event.Tool.Name,
				Output:   event.Result,
				IsError:  event.IsError,
			})
		}
	}

	ctx = context.WithValue(ctx, acpAskUserSessionKey{}, al.session.ID)
	// switch_mode and the command tools resolve the session's mode from ctx.
	ctx = tool.WithModeSwitcher(ctx, sessionModeSwitcher{al: al})

	err := al.agent.RunStreamWithContent(ctx, providerContent, onEvent, "human")
	if err != nil {
		return fmt.Errorf("agent execution: %w", err)
	}

	var assistantContent []ContentBlock
	var toolResultBlocks []ContentBlock
	if assistantText != "" {
		assistantContent = append(assistantContent, ContentBlock{Type: "text", Text: assistantText})
	}
	for _, tc := range toolCalls {
		if tc.Type == "tool_result" {
			toolResultBlocks = append(toolResultBlocks, tc)
		} else {
			assistantContent = append(assistantContent, tc)
		}
	}
	if len(assistantContent) > 0 {
		al.session.AddMessage("assistant", assistantContent)
	}
	if len(toolResultBlocks) > 0 {
		al.session.AddMessage("user", toolResultBlocks)
	}

	if err := al.session.Save(al.session.SaveDir()); err != nil {
		debug.Log("acp", "session save error: %v", err)
	}

	return nil
}

func (al *AgentLoop) Stop() {
	al.cancelMu.Lock()
	cancel := al.cancel
	al.cancelMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (al *AgentLoop) handleStreamEvent(event provider.StreamEvent) error {
	switch event.Type {
	case provider.StreamEventText:
		return al.transport.WriteNotification("session/update", SessionUpdateParams{
			SessionID: al.session.ID,
			Update: SessionUpdate{
				Type: "agent_message_chunk",
				Content: &ContentBlock{
					Type: "text",
					Text: event.Text,
				},
			},
		})

	case provider.StreamEventToolCallDone:
		return al.transport.WriteNotification("session/update", SessionUpdateParams{
			SessionID: al.session.ID,
			Update:    newToolCallUpdate(event.Tool.Name, event.Tool.ID, event.Tool.Arguments),
		})

	case provider.StreamEventToolResult:
		return al.transport.WriteNotification("session/update", SessionUpdateParams{
			SessionID: al.session.ID,
			Update:    newToolCallResultUpdate(event.Tool.Name, event.Tool.ID, event.Tool.Arguments, event.Result, event.IsError),
		})

	// The model's reasoning is shown as thought, the way the TUI shows it.
	case provider.StreamEventReasoning:
		return al.transport.WriteNotification("session/update", SessionUpdateParams{
			SessionID: al.session.ID,
			Update: SessionUpdate{
				Type: UpdateAgentThoughtChunk,
				Content: &ContentBlock{
					Type: "text",
					Text: event.Text,
				},
			},
		})

	case provider.StreamEventDone:
		return nil

	case provider.StreamEventError:
		// A turn that was stopped ends with stopReason "cancelled"; a
		// "context canceled" line in the reply would only be noise on top.
		if event.Error == nil || errors.Is(event.Error, context.Canceled) {
			return nil
		}
		return al.transport.WriteNotification("session/update", SessionUpdateParams{
			SessionID: al.session.ID,
			Update: SessionUpdate{
				Type: "agent_message_chunk",
				Content: &ContentBlock{
					Type: "text",
					Text: "Error: " + event.Error.Error(),
				},
			},
		})
	}

	return nil
}

func acpToProviderContent(blocks []ContentBlock) []provider.ContentBlock {
	out := make([]provider.ContentBlock, 0, len(blocks))
	for _, b := range blocks {
		switch b.Type {
		case "text":
			out = append(out, provider.TextBlock(b.Text))
		case "image":
			out = append(out, provider.ImageBlock(b.ImageMIME, b.ImageData))
		case "tool_use":
			out = append(out, provider.ContentBlock{
				Type:     "tool_use",
				ToolName: b.ToolName,
				ToolID:   b.ToolID,
				Input:    b.Input,
				IsError:  b.IsError,
			})
		case "tool_result":
			out = append(out, provider.ContentBlock{
				Type:     "tool_result",
				ToolName: b.ToolName,
				ToolID:   b.ToolID,
				Output:   b.Output,
				IsError:  b.IsError,
			})
		case "resource":
			if b.Resource != nil {
				if b.Resource.Text != nil && b.Resource.Text.Text != "" {
					out = append(out, provider.TextBlock(b.Resource.Text.Text))
				} else if b.Resource.Blob != nil {
					debug.Log("acp-bridge", "resource blob %q (%s) not inlinable - placeholder only", b.Resource.Blob.URI, b.Resource.Blob.MIMEType)
					out = append(out, provider.TextBlock(fmt.Sprintf("[embedded binary resource: %s (%s)]", b.Resource.Blob.URI, b.Resource.Blob.MIMEType)))
				} else {
					debug.Log("acp-bridge", "dropping resource block (no text and no blob content)")
				}
			} else {
				debug.Log("acp-bridge", "dropping resource block with nil resource object (malformed payload)")
			}
		default:
			if b.Text != "" {
				out = append(out, provider.TextBlock(b.Text))
			} else {
				debug.Log("acp-bridge", "dropping non-text content block type=%q (no text fallback)", b.Type)
			}
		}
	}
	return out
}

func providerToACPMessage(msgs []provider.Message) []Message {
	out := make([]Message, 0, len(msgs))
	for _, m := range msgs {
		blocks := make([]ContentBlock, 0, len(m.Content))
		for _, b := range m.Content {
			blocks = append(blocks, ContentBlock{
				Type:      b.Type,
				Text:      b.Text,
				ToolName:  b.ToolName,
				ToolID:    b.ToolID,
				Input:     b.Input,
				Output:    b.Output,
				IsError:   b.IsError,
				ImageMIME: b.ImageMIME,
				ImageData: b.ImageData,
			})
		}
		out = append(out, Message{Role: m.Role, Content: blocks})
	}
	return out
}

// permissionRequestTimeout bounds how long a permission request waits for the
// user; past it the call ends without a decision.
const permissionRequestTimeout = 5 * time.Minute

// permissionAnswer is the client's answer to a permission request: the id of
// the option the user picked, or "" when the request was dismissed.
type permissionAnswer struct {
	optionID string
}

// approved reports whether the user allowed the call, once or always.
func (a permissionAnswer) approved() bool {
	return a.optionID == permissionOptionAllow || a.optionID == permissionOptionAllowAlways
}

// RequestPermission sends one session/request_permission and returns the
// option the client selected. A dismissed request is an empty answer, not an
// error; only a failed exchange is.
func (al *AgentLoop) RequestPermission(ctx context.Context, req RequestPermissionRequest) (permissionAnswer, error) {
	req.SessionID = al.session.ID
	result, err := al.transport.SendRequest(ctx, "session/request_permission", req, permissionRequestTimeout)
	if err != nil {
		return permissionAnswer{}, fmt.Errorf("requesting permission: %w", err)
	}

	var response RequestPermissionResponse
	if err := json.Unmarshal(result, &response); err != nil {
		return permissionAnswer{}, fmt.Errorf("parsing permission response: %w", err)
	}

	optionID, _ := requestPermissionSelectedID(response)
	return permissionAnswer{optionID: optionID}, nil
}

// requestToolPermission asks the client about one gated tool call and applies
// the answer to the session. No answer at all (the request failed, timed out
// or was cancelled) leaves no decision behind, so the agent does not record a
// rejection the user never made.
func (al *AgentLoop) requestToolPermission(ctx context.Context, toolName string, rawInput json.RawMessage) permission.Decision {
	answer, err := al.RequestPermission(ctx, toolPermissionRequest(ctx, al, toolName, rawInput))
	if err != nil {
		debug.Log("acp", "permission request error: %v", err)
		return permission.Cancelled
	}
	switch answer.optionID {
	case permissionOptionAllow:
		return permission.Allow
	case permissionOptionAllowAlways:
		al.rememberAlwaysAllow(toolName, rawInput)
		return permission.Allow
	default:
		return permission.Deny
	}
}

// toolPermissionRequest is what the client shows for a gated tool call: the
// call's id, a human title, its kind and its arguments.
func toolPermissionRequest(ctx context.Context, al *AgentLoop, toolName string, rawInput json.RawMessage) RequestPermissionRequest {
	return RequestPermissionRequest{
		ToolCall: &ToolCallUpdate{
			ToolCallID: al.permissionCallID(ctx, toolName),
			Title:      toolCallTitle(toolName, rawInput),
			Name:       toolName,
			Kind:       ToolKind(toolKind(toolName)),
			Status:     ToolCallStatusPending,
			RawInput:   rawInput,
			Locations:  toolCallLocations(toolName, rawInput),
		},
		Options: toolPermissionOptions(toolName),
	}
}

// toolPermissionOptions offers what the interactive app offers: allow, always
// allow, reject. switch_mode gets no "always": escalating to bypass asks every
// time by design, so the choice would promise something that cannot happen.
func toolPermissionOptions(toolName string) []PermissionOption {
	if toolName == "switch_mode" {
		return []PermissionOption{
			{OptionID: permissionOptionAllow, Name: "Allow", Kind: PermissionOptionAllowOnce},
			{OptionID: permissionOptionReject, Name: "Reject", Kind: PermissionOptionRejectOnce},
		}
	}
	return []PermissionOption{
		{OptionID: permissionOptionAllow, Name: "Allow", Kind: PermissionOptionAllowOnce},
		{OptionID: permissionOptionAllowAlways, Name: "Always allow", Kind: PermissionOptionAllowAlways},
		{OptionID: permissionOptionReject, Name: "Reject", Kind: PermissionOptionRejectOnce},
	}
}

// writePreviewMaxBytes caps the diff a write confirmation carries, so that a
// huge file does not turn the request into megabytes on the wire.
const writePreviewMaxBytes = 64 * 1024

// writePermissionRequest is the confirmation of one file write. Like the
// interactive app's diff confirmation it offers allow and reject only.
func writePermissionRequest(ctx context.Context, al *AgentLoop, filePath, diffText string) RequestPermissionRequest {
	if len(diffText) > writePreviewMaxBytes {
		diffText = strings.ToValidUTF8(diffText[:writePreviewMaxBytes], "") + "\n... (diff truncated)"
	}
	rawInput, _ := json.Marshal(map[string]string{"file_path": filePath, "diff": diffText})
	return RequestPermissionRequest{
		ToolCall: &ToolCallUpdate{
			ToolCallID: al.permissionCallID(ctx, "write_file"),
			Title:      fmt.Sprintf("Write file: %s", filePath),
			Kind:       ToolKindEdit,
			Status:     ToolCallStatusPending,
			RawInput:   rawInput,
			Locations:  []ToolCallLocation{{Path: filePath}},
		},
		Options: []PermissionOption{
			{OptionID: permissionOptionAllow, Name: "Allow", Kind: PermissionOptionAllowOnce},
			{OptionID: permissionOptionReject, Name: "Reject", Kind: PermissionOptionRejectOnce},
		},
	}
}

// permissionCallID is the id of the tool call the request is about, taken from
// ctx; a request raised outside any call gets an id of its own, because the
// schema requires one.
func (al *AgentLoop) permissionCallID(ctx context.Context, toolName string) string {
	if id := agent.ToolCallIDFromContext(ctx); id != "" {
		return id
	}
	return fmt.Sprintf("%s-%d", toolName, al.permSeq.Add(1))
}

// rememberAlwaysAllow applies an "always allow" answer the way the interactive
// app does: a call that carries a command is remembered as a command-prefix
// rule, any other call as a tool override. Either way the rules file is
// rewritten, so every ggcode front-end shares the decision.
func (al *AgentLoop) rememberAlwaysAllow(toolName string, rawInput json.RawMessage) {
	if cmd := permission.ExtractCommandFromInput(string(rawInput)); cmd != "" {
		if pattern := permission.CommandPrefixToPattern(cmd); pattern != "" {
			al.policy.AllowCommandPattern(pattern)
			al.persistPermissionRules()
			debug.Log("acp", "always allow: command pattern %q", pattern)
			return
		}
	}
	al.policy.SetOverride(toolName, permission.Allow)
	al.persistPermissionRules()
	debug.Log("acp", "always allow: tool %s", toolName)
}

func (al *AgentLoop) persistPermissionRules() {
	configDir := config.ConfigDir()
	if err := permission.SaveRules(permission.RulesFilePath(configDir), permission.SnapshotRules(al.policy, configDir)); err != nil {
		debug.Log("acp", "failed to persist permission rules: %v", err)
	}
}

type acpAskUserSessionKey struct{}

var acpAskUserMu sync.Mutex

type acpAskUserSession struct {
	mu       sync.RWMutex
	handlers map[string]tool.AskUserHandler
	base     *tool.AskUserTool
}

func newACPAskUserSession(base *tool.AskUserTool) *acpAskUserSession {
	return &acpAskUserSession{
		handlers: make(map[string]tool.AskUserHandler),
		base:     base,
	}
}

func (s *acpAskUserSession) setHandler(sessionID string, h tool.AskUserHandler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlers[sessionID] = h
}

func (s *acpAskUserSession) handlerFor(ctx context.Context) (tool.AskUserHandler, bool) {
	sessionID, _ := ctx.Value(acpAskUserSessionKey{}).(string)
	if sessionID == "" {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	h, ok := s.handlers[sessionID]
	return h, ok
}

func (s *acpAskUserSession) Name() string { return s.base.Name() }

func sessionIDOf(ctx context.Context) string {
	id, _ := ctx.Value(acpAskUserSessionKey{}).(string)
	return id
}

func (s *acpAskUserSession) Description() string { return s.base.Description() }

func (s *acpAskUserSession) Parameters() json.RawMessage { return s.base.Parameters() }

func (s *acpAskUserSession) Execute(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	var req tool.AskUserRequest
	if err := json.Unmarshal(input, &req); err != nil {
		return tool.Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}
	handler, ok := s.handlerFor(ctx)
	if !ok {
		tag := sessionIDOf(ctx)
		if tag == "" {
			return s.base.Execute(ctx, input)
		}
		return tool.Result{IsError: true, Content: fmt.Sprintf("ask_user has no handler for ACP session %q", tag)}, nil
	}
	resp, err := handler(ctx, req)
	if err != nil {
		return tool.Result{IsError: true, Content: fmt.Sprintf("ask_user failed: %v", err)}, nil
	}
	if strings.TrimSpace(resp.Status) == "" {
		resp.Status = tool.AskUserStatusSubmitted
	}
	if strings.TrimSpace(resp.Title) == "" {
		resp.Title = req.Title
	}
	if resp.QuestionCount == 0 {
		resp.QuestionCount = len(req.Questions)
	}
	if resp.AnsweredCount == 0 && len(resp.Answers) > 0 {
		for _, answer := range resp.Answers {
			if answer.Answered {
				resp.AnsweredCount++
			}
		}
	}
	data, err := json.MarshalIndent(resp, "", "  ")
	if err != nil {
		return tool.Result{IsError: true, Content: fmt.Sprintf("marshal ask_user response: %v", err)}, nil
	}
	return tool.Result{Content: string(data)}, nil
}

func ensureAskUserDispatcher(registry *tool.Registry, base *tool.AskUserTool) *acpAskUserSession {
	acpAskUserMu.Lock()
	defer acpAskUserMu.Unlock()

	cur, _ := registry.Get("ask_user")
	if disp, ok := cur.(*acpAskUserSession); ok {
		return disp
	}
	disp := newACPAskUserSession(base)
	if !registry.Unregister("ask_user") {
		return nil
	}
	if err := registry.Register(disp); err != nil {
		_ = registry.Register(base)
		return nil
	}
	return disp
}

func askUserPermissionOptions(question tool.AskUserQuestion) []PermissionOption {
	var options []PermissionOption
	switch question.Kind {
	case tool.AskUserKindSingle, tool.AskUserKindMulti:
		for _, choice := range question.Choices {
			options = append(options, PermissionOption{
				OptionID: choice.ID,
				Name:     choice.Label,
				Kind:     PermissionOptionAllowOnce,
			})
		}
		if len(options) == 0 {
			options = []PermissionOption{
				{OptionID: "ok", Name: "OK", Kind: PermissionOptionAllowOnce},
				{OptionID: "cancel", Name: "Cancel", Kind: PermissionOptionRejectOnce},
			}
		}

	default:
		options = []PermissionOption{
			{OptionID: "ok", Name: "OK", Kind: PermissionOptionAllowOnce},
			{OptionID: "cancel", Name: "Cancel", Kind: PermissionOptionRejectOnce},
		}
	}
	return options
}

func (al *AgentLoop) setupAskUserHandler() {
	askTool, ok := al.registry.Get("ask_user")
	if !ok {
		return
	}
	var base *tool.AskUserTool
	switch t := askTool.(type) {
	case *tool.AskUserTool:
		base = t
	case *acpAskUserSession:
		base = t.base
	default:
		return
	}

	handler := func(ctx context.Context, req tool.AskUserRequest) (tool.AskUserResponse, error) {

		title := req.Title
		if len(req.Questions) > 0 && title == "" && req.Questions[0].Prompt != "" {
			title = req.Questions[0].Prompt
		}

		resp := tool.AskUserResponse{
			Status:        tool.AskUserStatusSubmitted,
			Title:         title,
			QuestionCount: len(req.Questions),
		}

		total := max(len(req.Questions), 1)
		for i := 0; i < total; i++ {
			var question tool.AskUserQuestion
			if i < len(req.Questions) {
				question = req.Questions[i]
			}
			options := askUserOptionsFor(question)

			answer, err := al.sendAskUserPermission(ctx, title, options)
			if err != nil {
				return tool.AskUserResponse{}, fmt.Errorf("ask_user permission request for question %q: %w", question.ID, err)
			}

			selectedID := answer.optionID
			if selectedID == "" {
				return tool.AskUserResponse{}, fmt.Errorf(
					"ask_user: the user dismissed the question in the IDE. " +
						"Please ask the user directly in your response text instead.",
				)
			}

			switch question.Kind {
			case tool.AskUserKindSingle, tool.AskUserKindMulti:
				resp.Answers = append(resp.Answers, tool.AskUserAnswer{
					ID:                question.ID,
					Title:             question.Title,
					Kind:              tool.AskUserKindSingle,
					CompletionStatus:  tool.AskUserCompletionAnswered,
					AnswerMode:        tool.AskUserAnswerModeSelectionOnly,
					Answered:          true,
					SelectedChoiceIDs: []string{selectedID},
					SelectedChoices:   []string{selectedID},
				})
				resp.AnsweredCount++

			case tool.AskUserKindText, "":
				return tool.AskUserResponse{}, fmt.Errorf(
					"ask_user: the IDE does not support text input for question %q (%s). "+
						"Please ask the user directly in your response text instead.",
					question.ID, question.Title,
				)
			}
		}

		return resp, nil
	}

	disp := ensureAskUserDispatcher(al.registry, base)
	if disp == nil {
		debug.Log("acp", "ask_user dispatcher installation failed for session %s", al.session.ID)
		return
	}
	disp.setHandler(al.session.ID, handler)
	base.SetHandler(handler)
	debug.Log("acp", "ask_user handler registered for session %s", al.session.ID)
}

func (al *AgentLoop) sendAskUserPermission(ctx context.Context, title string, options []PermissionOption) (permissionAnswer, error) {
	return al.RequestPermission(ctx, RequestPermissionRequest{
		ToolCall: &ToolCallUpdate{
			ToolCallID: al.permissionCallID(ctx, "ask_user"),
			Title:      title,
			Name:       "ask_user",
			Kind:       ToolKindExecute,
			Status:     ToolCallStatusPending,
		},
		Options: options,
	})
}

func askUserOptionsFor(question tool.AskUserQuestion) []PermissionOption {
	switch question.Kind {
	case tool.AskUserKindSingle, tool.AskUserKindMulti:
		return askUserPermissionOptions(question)
	case tool.AskUserKindText, "":
		return []PermissionOption{
			{OptionID: "submit", Name: "Submit", Kind: PermissionOptionAllowOnce},
			{OptionID: "cancel", Name: "Cancel", Kind: PermissionOptionRejectOnce},
		}
	default:
		return []PermissionOption{
			{OptionID: "ok", Name: "OK", Kind: PermissionOptionAllowOnce},
			{OptionID: "cancel", Name: "Cancel", Kind: PermissionOptionRejectOnce},
		}
	}
}

func requestPermissionSelectedID(resp RequestPermissionResponse) (string, bool) {
	switch resp.Outcome.Outcome {
	case "cancelled", "rejected":
		return "", false
	}
	if resp.Outcome.SelectedOption != nil {
		return string(resp.Outcome.SelectedOption.OptionID), true
	}
	return "", false
}
