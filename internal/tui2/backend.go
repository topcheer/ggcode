package tui2

import (
	"context"
	"fmt"
	"time"

	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
)

// ModelOption is one selectable vendor/endpoint/model combination for the
// model picker.
type ModelOption struct {
	Vendor       string
	Endpoint     string
	Model        string
	VendorName   string
	EndpointName string
	KeyStatus    string
	KeyMissing   bool
	// LoginBased marks a vendor that takes a login instead of an API key
	// (DevEco Code): the picker offers the login (enter) and the logout
	// (ctrl+x) for it.
	LoginBased bool
	// LoginNeeded marks such a vendor while nobody is logged in: choosing the
	// model starts the login (OnVendorLogin) and applies the switch once the
	// session lands.
	LoginNeeded bool
}

// VendorLoginFunc logs the shell into a vendor that takes a login instead of
// an API key (DevEco Code): the host runs the browser login, tells onOpen the
// page URL (and why the browser did not open, when it did not) and returns
// the account once the session is stored.
type VendorLoginFunc func(vendor string, onOpen func(url string, openErr error)) (who string, err error)

// VendorLogoutFunc drops ggcode's own login of such a vendor and reports
// whether a login of it still works (the DevEco Code CLI's, when present).
type VendorLogoutFunc func(vendor string) (stillLoggedIn bool, err error)

// SessionSummary is one entry in the session sidebar.
type SessionSummary struct {
	ID        string
	Title     string
	Detail    string
	Preview   string
	Project   string
	Pinned    bool
	Tags      []string
	UpdatedAt time.Time
	// Lock state populated by the host when another instance owns this
	// session's lock. The active session held by this shell is never marked
	// locked.
	Locked              bool
	LockHolderPID       int
	LockHolderSuspended bool
}

// SessionLockError reports that a session cannot be opened because another
// ggcode instance holds its lock. PID is 0 when the holder could not be
// determined; Suspended marks a Ctrl-Z'd holder so the UI can suggest fg or
// kill -CONT.
type SessionLockError struct {
	PID       int
	Suspended bool
}

func (e *SessionLockError) Error() string {
	if e == nil || e.PID <= 0 {
		return "session is locked by another instance"
	}
	if e.Suspended {
		return fmt.Sprintf("session is locked by a suspended instance (PID %d)", e.PID)
	}
	return fmt.Sprintf("session is locked by another instance (PID %d)", e.PID)
}

// BranchResult is returned by OnSessionBranch after creating a fork/rewind
// session so the shell can switch its transcript immediately.
type BranchResult struct {
	Summary  SessionSummary
	Messages []Message
}

// BranchInfo is one related session (parent, sibling or child) shown by
// /branches.
type BranchInfo struct {
	ID       string
	Title    string
	Detail   string
	Current  bool
	Relation string
}

// UsageInfo is one vendor quota/balance entry shown by /usage.
type UsageInfo struct {
	Vendor  string
	Balance string
	Windows []UsageWindowInfo
	Source  string
	Error   string
	// Stale marks an entry whose latest probe failed but which still carries the
	// last successful Balance / Windows: the sidebar keeps showing them (with
	// this flag and the Error) until a probe succeeds again instead of
	// replacing the numbers with "probe failed".
	Stale bool
}

// UsageWindowInfo describes one quota window (for example a 5h or weekly cap).
type UsageWindowInfo struct {
	Label       string
	UsedPercent float64
	ResetsAt    string
}

// SettingInfo is one safe key/value entry shown in the /config panel.
// Secrets must never be included by providers.
type SettingInfo struct {
	Group string
	Key   string
	Value string
}

// ConnectInfo is one row of the /connect page: an endpoint of a vendor. It never carries a key value.
type ConnectInfo struct {
	Vendor, VendorName, Endpoint, EndpointName string
	Protocol, BaseURL, AuthType                string
	KeyStatus                                  string // "key ready" | "vendor key" | "key missing" | "oauth" | "connected" | "logged in" | "not logged in" (translated by the shell)
	KeyEnvVar                                  string // environment variable NAME the key comes from, "" when none
	Models                                     []string
	ContextWindow, MaxTokens                   int
	Active                                     bool // current vendor/endpoint selection
	SupportsDiscovery                          bool
	Deletable                                  bool // false for built-in / login-based vendors
	// Login names the vendor login the row offers through OnConnectLogin ("" when
	// the row takes a key or has no login of its own): "copilot" (the GitHub
	// Copilot device flow) or "claude" (the Claude OAuth login), tui2-retirement
	// S5#40 / S5#41. LoginAskURL says the login starts with an enterprise URL
	// prompt (the Copilot "enterprise" endpoint) and LoginURL is the URL a
	// stored login was made with. LoggedIn reports a stored token, so the row
	// offers the logout too. Never a token value.
	Login       string
	LoginAskURL bool
	LoginURL    string
	LoggedIn    bool
}

// ConnectLoginPrompt is what the host shows the user while a vendor login
// waits for them: the page to open (URL, "" until the flow has one), the
// device-flow code to enter there (UserCode, "" for a plain browser login) and
// the browser error when the host tried to open the page and could not (the
// page then shows the URL as the way in).
type ConnectLoginPrompt struct {
	URL      string
	UserCode string
	OpenErr  error
}

// ConnectLoginFunc runs one vendor login of the /connect page (S5#40 /
// S5#41: GitHub Copilot's device flow with an optional enterprise URL, the
// Claude OAuth login). It is BLOCKING: the page calls it from a goroutine with
// a ctx it cancels when the user backs out (esc), reports the code / URL back
// through show while it waits, and a nil error means the token is stored where
// the host resolves it. who is the account that signed in ("" when the login
// does not say).
type ConnectLoginFunc func(ctx context.Context, vendor, endpoint, enterpriseURL string, show func(ConnectLoginPrompt)) (who string, err error)

// ConnectConfigInfo is one save from the /connect forms.
type ConnectConfigInfo struct {
	Mode                                       string // "vendor" (new vendor + its first endpoint) | "endpoint" (new endpoint) | "key" | "url" | "limits" | "models"
	Vendor, VendorName, Endpoint, EndpointName string
	Protocol, BaseURL                          string
	APIKey                                     string `json:"-"` // "" = keep the current key (unless ClearKey); never serialized - it is the typed secret
	ClearKey                                   bool   // remove the key (endpoint scope, or vendor scope when VendorScoped)
	VendorScoped                               bool   // Mode "key": edit the vendor-level key
	Models                                     []string
	ContextWindow, MaxTokens                   int
}

// PCInfo is the /pc page's view of the PrivateClaw relay adapter and its
// sessions (A9, S4#16 F8). It never carries a session key or an invite
// payload: the invite URI (which embeds the key) exists only in PCResult and
// is shown only inside the QR dialog. Status is the adapter state the host
// reads from the IM snapshot ("not running" | "idle" | "connecting" |
// "connected" | "error" | "disconnected"; translated by the shell) and Relay
// is the relay host shown once in the list title.
type PCInfo struct {
	Adapter   string
	Relay     string
	Status    string
	LastError string // redacted by the host; shown next to Status "error"
	Sessions  []PCSessionRow
}

// PCSessionRow is one relay session as the list shows it.
type PCSessionRow struct {
	SessionID        string
	Label            string
	State            string // "awaiting_hello" | "active" (translated by the shell)
	GroupMode        bool
	ParticipantCount int
	ExpiresAt        time.Time
	Expired          bool
	Bound            bool // bound to this workspace
}

// PCRequest is one /pc operation: Op is "create" | "renew" | "close" | "bind" |
// "unbind"; SessionID names the row (create has none); Label and Group are the
// create form's fields.
type PCRequest struct {
	Op        string
	SessionID string
	Label     string
	Group     bool
}

// PCResult is the outcome of a /pc operation handed back to the UI goroutine.
// InviteURI is a credential (it embeds the session key): it is only ever
// passed to the QR dialog, never to a row, a toast, the status line or a log.
type PCResult struct {
	SessionID string
	InviteURI string `json:"-"`
}

// SessionSearchHit is one cross-session content match shown by /search.
type SessionSearchHit struct {
	SessionID string
	Title     string
	Role      string
	Snippet   string
	Timestamp string
}

// SessionInfo is the read-only metadata rendered in the header, status bar,
// and context/usage meter.
type SessionInfo struct {
	Vendor            string
	Endpoint          string
	Model             string
	Mode              string
	WorkingDir        string
	SessionID         string
	ContextUsed       int
	ContextWindow     int
	InputTokens       int
	OutputTokens      int
	CacheReadTokens   int
	CacheWriteTokens  int
	PromptTokensTotal int
	ReasoningEffort   string
}

// TurnRequest carries the per-turn callbacks the shell hands to a backend.
type TurnRequest struct {
	OnEvent    func(provider.StreamEvent)
	OnApproval func(ctx context.Context, toolName, input string) permission.Decision
	// OnInterrupt is drained by the agent at each LLM iteration boundary
	// (and at mid-tool checkpoints) so queued follow-ups are injected into the
	// running conversation instead of waiting for the entire run to finish.
	OnInterrupt func() []provider.ContentBlock
	// Content, when non-empty, is the full user message (text plus image
	// blocks). It is used for image attachments; ordinary text turns leave it
	// nil and send only the prompt string.
	Content []provider.ContentBlock
	// Origin marks whose words the turn is: humanTurnOrigin (agent.OriginHuman)
	// for the user's own typing (composer, queued follow-ups, slash prompts);
	// empty for machine-written turns such as the idle digests. Human turns are
	// exempt from the session store's duplicate-prompt collapse on reload
	// (session.dedupeUserMsgs) and may record session rules from the user's
	// words; the legacy TUI passes OriginHuman on the same paths
	// (internal/tui/submit.go).
	Origin string
}

// ApprovalBridge mirrors local tool-approval state to remote surfaces (IM and
// the mobile share tunnel). The shell owns the local modal; the bridge only
// transports request/result events so the two surfaces can answer the same
// pending approval first-wins.
type ApprovalBridge interface {
	ApprovalRequested(id, toolName, input string)
	ApprovalResolved(id, toolName, decision string)
}

// AgentContextEventKind identifies one row of an agent's ordered event stream.
type AgentContextEventKind uint8

const (
	AgentContextText AgentContextEventKind = iota
	AgentContextReasoning
	AgentContextToolCall
	AgentContextToolResult
	AgentContextError
)

// AgentContextEvent is one ordered event from a sub-agent or teammate's
// in-memory ring: the same material the subagent_context tool renders for the
// model. ToolCall carries Name+Args, ToolResult carries Name+Result+IsError.
type AgentContextEvent struct {
	Kind       AgentContextEventKind
	Text       string
	ToolName   string
	ToolID     string
	ToolArgs   string
	ToolResult string
	IsError    bool
}

// AgentContextSnapshot is the full-screen agent view's data: identity/header
// fields plus the ordered events. Events may be empty for a live agent whose
// runtime only streams text; the view then falls back to AgentState.
type AgentContextSnapshot struct {
	AgentID     string
	Name        string
	Kind        string
	Status      string
	Model       string
	CurrentTool string
	Result      string
	Events      []AgentContextEvent
	// EventsDropped counts older ring entries that were evicted.
	EventsDropped int
}

// Backend is the narrow seam between the opentui shell and the agent layer.
// Production uses AgentBackend; tests use a fake implementing the same calls.
type Backend interface {
	Info() SessionInfo
	RunTurn(ctx context.Context, prompt string, req TurnRequest) error
	AllowToolAlways(toolName, input string) string
	// AgentContext returns a worker's ordered event stream (text, reasoning,
	// tool calls, tool results) for the full-screen agent view. It returns an
	// error when the worker is unknown or the runtime exposes no event ring.
	AgentContext(ctx context.Context, agentID string) (*AgentContextSnapshot, error)
}

// RefusalInhibitor is implemented by backends whose agent can suppress the
// next refusal-rule write for built-in, agent-authored prompts (cron, /init).
type RefusalInhibitor interface {
	InhibitNextRefusalRuleWrite()
}

// TurnSummaryProvider is implemented by backends that can summarize the run
// that just finished. The shell appends the metrics digest and changed-file
// summary to the transcript after a successful run, matching the legacy TUI.
type TurnSummaryProvider interface {
	TurnMetricsDigest(lang string) string
	RunChangeSummary() string
}

// ModeController is implemented by backends that can cycle the live
// permission mode (Shift+Tab / palette command).
type ModeController interface {
	CyclePermissionMode() (string, error)
}

// ReasoningEffortController is implemented by backends that can cycle the
// live model reasoning effort (Ctrl+G / palette command).
type ReasoningEffortController interface {
	CycleReasoningEffort() (string, bool)
}

// PermissionModeSetter is implemented by backends that accept an explicit
// permission mode (for example /mode bypass).
type PermissionModeSetter interface {
	SetPermissionMode(mode string) (string, error)
}

// ReasoningEffortSetter is implemented by backends that accept an explicit
// reasoning effort (for example /effort high).
type ReasoningEffortSetter interface {
	SetReasoningEffort(effort string) (string, bool)
}

// ContextCompactor is implemented by backends that can summarize older
// messages to free context space (/compact).
type ContextCompactor interface {
	CompactContext(ctx context.Context) (before, after int, err error)
}

// MCPInfo describes one configured MCP server for the /mcp panel.
type MCPInfo struct {
	Name          string
	Transport     string
	Status        string
	Error         string
	ToolNames     []string
	PromptNames   []string
	ResourceNames []string
	Connected     bool
	Pending       bool
	Disabled      bool
	Migrated      bool
	OAuthRequired bool
}

// SettingsInput is the safe, editable subset of the user configuration.
type SettingsInput struct {
	Theme            string
	Language         string
	DefaultMode      string
	MaxIterations    int
	SubagentsTimeout string
}

// MCPServerConfigInfo is the editable configuration of one MCP server.
type MCPServerConfigInfo struct {
	Name    string
	Type    string
	Command string
	URL     string
	Args    []string
	Env     map[string]string
	Headers map[string]string
}

// MCPOAuthPrompt is what the host shows the user while a login waits for
// them: the verification URL, the device user code ("" for the browser
// auth-code flow), and non-fatal notes (dynamic client registration health).
type MCPOAuthPrompt struct {
	VerifyURL, UserCode string
	OpenErr             error  // the host could not open the browser itself (nil = not tried / ok)
	Note                string // trUI'd by the shell when it is one of the known notes
	// ExpiresIn is how long the device code stays valid, counted from the
	// moment the prompt arrives (0 = the host did not say); the panel shows
	// the remaining time while it waits.
	ExpiresIn time.Duration
}

// MCPOAuthHealth is the panel's view of a server's stored token - never the token.
type MCPOAuthHealth struct {
	Authorized, Expired bool
	ExpiresAt           time.Time
	HasRefresh          bool
}

// IMAdapterConfigInfo is the editable configuration of one IM adapter.
// Extra carries the platform fields plus every unknown extra key; Env carries
// the adapter's env block (S4#21). The form never echoes a secret-looking
// value: a blank secret input means "keep the current one", and EnvRemoved
// lists env keys whose rows were deleted so the save can drop them.
type IMAdapterConfigInfo struct {
	Name       string
	Platform   string
	Enabled    bool
	Workspace  string
	OutputMode string // per-adapter output_mode override ("" = inherit)
	Extra      map[string]string
	Env        map[string]string
	EnvRemoved []string
}

// IMAdapterInfo describes one IM adapter for the /im panel.
type IMAdapterInfo struct {
	Name      string
	Platform  string
	Workspace string
	Status    string
	Error     string
	ChannelID string
	Enabled   bool
	Healthy   bool
	Bound     bool
	Muted     bool
	Disabled  bool

	// OutputMode is the adapter's own output_mode override from the config
	// ("" = inherit the global im.output_mode); the panel shows and cycles it
	// with O (tui2-retirement S4#18).
	OutputMode string

	// OwnerSession is the session that last claimed the binding (its binding
	// store LastSessionID); OwnerActive reports whether a live ggcode process
	// still serves it (the session lock is held, or an instance is registered
	// in the bound workspace when no session was recorded). Only meaningful for
	// adapters bound outside the active workspace.
	OwnerSession string
	OwnerActive  bool
}

// IMPairingInfo describes an inbound IM pairing challenge. The 4-digit Code is
// rendered in the TUI while the user enters it in the IM channel; binding
// completes automatically once the matching code arrives.
type IMPairingInfo struct {
	Kind            string
	Adapter         string
	Platform        string
	ChannelID       string
	Code            string
	ExistingChannel string
	RequestedAt     time.Time
}

// SkillInfo is one reusable skill shown in the /skills browser.
type SkillInfo struct {
	Name         string
	Description  string
	Source       string
	Path         string
	WhenToUse    string
	ArgumentHint string
}

// ToolInfo is one registered tool shown in the /tools browser.
type ToolInfo struct {
	Name        string
	Description string
}

// KeyedInstructionInfo is one session keyed instruction for /instructions.
type KeyedInstructionInfo struct {
	Key   string
	Value string
	Actor string
}

// ContextDocs is the instruction/memory context rendered by /instructions.
type ContextDocs struct {
	WorkingDir         string
	SystemPrompt       string
	ProjectMemoryFiles []string
	KeyedInstructions  []KeyedInstructionInfo
}

// ToolAllower is implemented by backends that can record an always-allow
// rule on the live permission policy. It returns the rule that was recorded
// (a command prefix pattern for shell commands, otherwise the tool name).
type ToolAllower interface {
	AllowToolAlways(toolName, input string) string
}

// ApprovalFloor is implemented by backends whose permission policy keeps a
// dangerous floor (extremely dangerous commands, exfiltration). The shell's
// "allow for this session" memory must not skip the dialog for such calls -
// the learned-approval path already refuses them (PermissionPolicy.
// BlocksAutoApprove) and the dialog hides the session-wide action for them.
type ApprovalFloor interface {
	BlocksAlwaysApprove(toolName, input string) bool
}

// SkillCatalog is implemented by backends that can enumerate skills.
type SkillCatalog interface {
	Skills() []SkillInfo
}

// ToolCatalog is implemented by backends that can enumerate registered tools.
type ToolCatalog interface {
	Tools() []ToolInfo
}

// ContextCatalog is implemented by backends that can expose instructions and
// memory context (/instructions).
type ContextCatalog interface {
	ContextDocs() ContextDocs
}

// PluginInfo is one loaded plugin rendered by the /plugins panel.
type PluginInfo struct {
	Name    string
	Success bool
	Tools   []string
	Error   string
}

// HookInfo is one configured hook rendered by the /hooks panel.
type HookInfo struct {
	Event        string
	Match        string
	MatchMode    string
	Type         string
	Command      string
	URL          string
	Method       string
	Timeout      string
	InjectOutput bool
	// Disabled mirrors hooks.Hook.Disabled: the hook stays configured and
	// hooks.Dispatch skips it (/hooks disable).
	Disabled bool
}

// AutopilotGoalController is implemented by backends that can set the
// strategist-visible autopilot goal (/goal <text>).
type AutopilotGoalController interface {
	SetAutopilotGoal(goal string)
	AutopilotGoal() string
	ClearAutopilotGoal()
}

// HookCatalog is implemented by backends that can enumerate configured hooks.
type HookCatalog interface {
	HookInfos() []HookInfo
}

// CronInfo is one scheduled job rendered by the /cron panel.
type CronInfo struct {
	ID           string
	CronExpr     string
	Prompt       string
	Recurring    bool
	QueueIfBusy  bool
	Paused       bool
	NextFire     time.Time
	LastFire     time.Time
	FireCount    int
	MissedCount  int
	PausedReason string
}

// TaskInfo is one task-board entry rendered by the /tasks panel.
type TaskInfo struct {
	ID          string
	Subject     string
	Description string
	ActiveForm  string
	Status      string
	Owner       string
	BlockedBy   []string
}

// CheckpointInfo describes one file checkpoint for the /checkpoints panel.
type CheckpointInfo struct {
	ID        string
	Path      string
	ToolCall  string
	RunID     string
	Timestamp time.Time
	Existed   bool
	Intent    string
}

// CheckpointController is implemented by backends that expose file
// checkpoints (undo / revert / redo).
type CheckpointController interface {
	Checkpoints() []CheckpointInfo
	UndoLastCheckpoint() (string, error)
	UndoCheckpointRun() ([]string, error)
	RevertCheckpoint(id string) ([]string, error)
	RedoCheckpoint() (string, error)
}
