package acp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/topcheer/ggcode/internal/debug"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/version"
	"strings"
)

type Handler struct {
	transport      *Transport
	sessions       map[string]*Session
	sessionsMu     sync.RWMutex
	initialized    bool
	authMu         sync.Mutex
	authenticated  bool
	authErr        error
	authMethodUsed string
	version        int
	clientCaps     ClientCapabilities
	clientInfo     *ImplementationInfo
	cfg            *config.Config
	toolRegistry   *tool.Registry
	prov           provider.Provider
	sessionsDir    string
	workspaceDirs  map[string]string
	agentLoops     map[string]*AgentLoop
	// process is the application's runtime core the sessions run on; nil
	// until SetRuntime and then for tests that build loops by hand.
	process *processRuntime
	// lastCommands is the slash-command list each session was last told it
	// has, so that a change on disk is announced once.
	lastCommands map[string]string
	commandsMu   sync.Mutex
}

func NewHandler(cfg *config.Config, registry *tool.Registry, transport *Transport, prov provider.Provider) *Handler {
	homeDir := config.HomeDir()
	sessionsDir := filepath.Join(homeDir, ".ggcode", "acp-sessions")
	os.MkdirAll(sessionsDir, 0o755)

	return &Handler{
		transport:     transport,
		sessions:      make(map[string]*Session),
		cfg:           cfg,
		toolRegistry:  registry,
		prov:          prov,
		sessionsDir:   sessionsDir,
		workspaceDirs: make(map[string]string),
		agentLoops:    make(map[string]*AgentLoop),
		lastCommands:  make(map[string]string),
	}
}

func isAuthMethodRequired(methodID string) bool {
	return methodID == "agent" || methodID == "api-key"
}

func (h *Handler) Run(ctx context.Context) error {
	if h.process != nil {
		h.watchSkills(ctx)
	}
	msgs := h.transport.Messages()
	for {
		var in Incoming
		select {
		case <-ctx.Done():
			// SIGTERM to this process lands here. The read waits on stdin in
			// its own goroutine and cannot be interrupted, so the run just
			// ends; that goroutine ends with the process.
			h.transport.FailAllPending(ctx.Err())
			h.cleanupEmptySessions()
			return nil
		case in = <-msgs:
		}

		if in.Err != nil {
			// The peer went away, or the input failed: the connection is over.
			if !errors.Is(in.Err, io.EOF) {
				debug.Log("acp", "error reading message: %v", in.Err)
			}
			h.transport.FailAllPending(fmt.Errorf("client disconnected"))
			h.cleanupEmptySessions()
			return nil
		}
		if in.ParseErr != nil {
			// One line that is not JSON-RPC does not end the connection.
			debug.Log("acp", "error reading message: %v", in.ParseErr)
			continue
		}

		if in.Response != nil {
			h.transport.DeliverResponse(in.Response)
			continue
		}

		if in.Request != nil {
			h.handleRequest(ctx, in.Request)
		}
	}
}

func (h *Handler) handleRequest(ctx context.Context, req *JSONRPCRequest) {
	// Everything but the handshake is rejected until initialize succeeded
	// (ACP "Errors": a request that arrived before initialization gets -32600).
	if req.Method != "initialize" && req.Method != "session/authenticate" && !h.initialized {
		if req.ID != nil {
			_ = h.transport.WriteError(req.ID, ErrCodeInvalidRequest, "not initialized: send initialize first")
		}
		return
	}
	switch req.Method {
	case "initialize":
		h.dispatch(ctx, req, h.handleInitialize)
	case "session/authenticate":
		h.dispatch(ctx, req, h.handleAuthenticate)
	case "session/new":
		h.dispatch(ctx, req, h.handleSessionNew)
	case "session/prompt":
		h.dispatch(ctx, req, h.handleSessionPrompt)
	case "session/cancel":
		h.dispatch(ctx, req, h.handleSessionCancel)
	case "session/load":
		h.dispatch(ctx, req, h.handleSessionLoad)
	case "session/set_mode":
		h.dispatch(ctx, req, h.handleSessionSetMode)
	case "session/close":
		h.dispatch(ctx, req, h.handleSessionClose)
	case "session/list":
		h.dispatch(ctx, req, h.handleSessionList)
	case "session/resume":
		h.dispatch(ctx, req, h.handleSessionResume)
	case "session/set_config_option":
		h.dispatch(ctx, req, h.handleSetConfigOption)
	case "session/set_title":
		h.dispatch(ctx, req, h.handleSessionSetTitle)
	default:
		if req.ID != nil {
			_ = h.transport.WriteError(req.ID, ErrCodeMethodNotFound, fmt.Sprintf("method not found: %s", req.Method))
		}
	}
}

// dispatch runs a request handler and writes its JSON-RPC response. A handler
// may hand back a *deferredPrompt instead of a plain result, in which case the
// response is written by a separate goroutine once the agent turn ends.
func (h *Handler) dispatch(ctx context.Context, req *JSONRPCRequest, handler func(json.RawMessage) (interface{}, error)) {
	result, err := handler(req.Params)
	if err != nil {
		if req.ID != nil {
			code, data := requestErrorCode(err)
			_ = h.transport.WriteErrorData(req.ID, code, err.Error(), data)
		}
		return
	}
	if req.ID == nil {
		return
	}
	if deferred, ok := result.(*deferredPrompt); ok {
		safego.Go("acp.handler.promptResponse", func() {
			h.awaitPromptCompletion(ctx, req.ID, deferred.done)
		})
		return
	}
	if err := h.transport.WriteResponse(req.ID, result); err != nil {
		debug.Log("acp", "writing response to %s: %v", req.Method, err)
		return
	}
	// What the client may hear about a session only once the response that
	// establishes it has gone out.
	if session := h.sessionOfResult(req, result); session != nil {
		h.announceSession(session)
	}
}

// sessionOfResult is the session a successful request established, for the
// requests that do: session/new, session/load and session/resume. Its
// notifications (the session's slash commands, its context) go out after the
// response: until the client has that, the session does not exist for it.
func (h *Handler) sessionOfResult(req *JSONRPCRequest, result interface{}) *Session {
	var id string
	switch req.Method {
	case "session/new":
		if created, ok := result.(NewSessionResponse); ok {
			id = created.SessionID
		}
	case "session/load", "session/resume":
		var params struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(req.Params, &params) == nil {
			id = params.SessionID
		}
	default:
		return nil
	}
	if id == "" {
		return nil
	}
	h.sessionsMu.RLock()
	defer h.sessionsMu.RUnlock()
	return h.sessions[id]
}

// promptCompletion is how the agent-turn goroutine reports the end of a turn
// to the goroutine that answers session/prompt.
type promptCompletion struct {
	stopReason StopReason
	err        error
}

// deferredPrompt is what handleSessionPrompt returns in place of a plain
// result. ACP clients treat the session/prompt response as the end-of-turn
// signal, so it must not be written before the turn is over: answered early
// (#6009), a standard client ends the turn before any update arrives.
type deferredPrompt struct {
	done <-chan promptCompletion
}

// awaitPromptCompletion writes the session/prompt response for one turn. A
// failed turn is reported as a JSON-RPC error: "error" is not a StopReason the
// ACP schema knows, and the turn's error text, when there is any, has already
// been streamed as an agent_message_chunk.
func (h *Handler) awaitPromptCompletion(ctx context.Context, id RequestID, done <-chan promptCompletion) {
	select {
	case completion := <-done:
		if completion.err != nil {
			_ = h.transport.WriteError(id, ErrCodeInternalError, completion.err.Error())
			return
		}
		_ = h.transport.WriteResponse(id, SessionPromptResult{StopReason: completion.stopReason})
	case <-ctx.Done():
		// The connection is going away; there is nothing left to answer.
	}
}

func (h *Handler) handleInitialize(params json.RawMessage) (interface{}, error) {
	var initParams InitializeParams
	if err := json.Unmarshal(params, &initParams); err != nil {
		return nil, fmt.Errorf("invalid initialize params: %w", err)
	}

	h.version = initParams.ProtocolVersion
	h.clientCaps = initParams.ClientCapabilities
	h.clientInfo = initParams.ClientInfo
	h.initialized = true

	result := InitializeResult{
		ProtocolVersion: ProtocolVersion,
		AgentCapabilities: AgentCapabilities{
			LoadSession: true,
			PromptCapabilities: &PromptCapabilities{
				Image:           h.supportsImages(),
				Audio:           false,
				EmbeddedContext: true,
			},
			MCPCapabilities: &MCPCapabilities{
				HTTP: true,
				SSE:  true,
			},
			SessionCapabilities: &SessionCapabilities{
				Close:  &SessionCloseCapabilities{},
				List:   &SessionListCapabilities{},
				Resume: &SessionResumeCapabilities{},
				Title:  &SessionTitleCapabilities{},
			},
		},
		AgentInfo: ImplementationInfo{
			Name:    "ggcode",
			Title:   "ggcode AI Coding Agent",
			Version: version.Version,
		},
		AuthMethods: h.getAuthMethods(),
	}

	return result, nil
}

func (h *Handler) handleAuthenticate(params json.RawMessage) (interface{}, error) {
	var authParams AuthenticateParams
	if err := json.Unmarshal(params, &authParams); err != nil {
		return nil, fmt.Errorf("invalid authenticate params: %w", err)
	}

	switch authParams.MethodID {
	case "agent":
		authHandler := NewAuthHandler(h.transport, "")
		h.authMu.Lock()
		h.authMethodUsed = "agent"
		h.authErr = nil
		h.authMu.Unlock()
		safego.Go("acp.handler.deviceFlow", func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
			defer cancel()
			if err := authHandler.HandleAgentAuth(ctx); err != nil {
				debug.Log("acp", "device flow auth error: %v", err)
				h.authMu.Lock()
				h.authErr = fmt.Errorf("agent authentication failed: %w", err)
				h.authenticated = false
				h.authMu.Unlock()
				return
			}
			h.authMu.Lock()
			h.authenticated = true
			h.authErr = nil
			h.authMu.Unlock()
		})
		return AuthenticateResult{}, nil
	case "api-key":
		authHandler := NewAuthHandler(h.transport, "")
		authMethods := h.getAuthMethods()
		for _, m := range authMethods {
			if m.ID == "api-key" {
				if err := authHandler.HandleEnvVarAuth(m.Vars); err != nil {
					return nil, fmt.Errorf("env var auth: %w", err)
				}
				break
			}
		}
		h.authMu.Lock()
		h.authenticated = true
		h.authErr = nil
		h.authMethodUsed = "api-key"
		h.authMu.Unlock()
		return AuthenticateResult{}, nil
	default:
		return nil, fmt.Errorf("unknown auth method: %s", authParams.MethodID)
	}
}

func (h *Handler) handleSessionNew(params json.RawMessage) (interface{}, error) {
	if !h.initialized {
		return nil, notInitialized()
	}

	var sessionParams SessionNewParams
	if err := json.Unmarshal(params, &sessionParams); err != nil {
		return nil, fmt.Errorf("invalid session/new params: %w", err)
	}

	if err := validateCWD(sessionParams.CWD); err != nil {
		return nil, err
	}

	session := NewSession(sessionParams.CWD, sessionParams.MCPServers)

	sessionDir := workspaceSessionsDir(h.sessionsDir, sessionParams.CWD)
	os.MkdirAll(sessionDir, 0o755)
	session.SetSaveDir(sessionDir)

	h.sessionsMu.Lock()
	h.sessions[session.ID] = session
	h.workspaceDirs[session.ID] = sessionDir
	h.sessionsMu.Unlock()

	h.setUpSession(session)

	return SessionNewResult{
		SessionID:     session.ID,
		Modes:         h.modeStateFor(session),
		ConfigOptions: h.configOptionsFor(session),
	}, nil
}

// setUpSession gives a session its runtime - tool scope, skills, memory,
// sub-agents, provider - and connects the MCP servers the client sent for
// it, before the client hears of the session.
func (h *Handler) setUpSession(session *Session) {
	session.setRuntime(h.newSessionRuntime(session))
	if len(session.MCPServers) > 0 {
		if err := h.connectMCPServers(context.Background(), session, session.MCPServers); err != nil {
			debug.Log("acp", "MCP server connection errors: %v", err)
		}
	}
}

// sessionRegistry is the session's tool scope: its own when it has a
// runtime, else the registry every session of the process shares.
func (h *Handler) sessionRegistry(session *Session) *tool.Registry {
	if rt := session.Runtime(); rt != nil {
		return rt.registry
	}
	return h.toolRegistry
}

func (h *Handler) checkPromptAuth() error {
	h.authMu.Lock()
	authenticated := h.authenticated
	authErr := h.authErr
	authMethod := h.authMethodUsed
	h.authMu.Unlock()
	if authMethod == "" || !isAuthMethodRequired(authMethod) || authenticated {
		return nil
	}
	if authErr != nil {
		return &RequestError{
			Code:    ErrCodeAuthRequired,
			Message: fmt.Sprintf("authentication required (%s): %v", authMethod, authErr),
		}
	}
	return &RequestError{
		Code:    ErrCodeAuthRequired,
		Message: fmt.Sprintf("authentication required (%s): authentication is still in progress", authMethod),
	}
}

func (h *Handler) agentLoopForSession(session *Session) *AgentLoop {
	h.sessionsMu.Lock()
	defer h.sessionsMu.Unlock()
	if loop, ok := h.agentLoops[session.ID]; ok {
		return loop
	}
	loop := NewAgentLoop(h.cfg, h.sessionRegistry(session), h.transport, session, h.clientCaps, h.prov)
	if msgs := session.Messages(); len(msgs) > 0 {
		loop.RestoreConversation(msgs)
	}
	// When the model changes the mode itself (switch_mode tool), the change
	// becomes the session's mode and the client is told about it.
	loop.onModeChanged = func(mode string) {
		session.SetMode(mode)
		h.sessionsMu.RLock()
		_, active := h.sessions[session.ID]
		h.sessionsMu.RUnlock()
		if active {
			h.notifyModeChanged(session.ID, mode)
			h.notifyConfigOptions(session)
		}
	}
	// The session titled itself from its first message, or refined its title
	// after its first run.
	loop.onTitleChanged = func(title string) {
		h.notifySessionInfo(session.ID, title)
	}
	h.agentLoops[session.ID] = loop
	return loop
}

func (h *Handler) handleSessionPrompt(params json.RawMessage) (interface{}, error) {
	if !h.initialized {
		return nil, notInitialized()
	}

	var promptParams SessionPromptParams
	if err := json.Unmarshal(params, &promptParams); err != nil {
		return nil, fmt.Errorf("invalid session/prompt params: %w", err)
	}

	h.sessionsMu.RLock()
	session, ok := h.sessions[promptParams.SessionID]
	h.sessionsMu.RUnlock()
	if !ok {
		return nil, unknownSession(promptParams.SessionID)
	}

	if err := h.checkPromptAuth(); err != nil {
		return nil, err
	}

	loop := h.agentLoopForSession(session)
	if !session.TryBeginRun() {
		return nil, fmt.Errorf("session %s already has a prompt in flight; wait for its response or send session/cancel first", promptParams.SessionID)
	}

	// A slash command the user picked arrives as "/name args"; it runs as the
	// command's template, as it does when typed into the interactive app.
	prompt := promptParams.Prompt
	if rt := session.Runtime(); rt != nil {
		prompt = rt.expandSlashCommand(prompt)
	}

	ctx, cancel := context.WithCancel(context.Background())
	session.SetCancel(cancel)

	done := make(chan promptCompletion, 1)
	safego.Go("acp.handler.agentLoop", func() {
		completion := promptCompletion{stopReason: StopReasonEndTurn}

		// Deferred calls run in reverse order, so the response is the very last
		// thing to happen: a client may send its next prompt as soon as it
		// reads the response, and by then the run slot must be free.
		defer func() { done <- completion }()
		defer cancel()
		defer session.EndRun()
		defer func() {
			h.sessionsMu.Lock()
			delete(h.agentLoops, promptParams.SessionID)
			h.sessionsMu.Unlock()
			// The turn is over: the tools bound to its agent go with it.
			loop.Dispose()
		}()
		if err := loop.ExecutePrompt(ctx, prompt); err != nil {
			debug.Log("acp", "agent loop error: %v", err)
			switch {
			case errors.Is(err, context.Canceled):
				completion.stopReason = StopReasonCancelled
			case errors.Is(err, agent.ErrPolicyBlocked):
				// The provider refused: the schema has a stop reason for it,
				// and the turn is over rather than failed.
				completion.stopReason = StopReasonRefusal
			default:
				// The failure is the JSON-RPC error response of this request;
				// the schema has no stop reason for it.
				completion.stopReason = ""
				completion.err = err
			}
		} else if ctx.Err() != nil {
			// Cancelled, and the agent stopped without an error of its own.
			completion.stopReason = StopReasonCancelled
		} else {
			completion.stopReason = loop.StopReason()
		}
		h.sessionsMu.RLock()
		_, stillActive := h.sessions[promptParams.SessionID]
		sDir := h.workspaceDirs[promptParams.SessionID]
		h.sessionsMu.RUnlock()
		if !stillActive {
			debug.Log("acp", "session %s was closed during prompt, skipping save", promptParams.SessionID)
		} else if sDir == "" {
			debug.Log("acp", "session %s has no workspace dir, skipping save", promptParams.SessionID)
		} else if saveErr := session.Save(sDir); saveErr != nil {
			debug.Log("acp", "failed to save session: %v", saveErr)
		}
	})

	return &deferredPrompt{done: done}, nil
}

func (h *Handler) handleSessionCancel(params json.RawMessage) (interface{}, error) {
	var cancelParams SessionCancelParams
	if err := json.Unmarshal(params, &cancelParams); err != nil {
		return nil, fmt.Errorf("invalid session/cancel params: %w", err)
	}

	h.sessionsMu.RLock()
	session, ok := h.sessions[cancelParams.SessionID]
	h.sessionsMu.RUnlock()
	if !ok {
		return nil, unknownSession(cancelParams.SessionID)
	}

	session.DoCancel()
	return struct{}{}, nil
}

func (h *Handler) handleSessionLoad(params json.RawMessage) (interface{}, error) {
	if !h.initialized {
		return nil, notInitialized()
	}

	var loadParams SessionLoadParams
	if err := json.Unmarshal(params, &loadParams); err != nil {
		return nil, invalidParams("invalid session/load params: %v", err)
	}

	h.sessionsMu.RLock()
	_, exists := h.sessions[loadParams.SessionID]
	h.sessionsMu.RUnlock()
	if exists {
		return nil, invalidParams("session %s already active: cannot load", loadParams.SessionID)
	}

	// loadedFrom is the directory the stored session was read from.
	loadedFrom := h.sessionsDir
	session, err := LoadSession(h.sessionsDir, loadParams.SessionID)
	if err != nil {
		session, err = h.loadSessionFromWorkspaces(loadParams.SessionID)
		if err != nil {
			return nil, unknownSession(loadParams.SessionID)
		}
		loadedFrom = session.SaveDir()
	} else {
		sub := filepath.Join(workspaceSessionsDir(h.sessionsDir, session.CWD), loadParams.SessionID+".json")
		if sub != filepath.Join(h.sessionsDir, loadParams.SessionID+".json") {
			if subData, subErr := os.ReadFile(sub); subErr == nil {
				var sd SessionData
				if json.Unmarshal(subData, &sd) == nil && sd.ID == session.ID {
					if s2, lErr := LoadSession(workspaceSessionsDir(h.sessionsDir, session.CWD), loadParams.SessionID); lErr == nil {
						session = s2
						loadedFrom = filepath.Dir(sub)
					}
					_ = os.Remove(filepath.Join(h.sessionsDir, loadParams.SessionID+".json"))
				}
			}
		}
	}

	// The client states where the session now lives (the schema's cwd). A
	// session opened from another directory follows the client: it keeps its
	// history and moves to that directory.
	previousFile := ""
	if loadParams.CWD != "" && loadParams.CWD != session.CWD {
		if err := validateCWD(loadParams.CWD); err != nil {
			return nil, invalidParams("session/load cwd: %v", err)
		}
		previousFile = filepath.Join(loadedFrom, session.ID+".json")
		session.SetCWD(loadParams.CWD)
	}

	sessionDir := workspaceSessionsDir(h.sessionsDir, session.CWD)
	os.MkdirAll(sessionDir, 0o755)
	session.SetSaveDir(sessionDir)
	h.sessionsMu.Lock()
	h.sessions[session.ID] = session
	h.workspaceDirs[session.ID] = sessionDir
	h.sessionsMu.Unlock()

	if previousFile != "" && previousFile != filepath.Join(sessionDir, session.ID+".json") {
		// Move the stored session: write the new copy first, then drop the old.
		if err := session.Save(sessionDir); err != nil {
			debug.Log("acp", "moving session %s to %s: %v", session.ID, sessionDir, err)
		} else {
			_ = os.Remove(previousFile)
		}
	}

	// The session gets its runtime here, before anything may run in it.
	session.setRuntime(h.newSessionRuntime(session))

	if len(loadParams.MCPServers) > 0 {
		if err := h.connectMCPServers(context.Background(), session, loadParams.MCPServers); err != nil {
			debug.Log("acp", "MCP server connection errors: %v", err)
		}
	}

	// History is replayed before the response, so a client that waits for the
	// response and then renders has every chunk in order (#6009).
	h.replaySessionHistory(session)

	return SessionLoadResult{
		Modes:         h.modeStateFor(session),
		ConfigOptions: h.configOptionsFor(session),
	}, nil
}

func (h *Handler) handleSessionSetMode(params json.RawMessage) (interface{}, error) {
	if !h.initialized {
		return nil, notInitialized()
	}

	var modeParams SessionSetModeParams
	if err := json.Unmarshal(params, &modeParams); err != nil {
		return nil, invalidParams("invalid session/set_mode params: %v", err)
	}
	if modeParams.ModeID == "" {
		return nil, invalidParams("session/set_mode requires modeId")
	}

	h.sessionsMu.RLock()
	session, ok := h.sessions[modeParams.SessionID]
	loop := h.agentLoops[modeParams.SessionID]
	h.sessionsMu.RUnlock()
	if !ok {
		return nil, unknownSession(modeParams.SessionID)
	}

	if err := h.applySessionMode(session, loop, modeParams.ModeID); err != nil {
		return nil, err
	}
	h.persistSession(session)
	// Both API generations stay in sync: the mode for clients on the modes
	// field, the configuration state for clients on config options.
	h.notifyModeChanged(session.ID, h.sessionMode(session))
	h.notifyConfigOptions(session)

	return SessionSetModeResult{}, nil
}

// applySessionMode makes mode - a canonical id or a legacy alias - the
// session's mode: stored on the session, and applied to the loop's policy
// when a turn is in flight.
func (h *Handler) applySessionMode(session *Session, loop *AgentLoop, mode string) error {
	if !permission.IsSwitchableModeID(mode) {
		return invalidParams("unknown mode %q; available modes: %s", mode, strings.Join(switchableModeIDs(), ", "))
	}
	canonical := permission.ParsePermissionMode(mode).String()
	session.SetMode(canonical)
	if loop != nil {
		if err := loop.SetMode(canonical); err != nil {
			return err
		}
	}
	debug.Log("acp", "session %s mode changed to %s", session.ID, canonical)
	return nil
}

// notifyModeChanged sends the current_mode_update the ACP spec asks for
// whenever the session's mode changed, whichever side changed it.
func (h *Handler) notifyModeChanged(sessionID, mode string) {
	if err := h.transport.WriteNotificationReliable("session/update", SessionUpdateParams{
		SessionID: sessionID,
		Update:    SessionUpdate{Type: UpdateCurrentMode, CurrentModeID: mode},
	}); err != nil {
		debug.Log("acp", "current_mode_update for session %s failed: %v", sessionID, err)
	}
}

func (h *Handler) getAuthMethods() []AuthMethod {
	secret := true
	optional := false
	return []AuthMethod{
		{
			ID:          "agent",
			Name:        "ggcode Agent Auth",
			Description: "Authenticate through ggcode (GitHub Device Flow)",
		},
		{
			ID:   "api-key",
			Name: "API Key",
			Type: "env_var",
			Vars: []AuthEnvVar{
				{
					Name:     "GGCODE_API_KEY",
					Label:    "API Key",
					Secret:   &secret,
					Optional: &optional,
				},
			},
		},
	}
}

func validateCWD(cwd string) error {
	if cwd == "" || cwd == "/" || !filepath.IsAbs(cwd) {
		return fmt.Errorf("invalid cwd %q: must be an absolute project directory path", cwd)
	}
	info, err := os.Stat(cwd)
	if err != nil {
		return fmt.Errorf("cwd %q does not exist: %w", cwd, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("cwd %q is not a directory", cwd)
	}
	return nil
}

func workspaceSessionsDir(baseDir, cwd string) string {
	if cwd == "" {
		return baseDir
	}
	absCWD := cwd
	h := sha256.Sum256([]byte(absCWD))
	short := fmt.Sprintf("%x", h[:8])
	return filepath.Join(baseDir, short)
}

func (h *Handler) loadSessionFromWorkspaces(sessionID string) (*Session, error) {
	entries, err := os.ReadDir(h.sessionsDir)
	if err != nil {
		return nil, fmt.Errorf("reading sessions directory: %w", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		wsDir := filepath.Join(h.sessionsDir, entry.Name())
		s, err := LoadSession(wsDir, sessionID)
		if err == nil {
			s.SetSaveDir(wsDir)
			return s, nil
		}
	}
	return nil, fmt.Errorf("session %s not found in any workspace", sessionID)
}

func (h *Handler) cleanupEmptySessions() {
	h.sessionsMu.RLock()
	type sessionInfo struct {
		id      string
		saveDir string
	}
	var toCheck []sessionInfo
	for id, s := range h.sessions {
		if !s.HasMessages() {
			toCheck = append(toCheck, sessionInfo{id: id, saveDir: h.workspaceDirs[id]})
		}
	}
	h.sessionsMu.RUnlock()

	for _, si := range toCheck {
		if si.saveDir == "" {
			continue
		}
		path := filepath.Join(si.saveDir, si.id+".json")
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			debug.Log("acp", "failed to remove empty session file %s: %v", path, err)
		}
	}
}

func (h *Handler) handleSessionClose(params json.RawMessage) (interface{}, error) {
	var req CloseSessionRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, invalidParams("parsing session/close params: %v", err)
	}

	h.sessionsMu.RLock()
	session, ok := h.sessions[req.SessionID]
	h.sessionsMu.RUnlock()

	if !ok {
		// Closing a session that does not exist succeeds (ACP "Errors").
		return CloseSessionResponse{}, nil
	}

	session.DoCancel()

	if session.mcpManager != nil {
		if err := session.mcpManager.Close(); err != nil {
			debug.Log("acp", "MCP cleanup error on session close: %v", err)
		}
	}
	// Sub-agents the session spawned are its own: they go with it.
	session.Runtime().Close()

	h.sessionsMu.Lock()
	delete(h.sessions, req.SessionID)
	delete(h.agentLoops, req.SessionID)
	delete(h.workspaceDirs, req.SessionID)
	h.sessionsMu.Unlock()
	h.commandsMu.Lock()
	delete(h.lastCommands, req.SessionID)
	h.commandsMu.Unlock()

	debug.Log("acp", "session %s closed", req.SessionID)
	return CloseSessionResponse{}, nil
}

func (h *Handler) handleSessionList(params json.RawMessage) (interface{}, error) {
	var req ListSessionsRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, invalidParams("parsing session/list params: %v", err)
	}

	var sessions []SessionInfo
	for _, dir := range h.sessionSearchDirs(req.CWD) {
		sessions = append(sessions, readSessionInfos(dir)...)
	}

	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].UpdatedAt > sessions[j].UpdatedAt
	})
	if sessions == nil {
		sessions = []SessionInfo{}
	}
	return ListSessionsResponse{Sessions: sessions}, nil
}

func (h *Handler) sessionSearchDirs(cwd string) []string {
	if cwd != "" {
		return []string{workspaceSessionsDir(h.sessionsDir, cwd)}
	}
	entries, err := os.ReadDir(h.sessionsDir)
	if err != nil {
		return nil
	}
	var dirs []string
	for _, entry := range entries {
		if entry.IsDir() {
			dirs = append(dirs, filepath.Join(h.sessionsDir, entry.Name()))
		}
	}
	return dirs
}

// sessionFileMeta is the head of a stored session as session/list reads it.
// messages is only consulted to title a session that has no title of its own.
type sessionFileMeta struct {
	ID        string    `json:"id"`
	CWD       string    `json:"cwd"`
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	Messages  []Message `json:"messages"`
}

func readSessionInfos(dir string) []SessionInfo {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var infos []SessionInfo
	for _, f := range files {
		if f.IsDir() || filepath.Ext(f.Name()) != ".json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			continue
		}
		var sd sessionFileMeta
		if err := json.Unmarshal(data, &sd); err != nil || sd.ID == "" {
			continue
		}
		title := sd.Title
		if title == "" {
			title = titleFromMessages(sd.Messages)
		}
		infos = append(infos, SessionInfo{
			SessionID: sd.ID,
			Title:     title,
			CWD:       sd.CWD,
			CreatedAt: sd.CreatedAt.Format(time.RFC3339),
			UpdatedAt: sd.UpdatedAt.Format(time.RFC3339),
		})
	}
	return infos
}

func (h *Handler) handleSessionResume(params json.RawMessage) (interface{}, error) {
	var req ResumeSessionRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, invalidParams("parsing session/resume params: %v", err)
	}

	session, err := h.loadSessionFromWorkspaces(req.SessionID)
	if err != nil {
		return nil, unknownSession(req.SessionID)
	}

	h.sessionsMu.RLock()
	_, exists := h.sessions[req.SessionID]
	h.sessionsMu.RUnlock()
	if exists {
		return nil, invalidParams("session %s already active: cannot resume", req.SessionID)
	}

	if req.CWD != "" {
		if err := validateCWD(req.CWD); err != nil {
			return nil, invalidParams("session/resume cwd: %v", err)
		}
		session.SetCWD(req.CWD)
		sessionDir := workspaceSessionsDir(h.sessionsDir, req.CWD)
		os.MkdirAll(sessionDir, 0o755)
		session.SetSaveDir(sessionDir)
	} else if err := validateCWD(session.CWD); err != nil {
		return nil, invalidParams("session has invalid stored cwd: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	session.SetCancel(cancel)

	// The session gets its runtime first: the servers the client sent are
	// connected into its own tool scope.
	session.setRuntime(h.newSessionRuntime(session))
	if len(req.MCPServers) > 0 {
		if err := h.connectMCPServers(ctx, session, req.MCPServers); err != nil {
			debug.Log("acp", "MCP server connection errors: %v", err)
		}
	}

	h.sessionsMu.Lock()
	h.sessions[req.SessionID] = session
	h.workspaceDirs[req.SessionID] = session.SaveDir()
	h.sessionsMu.Unlock()

	debug.Log("acp", "session %s resumed", req.SessionID)
	return ResumeSessionResponse{
		Modes:         h.modeStateFor(session),
		ConfigOptions: h.configOptionsFor(session),
	}, nil
}

func (h *Handler) handleSetConfigOption(params json.RawMessage) (interface{}, error) {
	if !h.initialized {
		return nil, notInitialized()
	}

	var req SetSessionConfigOptionRequest
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, invalidParams("parsing session/set_config_option params: %v", err)
	}

	h.sessionsMu.RLock()
	session, ok := h.sessions[req.SessionID]
	loop := h.agentLoops[req.SessionID]
	h.sessionsMu.RUnlock()
	if !ok {
		return nil, unknownSession(req.SessionID)
	}

	// An unknown option or value is a client bug and must not pass silently.
	switch req.ConfigID {
	case sessionConfigMode:
		if err := h.applySessionMode(session, loop, string(req.Value)); err != nil {
			return nil, invalidParams("config option %q: %v", req.ConfigID, err)
		}
		h.notifyModeChanged(session.ID, h.sessionMode(session))
	case sessionConfigModel:
		if err := h.applySessionModel(session, loop, string(req.Value)); err != nil {
			return nil, invalidParams("config option %q: %v", req.ConfigID, err)
		}
	case sessionConfigThoughtLevel:
		// The level is only the session's to set where it was offered.
		if _, offered := h.thoughtLevelOption(session); !offered {
			return nil, invalidParams("config option %q is not available: the session's model takes no thought level", req.ConfigID)
		}
		if err := h.applyThoughtLevel(session, loop, string(req.Value)); err != nil {
			return nil, invalidParams("config option %q: %v", req.ConfigID, err)
		}
	default:
		return nil, invalidParams("unknown config option %q", req.ConfigID)
	}
	h.persistSession(session)

	return SetSessionConfigOptionResponse{
		ConfigOptions: h.configOptionsFor(session),
	}, nil
}

// The session's configuration options, most important first.
const (
	sessionConfigMode         = "mode"
	sessionConfigModel        = "model"
	sessionConfigThoughtLevel = "thought_level"
)

// availableSessionModes is the mode picker every session gets: the modes a
// user can switch between, taken from the application's own list.
func availableSessionModes() []SessionMode {
	modes := permission.SwitchableModes()
	out := make([]SessionMode, 0, len(modes))
	for _, m := range modes {
		out = append(out, SessionMode{ID: m.ID, Name: m.Name, Description: m.Description})
	}
	return out
}

// defaultSessionMode is the mode a session starts in when none was chosen for
// it: the configured default, as in the interactive app.
func (h *Handler) defaultSessionMode() string {
	return agentruntime.InteractivePermissionMode(h.cfg, false).String()
}

// sessionMode is the session's effective mode in canonical-id form: the one
// chosen for it, else the default.
func (h *Handler) sessionMode(session *Session) string {
	if mode := session.Mode(); mode != "" {
		return mode
	}
	return h.defaultSessionMode()
}

// modeStateFor is the `modes` object of the session setup responses.
func (h *Handler) modeStateFor(session *Session) *SessionModeState {
	return &SessionModeState{
		CurrentModeID:  h.sessionMode(session),
		AvailableModes: availableSessionModes(),
	}
}

// configOptionsFor is the session's configuration state, most important
// first: the mode selector, the model selector, and the thought level where
// the model has one. session/set_config_option answers with the same shape.
func (h *Handler) configOptionsFor(session *Session) []SessionConfigOption {
	options := []SessionConfigOption{h.modeOption(session)}
	if option, ok := h.modelOption(session); ok {
		options = append(options, option)
	}
	if option, ok := h.thoughtLevelOption(session); ok {
		options = append(options, option)
	}
	return options
}

// modeOption is the mode selector: the modes a user can switch between.
func (h *Handler) modeOption(session *Session) SessionConfigOption {
	modes := availableSessionModes()
	options := make(SessionConfigSelectOptions, 0, len(modes))
	for _, m := range modes {
		options = append(options, SessionConfigSelectOption{
			Value:       m.ID,
			Name:        m.Name,
			Description: m.Description,
		})
	}
	return SessionConfigOption{
		Type:         "select",
		ID:           sessionConfigMode,
		Name:         "Mode",
		Description:  "Permission mode for the session",
		Category:     ConfigCategoryMode,
		CurrentValue: h.sessionMode(session),
		Options:      options,
	}
}

// supportsImages reports whether the configured model takes image input, so
// clients know whether to offer attachments.
func (h *Handler) supportsImages() bool {
	if h.cfg == nil {
		return false
	}
	resolved, err := h.cfg.ResolveActiveEndpoint()
	if err != nil {
		return false
	}
	return resolved.SupportsVision
}

func (h *Handler) connectMCPServers(ctx context.Context, session *Session, servers []MCPServer) error {
	if len(servers) == 0 {
		return nil
	}
	if session.mcpManager != nil {
		if err := session.mcpManager.Close(); err != nil {
			debug.Log("acp", "MCP close on manager replacement: %v", err)
		}
	}
	mgr := NewMCPManager(h.sessionRegistry(session))
	if err := mgr.ConnectServers(ctx, servers); err != nil {
		debug.Log("acp", "MCP server connection errors: %v", err)
	}
	session.mcpManager = mgr
	return nil
}
