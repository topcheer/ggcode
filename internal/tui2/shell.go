// Package tui2 is the opentui-backed ggcode shell. It renders the transcript,
// composer, session sidebar, command palette, permission dialogs, and
// context/usage meters directly on go-opentui while the existing agent,
// session, and permission layer stays behind the Backend interface.
package tui2

import (
	"context"
	"errors"
	"fmt"
	"github.com/topcheer/ggcode/internal/uilang"
	"math"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/filemention"
	ggimage "github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/safego"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/imageproto"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// Message is one transcript row rendered by the shell.
type Message struct {
	Role string
	Text string
	// Origin is the stored source of a user message (provider.Message.Origin:
	// "human" for the user's own words, "" for unknown or machine-written).
	// It feeds Entry.Origin for the presentation split only.
	Origin string
	// Tool-row fields (Role == "tool") preserve historical tool calls and
	// results when a session transcript is reloaded.
	ToolID     string
	ToolName   string
	ToolArgs   string
	ToolResult string
	ToolError  bool
}

// UpdateReview is the confirmation payload shown before applying an update.
type UpdateReview struct {
	CurrentVersion string
	LatestVersion  string
	HasUpdate      bool
	Notes          string
}

// ShareInvite is the mobile-share invitation surfaced by the shell. The QR
// text is rendered in a modal QR dialog so it stays scannable without filling
// the transcript.
type ShareInvite struct {
	URL       string
	QRCode    string
	QRCodePNG []byte
}

// ETunnelInvite is the public WebUI tunnel invitation surfaced by /et.
type ETunnelInvite struct {
	URL     string
	QRCode  string
	Started bool
	Plan    string
}

// ETunnelStatus is the read-only /et status snapshot.
type ETunnelStatus struct {
	Active      bool   `json:"active"`
	URL         string `json:"url"`
	Plan        string `json:"plan"`
	Subdomain   string `json:"subdomain"`
	TokenMasked string `json:"-"`
	LocalURL    string `json:"localUrl"`
}

// ETunnelLoginResult reports the outcome of the browser authorization flow.
type ETunnelLoginResult struct {
	Plan       string
	Subdomains []string
	Err        error
}

// Options configures the opentui shell. App is optional for tests; when nil the
// shell creates its own opentui app.
type Options struct {
	App         *opentui.App
	Title       string
	SessionName string
	// SeatName labels the shell's turn goroutine (seat=<name>) in the
	// goroutine profile, so an outside reader can count a seat's goroutines
	// (observe). Empty for a shell that is not a named seat.
	SeatName        string
	Model           string
	Vendor          string
	Backend         Backend
	Messages        []Message
	Sessions        []SessionSummary
	ActiveSessionID string
	OnSubmit        func(string)
	// FrameHost mounts the shell's chrome under this node instead of the app
	// root, so several shells (one per agent) and other screens can share one
	// App and be shown one at a time (see Screens). The node must be unparented.
	FrameHost *core.Node
	// NoFocus skips focusing the composer at construction (shells built while
	// another screen is shown).
	NoFocus bool
	// BackLabel / OnBack add a leading status-bar button ("← Room") that returns
	// to the fleet screen the shell was opened from.
	BackLabel string
	OnBack    func()
	// OnCommand lets the host handle slash commands the shell does not know
	// (/agent, /all, /continue of the fleet). Returning true marks the command
	// handled; the shell never sends it to the model.
	OnCommand func(text string) bool
	// OnRoomToggle shows the Room or the last panel (Alt+R); nil keeps Alt+R
	// unbound (a shell that runs alone). It returns true when handled.
	OnRoomToggle func() bool
	// OnBoard opens the fleet Board (Alt+B); nil, or returning false, keeps
	// Alt+B on its normal action (bookmark the latest response).
	OnBoard func() bool
	// OnApprovalQueue reports how many approval requests of this shell are
	// open or queued (the fleet shows them as badges on hidden panels).
	OnApprovalQueue func(pending int)
	// IsForeground reports whether this shell is the screen the human looks
	// at. A shell that is not foreground keeps approval requests queued (the
	// fleet shows a badge) and opens them when it comes back
	// (ResumeApprovals). nil means always foreground.
	IsForeground func() bool
	// IsVisible reports whether this shell is the screen on display (its
	// frame is the current one). The keymap is application-wide and every
	// shell binds the same chords, so a hidden panel's actions must not fire:
	// Shift+Tab once flipped a hidden agent's permission mode. nil means
	// always visible (a shell that runs alone). App-level chords (quit, paste,
	// copy, the Room toggle) stay live on every shell.
	IsVisible func() bool
	// AgentLabel names the agent in dialog titles ("Permission required · x").
	AgentLabel string
	// OnSessionSelect activates a session after the shell switched its sidebar
	// selection. A non-nil error rolls the selection back to the previous
	// session (the caller is expected to keep serving it).
	OnSessionSelect func(string) error
	// BeforeSessionSelect optionally acquires/checks a session lock before the
	// shell mutates active state. Returning a *SessionLockError blocks the
	// switch with an actionable warning.
	BeforeSessionSelect func(string) error
	OnNewSession        func()
	OnSessionRename     func(id, title string) error
	OnSessionDelete     func(id string) error
	OnSessionPin        func(id string, pinned bool) error
	SessionSearch       func(query string, limit int) []SessionSearchHit
	OnSessionTags       func(id string, add, remove []string) ([]string, error)
	OnSessionBranch     func(dropRounds int, rewind bool) (BranchResult, error)
	OnSessionBranches   func() []BranchInfo
	// OnSessionBranchLoaded runs on the UI goroutine after a /branch has
	// replaced the transcript with the branched session's messages - the
	// moment a share rebind may snapshot the tail as that session's History.
	OnSessionBranchLoaded func()
	ConfigProvider        func() []SettingInfo
	StatsProvider         func() string
	UsageProvider         func() []UsageInfo
	// UsageResolver, when set, is called on the UI thread right before a probe
	// spawns and returns the provider for that probe. The host resolves the
	// config/session selection here (both are UI-thread state) instead of on
	// the probe goroutine; UsageProvider is the fallback for hosts without one.
	UsageResolver func() func() []UsageInfo
	// UsageRetry makes the next UsageProvider call re-probe instead of
	// returning a cached failure (called when the usage panel opens or the
	// user refreshes it).
	UsageRetry    func()
	GoalProvider  func() string
	OnDiagnostic  func(kind, arg string) (string, error)
	OnInitProject func() (string, error)
	// CustomCommands exposes .ggcode/commands/*.md as /name (dispatch and
	// completion); nil keeps "Unknown command" for them.
	CustomCommands   CustomCommandCatalog
	OnExportTrace    func(id string, otel bool) (string, error)
	OnBugReport      func() string
	OnCommitPrompt   func(amend bool, custom string) (string, error)
	OnLanChatReport  func() string
	LANChat          LANChatSink
	OnGuidance       func(arg string) string
	OnForecast       func(arg string) string
	OnLanguageChange func(lang string) error
	OnStyleChange    func(style string) error
	OnNickChange     func(input string) (string, error)
	OnReviewPrompt   func() (string, error)
	OnReflect        func() (string, error)
	OnNotifyChange   func(arg string) (string, error)
	// OnInboxAdded / OnInboxResolved observe the unified inbox (U2): the
	// first fires when a producer lands a pending item, the second when the
	// producer resolves it (or the user views a result/report item). Both run
	// on the UI thread; the notification wiring subscribes here so every kind
	// notifies exactly once from one event source.
	OnInboxAdded    func(InboxItem)
	OnInboxResolved func(InboxItem)
	// InboxAwayAfter overrides how long without a local keypress makes the
	// user "away" for the cron_result rule (zero = the 5-minute default).
	InboxAwayAfter      time.Duration
	OnTmuxCommand       func(arg string) (string, error)
	OnImpersonateReport func() string
	OnStreamReport      func() string
	OnStreamAction      func(action string) error
	OnboardingRequired  bool
	// OpenSessionsOnStart opens the session picker as soon as the shell starts
	// (used by --resume-picker on the default opentui frontend).
	OpenSessionsOnStart  bool
	Language             string
	ImageProtocol        imageproto.Protocol
	ImageTmuxPassthrough bool
	// ImageKittyPlace is set when the terminal implements Kitty's
	// display-again / delete-by-id actions (see imageproto.Plan.KittyPlace).
	ImageKittyPlace bool

	// sticky is injected by tests to drive the persistent native-image lock
	// wrapper with a simulated screen. Production creates it when needed.
	sticky *stickyImageScreen
	// DraftsDir enables per-session unsent composer drafts. Empty disables
	// persistence; production passes DefaultDraftsDir().
	DraftsDir     string
	OnThemeSelect func(name string) error
	ThemeName     string
	Keybindings   map[string]string
	// ClipboardImageProvider overrides clipboard image discovery in tests.
	ClipboardImageProvider func() ([]ggimage.Image, error)
	WorkspaceProvider      func() []WorkspaceInfo
	ActiveWorkspace        string
	OnWorkspaceSelect      func(path string) error
	ProfileProvider        func() []ProfileInfo
	ActiveProfile          string
	OnProfileSelect        func(path string) error
	OnModelSwitch          func(vendor, endpoint, model string) error
	OnVendorLogin          VendorLoginFunc // vendors that take a login instead of a key (DevEco Code)
	OnVendorLogout         VendorLogoutFunc
	ModelOptions           []ModelOption
	// /connect page (U5 F3): the shell reads vendor/endpoint rows only through
	// ConnectProvider and never renders a key value - ConnectInfo carries status
	// strings and the env var NAME, never the key. OnConnectSave receives the
	// typed key from the masked form input; OnConnectDelete removes a vendor
	// ("vendor") or endpoint ("endpoint"). Model discovery is split so the
	// host's config (which has no lock) is only ever touched on the UI
	// goroutine (#6222 review): OnConnectDiscover runs on the UI goroutine,
	// resolves vendor/endpoint and returns the network listing to run off the
	// UI thread; OnConnectDiscovered receives the listed model IDs on the UI
	// goroutine and persists them.
	ConnectProvider     func() []ConnectInfo
	OnConnectSave       func(ConnectConfigInfo) error
	OnConnectDelete     func(kind, vendor, endpoint string) error // kind "vendor" | "endpoint"
	OnConnectDiscover   func(vendor, endpoint string) (list func() ([]string, error), err error)
	OnConnectDiscovered func(vendor, endpoint string, models []string) error
	// Vendor logins of the page (tui2-retirement S5#40 / S5#41): OnConnectLogin
	// is BLOCKING like OnMCPOAuthLogin - the page runs it from a goroutine with
	// a ctx it cancels on esc, and the host reports the device code / URL
	// through the prompt callback while it waits; a nil error means the token
	// is stored where the host resolves it. OnConnectLogout drops that token
	// (synchronous).
	OnConnectLogin  ConnectLoginFunc
	OnConnectLogout func(vendor, endpoint string) error
	// /pc page (A9, S4#16 F8): PCProvider runs on the UI goroutine and reads
	// memory only (the IM snapshot + the adapter's session list); PCInfo carries
	// no session key and no invite payload. OnPCInvite resolves a session's
	// invite URI on the UI goroutine (memory only: GetInviteURI) - the URI is a
	// credential and goes straight into the QR dialog. OnPCAction prepares an
	// operation on the UI goroutine (resolves the adapter / session, validates)
	// and returns the blocking half - relay dial / request / binding-store
	// write - to run off the UI thread, like OnConnectDiscover. OnPCDone runs on
	// the UI goroutine with the result, on success AND on error (the host
	// unbinds the workspace after a close even when the relay call failed).
	PCProvider     func() PCInfo
	OnPCInvite     func(sessionID string) (uri string, err error)
	OnPCAction     func(op string, req PCRequest) (run func() (PCResult, error), err error) // op "create" | "renew" | "close" | "bind" | "unbind"
	OnPCDone       func(op string, req PCRequest, res PCResult, err error) error
	OnTurnComplete func()
	// OnTurnFinished reports how the run ended (failed or canceled by the
	// user); hosts use it for receipts and presence (LAN chat busy flag).
	OnTurnFinished func(failed, canceled bool)
	MCPProvider    func() []MCPInfo
	OnMCPAction    func(action, name string) error
	// OnMCPOAuthLogin runs one MCP OAuth login. It is BLOCKING: the /mcp panel
	// calls it from a goroutine with a ctx it cancels when the panel closes,
	// and the host reports the verification URL / device code back through
	// prompt while it waits for the user. A nil error means the token is
	// stored and the host has reconnected the server.
	OnMCPOAuthLogin func(ctx context.Context, server string, prompt func(MCPOAuthPrompt)) error
	// OnMCPOAuthReset deletes a server's stored tokens and forces a re-auth
	// (synchronous).
	OnMCPOAuthReset func(server string) error
	// OnMCPDelete uninstalls a server; the panel confirms first.
	OnMCPDelete       func(server string) error
	MCPOAuthProvider  func(server string) MCPOAuthHealth
	IMProvider        func() []IMAdapterInfo
	IMPairingProvider func() *IMPairingInfo
	OnIMAction        func(action, name string) (int, error) // batch actions ("mute-all" etc.) use name "" and report the count (S4#19)
	TaskProvider      func() []TaskInfo
	OnTaskStatus      func(id, status string) error
	CronProvider      func() []CronInfo
	OnCronAction      func(action, id string) error
	OnCronCreate      func(schedule, prompt string, recurring, queueIfBusy bool) error
	OnCronUpdate      func(id, schedule, prompt string, queueIfBusy bool) error
	OnCronValidate    func(schedule string) (string, error)
	OnWebUIURL        func() string
	OnOpenURL         func(string) error
	OnShareStart      func() (ShareInvite, error)
	OnShareStop       func() error
	OnShareStatus     func() string
	ApprovalBridge    ApprovalBridge
	OnETunnelStart    func() (ETunnelInvite, error)
	OnETunnelStop     func() error
	OnETunnelStatus   func() ETunnelStatus
	OnETunnelSetup    func(subdomain, token string) error
	OnETunnelLogin    func(onAuthURL func(string)) (<-chan ETunnelLoginResult, error)
	OnStreamEvent     func(provider.StreamEvent)
	// OnUserPrompt fires for every submitted prompt. sourceAdapter is the IM
	// adapter that delivered it ("" for local/webui/tunnel input) so mirrors can
	// skip echoing a message back to the channel it came from.
	OnUserPrompt func(text, sourceAdapter string)
	// OnTurnStart fires when a real agent turn is about to start. Unlike
	// OnUserPrompt it is not called for local slash/shell commands or for
	// prompts that are only queued, so remote status projectors stay accurate.
	OnTurnStart func()
	// OnTurnError fires when a turn ends in failure (not cancellation) so IM
	// mirrors can push a user-facing error to remote channels.
	OnTurnError func(err error)
	// OnCronFiring receives the "[cron] firing" (or "[intention] firing")
	// system row when a scheduled job actually starts a turn (not when it is
	// queued or skipped).
	OnCronFiring func(text string)
	// OnAskUserQuestion is invoked when a questionnaire opens and again after a
	// remote partial answer moves to the next unanswered question, so IM mirrors
	// can push that question to remote channels. id identifies the questionnaire
	// instance so remote surfaces can correlate their answer.
	OnAskUserQuestion func(id string, req toolpkg.AskUserRequest, questionIndex int)
	// OnAskUserResolved is invoked after the questionnaire is submitted or
	// cancelled so IM mirrors can echo the answers back to remote channels and
	// remote surfaces can close their cards.
	OnAskUserResolved func(id string, req toolpkg.AskUserRequest, resp toolpkg.AskUserResponse)
	OnRestart         func(debug bool)
	OnUpdateCheck     func() (string, error)
	OnSkillsChanged   func()
	// MCPAnswers is the Esc-deferred MCP question queue behind
	// /mcp answers|answer|discard (#5699); nil keeps the "unavailable" reply.
	MCPAnswers MCPAnswerQueue
	// MemoryAdmin is the auto-memory store behind /memory clear|forget|restore|forgotten.
	MemoryAdmin MemoryAdmin
	// SkillSwitch persists /skills enable|disable across restarts.
	SkillSwitch SkillSwitch
	// HookEditor persists /hooks enable|disable|edit|delete and applies them live.
	HookEditor        HookEditor
	OnUpdateApply     func() (string, error)
	OnUpdateReview    func() (UpdateReview, error)
	MCPConfigProvider func() []MCPServerConfigInfo
	OnMCPSave         func(MCPServerConfigInfo) error
	IMConfigProvider  func() []IMAdapterConfigInfo
	OnIMSave          func(original string, in IMAdapterConfigInfo) (IMSaveResult, error)
	OnIMNostrKeygen   func(name string) (IMSaveResult, error)
	OnIMDelete        func(name string) error
	OnIMBind          func(name string) error
	OnIMRebind        func(name string) error
	OnIMUnbind        func(name string) error
	OnIMClearChannel  func(name string) error
	OnIMQR            func(name string) (IMQRSource, error)
	OnIMPairingReject func() error
	// WeChat QR login (legacy `a` on /wechat, S4#12): OnIMWechatQR requests a
	// login QR for the adapter ("" = none selected) and returns the QR image
	// content plus the poll token; OnIMWechatPoll reports its status
	// (wait/scanned/confirmed/other) against the same adapter's base URL;
	// OnIMWechatConfirm persists a confirmed bot token (creating the adapter
	// when name is "") and returns the name used.
	OnIMWechatQR      func(name string) (qr string, token string, err error)
	OnIMWechatPoll    func(name, token string) (status, botToken string, err error)
	OnIMWechatConfirm func(name, botToken string) (adapterName string, err error)
	// Signal daemon step (legacy signal panel's d / r, S4#10): the Signal
	// form shows whether the signal-cli REST API at the entered base_url is
	// reachable. OnIMSignalDaemonCheck probes it (GET /v1/about, bounded by
	// the host to a few seconds; "" = the adapter's default base URL);
	// OnIMSignalDockerAvailable says whether docker is on PATH (the host runs
	// exec.LookPath, tui2 never does) and gates the install offer;
	// OnIMSignalDaemonInstall runs the Docker install and returns its combined
	// output for the transcript.
	OnIMSignalDaemonCheck     func(baseURL string) error
	OnIMSignalDockerAvailable func() bool
	OnIMSignalDaemonInstall   func() (string, error)
	// IMOutputModeProvider reports the global output mode ("" = verbose); the
	// /im panel shows it and o cycles it through OnIMOutputMode. O cycles the
	// selected adapter's own override through OnIMAdapterOutputMode ("" =
	// inherit) (tui2-retirement S4#18).
	IMOutputModeProvider  func() string
	OnIMOutputMode        func(mode string) error
	OnIMAdapterOutputMode func(name, mode string) error
	SettingsProvider      func() SettingsInput
	OnSettingsSave        func(SettingsInput) error
	PluginProvider        func() []PluginInfo
	// LSPProvider reports the language servers the engine detected for a
	// workspace - one row per language with its state, binary and install
	// options (the /lsp panel, tui2-retirement S5#12). refresh drops the
	// engine's probe cache first so a just-installed server is seen. Nil keeps
	// /lsp to a transcript line.
	LSPProvider func(workspace string, refresh bool) []LSPServerInfo
	// OnLSPInstall runs one install option of a language server in the given
	// workspace, off the UI goroutine - the host owns the engine: it runs the
	// command and drops the probe cache - and returns the combined output.
	OnLSPInstall func(workspace, languageID, optionID string) (string, error)
	Theme        *Theme
	// StatusLine enables the user-scripted status line (docs/guide/statusline.md):
	// a command runs at run boundaries and its first stdout line renders as a
	// persistent bar above the composer; OSC7501 emits the OSC 7501 program-status
	// records at state transitions. The zero value keeps both off (no node, no
	// process, no write).
	StatusLine config.StatusLineConfig
}

// queuedPrompt is one prompt waiting for the running turn to end.
type queuedPrompt struct {
	text   string
	entry  *Entry
	images []attachedImage
	hidden bool
	// display is the composer-facing text (prompt plus image markers) copied
	// at enqueue time so QueueSnapshot can serve a hosted WebUI from any
	// goroutine without dereferencing entry, which belongs to the UI
	// goroutine. Empty for hidden prompts (D4, S3#54).
	display string
	// origin is forwarded as TurnRequest.Origin (humanTurnOrigin unless a
	// scheduler wrote the prompt).
	origin string
	// cron is the scheduled job a queued cron prompt belongs to, so the turn
	// it starts can file a cron_result item (nil for every other prompt).
	cron *CronTurnInfo
	// session is the active session when the prompt was queued. A hidden
	// (scheduler-written) prompt survives a cancel by design and must still
	// fire in that session only: startNextQueued drops it if the user has
	// since switched sessions. Empty = unscoped (never dropped).
	session string
}

// Shell is the opentui ggcode shell: header, session sidebar, transcript,
// composer, status/usage bar, command palette, and approval dialogs.
type Shell struct {
	app                    *opentui.App
	opts                   Options
	closed                 chan struct{}
	closedOnce             sync.Once
	theme                  Theme
	themeName              string
	keyBindings            map[string]string
	keybindingOrder        []string
	keybindingDescriptions map[string]string
	keybindingWarnings     []string
	workspaces             []WorkspaceInfo
	projectAllowsMu        sync.Mutex
	projectAllows          map[string]bool
	profiles               []ProfileInfo
	backend                Backend
	nav                    *opentui.Navigator

	brand            *widgets.Text
	headerTitle      *widgets.Text
	headerHint       *widgets.Text
	inboxBadgeText   *widgets.Text
	sidebarWrap      *core.Node
	sidebarLogo      *core.Node
	sidebarDash      *core.Node
	sidebarDashRows  []sidebarDashRow
	sidebarDashHover int
	sidebarTodo      *core.Node
	sidebarTodoHover int
	// todos is the live todo_write list shown in the sidebar TODO section.
	todos                  []toolpkg.Todo
	sidebarSkillCountCache int
	sidebarSkillCountAt    time.Time
	sidebarMCPValueCache   string
	sidebarMCPValueAt      time.Time
	sidebarIMValueCache    string
	sidebarIMValueAt       time.Time
	sidebarNew             *core.Node
	sidebarList            *widgets.VirtualList
	sidebarTodayList       *widgets.VirtualList
	sidebarFilter          *widgets.Input
	sidebarEmpty           *widgets.Text
	sidebarSessions        []SessionSummary
	sidebarRows            []sidebarRow
	sidebarTodayRows       []sidebarRow
	sidebarHistoryRows     []sidebarRow
	sidebarHistoryAll      []sidebarRow
	sidebarGapLogo         *core.Node
	sidebarGapLists        *core.Node
	sidebarGapTodayHistory *core.Node
	sidebarGapHistoryDash  *core.Node
	sidebarGapTodoAgents   *core.Node
	sidebarGapAgentsDash   *core.Node
	sidebarGapFooter       *core.Node
	sidebarGapFooterSplit  *core.Node
	sidebarDashSpaced      bool
	sidebarFilterText      string
	sidebarHistoryTrigger  *core.Node // collapsed History header; anchors the dropdown
	sidebarGrouping        string
	sidebarCompact         bool
	sidebarHistoryCompact  bool
	sidebarTerminalH       int
	sidebarUsage           []UsageInfo
	// sidebarUsageGood is the last successful probe per vendor; a failed probe
	// keeps its values on the row (flagged Stale) instead of blanking them.
	sidebarUsageGood     []UsageInfo
	sidebarUsageInflight bool
	// sidebarUsageGen invalidates an in-flight probe when the provider it must
	// read changed (active session switched, /model re-run): the result of an
	// older generation is dropped instead of being shown next to the new one.
	sidebarUsageGen       uint64
	sidebarUsageStop      func()
	sidebarUsageKickStop  func()
	workspaceText         *widgets.Text
	branchText            *widgets.Text
	sidebarHint           *widgets.Text
	welcomeWrap           *core.Node
	welcome               *core.Node
	list                  *widgets.VirtualList
	composerWrap          *core.Node
	composer              *widgets.Textarea
	composerPrompt        *widgets.Text
	composerMode          composerMode
	shellRun              *shellRunState
	composerPreview       *core.Node
	composerPreviewText   *widgets.Text
	composerPreviewImage  *core.Node
	composerPreviewRemove *widgets.Text
	stickyScreen          *stickyImageScreen
	frameNativeRects      []core.Rect
	slashBar              *widgets.Text
	slashList             []slashCommandSpec
	slashIdx              int
	// slashArgs are the hosts' argument completers per command (no slash);
	// see SetSlashArgCompleter.
	slashArgs  map[string]func(args []string, partial string) []SlashSuggestion
	statusIcon *widgets.Spinner
	backButton *widgets.Button
	statusBar  *core.Node
	statusText *widgets.Text
	// fleetBadge is the status-bar segment with the fleet summary (working,
	// unread, approvals, Alt+R hint); hidden while a shell runs alone.
	fleetBadge *widgets.Text
	// pathCycle is the --workspace directory completion in progress.
	pathCycle         pathCycle
	sidebarToggleHint *widgets.Text
	// statusRaw is the status line's exact catalog key - a literal ("Ready")
	// through SetStatus, or a key with one %d verb through SetStatusf, which
	// also sets statusFmt (to the same key) and statusArg (the count): the
	// pair is rendered at draw time by statusDisplay, so SetLanguage can
	// re-translate the key and re-render the count on a live /lang switch.
	statusRaw string
	statusFmt string
	statusArg int
	modeText  *widgets.Text
	modelText *widgets.Text
	meter     *widgets.Meter
	// meterCompact is the width-driven compact meter mode (no token usage in
	// its text); meterInfo is the last SessionInfo so the text can be rebuilt
	// when the mode changes on resize.
	meterCompact bool
	meterInfo    SessionInfo
	meterInfoSet bool
	// statusLine is the user-scripted status line runner (nil when
	// statusline.command is unset); statusLineBar is its one-line widget above
	// the composer, hidden until the first successful refresh.
	statusLine    *statusLineRunner
	statusLineBar *widgets.Text
	// osc emits the OSC 7501 program-status records (nil-safe no-op when
	// statusline.osc_7501 is unset).
	osc *oscStatus

	entries     []*Entry
	nextEntryID int
	sessions    []SessionSummary
	activeSess  string
	// lastSelectErr is the error of the most recent failed session switch, so
	// RequestSessionSwitch can hand the cause to remote callers.
	lastSelectErr     error
	newSessSeq        int
	draftMu           sync.Mutex
	draftTimer        *time.Timer
	draftText         string
	draftSession      string
	draftPending      bool
	draftsDir         string
	sidebarShown      bool
	autoSidebarHidden bool
	wasNarrow         bool
	// mountRoot is the node the chrome was built under: the App root, or the
	// FrameHost the Options named (a hidden panel's frame - see MountRoot).
	mountRoot *core.Node
	// Deferred transcript layout while the frame is off screen (see hidden):
	// rows whose content changed are re-measured when the frame is shown
	// again, never while it is detached. pendingRefresh holds those row
	// indices; noticesStale re-syncs the welcome-notice list height.
	pendingRefresh map[int]struct{}
	noticesStale   bool

	running    bool
	compacting bool
	// lastTurnEndedAt is when the most recent turn finished. The sub-agent
	// idle wake drains only reports enqueued after it (#5700 finished-parent
	// silence): reports already pending at run end belong to the next run's
	// in-run completion feed, not to a self-wake.
	lastTurnEndedAt time.Time
	// idleWakeMgr is the sub-agent manager whose idle reports wake an idle
	// parent (StartSubagentIdleWake). idleWakeStop tears the listener down;
	// nil when no wake source was wired.
	idleWakeMgr      idleReportSource
	idleWakeStop     chan struct{}
	idleWakeStopOnce sync.Once
	idleWakeOnce     sync.Once
	idleWakeMu       sync.Mutex
	// leaderInboxWake is the session-inbox wake listener (workstream 3b):
	// leaderWakeStore is the shared LeaderInboxStore, leaderWakeSession
	// resolves the live session id, leaderWakeStop tears the listener down.
	leaderWakeMu       sync.Mutex
	leaderWakeStore    *toolpkg.LeaderInboxStore
	leaderWakeSession  func() string
	leaderWakeStop     chan struct{}
	leaderWakeStopOnce sync.Once
	leaderWakeOnce     sync.Once
	confirmAction      string
	confirmUntil       time.Time
	cancel             context.CancelFunc
	cancelRequested    bool
	// turnDone is closed when the in-flight backend turn's goroutine returns
	// (after RunTurn, before finishTurn is posted). The runtime's exit cleanup
	// waits on it so a quit mid-turn persists the session only after the agent
	// stopped writing to it; turnDoneMu guards the pointer because the waiter
	// runs outside the UI thread.
	turnDoneMu sync.Mutex
	turnDone   chan struct{}
	// subagentCanceler is the cancel cascade hooked by the runtime
	// (production: subMgr.CancelAll). CancelRun invokes it so cancelling the
	// turn also cancels that turn's sub-agents (workstream 4a).
	subagentCancelMu sync.Mutex
	subagentCanceler func()
	queued           []queuedPrompt
	queuedMu         sync.Mutex
	lastPrompt       string
	nextTurn         int
	activeTurn       atomic.Int64
	spinnerStop      func()
	elapsedStop      func()
	// elapsedTickInterval is the refresh period of the running-tool elapsed
	// suffix; zero means the 1s production default. Tests shorten it so they do
	// not wait on wall-clock seconds.
	elapsedTickInterval time.Duration
	jumpStop            func()
	listWrap            *core.Node
	jumpBottom          *widgets.Button
	pendingImages       []attachedImage
	turnStartEntry      int

	imageMu            sync.Mutex
	imageCache         map[string]*imageCacheEntry
	imageLoading       map[string]bool
	imageEncoded       map[string][]byte
	imageEncodedLoad   map[string]bool
	imageEncodedFailed map[string]bool
	imageContentKeys   map[string]string
	seenImages         map[string]imageSeen
	imagePreview       *imagePreviewState
	imageProtocol      imageproto.Protocol
	imageDims          map[string]imageDim // header pixel sizes per cache key
	imageThumbLoading  map[string]bool     // thumbnails being generated off the UI thread

	streamMu         sync.Mutex
	pendingText      string
	pendingReasoning string
	streamScheduled  bool

	currentAssistant *Entry
	currentReasoning *Entry
	// interruptMeansQuit: see InterruptMeansQuit (set by the fleet host).
	interruptMeansQuit func() bool
	// systemStatusEntry is the transcript row currently showing a transient
	// provider/agent status notice (retry backoff, rate-limit, stream stall).
	// Consecutive notices inside a turn rewrite that row in place instead of
	// stacking one row per attempt, so a retry storm renders as a single
	// changing line (the legacy TUI reused one system item the same way).
	systemStatusEntry *Entry
	thinkMode         bool
	thinkPartial      string

	agents       map[string]*AgentState
	agentOrder   []string
	agentEntries map[string]*Entry
	// teamNames maps team id -> human-readable team name, learned from swarm
	// events and team_create/team_restore results, so team-level labels say
	// "team docs-overhaul" rather than the opaque id.
	teamNames      map[string]string
	agentsOpen     bool
	agentsPanel    *listPanelState
	subagentsPanel *listPanelState
	swarmPanel     *listPanelState
	agentLivePanel *listPanelState
	// agentSidebar is the right-sidebar SubAgents section, agentsStrip the
	// bottom "N agents" status segment, agentView the open full-screen view,
	// and agentTickStop the 1s elapsed ticker kept alive while agents run
	// (see agent_sidebar.go / agent_view.go).
	agentSidebar  *agentSidebarState
	agentsStrip   *widgets.Text
	agentView     *agentViewState
	agentTickStop func()

	// agentEventSink is the optional fan-out target for sub-agent/teammate
	// events (workstream 5b1; production installs the WebUI bridge's
	// BroadcastEvent). Nil - the TUI-only path - makes every emit a no-op.
	// agentDoneSent dedupes subagent_done per agent ID because the manager can
	// report the same completion twice (cancel then backfill). ResetAgentDone
	// clears one ID when a swarm teammate starts working again, so a stable
	// teammate ID completes once per task instead of once per session (D9-3).
	// Both are guarded by agentEventMu: callbacks arrive from agent goroutines
	// while the sink is installed on the UI thread.
	agentEventMu   sync.Mutex
	agentEventSink func(provider.StreamEvent)
	agentDoneSent  map[string]bool
	// queueEventSink mirrors every prompt-queue mutation to a hosted WebUI
	// (D4, S3#54 S4#48 S6#50). Guarded by its own mutex because the sink is
	// installed from the host thread while emitQueueEvent runs on the UI
	// goroutine (same shape as agentEventSink).
	queueEventMu   sync.Mutex
	queueEventSink func(event, text string, count int)
	// systemRowSink mirrors transcript system rows - and host notices projected
	// through ProjectSystemLine - to the mobile share (D4, S4#54). Guarded by
	// its own mutex: installed from the host thread, called from the UI
	// goroutine by appendEntry.
	systemRowMu   sync.Mutex
	systemRowSink func(text string)
	// systemRowMirror is the local twin of systemRowSink (same funnel, same
	// mutex): it gets the line unredacted, for the host's own surfaces only -
	// the fleet UI shows the home shell's process-level rows (/webui, /share,
	// /et, "Switched model to") in the Room stream when a Room command ran
	// them on the hidden home panel. Never wire it to anything that leaves
	// the process: the share credentials are intact here.
	systemRowMirror func(text string)
	// systemRowMirrors are additional local-only mirrors (the fleet UI's
	// seat-answer mirror): same unredacted funnel as systemRowMirror, but a
	// second subscriber does not replace the Room's. Each entry is a pointer so
	// its remove function can delete exactly itself.
	systemRowMirrors map[string]*consoleMirror
	// tailCache is the newest bounded transcript tail, computed on the UI
	// goroutine (transcript_tail.go): TranscriptTail serves it fresh instead of
	// hopping to the UI goroutine, which stalls when that goroutine is the
	// caller or is blocked on the reader (session switch while sharing, #6233
	// review). Nil until first computed; dropped by invalidateTranscriptTail.
	tailCache atomic.Pointer[transcriptTailCache]

	mcpPanel *listPanelState
	mcpInfos []MCPInfo
	// mcpOAuth holds the login flows the /mcp panel started, by server name
	// (nil = none). UI-goroutine only; the login itself runs in safego.Go
	// and reports through s.ui. mcpOAuthSig is the flow signature the Poll
	// ticker last rendered; mcpConfirmDlg is the reset-auth / uninstall
	// confirmation; mcpKeepFlowsOnClose is set by OpenMCPForm so the edit
	// form's close/reopen round trip does not cancel a login in progress.
	mcpOAuth               map[string]*mcpOAuthFlow
	mcpOAuthSig            string
	mcpConfirmDlg          *widgets.Dialog
	mcpKeepFlowsOnClose    bool
	imPanel                *listPanelState
	imInfos                []IMAdapterInfo
	imLastPairingSignature string
	imVisibleAdapters      int
	qrDlg                  *widgets.Dialog
	qrCopyBtn              *widgets.Button     // the open QR dialog's Copy URL button (label pinned per language)
	qrSubtitle             *widgets.Text       // the open QR dialog's status line (setQRDialogSubtitle)
	qrShare                bool                // the open QR dialog is the mobile share invite (CloseShareQR, S4#41)
	imQRPending            string              // adapter whose QR is resolving off the UI goroutine ("" when idle)
	imWechatLogin          *imWechatLoginState // a WeChat QR login polling while its dialog is up; nil when idle
	imPairLastCode         string              // last pairing code the dialog showed: typed after Esc it is still recognised (#6168)
	imPairLastAt           time.Time
	sharePanel             *connectionPanelState
	webuiPanel             *connectionPanelState
	lastShareInvite        ShareInvite
	lastETInvite           ETunnelInvite
	skillsPanel            *listPanelState
	lanChatPanel           *listPanelState
	lanChat                LANChatSink
	lanChatUnread          int
	lanChatLastSender      LANChatInboundMessage
	lanChatApproval        *lanChatApprovalState
	lanChatEvents          []string
	// inbox is the unified pending-items store (U2); inboxPanel is its open
	// /inbox panel; lanChatSeq numbers inbound LAN human messages so each one
	// gets a stable item id.
	inbox      *inboxStore
	inboxPanel *listPanelState
	lanChatSeq int
	// lastActivityAt is the last local keypress; "away" (no activity for
	// inboxAwayAfter) decides whether a finished one-shot cron is inbox-worthy.
	lastActivityAt time.Time
	// cronTurnPending is the cron job the next started turn belongs to (set by
	// SubmitCron / startNextQueued, consumed by startTurnAs); cronTurns maps
	// a running turn to its cron job so finishTurn can file a cron_result.
	cronTurnPending     *CronTurnInfo
	cronTurns           map[int]CronTurnInfo
	lanChatMentionPanel *listPanelState
	impersonatePanel    *listPanelState
	streamPanel         *listPanelState
	onboardPanel        *listPanelState
	language            string
	languageMu          sync.RWMutex
	updatePanel         *listPanelState
	updateHintFrom      string // release a startup update check found (current version); "" when none (S6#60)
	updateHintTo        string // ... and its latest version: the sidebar's Update row names it until /update clears it
	skillsList          []SkillInfo
	toolsPanel          *listPanelState
	toolsList           []ToolInfo
	filesPanel          *listPanelState
	fileRoot            string
	fileDir             string
	fileMentionMode     bool
	sessionsPanel       *listPanelState
	addAgentsPanel      *addAgentsPicker
	searchPanel         *listPanelState
	searchCache         map[string][]SessionSearchHit
	searchInflight      map[string]bool
	configPanel         *listPanelState
	usagePanel          *listPanelState
	usageCache          []UsageInfo
	usageLoaded         bool
	usageInflight       bool
	statsOpen           bool
	statsDLG            *widgets.Dialog
	statsMD             *widgets.Markdown
	goalOpen            bool
	goalDLG             *widgets.Dialog
	goalMD              *widgets.Markdown
	inspectorPanel      *listPanelState
	branchesPanel       *listPanelState
	contextOpen         bool
	contextDLG          *widgets.Dialog
	contextMD           *widgets.Markdown
	diffOpen            bool
	diffDLG             *widgets.Dialog
	diffView            *widgets.Diff
	diffRoot            string
	checkpointsPanel    *listPanelState
	debugOpen           bool
	debugDLG            *widgets.Dialog
	debugText           *widgets.Text
	toolPanel           *toolOutputPanel
	tasksPanel          *listPanelState
	cronPanel           *listPanelState
	cronForm            *cronFormState
	mcpForm             *mcpFormState
	imForm              *imFormState
	imPicker            *imPickerState
	imPairing           *imPairingState
	imDeleteDlg         *widgets.Dialog
	imConfirmDlg        *widgets.Dialog // batch-action confirmation (mute-all / disable-all)
	settingsForm        *settingsFormState
	pluginsPanel        *listPanelState
	hooksPanel          *listPanelState
	lsp                 *lspPanelState // /lsp working set; outlives the dialog while an install runs

	paletteOpen   bool
	paletteDLG    *widgets.Dialog
	paletteIn     *widgets.Input
	paletteSel    *widgets.Select
	paletteCmds   []paletteCommand
	paletteRecent []string
	initPromptDLG *widgets.Dialog

	toastMu      sync.Mutex
	toastHistory []toastRecord
	toastPanel   *listPanelState

	approvalSeq int
	approvalID  atomic.Int64
	approval    *approvalState
	// approvalQueue holds approval requests made while another modal holds the
	// single approval slot (parallel tool calls). UI-thread only.
	// approvalResolvedAt is when the last approval closed; the IM bridge uses
	// it for the stale-reply window.
	approvalQueue      []*pendingApproval
	approvalResolvedAt time.Time

	askUserID atomic.Int64
	askUser   *askUserState

	// promptSourceAdapter is the IM adapter that delivered the prompt currently
	// being submitted ("" otherwise). UI-thread only; consumed by Submit.
	promptSourceAdapter string

	findOpen bool
	findDLG  *widgets.Dialog
	findIn   *widgets.Input
	findSel  *widgets.Select
	findHint *widgets.Text
	findHits []int

	historyOpen    bool
	historyDLG     *widgets.Dialog
	historyIn      *widgets.Input
	historySel     *widgets.Select
	historyHint    *widgets.Text
	historyHits    []int
	history        []string
	historyNav     int
	historyLoading bool

	renameOpen bool
	renameDLG  *widgets.Dialog
	renameIn   *widgets.Input
	deleteSess *deleteSessionState

	modelOpen    bool
	modelDLG     *widgets.Dialog
	modelIn      *widgets.Input
	modelSel     *widgets.Select
	modelHint    *widgets.Text
	modelHits    []int
	modelOptions []ModelOption
	// modelDropdown is the open status-bar model dropdown (nil when closed) so
	// SetModelOptions can re-render its rows in place after the host changed the
	// option list (/connect saves).
	modelDropdown *widgets.Dropdown
	// connectPanel is the open /connect list panel (U5 F3); connectForm is its
	// open edit dialog; connectConfirm its delete confirmation;
	// connectDiscoverBusy keeps one discovery running at a time. connectLogin is
	// the page's pending vendor login (S5#40 / S5#41: its dialog shows the
	// device code / URL and esc cancels it) and connectLoginURL the enterprise
	// URL prompt a Copilot enterprise login starts with.
	connectPanel        *listPanelState
	connectForm         *connectFormState
	connectConfirm      *widgets.Dialog
	connectDiscoverBusy bool
	connectLogin        *connectLoginFlow
	connectLoginURL     *connectLoginURLForm
	// pcPanel is the open /pc list panel (A9), pcForm its new-session dialog,
	// pcConfirm its close / unbind confirmation; pcBusy keeps one relay
	// operation running at a time (CloseSession cannot be cancelled and a dead
	// relay holds it for the dial + request timeouts).
	pcPanel   *listPanelState
	pcForm    *pcFormState
	pcConfirm *widgets.Dialog
	pcBusy    bool
	// vendorLoginBusy keeps one browser login running at a time.
	vendorLoginBusy bool

	helpOpen bool
	helpDLG  *widgets.Dialog
	helpMD   *widgets.Markdown

	infoOpen bool
	infoDLG  *widgets.Dialog
	infoMD   *widgets.Markdown
}

// New builds the shell tree and focuses the composer.
func New(opts Options) *Shell {
	sticky := opts.sticky
	if opts.App == nil {
		title := opts.Title
		if title == "" {
			title = TerminalTitle(opts.ActiveWorkspace, opts.Model)
		}
		appScreen, createdSticky := newStickyAppScreen(opts.ImageProtocol)
		if sticky == nil {
			sticky = createdSticky
		}
		opts.App = opentui.New(opentui.Options{
			Screen:        appScreen,
			Mouse:         true,
			Title:         title,
			FrameInterval: 16 * time.Millisecond,
		})
	}
	if opts.SessionName == "" {
		opts.SessionName = "default"
	}
	th := DefaultTheme()
	if opts.Theme != nil {
		th = *opts.Theme
	}
	themeName := strings.TrimSpace(opts.ThemeName)
	if themeName == "" {
		themeName = "dark"
	}
	s := &Shell{
		app:             opts.App,
		opts:            opts,
		closed:          make(chan struct{}),
		theme:           th,
		themeName:       themeName,
		backend:         opts.Backend,
		nav:             opentui.NewNavigator(opts.App),
		imageProtocol:   opts.ImageProtocol,
		stickyScreen:    sticky,
		draftsDir:       strings.TrimSpace(opts.DraftsDir),
		lanChat:         opts.LANChat,
		sidebarShown:    true,
		sidebarGrouping: "recency",
		modelOptions:    append([]ModelOption(nil), opts.ModelOptions...),
	}
	if sticky != nil {
		sticky.rectsFn = s.takeFrameNativeImageRects
	}
	opts.App.SetImagePlan(imageproto.Plan{
		Protocol:        opts.ImageProtocol,
		TmuxPassthrough: opts.ImageTmuxPassthrough,
		KittyPlace:      opts.ImageKittyPlace,
	})
	s.initSessions()
	if s.backend == nil && opts.OnSubmit == nil {
		// A shell can still render local messages without a backend.
	}

	root := s.app.Root()
	if opts.FrameHost != nil {
		root = opts.FrameHost
	}
	s.mountRoot = root
	root.Style.Direction = core.Column
	root.Style.Width = core.Percent(100)
	root.Style.Height = core.Percent(100)
	root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}

	// Restore the todo list before the sidebar is built so the TODO section
	// is budgeted from the first layout.
	s.replayTodosFromMessages(opts.Messages)
	s.buildHeader(root)
	body := s.buildBody(root)
	_ = body
	s.buildSlashBar(root)
	if command := strings.TrimSpace(opts.StatusLine.Command); command != "" {
		s.statusLine = newStatusLineRunner(command, time.Duration(opts.StatusLine.TimeoutMS)*time.Millisecond, s.statusLineDelivered)
	}
	s.buildComposer(root)
	s.buildStatus(root)
	s.bindKeys()
	s.inbox = newInboxStore()
	s.cronTurns = map[int]CronTurnInfo{}
	s.noteActivity()

	s.resetHistoryFromMessages(opts.Messages)
	s.historyNav = -1
	s.lastPrompt = lastUserPromptFromMessages(opts.Messages)
	for _, m := range opts.Messages {
		if e := restoredEntry(m); e != nil {
			s.appendEntry(e, false)
		}
	}
	s.detectImagesInEntries(0, len(s.entries), false)
	s.reloadList(len(s.entries))
	s.updateTranscriptVisibility()
	if len(s.entries) > 0 {
		s.list.ScrollToBottom()
	}
	s.updateInfo()
	if draft := s.loadSessionDraft(s.activeSess); draft != "" {
		s.composer.SetValue(draft)
		s.scheduleDraftSave(draft)
	}
	if !opts.NoFocus && s.keyboardSide() {
		s.app.Focus(s.composer.Node)
	}
	// Startup is the idle boundary of the OSC 7501 protocol.
	s.osc = newOSCStatus(opts.StatusLine.OSC7501)
	s.osc.idle()
	s.app.OnResize(s.handleResize)
	if w, _ := s.app.Size(); w > 0 {
		s.applySidebarAuto(w)
		s.updateShortcutHint(w)
		s.updateAgentsStripVisibility(w)
	}
	if lang := strings.TrimSpace(opts.Language); lang != "" {
		s.SetLanguage(lang)
	}
	if s.opts.OnboardingRequired {
		s.OpenOnboarding()
	} else if s.opts.OpenSessionsOnStart {
		s.OpenSessions()
	}
	return s
}

// sidebarWidth is the fixed width (cells) of the right sidebar column. It was
// widened by two fifths from 26 so dashboard rows and session titles wrap less.
const sidebarWidth = 36

// responsiveSidebarMinWidth is the terminal width below which the sidebar is
// auto-hidden so the transcript keeps at least sidebarWidth cells.
const responsiveSidebarMinWidth = 72

// handleResize applies responsive layout rules after a terminal resize.
func (s *Shell) handleResize(w, h int) {
	if w <= 0 {
		return
	}
	if h > 0 {
		s.sidebarTerminalH = h
		compact := h <= 28
		if compact != s.sidebarCompact {
			s.sidebarCompact = compact
			if s.sidebarList != nil {
				s.rebuildSidebar()
			}
		} else if s.sidebarWrap != nil {
			s.applySidebarHeights()
		}
	}
	s.applySidebarAuto(w)
	s.updateShortcutHint(w)
	s.updateAgentsStripVisibility(w)
	s.updateInboxBadgeAt(w)
	s.updateMeterWidth(w)
}

// updateShortcutHint shows the persistent ctrl+b sidebar hint on terminals
// wide enough for the fixed controls. The status message never influences
// it: the activity text has a zero flex basis, so a long message truncates
// inside its own segment instead of pushing the resident segments around
// (they keep their width, and nothing jumps while statuses change).
func (s *Shell) updateShortcutHint(w int) {
	if s.sidebarToggleHint == nil {
		return
	}
	show := w >= statusHintMinWidth
	if s.sidebarToggleHint.Node.Visible != show {
		s.sidebarToggleHint.Node.Visible = show
	}
	if show {
		s.sidebarToggleHint.Node.MarkDirty()
	}
}

// applySidebarAuto hides the sidebar when crossing into a narrow terminal and
// restores it when widening again, unless the user explicitly toggled it.
func (s *Shell) applySidebarAuto(w int) {
	narrow := w < responsiveSidebarMinWidth
	if narrow {
		if !s.wasNarrow {
			s.wasNarrow = true
			if s.sidebarShown {
				s.sidebarShown = false
				s.autoSidebarHidden = true
				s.sidebarWrap.Visible = false
				s.sidebarWrap.MarkDirty()
				s.app.RequestRender()
			}
		}
		return
	}
	s.wasNarrow = false
	if s.autoSidebarHidden {
		s.autoSidebarHidden = false
		s.sidebarShown = true
		s.sidebarWrap.Visible = true
		s.sidebarWrap.MarkDirty()
		s.app.RequestRender()
	}
}

func (s *Shell) initSessions() {
	s.sessions = append([]SessionSummary(nil), s.opts.Sessions...)
	s.activeSess = s.opts.ActiveSessionID
	if len(s.sessions) == 0 {
		id := s.opts.SessionName
		if id == "" {
			id = "default"
		}
		title := s.opts.SessionName
		if title == "" {
			title = "default"
		}
		s.sessions = []SessionSummary{{ID: id, Title: title, Detail: s.sessionDetail(), UpdatedAt: time.Now()}}
		s.activeSess = id
	}
	if s.activeSess == "" {
		s.activeSess = s.sessions[0].ID
	}
}

func (s *Shell) sessionDetail() string {
	model := s.opts.Model
	if s.backend != nil {
		info := s.backend.Info()
		if info.Model != "" {
			model = info.Model
		}
	}
	if model == "" {
		return "new session"
	}
	return model
}

// ActiveSessionID is the session the shell has open ("" before the first
// turn of a fresh session).
func (s *Shell) ActiveSessionID() string {
	if s == nil {
		return ""
	}
	return s.activeSess
}

func (s *Shell) activeSession() SessionSummary {
	for _, sess := range s.sessions {
		if sess.ID == s.activeSess {
			return sess
		}
	}
	if len(s.sessions) > 0 {
		return s.sessions[0]
	}
	return SessionSummary{ID: s.activeSess, Title: s.opts.SessionName}
}

func (s *Shell) buildHeader(root *core.Node) {
	th := s.theme
	header := core.NewNode("tui2.header")
	header.Style.Direction = core.Row
	header.Style.AlignItems = core.AlignCenter
	header.Style.Height = core.Px(1)
	header.Style.FlexShrink = 0
	header.Style.Padding = core.Symmetric(0, 1)
	header.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Panel})
	}
	// The top model/session bar was removed from the layout; the widgets are
	// still kept for state updates and tests, but the body now starts at row 0.
	_ = root

	s.brand = widgets.NewText("tui2.brand", widgets.TextOptions{
		Text:  "ggcode",
		Style: core.Style{Fg: th.Accent, Bold: true, Bg: th.Panel},
		Wrap:  textutil.NoWrap,
	})
	s.brand.Node.Style.Height = core.Px(1)
	s.brand.Node.Style.FlexShrink = 0
	s.brand.Node.Style.Margin = core.Insets{Right: 1}
	header.AddChild(s.brand.Node)

	div := widgets.NewText("tui2.header.div", widgets.TextOptions{
		Text:  "\u2502",
		Style: core.Style{Fg: th.Border, Bg: th.Panel},
		Wrap:  textutil.NoWrap,
	})
	div.Node.Style.Height = core.Px(1)
	div.Node.Style.FlexShrink = 0
	div.Node.Style.Margin = core.Insets{Right: 1}
	header.AddChild(div.Node)

	s.headerTitle = widgets.NewText("tui2.header.title", widgets.TextOptions{
		Style:    core.Style{Fg: th.Text, Bg: th.Panel},
		Wrap:     textutil.NoWrap,
		Truncate: true,
	})
	s.headerTitle.Node.Style.Height = core.Px(1)
	s.headerTitle.Node.Style.FlexGrow = 1
	s.headerTitle.Node.Style.FlexShrink = 1
	header.AddChild(s.headerTitle.Node)

	s.headerHint = widgets.NewText("tui2.header.hint", widgets.TextOptions{
		Text:  "ctrl+p commands",
		Style: core.Style{Fg: th.Muted, Bg: th.Panel},
		Wrap:  textutil.NoWrap,
	})
	s.headerHint.Node.Style.Height = core.Px(1)
	s.headerHint.Node.Style.FlexShrink = 0
	s.headerHint.Node.Style.Margin = core.Insets{Left: 1}
	header.AddChild(s.headerHint.Node)
}

func (s *Shell) buildBody(root *core.Node) *core.Node {
	th := s.theme
	body := core.NewNode("tui2.body")
	body.Style.Direction = core.Row
	body.Style.FlexGrow = 1
	body.Style.FlexShrink = 1
	root.AddChild(body)

	s.sidebarWrap = core.NewNode("tui2.sidebar")
	s.sidebarWrap.Style.Direction = core.Column
	s.sidebarWrap.Style.Width = core.Px(sidebarWidth)
	s.sidebarWrap.Style.FlexShrink = 0
	s.sidebarWrap.Style.Padding = core.Insets{Left: 2, Right: 1}
	s.sidebarWrap.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Panel})
		bx := n.Bounds.X
		for y := n.Bounds.Y; y < n.Bounds.Bottom(); y++ {
			ctx.Text(bx, y, "\u2502", core.Style{Fg: th.Border, Bg: th.Panel}, "")
		}
	}

	s.sidebarLogo = s.newSidebarLogo()
	s.sidebarWrap.AddChild(s.sidebarLogo)
	s.sidebarGapLogo = s.newSidebarSpacer("tui2.sidebar.gap.logo")
	s.sidebarWrap.AddChild(s.sidebarGapLogo)

	sideTitle := widgets.NewText("tui2.sidebar.title", widgets.TextOptions{
		Text:  "SESSIONS",
		Style: core.Style{Fg: th.Muted, Bold: true, Dim: true, Bg: th.Panel},
		Wrap:  textutil.NoWrap,
	})
	sideTitle.Node.Style.Height = core.Px(1)
	sideTitle.Node.Style.FlexShrink = 0
	s.sidebarWrap.AddChild(sideTitle.Node)

	s.sidebarFilter = widgets.NewInput("tui2.sidebar.filter", widgets.InputOptions{
		Style:       core.Style{Bg: th.Panel, Fg: th.Muted},
		FocusStyle:  core.Style{Bg: th.Bg, Fg: th.Text},
		CursorStyle: core.Style{Bg: th.Accent, Fg: th.Bg},
		Placeholder: s.trUI("Filter sessions\u2026"),
		OnChange:    s.filterSidebarSessions,
		OnSubmit:    func(string) { s.selectFilteredSession() },
		OnCancel:    func() { s.clearSidebarFilter(true) },
	})
	s.sidebarFilter.Node.Style.Height = core.Px(1)
	s.sidebarFilter.Node.Style.FlexShrink = 0
	s.sidebarWrap.AddChild(s.sidebarFilter.Node)

	s.sidebarEmpty = widgets.NewText("tui2.sidebar.empty", widgets.TextOptions{
		Text:     s.trUI("No matching sessions"),
		Style:    core.Style{Fg: th.Muted, Bg: th.Panel},
		Wrap:     textutil.NoWrap,
		Truncate: true,
	})
	s.sidebarEmpty.Node.Style.Height = core.Px(1)
	s.sidebarEmpty.Node.Style.FlexShrink = 0
	s.sidebarEmpty.Node.Visible = false
	s.sidebarWrap.AddChild(s.sidebarEmpty.Node)

	s.sidebarNew = core.NewNode("tui2.sidebar.new")
	s.sidebarNew.Style.Height = core.Px(1)
	s.sidebarNew.Style.FlexShrink = 0
	s.sidebarNew.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		bg := th.Panel
		fg := th.Accent
		dim := true
		if n.Hovered {
			bg = th.Hover
			fg = th.Text
			dim = false
		}
		ctx.Fill(n.Bounds, core.Style{Bg: bg})
		label := textutil.Truncate("+ New session", n.Bounds.W, "\u2026")
		ctx.Text(n.Bounds.X, n.Bounds.Y, label, core.Style{Fg: fg, Bg: bg, Bold: true, Dim: dim}, "")
	}
	s.sidebarNew.EventFunc = func(n *core.Node, ev *core.Event) bool {
		if ev.Type != core.EventMouse {
			return false
		}
		switch ev.Mouse.Action {
		case core.MouseEnter:
			n.Hovered = true
			n.MarkDirty()
			return true
		case core.MouseLeave:
			n.Hovered = false
			n.MarkDirty()
			return true
		case core.MouseClick:
			s.NewSession()
			return true
		}
		return false
	}
	s.sidebarWrap.AddChild(s.sidebarNew)

	s.sidebarGapLists = s.newSidebarSpacer("tui2.sidebar.gap.lists")
	s.sidebarWrap.AddChild(s.sidebarGapLists)

	s.sidebarTodayList = widgets.NewVirtualList("tui2.sidebar.today", widgets.VirtualListOptions{
		FixedItemHeight: 2,
		ShowScrollbar:   true,
		Scrollbar:       core.Style{Fg: th.Border, Dim: true},
		HeightFor: func(index, width int) int {
			if index >= 0 && index < len(s.sidebarTodayRows) && s.sidebarTodayRows[index].IsHeader {
				return 1
			}
			return 2
		},
		Build: s.buildSidebarTodayRow,
	})
	s.sidebarTodayList.Node.Style.FlexShrink = 0
	s.sidebarWrap.AddChild(s.sidebarTodayList.Node)
	s.sidebarGapTodayHistory = s.newSidebarSpacer("tui2.sidebar.gap.todayHistory")
	s.sidebarWrap.AddChild(s.sidebarGapTodayHistory)

	s.sidebarList = widgets.NewVirtualList("tui2.sidebar.list", widgets.VirtualListOptions{
		FixedItemHeight: 2,
		ShowScrollbar:   true,
		Scrollbar:       core.Style{Fg: th.Border, Dim: true},
		HeightFor: func(index, width int) int {
			if index >= 0 && index < len(s.sidebarHistoryRows) && s.sidebarHistoryRows[index].IsHeader {
				return 1
			}
			if s.sidebarHistoryCompact {
				return 1
			}
			return 2
		},
		Build: s.buildSidebarHistoryRow,
	})
	s.sidebarList.Node.Style.FlexShrink = 0
	s.sidebarWrap.AddChild(s.sidebarList.Node)
	s.sidebarGapHistoryDash = s.newSidebarSpacer("tui2.sidebar.gap.historyDash")
	s.sidebarWrap.AddChild(s.sidebarGapHistoryDash)

	// The TODO section sits between the history list and the dashboard and is
	// only visible while the session has todos (see sidebar_todo.go).
	s.sidebarTodoHover = -1
	s.sidebarTodo = s.newSidebarTodo()
	s.sidebarWrap.AddChild(s.sidebarTodo)
	// Structural one-row gap between the TODO list and the SubAgents section
	// (both are stacked lists; without the gap their headers read as one block).
	s.sidebarGapTodoAgents = s.newSidebarSpacer("tui2.sidebar.gap.todoAgents")
	s.sidebarWrap.AddChild(s.sidebarGapTodoAgents)

	// SubAgents section: after the todos and before the dashboard, visible
	// only while agents are tracked (height budget in applySidebarHeights).
	s.agentSidebar = s.newSidebarAgentsSection()
	s.sidebarWrap.AddChild(s.agentSidebar.node)
	// Structural gap between the SubAgents list and the stats block below it.
	s.sidebarGapAgentsDash = s.newSidebarSpacer("tui2.sidebar.gap.agentsDash")
	s.sidebarWrap.AddChild(s.sidebarGapAgentsDash)

	s.sidebarDash = s.newSidebarDashboard()
	s.sidebarWrap.AddChild(s.sidebarDash)
	s.sidebarGapFooter = s.newSidebarSpacer("tui2.sidebar.gap.footer")
	s.sidebarWrap.AddChild(s.sidebarGapFooter)

	s.sidebarHint = widgets.NewText("tui2.sidebar.hint", widgets.TextOptions{
		Text:     "ctrl+b \u00b7 alt+f \u00b7 ctrl+n",
		Style:    core.Style{Fg: th.Muted, Bg: th.Panel, Dim: true},
		Wrap:     textutil.NoWrap,
		Truncate: true,
	})
	s.sidebarHint.Node.Style.Height = core.Px(1)
	s.sidebarHint.Node.Style.FlexShrink = 0
	s.sidebarWrap.AddChild(s.sidebarHint.Node)
	s.sidebarGapFooterSplit = s.newSidebarSpacer("tui2.sidebar.gap.footerSplit")
	s.sidebarWrap.AddChild(s.sidebarGapFooterSplit)

	s.workspaceText = widgets.NewText("tui2.sidebar.workspace", widgets.TextOptions{
		Style:    core.Style{Fg: th.Muted, Bg: th.Panel, Dim: true},
		Wrap:     textutil.NoWrap,
		Truncate: true,
	})
	s.workspaceText.Node.Style.Height = core.Px(1)
	s.workspaceText.Node.Style.FlexShrink = 0
	s.workspaceText.Node.Visible = false
	s.sidebarWrap.AddChild(s.workspaceText.Node)

	s.branchText = widgets.NewText("tui2.sidebar.branch", widgets.TextOptions{
		Style:    core.Style{Fg: th.Muted, Bg: th.Panel, Dim: true},
		Wrap:     textutil.NoWrap,
		Truncate: true,
	})
	s.branchText.Node.Style.Height = core.Px(1)
	s.branchText.Node.Style.FlexShrink = 0
	s.branchText.Node.Visible = false
	s.sidebarWrap.AddChild(s.branchText.Node)
	s.rebuildSidebar()

	main := core.NewNode("tui2.main")
	main.Style.Direction = core.Column
	main.Style.FlexGrow = 1
	main.Style.FlexShrink = 1
	body.AddChild(main)
	body.AddChild(s.sidebarWrap)

	s.welcomeWrap = core.NewNode("tui2.welcome.wrap")
	s.welcomeWrap.Style.Direction = core.Column
	s.welcomeWrap.Style.Justify = core.JustifyCenter
	s.welcomeWrap.Style.FlexGrow = 1
	s.welcomeWrap.Style.FlexShrink = 1
	s.welcomeWrap.Style.Padding = core.Symmetric(0, 2)
	s.welcome = s.newWelcomeHint()
	s.welcomeWrap.AddChild(s.welcome)

	s.list = widgets.NewVirtualList("tui2.list", widgets.VirtualListOptions{
		StickyBottom:  true,
		ShowScrollbar: true,
		Scrollbar:     core.Style{Fg: th.Border, Dim: true},
		HeightFor:     s.entryHeight,
		Build:         s.buildEntryRow,
	})
	// Layout work a hidden shell deferred is applied at the start of the
	// list's own layout - the frame was shown again - so the changed rows
	// are re-measured before the list places them (flushDeferredLayout).
	listLayout := s.list.Node.OnLayoutFunc
	s.list.Node.OnLayoutFunc = func(n *core.Node) {
		s.flushDeferredLayout()
		listLayout(n)
	}
	s.list.Node.Style.FlexGrow = 1
	s.list.Node.Style.FlexShrink = 1
	s.list.Node.Style.Padding.Top = 1

	// The list gets its own box so the "jump to latest" hotspot can float over
	// the transcript's bottom-right corner without covering the composer or the
	// welcome screen.
	s.listWrap = core.NewNode("tui2.list.wrap")
	s.listWrap.Style.Direction = core.Column
	s.listWrap.Style.FlexGrow = 1
	s.listWrap.Style.FlexShrink = 1
	s.listWrap.Style.MinHeight = core.Px(0)
	s.listWrap.AddChild(s.list.Node)
	s.jumpBottom = widgets.NewButton("tui2.jumpLatest", widgets.ButtonOptions{
		Label:   s.trUI("↓ Latest"),
		Style:   core.Style{Fg: th.Accent, Bg: th.Panel, Bold: true},
		Hover:   core.Style{Fg: th.Panel, Bg: th.Accent, Bold: true},
		Padding: core.Symmetric(0, 1),
		OnClick: s.jumpToLatest,
	})
	s.jumpBottom.Node.Style.Position = core.PositionAbsolute
	s.jumpBottom.Node.Style.Bottom = core.Px(0)
	s.jumpBottom.Node.Style.Right = core.Px(2)
	s.jumpBottom.Node.Z = 1
	s.jumpBottom.Node.Visible = false
	s.listWrap.AddChild(s.jumpBottom.Node)
	// Wheel and scrollbar drags are handled inside the list without notifying
	// the shell, so the hotspot is synced from a slow UI ticker.
	s.jumpStop = s.app.AddTicker(150*time.Millisecond, func(time.Time) { s.syncJumpBottom() })
	main.AddChild(s.listWrap)
	// Below the transcript so startup notices stay on top while the
	// welcome is up; hidden once the conversation starts.
	main.AddChild(s.welcomeWrap)
	return body
}

func (s *Shell) buildComposer(root *core.Node) {
	th := s.theme
	s.buildStatusLineBar(root)
	s.composerPreview = core.NewNode("tui2.composer.preview")
	s.composerPreview.Style.Direction = core.Column
	s.composerPreview.Style.FlexShrink = 0
	s.composerPreview.Style.Padding = core.Insets{Left: 2, Right: 1}
	s.composerPreview.Style.Height = core.Px(0)
	s.composerPreview.Visible = false
	s.composerPreview.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Surface})
		bar := core.Style{Fg: th.Warning, Bg: th.Surface, Bold: true}
		for y := n.Bounds.Y; y < n.Bounds.Y+n.Bounds.H; y++ {
			ctx.Text(n.Bounds.X, y, "\u258c", bar, "")
		}
	}
	s.composerPreview.EventFunc = func(n *core.Node, ev *core.Event) bool {
		if ev.Type != core.EventMouse || ev.Mouse.Action != core.MouseClick || len(s.pendingImages) == 0 {
			return false
		}
		img := s.pendingImages[len(s.pendingImages)-1]
		s.OpenImagePreview(ImageRef{Path: img.sourcePath, Label: img.filename, Source: "pending", Data: img.img.Data, MIME: img.img.MIME})
		return true
	}
	root.AddChild(s.composerPreview)

	s.composerWrap = core.NewNode("tui2.composer.wrap")
	s.composerWrap.Style.Direction = core.Row
	s.composerWrap.Style.FlexShrink = 0
	s.composerWrap.Style.Padding = core.Insets{Top: 1, Right: 1, Left: 1}
	s.composerWrap.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Panel})
		rule := strings.Repeat("\u2500", max(0, n.Bounds.W))
		ctx.Text(n.Bounds.X, n.Bounds.Y, rule, core.Style{Fg: th.Border, Bg: th.Panel}, "")
	}
	root.AddChild(s.composerWrap)

	s.composerPrompt = widgets.NewText("tui2.composer.prompt", widgets.TextOptions{
		Text:  "\u276f",
		Style: core.Style{Fg: th.Accent, Bold: true, Bg: th.Panel},
		Wrap:  textutil.NoWrap,
	})
	s.composerPrompt.Node.Style.Height = core.Px(1)
	s.composerPrompt.Node.Style.FlexShrink = 0
	s.composerPrompt.Node.Style.Margin = core.Insets{Right: 1}
	s.composerWrap.AddChild(s.composerPrompt.Node)

	s.composer = widgets.NewTextarea("tui2.composer", widgets.TextareaOptions{
		Style:        core.Style{Bg: th.Panel, Fg: th.Text},
		FocusStyle:   core.Style{Bg: th.Panel, Fg: th.Text},
		CursorStyle:  core.Style{Bg: th.AccentSoft, Fg: th.Text},
		Placeholder:  composerIdlePlaceholder,
		MinLines:     1,
		MaxLines:     6,
		EnterSubmits: true,
		OnChange:     s.onComposerChange,
		OnSubmit:     s.Submit,
		OnCancel:     s.handleComposerCancel,
	})
	s.composer.Node.Style.FlexGrow = 1
	s.composer.Node.Style.FlexShrink = 1
	origComposerKey := s.composer.Node.KeyFunc
	s.composer.Node.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		// Backspace/Delete on an empty composer removes the newest pending
		// pasted/attached image before touching any text.
		if (ev.Key == core.KeyBackspace || ev.Key == core.KeyDelete) &&
			len(s.pendingImages) > 0 && strings.TrimSpace(s.composer.Value()) == "" {
			s.removeLatestPendingImage()
			return true
		}
		if s.handleComposerModeKey(ev) {
			return true
		}
		if s.handleSlashNavKey(ev) {
			return true
		}
		if s.handlePathCompleteKey(ev) {
			return true
		}
		if s.handleComposerHistoryKey(ev) {
			return true
		}
		if origComposerKey != nil {
			return origComposerKey(n, ev)
		}
		return false
	}
	s.composerWrap.AddChild(s.composer.Node)
}

// statusBasisWidth is the flex basis of the activity text in the status
// bar: wide terminals give it all the room the resident segments leave, while
// narrow ones keep at least this much before the shrink phase runs.
const statusBasisWidth = 24

// The hint, the agents strip and the ctx meter follow width-driven rules so
// none of them changes while statuses change: the hint hides below
// statusHintMinWidth columns, and below statusMeterCompactBelow the meter
// drops to its compact width (label, bar and percentage only) so the
// activity keeps a readable share.
const (
	statusHintMinWidth      = 96
	statusMeterFullWidth    = 36
	statusMeterCompactWidth = 18
	statusMeterCompactBelow = 120
)

// updateMeterWidth applies the width-driven meter rule (see the constants)
// and re-renders the meter text for the new width.
func (s *Shell) updateMeterWidth(w int) {
	if s.meter == nil {
		return
	}
	width := statusMeterFullWidth
	compact := w < statusMeterCompactBelow
	if compact {
		width = statusMeterCompactWidth
	}
	if int(s.meter.Node.Style.Width.Value) != width {
		s.meter.Node.Style.Width = core.Px(width)
		s.meter.Node.MarkDirty()
	}
	if s.meterCompact != compact {
		s.meterCompact = compact
		if s.meterInfoSet {
			s.updateMeter(s.meterInfo)
		}
	}
}

// MountRoot returns the node the shell's chrome is mounted under: the App
// root for the one screen of a single-agent process, or the FrameHost the
// Options named - a hidden panel's frame, which its owner attaches to and
// detaches from the App root to show and hide the panel (tui2.Screens). A
// nil FrameHost therefore mounts the shell on the App root itself, where no
// screen switcher can hide it: owners of hidden panels must pass one.
func (s *Shell) MountRoot() *core.Node {
	if s == nil {
		return nil
	}
	return s.mountRoot
}

// buildStatus assembles the bottom status bar.
func (s *Shell) buildStatus(root *core.Node) {
	th := s.theme
	bar := core.NewNode("tui2.status.bar")
	s.statusBar = bar
	bar.Style.Direction = core.Row
	bar.Style.AlignItems = core.AlignCenter
	bar.Style.Height = core.Px(1)
	bar.Style.FlexShrink = 0
	bar.Style.Padding = core.Symmetric(0, 1)
	bar.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Panel})
	}
	root.AddChild(bar)

	s.statusIcon = widgets.NewSpinner("tui2.status.icon", widgets.SpinnerOptions{
		Frames: []string{"\u25cf"},
		Style:  core.Style{Fg: th.Success, Bg: th.Panel},
	})
	s.statusIcon.Node.Style.Height = core.Px(1)
	s.statusIcon.Node.Style.FlexShrink = 0
	s.statusIcon.Node.Style.Margin = core.Insets{Right: 1}
	bar.AddChild(s.statusIcon.Node)

	// Without a label the button stays hidden (see SetBackAction).
	if label := strings.TrimSpace(s.opts.BackLabel); label != "" {
		s.SetBackAction(label, s.opts.OnBack)
	}

	s.statusText = widgets.NewText("tui2.status", widgets.TextOptions{
		Text:     "Ready",
		Style:    core.Style{Fg: th.Text, Bg: th.Panel},
		Wrap:     textutil.NoWrap,
		Truncate: true,
	})
	s.statusText.Node.Style.Height = core.Px(1)
	// The activity text has a fixed flex basis (independent of its length)
	// and grows into whatever the resident segments leave, so a long message
	// never pushes (or re-sizes) the hint, model, mode and ctx meter - it
	// truncates with an ellipsis inside its own segment instead, and the
	// fixed controls keep their width while statuses change. Only when the
	// terminal is too narrow for the resident segments plus this basis does
	// the usual shrink run (width-driven, never status-driven).
	s.statusText.Node.Style.Width = core.Px(statusBasisWidth)
	s.statusText.Node.Style.FlexGrow = 1
	s.statusText.Node.Style.FlexShrink = 1
	bar.AddChild(s.statusText.Node)

	// The fleet summary sits right of the activity text (hidden by default).
	s.fleetBadge = widgets.NewText("tui2.status.fleet", widgets.TextOptions{
		Text:     "",
		Style:    core.Style{Fg: th.Warning, Bg: th.Panel},
		Wrap:     textutil.NoWrap,
		Truncate: true,
	})
	s.fleetBadge.Node.Style.Height = core.Px(1)
	s.fleetBadge.Node.Style.FlexShrink = 0
	s.fleetBadge.Node.Style.Margin = core.Insets{Right: 1}
	s.fleetBadge.Node.Visible = false
	bar.AddChild(s.fleetBadge.Node)

	// Inbox badge (U2): the unread count with the top kind, click opens
	// /inbox. Hidden without unread items and on narrow terminals; its text
	// changes only when the inbox does (never while statuses change), so it
	// does not flicker per frame.
	s.inboxBadgeText = widgets.NewText("tui2.status.inbox", widgets.TextOptions{
		Style: core.Style{Fg: th.Accent, Bold: true, Bg: th.Panel},
		Wrap:  textutil.NoWrap,
	})
	s.inboxBadgeText.Node.Style.Height = core.Px(1)
	s.inboxBadgeText.Node.Style.FlexShrink = 0
	s.inboxBadgeText.Node.Style.Margin = core.Insets{Left: 1, Right: 1}
	s.inboxBadgeText.Node.Visible = false
	s.clickableSegment(s.inboxBadgeText, func(*core.Node) { s.OpenInbox() })
	bar.AddChild(s.inboxBadgeText.Node)

	// "N agents" segment: click opens the agent list; hidden without agents
	// or on narrow terminals (updateAgentsStripVisibility).
	s.agentsStrip = s.newAgentsStrip()
	bar.AddChild(s.agentsStrip.Node)

	s.sidebarToggleHint = widgets.NewText("tui2.status.shortcut", widgets.TextOptions{
		Text:  "ctrl+b sidebar",
		Style: core.Style{Fg: th.Muted, Bg: th.Panel, Dim: true},
		Wrap:  textutil.NoWrap,
	})
	s.sidebarToggleHint.Node.Style.Height = core.Px(1)
	s.sidebarToggleHint.Node.Style.FlexShrink = 0
	s.sidebarToggleHint.Node.Style.Margin = core.Insets{Left: 1}
	bar.AddChild(s.sidebarToggleHint.Node)

	// Model quick-switcher: click (or Enter) opens the anchored model dropdown;
	// the full filterable picker stays on Alt+M.
	s.modelText = widgets.NewText("tui2.status.model", widgets.TextOptions{
		Text:     "▾",
		Style:    core.Style{Fg: th.Accent, Bg: th.Panel},
		Wrap:     textutil.NoWrap,
		Truncate: true,
	})
	s.modelText.Node.Style.Height = core.Px(1)
	s.modelText.Node.Style.FlexShrink = 0
	s.modelText.Node.Style.MaxWidth = core.Px(20)
	s.modelText.Node.Style.Margin = core.Insets{Left: 1, Right: 1}
	s.clickableSegment(s.modelText, s.OpenModelDropdown)
	bar.AddChild(s.modelText.Node)

	s.modeText = widgets.NewText("tui2.status.mode", widgets.TextOptions{
		Style: core.Style{Fg: th.Warning, Bold: true, Bg: th.Panel},
		Wrap:  textutil.NoWrap,
	})
	s.modeText.Node.Style.Height = core.Px(1)
	s.modeText.Node.Style.FlexShrink = 0
	s.modeText.Node.Style.Margin = core.Insets{Left: 1, Right: 1}
	// Permission-mode switcher: click (or Enter) opens the anchored mode
	// dropdown; Shift+Tab keeps cycling.
	s.clickableSegment(s.modeText, s.OpenModeDropdown)
	bar.AddChild(s.modeText.Node)

	s.meter = widgets.NewMeter("tui2.status.meter", widgets.MeterOptions{
		Label:      "ctx",
		Style:      core.Style{Fg: th.Text, Bg: th.Panel},
		FillStyle:  core.Style{Fg: th.Success, Bg: th.Panel, Bold: true},
		TrackStyle: core.Style{Fg: th.Border, Bg: th.Panel},
	})
	s.meter.Node.Style.Width = core.Px(statusMeterFullWidth)
	s.meter.Node.Style.MinWidth = core.Px(statusMeterCompactWidth)
	// The status text's basis does not depend on its length, so the meter
	// only yields further when the terminal is too narrow even for the compact
	// layout - never because the activity message is long.
	s.meter.Node.Style.FlexShrink = 10
	bar.AddChild(s.meter.Node)
}

// SetComposerText replaces the composer's text (what typing would leave)
// and runs the change hooks (slash completion, mention strip).
func (s *Shell) SetComposerText(text string) {
	if s == nil || s.composer == nil {
		return
	}
	s.composer.SetValue(text)
	s.onComposerChange(text)
}

// ComposerText returns the composer's current text (the fleet checks it
// before moving the human off a panel they are typing in).
func (s *Shell) ComposerText() string {
	if s == nil || s.composer == nil {
		return ""
	}
	return s.composer.Value()
}

// DialogOpen reports whether the shell shows a top layer (dialog, picker,
// palette) - the fleet does not switch screens under an open dialog.
func (s *Shell) DialogOpen() bool {
	return s != nil && s.liveTopLayer() != nil
}

// UsageProbe returns the live usage probe for the shell's current selection:
// the resolver's answer when the host wired one (resolved on the calling
// goroutine, so the UI thread hands the probe goroutine a fixed endpoint),
// else UsageProvider, nil when the host wired neither. A panel without it
// shows no vendor usage row and /usage says it is unavailable.
func (s *Shell) UsageProbe() func() []UsageInfo {
	if s == nil {
		return nil
	}
	if s.opts.UsageResolver != nil {
		return s.opts.UsageResolver()
	}
	return s.opts.UsageProvider
}

// DiagnosticProbe runs kind/arg through the host's OnDiagnostic - the closure
// /cost, /evidence, /why ... go through - so a host can tell a panel whose
// diagnostics describe its own agent from one with none wired.
func (s *Shell) DiagnosticProbe(kind, arg string) (string, error) {
	if s == nil || s.opts.OnDiagnostic == nil {
		return "", fmt.Errorf("diagnostics are unavailable in this session")
	}
	return s.opts.OnDiagnostic(kind, arg)
}

func (s *Shell) bindKeys() {
	km := s.app.Keymap()
	type bindingDef struct {
		action, key, desc string
		on                func()
	}
	bindings := []bindingDef{
		{"palette.open", "ctrl+p", "Open command palette", s.OpenPalette},
		{"sidebar.toggle", "ctrl+b", "Toggle session sidebar", s.ToggleSidebar},
		{"sidebar.filter", "alt+f", "Filter sessions", s.FocusSidebarFilter},
		{"session.new", "ctrl+n", "New session", s.NewSession},
		{"chat.clear", "ctrl+l", "New session (legacy /clear)", s.NewSession},
		{"app.quit", "ctrl+q", "Quit ggcode", s.Quit},
		{"app.interrupt", "ctrl+c", "Cancel run / clear composer", s.handleInterrupt},
		{"mode.cycle", "shift+tab", "Cycle permission mode", s.handleModeCycleKey},
		{"find.open", "ctrl+f", "Find in transcript", s.OpenFind},
		{"history.open", "ctrl+r", "Prompt history", s.OpenHistory},
		{"effort.cycle", "ctrl+g", "Cycle reasoning effort", s.cycleReasoningEffort},
		{"transcript.toggle_last", "alt+e", "Expand/collapse last tool output", func() { s.ToggleLastExpandable() }},
		{"tool.output_panel", "ctrl+o", "Running tool: full output panel", s.OpenRunningToolOutput},
		{"tool.toggle_follow", "alt+p", "Running tool: pause/resume following output", func() { s.ToggleRunningToolFollow() }},
		{"tool.abort", "ctrl+x", "Running tool: abort the run", s.AbortRunningTool},
		{"session.prev", "alt+up", "Previous session", func() { s.CycleSession(-1) }},
		{"session.next", "alt+down", "Next session", func() { s.CycleSession(1) }},
		{"model.open", "alt+m", "Model picker", s.OpenModelPicker},
		{"image.preview_latest", "alt+i", "Preview latest image", s.OpenLatestImagePreview},
		{"toasts.open", "alt+t", "Notification history", s.OpenToastHistory},
		{"agents.open", "alt+a", "Agents & teams", s.OpenAgents},
		{"bookmark.toggle", "alt+b", "Bookmark latest response", func() {
			// In a fleet Alt+B opens the Board first - from every frame: the
			// Room and the Board hint Alt+B while this shell is hidden, and
			// the keymap eats the chord before their own handlers see it, so
			// the Board branch is app-level. The bookmark is the shell's own
			// action and stays gated on the shell being shown (hint audit
			// 2026-12-28).
			if s.opts.OnBoard != nil && s.opts.OnBoard() {
				return
			}
			if s.opts.IsVisible != nil && !s.opts.IsVisible() {
				return
			}
			s.toggleBookmarkLatest()
		}},
		{"fleet.room_toggle", "alt+r", "Room / last agent panel", func() {
			if s.opts.OnRoomToggle != nil {
				s.opts.OnRoomToggle()
			}
		}},
		{"message.copy_last", "alt+c", "Copy latest response", s.copyLastResponse},
		{"selection.copy", "ctrl+shift+c", "Copy selection", func() { s.app.CopySelection() }},
		{"clipboard.paste", "ctrl+v", "Paste image or text", s.pasteClipboard},
		{"transcript.page_up", "pgup", "Scroll up one page", func() {
			if s.liveTopLayer() == nil {
				s.scrollTranscriptPage(-1)
			}
		}},
		{"transcript.page_down", "pgdn", "Scroll down one page", func() {
			if s.liveTopLayer() == nil {
				s.scrollTranscriptPage(1)
			}
		}},
		{"transcript.top", "alt+home", "Scroll to top", func() {
			if s.liveTopLayer() == nil && s.list != nil {
				s.list.ScrollToTop()
				s.syncJumpBottom()
			}
		}},
		{"transcript.bottom", "alt+end", "Scroll to bottom", func() {
			if s.liveTopLayer() == nil && s.list != nil {
				s.list.ScrollToBottom()
				s.syncJumpBottom()
			}
		}},
	}
	defaults := make(map[string]string, len(bindings))
	s.keyBindings = make(map[string]string, len(bindings))
	s.keybindingOrder = make([]string, 0, len(bindings))
	s.keybindingDescriptions = make(map[string]string, len(bindings))
	for _, b := range bindings {
		km.Bind(b.key, b.action)
		// Every bound key is a local keypress for the inbox's "away" rule.
		on := b.on
		switch b.action {
		case "app.quit", "app.interrupt", "clipboard.paste", "selection.copy", "fleet.room_toggle", "bookmark.toggle":
			// App-level: live on every shell, shown or hidden (bookmark.toggle
			// gates its own bookmark branch above; handleInterrupt decides
			// itself what a hidden shell does with the chord).
		default:
			b.on = func() {
				if s.opts.IsVisible != nil && !s.opts.IsVisible() {
					return
				}
				on()
			}
		}
		km.On(b.action, func() { s.noteActivity(); b.on() })
		defaults[b.action] = b.key
		s.keyBindings[b.action] = b.key
		s.keybindingOrder = append(s.keybindingOrder, b.action)
		s.keybindingDescriptions[b.action] = b.desc
	}
	s.applyKeybindingOverrides(km, defaults)
}

func (s *Shell) scrollTranscriptPage(dir int) {
	if s.list == nil {
		return
	}
	page := s.list.Node.Bounds.H - 2
	if page < 1 {
		page = 10
	}
	s.list.ScrollBy(dir * page)
	s.syncJumpBottom()
}

// liveTopLayer returns the top modal layer when its node is still attached.
// Dialog.Close detaches immediately while layer reconciliation happens on the
// next navigator push/render, so a stale layer must not block opening a new
// modal from a palette command.
func (s *Shell) liveTopLayer() *opentui.Layer {
	top := s.app.TopLayer()
	if top == nil || top.Node == nil || top.Node.ParentNode == nil {
		return nil
	}
	return top
}

// InterruptMeansQuit, set by the fleet host, reports whether Ctrl+C should
// arm quit directly even while the shell runs a turn: on the Room screen the
// home shell's turn is the Room host's wake, invisible there, and the owner
// expects two Ctrl+C to leave the TUI from the Room as from the home screen
// (2026-12-29). Read on the UI loop; nil means the home-screen behaviour
// (a running turn is cancelled first).
func (s *Shell) InterruptMeansQuit() func() bool { return s.interruptMeansQuit }

// SetInterruptMeansQuit installs the predicate InterruptMeansQuit reports.
func (s *Shell) SetInterruptMeansQuit(fn func() bool) { s.interruptMeansQuit = fn }

// TunnelRunState reports the shell's current busy flag and status-line text so
// remote approval bridges can push an accurate post-decision state update.
func (s *Shell) TunnelRunState() (busy bool, status string) {
	if s == nil {
		return false, ""
	}
	if s.statusText != nil {
		status = s.statusText.Value
	}
	return s.running, status
}

// App returns the underlying opentui application.
// SetAgentLabel renames the agent in the dialog titles ("Permission required
// · x"): a Room seat's id (its LAN identity) changes with set_identity, and
// the panel's title follows (seat ids, owner ruling 2027-01-01).
func (s *Shell) SetAgentLabel(label string) {
	s.opts.AgentLabel = strings.TrimSpace(label)
}

// SetBackAction shows (label non-empty) or hides the status-bar back button
// that returns to the fleet screen. The fleet host calls it when the fleet
// grows to several agents or shrinks back to one.
func (s *Shell) SetBackAction(label string, fn func()) {
	label = strings.TrimSpace(label)
	if s.backButton == nil {
		if label == "" {
			return
		}
		th := s.theme
		back := widgets.NewButton("tui2.status.back", widgets.ButtonOptions{
			Label: label,
			Style: core.Style{Fg: th.Accent, Bg: th.Panel},
			Hover: core.Style{Fg: th.Bg, Bg: th.Accent},
		})
		back.Node.Style.Height = core.Px(1)
		back.Node.Style.FlexShrink = 0
		back.Node.Style.Margin = core.Insets{Right: 1}
		back.Node.Visible = false
		s.insertStatusLeading(back.Node)
		s.backButton = back
	}
	s.backButton.SetLabel(label)
	s.backButton.OnClick = fn
	s.backButton.Node.Visible = label != "" && fn != nil
	s.backButton.Node.MarkDirty()
}

// insertStatusLeading puts a node right after the status icon - the leading
// position the back button takes when a shell is built with a BackLabel - so
// a button shown later through SetBackAction (the home shell, whose label
// arrives with the first roster refresh) lands where every seat's does.
// Owner report 2027-01-01: the home's "← Room" sat at the far right of the
// status bar while every seat's sat at the far left.
func (s *Shell) insertStatusLeading(child *core.Node) {
	if child.ParentNode != nil {
		child.ParentNode.RemoveChild(child)
	}
	child.ParentNode = s.statusBar
	nodes := make([]*core.Node, 0, len(s.statusBar.ChildNodes)+1)
	nodes = append(nodes, s.statusBar.ChildNodes...)
	at := min(1, len(nodes))
	nodes = append(nodes[:at], append([]*core.Node{child}, nodes[at:]...)...)
	s.statusBar.ChildNodes = nodes
	s.statusBar.MarkDirty()
}

// BindKeys re-registers this shell's shortcuts on the shared App keymap. With
// several shells on one App only the shown shell must own the keys, so the
// host calls this right after showing the shell's frame.
func (s *Shell) BindKeys() { s.bindKeys() }

// FocusComposer moves keyboard focus to the composer.
func (s *Shell) FocusComposer() { s.app.Focus(s.composer.Node) }

// StatusProviders exposes the process-level status sources (IM adapters, the
// local WebUI URL, the mobile share, the etunnel) so a seat shell can mirror
// them in its sidebar: the process runs these for every agent, and "WebUI
// unavailable" on an agent panel read as if the WebUI had died (UX journey
// 2026-12-29). The seat's own commands still run on the host.
func (s *Shell) StatusProviders() (im func() []IMAdapterInfo, webuiURL func() string, share func() string, et func() ETunnelStatus) {
	if s == nil {
		return nil, nil, nil, nil
	}
	return s.opts.IMProvider, s.opts.OnWebUIURL, s.opts.OnShareStatus, s.opts.OnETunnelStatus
}

// ResumeApprovals opens the next queued approval (if any) on the UI thread -
// the fleet host calls it when the shell becomes the foreground screen.
func (s *Shell) ResumeApprovals() { s.ui(func() { s.openNextApproval() }) }

// App returns the underlying opentui App.
func (s *Shell) App() *opentui.App { return s.app }

// Run starts the opentui event loop.
func (s *Shell) Run() error {
	defer s.flushPendingDraft()
	defer s.stopJumpBottom()
	defer s.StopSubagentIdleWake()
	defer s.StopLeaderInboxIdleWake()
	s.startSidebarUsage()
	defer s.stopSidebarUsage()
	defer func() {
		s.closedOnce.Do(func() {
			if s.closed != nil {
				close(s.closed)
			}
			// A statusline follow-up coalesced while the last refresh was in
			// flight must not spawn after the TUI is gone (#6215 review).
			s.statusLine.stop()
		})
	}()
	// The composer takes the keyboard as soon as the loop runs: startup
	// layers mount before the composer is attached and restore focus to
	// nothing when they go, so a human's first keystrokes went nowhere (UX
	// journey 2026-12-29: two Tabs were needed before typing worked).
	if !s.opts.NoFocus {
		s.app.Post(func() {
			if s.liveTopLayer() == nil && s.keyboardSide() {
				s.app.Focus(s.composer.Node)
			}
		})
	}
	return s.app.Run()
}

func (s *Shell) markdownOpts(text string) widgets.MarkdownOptions {
	return s.markdownOptsBase(text, core.Style{Fg: s.theme.Text})
}

// markdownOptsBase is markdownOpts around a custom base text style. Thinking
// blocks use it to render markdown in the muted colour instead of italics. The
// option set itself is markdownOptions (markdown_widget.go), shared with the
// Room stream; only the link click's feedback is the Shell's status line.
func (s *Shell) markdownOptsBase(text string, base core.Style) widgets.MarkdownOptions {
	return markdownOptions(text, base, s.theme, s.markdownLink)
}

// markdownLink is the transcript's link click: the URL goes to the clipboard
// and the status line says so.
func (s *Shell) markdownLink(url string) {
	if s.app.CopyText(url) {
		s.SetStatus("Copied link: " + url)
	}
}

// mutedMarkdownOpts tones a block down: muted base text with muted headings,
// bullets and links instead of the accent colours assistant prose gets. Code
// and inline code keep their colours so structure survives. Shared by thinking
// blocks (agent view and transcript), free-text system rows (digests, the
// autopilot end-of-run summary) and harness-injected user-turn segments.
func (s *Shell) mutedMarkdownOpts(text string) widgets.MarkdownOptions {
	th := s.theme
	opts := s.markdownOptsBase(text, core.Style{Fg: th.Muted})
	opts.HeadingStyle = core.Style{Fg: th.Muted, Bold: true}
	opts.BulletStyle = core.Style{Fg: th.Muted}
	opts.LinkStyle = core.Style{Fg: th.Muted, Underline: true}
	return opts
}

// toolMarkdownOpts is the tool-row tone for prose arguments (a message, a task
// brief; see toolpkg proseArgKeys): the body reads at full contrast like the
// other tool text, while headings, bullets and links stay muted so the row
// does not out-shout the transcript around it; code and inline code keep
// their colours. Measured and drawn with the same options (toolBodyMarkdown).
func (s *Shell) toolMarkdownOpts(text string) widgets.MarkdownOptions {
	th := s.theme
	opts := s.markdownOptsBase(text, core.Style{Fg: th.Text})
	opts.HeadingStyle = core.Style{Fg: th.Muted, Bold: true}
	opts.BulletStyle = core.Style{Fg: th.Muted}
	opts.LinkStyle = core.Style{Fg: th.Muted, Underline: true}
	return opts
}

const (
	composerIdlePlaceholder = "Message or /command\u2026  (enter send \u00b7 ctrl+j newline \u00b7 ctrl+p palette)"
	composerBusyPlaceholder = "Follow-up\u2026  (enter queues \u00b7 esc cancels run)"
)

func entryFromMessage(m Message) *Entry {
	switch strings.ToLower(m.Role) {
	case "user":
		return &Entry{Kind: EntryUser, Text: m.Text, Origin: m.Origin}
	case "assistant":
		return &Entry{Kind: EntryAssistant, Text: m.Text, Done: true}
	case "reasoning", "thinking":
		// Historical thinking is collapsed by default so restoring a long
		// session does not bury the visible answer; click expands it.
		return &Entry{Kind: EntryReasoning, Text: m.Text}
	case "tool", "tool_call", "function":
		// Restored rows go through the same category renderer as live rows.
		// The session log records no per-call timing, so StartedAt/Duration
		// stay zero and the header omits any duration. Persisted results are
		// fenced for the model (<untrusted_tool_output>); the fence is stripped
		// here so every consumer sees the tool's real output.
		return &Entry{
			Kind: EntryTool, Done: true,
			Tool: ToolState{
				ID: m.ToolID, Name: m.ToolName, Args: m.ToolArgs,
				Result: toolpkg.StripUntrustedOutput(m.ToolResult), IsError: m.ToolError,
			},
		}
	case "error":
		return &Entry{Kind: EntryError, Text: m.Text}
	default:
		return &Entry{Kind: EntrySystem, Text: m.Text}
	}
}

func (s *Shell) appendEntry(e *Entry, scroll bool) *Entry {
	e.ID = fmt.Sprintf("entry-%d", s.nextEntryID)
	s.nextEntryID++
	s.entries = append(s.entries, e)
	s.updateTranscriptVisibility()
	s.list.SetCount(len(s.entries))
	// D4 (S4#54): durable system rows also reach the mobile share. appendEntry
	// always runs on the UI goroutine; transient notices (appendSystemNotice)
	// are excluded because they are rewritten in place, never a real row.
	if e.Kind == EntrySystem && !e.notice {
		s.projectSystemRow(e.Text, !e.panelOnly)
	} else if e.Kind == EntryError && !e.notice {
		// A failed Room command ("Invalid reasoning effort") is an error row:
		// the Room must learn the failure too, not only the success path.
		s.mirrorConsoleRow(e.Text)
	}
	if scroll {
		s.list.ScrollToBottom()
	}
	return e
}

func (s *Shell) entryIndex(e *Entry) int {
	for i, cur := range s.entries {
		if cur == e {
			return i
		}
	}
	return -1
}

func (s *Shell) refreshEntry(e *Entry) {
	if idx := s.entryIndex(e); idx >= 0 {
		s.refreshRow(idx)
	}
}

// hidden reports whether the shell's frame is off screen: mounted on a
// FrameHost that is not attached to the App root, because another screen (the
// Room, another agent's panel) is the one shown (tui2.Screens). go-opentui lays
// out and draws the root tree only, so text work done for a hidden frame is
// thrown away; the shell keeps its content model current (entries are appended)
// and defers the layout part until the frame is shown again
// (flushDeferredLayout). A shell mounted on the App root itself is always
// visible. The keymap's counterpart is Options.IsVisible.
func (s *Shell) hidden() bool {
	return s.mountRoot != nil && s.mountRoot != s.app.Root() && s.mountRoot.ParentNode == nil
}

// refreshRow re-measures transcript row index after its content changed.
// VirtualList.Refresh measures eagerly (word wrap, table layout) for rows that
// were measured before; on a hidden shell that work is only remembered and
// applied when the frame is shown again (flushDeferredLayout).
func (s *Shell) refreshRow(index int) {
	if index < 0 {
		return
	}
	if s.hidden() {
		if s.pendingRefresh == nil {
			s.pendingRefresh = make(map[int]struct{})
		}
		s.pendingRefresh[index] = struct{}{}
		return
	}
	s.list.Refresh(index)
}

// reloadList replaces the transcript's rows and drops every cached height
// (VirtualList.Refresh would re-measure at the stale indices otherwise), so the
// deferred refreshes of a hidden shell go with them.
func (s *Shell) reloadList(n int) {
	s.pendingRefresh = nil
	s.list.Reload(n)
}

// flushDeferredLayout applies the layout work a hidden shell skipped, right
// before its list lays out: each changed row is re-measured once and the
// welcome-notice height is re-synced. It runs from the list's OnLayoutFunc,
// which go-opentui only calls for an attached frame.
func (s *Shell) flushDeferredLayout() {
	if len(s.pendingRefresh) > 0 {
		pending := s.pendingRefresh
		s.pendingRefresh = nil
		count := s.list.Count()
		for idx := range pending {
			if idx < count {
				s.list.Refresh(idx)
			}
		}
	}
	if s.noticesStale {
		s.noticesStale = false
		if s.layoutNotices(s.conversationStarted()) {
			s.list.Node.MarkDirty()
		}
	}
}

// appendSystemNotice renders a transient provider/agent status notice. When
// the previous notice is still the last transcript row it is rewritten in
// place; any other row in between (text, tool call, error, new turn) starts a
// fresh one so the notice stays next to the content it qualifies.
func (s *Shell) appendSystemNotice(text string) {
	if s.systemStatusEntry != nil && len(s.entries) > 0 && s.entries[len(s.entries)-1] == s.systemStatusEntry {
		s.systemStatusEntry.Text = text
		s.refreshEntry(s.systemStatusEntry)
		return
	}
	s.systemStatusEntry = s.appendEntry(&Entry{Kind: EntrySystem, Text: text, Done: true, notice: true}, false)
}

// syncJumpBottom toggles the "jump to latest" hotspot: it is visible whenever
// the transcript is scrolled away from its newest row and hidden again once the
// list follows the bottom (wheel/scrollbar scrolls land inside the list, so
// this runs from a slow UI ticker and right after keyboard scrolls).
func (s *Shell) syncJumpBottom() {
	if s.jumpBottom == nil || s.list == nil {
		return
	}
	if s.list.Node.Visible && !s.conversationStarted() && s.layoutNotices(false) {
		s.list.Node.MarkDirty()
	}
	away := s.list.Node.Visible && s.list.MaxOffset() > 0 && s.list.Offset() < s.list.MaxOffset()
	if s.jumpBottom.Node.Visible == away {
		return
	}
	s.jumpBottom.Node.Visible = away
	s.jumpBottom.Node.MarkDirty()
}

// layoutNotices sizes the transcript list while the welcome hint is up: it
// shows only startup notices at their natural height so the hint stays
// centered in the pane below them. A VirtualList measures to zero, so
// FlexGrow alone would collapse it; the height is re-synced by the UI
// ticker because a resize re-wraps the notices. Once a conversation has
// started the list takes the whole pane again.
func (s *Shell) layoutNotices(started bool) bool {
	changed := false
	if started {
		if s.list.Node.Style.FlexGrow != 1 {
			s.list.Node.Style.FlexGrow = 1
			changed = true
		}
		if s.list.Node.Style.Height != core.Auto() {
			s.list.Node.Style.Height = core.Auto()
			changed = true
		}
		return changed
	}
	if s.list.Node.Style.FlexGrow != 0 {
		s.list.Node.Style.FlexGrow = 0
		changed = true
	}
	if s.hidden() {
		// Off screen there is nothing to size: the notices are re-measured when
		// the frame is shown again (flushDeferredLayout).
		s.noticesStale = true
		return changed
	}
	w := s.list.Node.Bounds.W
	if w <= 0 {
		w = 80
	}
	h := 2 // the list's top padding plus one spare row, so the scrollbar stays hidden
	for i := range s.entries {
		h += s.entryHeight(i, w)
	}
	if s.list.Node.Style.Height != core.Px(h) {
		s.list.Node.Style.Height = core.Px(h)
		changed = true
	}
	return changed
}

// jumpToLatest scrolls the transcript back to its newest row and resumes
// following the output.
func (s *Shell) jumpToLatest() {
	if s.list == nil {
		return
	}
	s.list.ScrollToBottom()
	s.syncJumpBottom()
}

func (s *Shell) stopJumpBottom() {
	if s.jumpStop != nil {
		s.jumpStop()
		s.jumpStop = nil
	}
}

// conversationStarted reports whether the transcript holds anything a
// user or the model produced. Startup notices (EntrySystem) alone leave
// the welcome hint up: they are not a conversation, and hiding the hint
// behind a lone notice left a new session looking empty.
func (s *Shell) conversationStarted() bool {
	for _, e := range s.entries {
		if e.Kind != EntrySystem {
			return true
		}
	}
	return false
}

func (s *Shell) updateTranscriptVisibility() {
	has := len(s.entries) > 0
	started := s.conversationStarted()
	changed := false
	if s.welcomeWrap != nil && s.welcomeWrap.Visible == started {
		s.welcomeWrap.Visible = !started
		changed = true
	}
	if s.list != nil && s.list.Node.Visible != has {
		s.list.Node.Visible = has
		changed = true
	}
	if s.list != nil && s.layoutNotices(started) {
		changed = true
	}
	s.syncJumpBottom()
	if changed {
		if s.welcomeWrap != nil {
			s.welcomeWrap.MarkDirty()
		}
		if s.list != nil {
			s.list.Node.MarkDirty()
		}
	}
}

// AppendMessage adds a transcript row and keeps the list stuck to the bottom.
func (s *Shell) AppendMessage(m Message) {
	if e := restoredEntry(m); e != nil {
		s.appendEntry(e, true)
	}
	s.syncTodosFromTool(m.ToolName, m.ToolArgs)
}

// statusQueuedSuffixKey is the suffix statusDisplay appends to a literal status
// while a run is in flight with prompts queued ("Thinking\u2026 \u00b7 1 queued",
// F4): a catalog key whose %d verb takes the live count, rendered at draw time
// like a SetStatusf pair (F6 - until then it was an English fmt.Sprintf
// sentence with no catalog entry). The English rendering is the pre-F6
// sentence byte for byte, so the F4 / F5 real-flow pins stay identical in
// English. The catalogs spell the separator as the literal U+00B7 character,
// the same Go value as this escape.
const statusQueuedSuffixKey = " \u00b7 %d queued"

// SetStatus updates the bottom status line. text is kept raw in statusRaw - the
// catalog key, or a formatted sentence - so a live /lang switch can re-translate
// it (SetLanguage); the queued follow-up count is a suffix statusDisplay adds
// at render time, never part of statusRaw (#6286 note 1: folded in before the
// store, it made the raw value a non-key and the line stayed in the old
// language for as long as prompts were queued). A status that carries a count
// of its own goes through SetStatusf.
// SetFleetBadge shows a fleet summary in the status bar ("2 working · ① 3 · ⚠ 1 · Alt+R Room");
// empty hides it. Must run on the UI thread.
func (s *Shell) SetFleetBadge(text string) {
	if s.fleetBadge == nil {
		return
	}
	text = strings.TrimSpace(text)
	s.fleetBadge.SetText(text)
	s.fleetBadge.Node.Visible = text != ""
	s.fleetBadge.Node.MarkDirty()
}

// SetStatus shows a transient status text.
func (s *Shell) SetStatus(text string) { s.setStatus(text, "", 0) }

// SetStatusf is SetStatus for a status line that names the queue with its own
// count: key is an exact catalog key carrying one %d verb ("Waiting \u00b7 %d
// queued") and n the count to render into it. A formatted sentence cannot be
// re-translated after the fact, so the key is stored raw exactly like a
// literal status and the count beside it (statusFmt / statusArg);
// statusDisplay renders both at draw time, which is what lets a live /lang
// switch re-translate the key and keep the count (#6293 review note 7: the two
// queue-naming lines were fmt.Sprintf English sentences, passed through the
// "queued" guard as before and stayed English in every language). Every
// catalog value keeps the verb (TestCatalogKeyParity), so the translated key
// takes the count too.
func (s *Shell) SetStatusf(key string, n int) { s.setStatus(key, key, n) }

// setStatus stores a literal status (fmtKey "", n ignored) or a SetStatusf
// pair (fmtKey == raw) and renders the line.
func (s *Shell) setStatus(raw, fmtKey string, n int) {
	if s.statusText == nil {
		return
	}
	s.statusRaw, s.statusFmt, s.statusArg = raw, fmtKey, n
	s.statusText.SetText(s.statusDisplay())
	if w, _ := s.app.Size(); w > 0 {
		s.updateShortcutHint(w)
	}
}

// statusDisplay is the status line as rendered: the raw status translated for
// the current language, with the live queued follow-up count appended while a
// run is in flight. The count is read on every render (SetStatus, SetLanguage)
// rather than folded into statusRaw, so the raw value stays an exact catalog
// key. The suffix is a catalog key of its own (statusQueuedSuffixKey, F6): the
// translated key takes the count at draw time, so a live /lang switch
// re-translates it with the line - until F6 it was an English sentence that
// stayed English in every language. The two lines that name the queue
// themselves ("Waiting \u00b7 %d queued" when a prompt is queued, "Interrupted
// \u00b7 %d queued" on a drain) come through SetStatusf: the count is rendered
// into the translated key, and the suffix is never appended to them - they
// carry it already. TunnelRunState hands this rendered line to remote
// approval bridges, so they see the count too.
func (s *Shell) statusDisplay() string {
	text := s.trUI(s.statusRaw)
	if s.statusFmt != "" {
		return fmt.Sprintf(text, s.statusArg)
	}
	if n := s.queuedCount(); s.running && n > 0 && !strings.Contains(strings.ToLower(s.statusRaw), "queued") {
		text += fmt.Sprintf(s.trUI(statusQueuedSuffixKey), n)
	}
	return text
}

// Running reports whether a turn is in flight.
func (s *Shell) Running() bool { return s.running }

// SubmitCron handles a scheduled-job firing. Unlike a human submission, the
// prompt is agent-authored: the transcript gets a "[cron] firing" system row,
// the prompt itself never appears as a user message, and a busy agent queues
// it silently (or skips it when queue_if_busy is false), matching legacy TUI.
// SubmitCron handles a scheduled-job firing when only the prompt is known
// (tests and callers without job metadata). The scheduler's runtime wiring
// uses SubmitCronJob so the result can be attributed to its job.
func (s *Shell) SubmitCron(text string, queueIfBusy bool) {
	s.SubmitCronJob(text, queueIfBusy, CronTurnInfo{})
}

// SubmitCronJob handles a scheduled-job firing. Unlike a human submission, the
// prompt is agent-authored: the transcript gets a "[cron] firing" system row
// ("[intention] firing" when meta names a fired intention), the prompt itself
// never appears as a user message, and a busy agent queues it silently (or
// skips it when queue_if_busy is false), matching legacy TUI. meta names the
// job (empty JobID = unknown); the turn it starts files a cron_result inbox
// item when it fails or a one-shot finishes while the user is away (U2).
func (s *Shell) SubmitCronJob(text string, queueIfBusy bool, meta CronTurnInfo) {
	if s == nil || strings.TrimSpace(text) == "" {
		return
	}
	if meta.JobID == "" {
		meta = s.cronTurnInfoForPrompt(text)
	}
	tag := meta.tag()
	text = WithCronDocSyncReminder(text)
	s.ui(func() {
		prev := s.composerMode
		if prev != composerNormal {
			s.forceComposerMode(composerNormal)
			defer s.forceComposerMode(prev)
		}
		ts := time.Now().Format("15:04:05")
		if s.compacting || s.running {
			// A cron turn must never start concurrently with a run or a context
			// compaction (runBackendTurn would race the compactor); queue it like
			// a busy agent, or skip it when queueing is not allowed. The queue is
			// drained when the run or the compaction finishes.
			if !queueIfBusy {
				s.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf("[%s] skipped (agent busy) (%s)", tag, ts)}, true)
				return
			}
			s.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf("[%s] firing (queued) (%s)", tag, ts)}, true)
			s.queuedMu.Lock()
			info := meta
			s.queued = append(s.queued, queuedPrompt{text: text, hidden: true, origin: humanTurnOrigin, cron: &info, session: s.activeSess})
			s.queuedMu.Unlock()
			s.updateHeaderHint()
			s.emitQueueEvent("append", "")
			return
		}
		if s.backend == nil {
			s.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf("[%s] skipped (no model attached) (%s)", tag, ts)}, true)
			return
		}
		sysMsg := fmt.Sprintf("[%s] firing (%s)", tag, ts)
		s.appendEntry(&Entry{Kind: EntrySystem, Text: sysMsg}, true)
		if s.opts.OnCronFiring != nil {
			s.opts.OnCronFiring(sysMsg)
		}
		info := meta
		s.cronTurnPending = &info
		s.startTurn(text, nil)
	})
}

// SubmitExternal queues/submits a prompt from a background scheduler (cron)
// or another runtime source onto the UI thread. External prompts always go
// to the agent: they must not be captured by a chat or shell composer mode
// the human happens to have open.
func (s *Shell) SubmitExternal(text string) {
	s.SubmitExternalFrom("", text)
}

// SubmitExternalFrom is SubmitExternal for a prompt delivered by an IM adapter.
// The adapter name reaches OnUserPrompt as the prompt origin so the IM echo is
// not sent back to the very channel the message came from.
func (s *Shell) SubmitExternalFrom(adapter, text string) {
	if s == nil || strings.TrimSpace(text) == "" {
		return
	}
	s.ui(func() {
		prev := s.composerMode
		if prev != composerNormal {
			s.forceComposerMode(composerNormal)
			defer s.forceComposerMode(prev)
		}
		s.promptSourceAdapter = adapter
		defer func() { s.promptSourceAdapter = "" }()
		s.submitExternal(text, nil)
	})
}

// SubmitExternalFromResult is SubmitExternalFrom for remote senders that can
// be told why a prompt was not accepted. It returns a user-facing reason when
// the shell dropped the prompt (today: a context compaction is running) and ""
// once the prompt was submitted.
func (s *Shell) SubmitExternalFromResult(adapter, text string) string {
	return s.SubmitExternalContent(adapter, text, nil)
}

// SubmitExternalContent is SubmitExternalFromResult for remote senders whose
// message carries image blocks (WebUI chat uploads, mobile tunnel pictures, IM
// attachments). Images become pending attachments exactly like a pasted image
// and travel with the turn; a message that only contains images still starts a
// turn with a neutral prompt instead of being dropped silently.
func (s *Shell) SubmitExternalContent(adapter, text string, blocks []provider.ContentBlock) string {
	if s == nil {
		return ""
	}
	text = strings.TrimSpace(text)
	var imgs []attachedImage
	var rejected []string
	for _, blk := range blocks {
		if blk.Type != "image" || strings.TrimSpace(blk.ImageData) == "" {
			continue
		}
		img, err := attachedImageFromBlock(blk)
		if err != nil {
			rejected = append(rejected, err.Error())
			continue
		}
		imgs = append(imgs, img)
	}
	return s.submitExternalImages(adapter, text, imgs, rejected, "Remote")
}

// SubmitExternalImages is SubmitExternalContent for a message whose images
// are files: the Room's attachments (a post that woke this seat with images,
// peers.ImagesFor). Each path is read like /image <path> (image.ReadFile) and
// travels with the turn exactly like a pasted image - the same
// buildTurnContent blocks and "[Attached image path(s)]" hint the home panel
// sends - so the model sees the image on this turn. A path that cannot be read
// is rejected with a notice in the panel and never blocks the turn: the text
// already carries the post's [image] markers. Returns "" once submitted (the
// SubmitExternalContent contract; the Room's wake does not read it back).
func (s *Shell) SubmitExternalImages(adapter, text string, paths []string) string {
	if s == nil {
		return ""
	}
	text = strings.TrimSpace(text)
	var imgs []attachedImage
	var rejected []string
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		img, err := ggimage.ReadFile(path)
		if err != nil {
			rejected = append(rejected, filepath.Base(path)+": "+err.Error())
			continue
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			abs = path
		}
		name := filepath.Base(abs)
		imgs = append(imgs, attachedImage{filename: name, sourcePath: abs, placeholder: ggimage.Placeholder(name, img), img: img})
	}
	return s.submitExternalImages(adapter, text, imgs, rejected, "Room")
}

// submitExternalImages is the shared tail of SubmitExternalContent and
// SubmitExternalImages: the images as pending attachments, the rejected ones
// as error entries (labelled by source: "Remote" / "Room"), the prompt
// through submitExternal on the UI thread, with the busy / abandoned contract
// SubmitExternalFromResult documents.
func (s *Shell) submitExternalImages(adapter, text string, imgs []attachedImage, rejected []string, source string) string {
	if text == "" && len(imgs) == 0 {
		if len(rejected) > 0 {
			return s.trUI("The image could not be read: ") + rejected[0]
		}
		return ""
	}
	reason := make(chan string, 1)
	// The UI callback may not run until after the caller's timeout. If it has
	// not claimed the request yet, abandon it; if it already started, report
	// success rather than telling the sender to retry a prompt that is about
	// to start (which would duplicate the message).
	var claimed, abandoned atomic.Bool
	s.ui(func() {
		if abandoned.Load() {
			return
		}
		claimed.Store(true)
		if s.compacting {
			reason <- s.trUI("Context is being compacted · please resend in a moment")
			return
		}
		prompt := text
		if prompt == "" {
			prompt = s.trUI("(image attached)")
		}
		for _, img := range imgs {
			s.appendEntry(&Entry{Kind: EntrySystem, Text: "Attached image: " + img.placeholder}, true)
		}
		for _, r := range rejected {
			s.appendEntry(&Entry{Kind: EntryError, Text: source + " image rejected: " + r}, true)
		}
		prev := s.composerMode
		if prev != composerNormal {
			s.forceComposerMode(composerNormal)
			defer s.forceComposerMode(prev)
		}
		s.promptSourceAdapter = adapter
		defer func() { s.promptSourceAdapter = "" }()
		s.submitExternal(prompt, imgs)
		reason <- ""
	})
	select {
	case r := <-reason:
		return r
	case <-time.After(2 * time.Second):
		if claimed.Load() {
			return ""
		}
		abandoned.Store(true)
		return s.trUI("The TUI is busy · please resend in a moment")
	}
}

// submitExternal runs the shared Submit path for a prompt that did not come from
// the composer (cron, LAN chat, IM, WebUI, mobile tunnel) without letting it
// take the human's in-progress composer state. Submit clears the composer and
// consumes pendingImages for the prompt it starts; for an external prompt that
// would wipe a half-typed message and attach the human's pasted images to
// somebody else's turn. The typed draft and the pasted images therefore stay
// in the composer for the human's own submission; only the images the external
// message carried travel with it.
func (s *Shell) submitExternal(text string, images []attachedImage) {
	var draft string
	if s.composer != nil {
		draft = s.composer.Value()
	}
	humanImages := s.pendingImages
	// The composer belongs to a session. An external slash command may switch
	// it synchronously under the submit (/new, /clear, /reset, /branch, /fork,
	// /rewind, /branch-switch <id> through the WebUI command bridge; /resume
	// opens the picker and switches later, outside submitExternal); the old
	// session's draft and images must then not be written under the new one.
	sess := s.activeSess
	s.pendingImages = append([]attachedImage(nil), images...)
	defer func() {
		if s.activeSess != sess {
			// Session switched under the submit: leave the new session's
			// composer as the command left it, but keep the human's draft with
			// the session it was typed in (Submit cleared that session's stored
			// draft before dispatching the command). The images the external
			// message carried belong to that command's turn, not to the new
			// session.
			s.pendingImages = nil
			if draft != "" && s.draftsEnabled() {
				_ = s.saveSessionDraft(sess, draft)
			}
			s.refreshPendingPreview()
			return
		}
		s.pendingImages = humanImages
		s.refreshPendingPreview()
		// Restore the draft only when Submit emptied the composer: a slash
		// command may have put its own text back (/edit), which must win.
		if s.composer != nil && draft != "" && strings.TrimSpace(s.composer.Value()) == "" {
			s.composer.SetValue(draft)
			// Submit dropped the stored draft; the change hook re-arms the
			// debounced save and the slash suggestions like typing would.
			s.onComposerChange(draft)
		}
	}()
	if s.compacting {
		// Submit would refuse it with a toast, and the sender - a LAN approve,
		// a queued prompt, cron - is not there to read the composer (L11): an
		// approved prompt that lands during a context compaction is queued
		// like a follow-up typed during a run and starts when the compaction
		// ends. The mirror fires now, as it does for a queued follow-up.
		if s.opts.OnUserPrompt != nil && text != "" {
			s.opts.OnUserPrompt(text, s.promptSourceAdapter)
		}
		s.recordHistory(text)
		s.queueFollowUp(text, images, humanTurnOrigin)
		return
	}
	s.Submit(text)
}

// queueFollowUp appends a prompt to the follow-up queue as a dimmed user row
// that starts automatically when the current turn (or compaction) ends - the
// path Enter takes while a turn runs, and an external prompt takes while a
// compaction runs. The caller owns the composer.
func (s *Shell) queueFollowUp(text string, imgs []attachedImage, origin string) {
	display := displayPromptWithImages(text, imgs)
	entry := s.appendEntry(&Entry{Kind: EntryUser, Text: display, Queued: true, Origin: origin}, true)
	s.appendImageRefsForAttachments(entry, imgs)
	s.queuedMu.Lock()
	s.queued = append(s.queued, queuedPrompt{text: text, entry: entry, images: imgs, display: display, origin: origin, session: s.activeSess})
	n := len(s.queued)
	s.queuedMu.Unlock()
	s.updateHeaderHint()
	s.emitQueueEvent("append", display)
	s.SetStatusf("Waiting \u00b7 %d queued", n)
	// A toast is a one-shot event (shown for three seconds, then kept as
	// pushed in the notification history), so it cannot re-translate on a
	// live /lang switch the way the status line does: the text is routed
	// through the catalog at emit time, in the current language (F6).
	s.toast(fmt.Sprintf(s.trUI("Queued \u00b7 %d waiting"), n), s.theme.Accent)
}

// forceComposerMode switches the composer mode even while a turn is running.
// enterComposerMode refuses that (the human may not change modes mid-turn),
// but an external prompt must reach the agent rather than being captured by
// the chat or shell mode the human left open.
func (s *Shell) forceComposerMode(mode composerMode) {
	if s == nil || s.composerMode == mode {
		return
	}
	s.composerMode = mode
	s.applyComposerModePrompt()
	if s.composer != nil {
		s.refreshComposerPlaceholder()
		s.composer.Node.MarkDirty()
	}
}

// Submit clears the composer and starts a turn on the backend (or forwards to
// the legacy OnSubmit hook / local echo when no backend is attached).
func (s *Shell) Submit(text string) {
	s.noteActivity()
	text = strings.TrimSpace(text)
	// Any submission re-arms the idle-report queue after a cancel silenced
	// it (#5700), so a cancelled run never leaves the wake permanently off.
	s.armIdleWake()
	// Same contract for the leader-inbox idle wake (3b).
	s.armLeaderWake()
	if text == "" && len(s.pendingImages) == 0 {
		s.clearDraftForSession(s.activeSess)
		return
	}
	// Before the OnUserPrompt mirror: a typed pairing code is not a prompt
	// and must not reach the model, the tunnel or the IM mirror (#6168).
	if s.composerMode == composerNormal && s.interceptIMPairingCode(text) {
		return
	}
	if s.opts.OnUserPrompt != nil && text != "" {
		s.opts.OnUserPrompt(text, s.promptSourceAdapter)
	}
	if s.composerMode == composerShell {
		s.clearDraftForSession(s.activeSess)
		s.hideSlashSuggestions()
		s.submitShellCommand(text)
		return
	}
	if s.composerMode == composerChat {
		s.clearDraftForSession(s.activeSess)
		s.hideSlashSuggestions()
		s.submitChatMessage(text)
		return
	}
	if s.compacting {
		s.toast(s.trUI("Compacting context \u00b7 please wait"), s.theme.Warning)
		return
	}
	s.clearDraftForSession(s.activeSess)
	s.hideSlashSuggestions()
	if strings.HasPrefix(text, "/") {
		// Clear before dispatch so commands like /edit or /history can put
		// new text back into the composer without it being wiped afterwards.
		s.composer.Clear()
		s.recordHistory(text)
		if s.handleSlashCommand(text) {
			return
		}
	}
	s.recordHistory(text)
	if s.running {
		// Queue follow-ups instead of rejecting them: the message shows up as
		// a dimmed user row and starts automatically when the current turn ends.
		imgs := s.takePendingImages()
		s.composer.Clear()
		s.queueFollowUp(text, imgs, humanTurnOrigin)
		return
	}
	imgs := s.takePendingImages()
	display := displayPromptWithImages(text, imgs)
	s.composer.Clear()
	entry := s.appendEntry(&Entry{Kind: EntryUser, Text: display, Origin: humanTurnOrigin}, true)
	s.appendImageRefsForAttachments(entry, imgs)
	if s.backend == nil {
		s.lastPrompt = text
		if s.opts.OnSubmit != nil {
			if strings.Contains(text, "@") {
				expanded, err := expandFileMentions(text, s.info().WorkingDir)
				if err != nil {
					// The turn never started: the images taken for it go back on the
					// composer so the human can retry (audit follow-up 6).
					s.restorePendingImages(imgs)
					s.appendEntry(&Entry{Kind: EntryError, Text: "Could not expand file mentions: " + err.Error()}, true)
					return
				}
				text = expanded
			}
			s.opts.OnSubmit(text)
		}
		return
	}
	s.startTurn(text, imgs)
}

// SetSubagentCanceler wires the sub-agent cancel cascade invoked by
// CancelRun (production: subMgr.CancelAll, see cmd/ggcode/tui2_open.go).
// Persistent swarm teams are deliberately NOT part of this hook: an
// interrupted turn must not tear down a team that survives across turns
// (#5856 persistent-team semantics).
func (s *Shell) SetSubagentCanceler(fn func()) {
	if s == nil {
		return
	}
	s.subagentCancelMu.Lock()
	s.subagentCanceler = fn
	s.subagentCancelMu.Unlock()
}

// cancelSubagents runs the wired sub-agent canceler, if any. Called from
// CancelRun after idle reports are silenced, so the cancelled children's
// terminal reports are dropped instead of waking the interrupted parent.
func (s *Shell) cancelSubagents() {
	if s == nil {
		return
	}
	s.subagentCancelMu.Lock()
	fn := s.subagentCanceler
	s.subagentCancelMu.Unlock()
	if fn != nil {
		fn()
	}
}

// cancelSubagentsAsync is cancelSubagents off the UI thread: the manager's
// CancelAll waits up to 5 s per agent for its runner to exit, and on the run
// loop nothing paints during that wait.
func (s *Shell) cancelSubagentsAsync() {
	if s == nil {
		return
	}
	s.subagentCancelMu.Lock()
	fn := s.subagentCanceler
	s.subagentCancelMu.Unlock()
	if fn != nil {
		safego.Go("tui2-cancel-subagents", fn)
	}
}

// SetAgentEventSink installs the optional fan-out target for sub-agent and
// swarm-teammate events (workstream 5b1). The runtime installer passes the
// WebUI bridge's BroadcastEvent once the bridge exists; without a WebUI the
// sink stays nil and every emit is a no-op, so TUI-only behaviour is
// unchanged. A nil fn clears the sink.
func (s *Shell) SetAgentEventSink(fn func(provider.StreamEvent)) {
	if s == nil {
		return
	}
	s.agentEventMu.Lock()
	s.agentEventSink = fn
	s.agentEventMu.Unlock()
}

// ResetAgentDone re-arms the subagent_done dedupe for one agent: the next
// EmitAgentDone for id reaches the sink again. A swarm teammate's ID is stable
// across tasks and the manager emits teammate_working before every task
// (internal/swarm/idle_runner.go), so the runtime calls this on that event -
// without it only the teammate's first task ever produced a done frame at a
// hosted WebUI (D9-3). A replayed idle for the SAME task carries no
// teammate_working in between and stays collapsed. Inert for a nil shell, an
// ID that was never recorded, and - like every emit - without a sink (delete
// on a nil map is a no-op).
func (s *Shell) ResetAgentDone(id string) {
	if s == nil {
		return
	}
	if id = strings.TrimSpace(id); id == "" {
		return
	}
	s.agentEventMu.Lock()
	delete(s.agentDoneSent, id)
	s.agentEventMu.Unlock()
}

// SetQueueEventSink installs the WebUI prompt-queue mirror (D4, S3#54
// S4#48 S6#50): every queue mutation then announces append/dequeue/drop/clear
// through fn. A nil fn clears the sink, so a TUI-only session is unaffected.
func (s *Shell) SetQueueEventSink(fn func(event, text string, count int)) {
	if s == nil {
		return
	}
	s.queueEventMu.Lock()
	s.queueEventSink = fn
	s.queueEventMu.Unlock()
}

// QueueSnapshot returns the visible queued prompts as display text, oldest
// first, as a fresh slice the caller may keep or mutate freely. It is safe to
// call from any goroutine (a hosted WebUI calls it from HTTP/WS goroutines):
// only queuedMu-guarded value fields are read, never the entry pointers, which
// belong to the UI goroutine. Hidden scheduler prompts are excluded on
// purpose - cron prompt text must not leave the TUI - so the length can be
// lower than the TUI header's "N queued", which counts them.
func (s *Shell) QueueSnapshot() []string {
	if s == nil {
		return []string{}
	}
	s.queuedMu.Lock()
	defer s.queuedMu.Unlock()
	out := make([]string, 0, len(s.queued))
	for i := range s.queued {
		if q := &s.queued[i]; !q.hidden {
			out = append(out, q.display)
		}
	}
	return out
}

// emitQueueEvent announces a queue mutation to the installed sink. It runs on
// the UI goroutine right after updateHeaderHint at each mutation site. text
// is the affected prompt's display text ("" for hidden prompts, for a
// clear - whose items are restored to the composer rather than announced -
// and for the drop of another session's stale entries);
// count is the full queue length including hidden entries - a WebUI with a
// snapshot function overrides it with the visible length.
func (s *Shell) emitQueueEvent(event, text string) {
	if s == nil {
		return
	}
	s.queueEventMu.Lock()
	sink := s.queueEventSink
	s.queueEventMu.Unlock()
	if sink == nil {
		return
	}
	sink(event, text, s.queuedCount())
}

// EmitAgentDelta fans out one live sub-agent/teammate text or reasoning
// chunk. Deltas are cumulative streaming fragments and may repeat; nothing is
// deduped here.
func (s *Shell) EmitAgentDelta(id, kind, text string) {
	s.emitAgentEvent(SubagentDeltaEvent(id, kind, text))
}

// EmitAgentDone fans out one completion frame for a sub-agent or teammate.
// The manager can report the same agent's completion twice (cancel then
// backfill), and a remote frontend must close the agent's stream only once,
// so done frames are emitted at most once per agent ID - until
// ResetAgentDone re-arms that ID for the agent's next task.
func (s *Shell) EmitAgentDone(id, result string, isError bool) {
	s.emitAgentEvent(SubagentDoneEvent(id, result, isError))
}

// emitAgentEvent forwards ev to the installed sink. Nil sink means nobody is
// listening (no WebUI): the call is a no-op and consumes no dedupe state, so a
// sink installed later still receives the next completion.
func (s *Shell) emitAgentEvent(ev provider.StreamEvent) {
	if s == nil {
		return
	}
	s.agentEventMu.Lock()
	sink := s.agentEventSink
	if sink == nil {
		s.agentEventMu.Unlock()
		return
	}
	if ev.Type == provider.StreamEventSubagentDone && ev.Subagent != nil {
		// Dedupe only addressable agents: an empty ID cannot be keyed and
		// must not collapse unrelated completions into a single frame.
		if id := strings.TrimSpace(ev.Subagent.ID); id != "" {
			if s.agentDoneSent == nil {
				s.agentDoneSent = make(map[string]bool)
			}
			if s.agentDoneSent[id] {
				s.agentEventMu.Unlock()
				return
			}
			s.agentDoneSent[id] = true
		}
	}
	s.agentEventMu.Unlock()
	// Call the sink outside the lock: it fans out to remote subscribers and
	// must never run under a Shell mutex.
	sink(ev)
}

// CancelRun cancels the in-flight turn and any follow-ups queued behind it.
// The sub-agent cancellation runs off the UI thread (see cancelSubagentsAsync)
// and the "Cancelling..." status is set before it, so the run loop stays live.
func (s *Shell) CancelRun() {
	s.cancelRun(true)
}

// cancelRun is CancelRun; Quit uses the synchronous form so the children are
// gone before the runtime's exit cleanup runs.
func (s *Shell) cancelRun(asyncSubagents bool) {
	if s.running && s.cancel != nil {
		s.cancelRequested = true
		// An interrupted parent must not be woken by a late idle report
		// (#5700 cancel-silence); results stay pollable via wait_agent and
		// the next user submission re-arms the wake.
		s.silenceIdleWake()
		// A cancelled leader must not be self-woken by a late worker report
		// either (3b); the reports stay queued for the turn-start feed.
		s.silenceLeaderWake()
		s.cancelQueued()
		s.cancel()
		// Cancelling the turn also stops that turn's sub-agents; the silent
		// idle reports above cover the reports their cancellation enqueues.
		s.SetStatus("Cancelling\u2026")
		if asyncSubagents {
			s.cancelSubagentsAsync()
		} else {
			s.cancelSubagents()
		}
	}
}

// Quit is the one graceful-exit path shared by Ctrl+Q, /quit and the SIGHUP
// handler (RequestQuit): an in-flight turn is cancelled first so the backend
// stops writing to the session, then the event loop stops and Run returns to
// the runtime's exit cleanup (session persist, lock release, ACP CloseAll).
func (s *Shell) Quit() {
	if s.running {
		s.cancelRun(false)
	}
	s.app.Quit()
}

// cancelQueued marks queued follow-up rows as cancelled and clears the queue.
// cancelQueued runs when a turn is cancelled: the typed follow-ups are put
// back into the composer (text before the current draft, images re-attached)
// instead of vanishing, as the legacy TUI did (S1#72). Hidden prompts
// (scheduler-written) stay queued for the next run, invisible by design.
func (s *Shell) cancelQueued() {
	s.queuedMu.Lock()
	queued := append([]queuedPrompt(nil), s.queued...)
	s.queued = nil
	for _, q := range queued {
		if q.hidden {
			s.queued = append(s.queued, q)
		}
	}
	s.queuedMu.Unlock()
	if len(queued) == 0 {
		return
	}
	var restored []string
	var restoredImgs []attachedImage
	for _, q := range queued {
		if q.hidden {
			continue
		}
		if strings.TrimSpace(q.text) != "" {
			restored = append(restored, strings.TrimSpace(q.text))
		}
		restoredImgs = append(restoredImgs, q.images...)
		if q.entry == nil {
			continue
		}
		q.entry.Queued = false
		q.entry.Cancelled = true
		s.refreshEntry(q.entry)
	}
	if len(restored) > 0 && s.composer != nil {
		pending := strings.Join(restored, "\n\n")
		draft := strings.TrimSpace(s.composer.Value())
		switch {
		case draft == "":
			s.composer.SetValue(pending)
		case draft == pending:
			// already there
		default:
			s.composer.SetValue(pending + "\n\n" + draft)
		}
		s.composer.Node.MarkDirty()
	}
	if len(restoredImgs) > 0 {
		s.pendingImages = append(s.pendingImages, restoredImgs...)
		s.refreshPendingPreview()
	}
	s.updateHeaderHint()
	s.emitQueueEvent("clear", "")
}

// updateHeaderHint refreshes the right-side header hint with the queue count.
// Both forms are catalog keys (F6): the count is rendered into the translated
// key here, and SetLanguage calls this on a live /lang switch, so the hint
// follows the language. (The header bar is no longer in the layout; the
// widget is kept for state and for the inbox badge refresh below.)
func (s *Shell) updateHeaderHint() {
	if s.headerHint == nil {
		return
	}
	text := s.trUI("ctrl+p commands")
	if n := s.queuedCount(); n > 0 {
		text = fmt.Sprintf(s.trUI("ctrl+p commands \u00b7 %d queued"), n)
	}
	// The unified inbox badge (U2) replaces the LAN unread count: LAN
	// messages are inbox items, so their unread count is a subset of it.
	text += s.inboxBadge()
	s.headerHint.SetText(text)
	s.headerHint.Node.MarkDirty()
	// The header bar is no longer in the layout; the status bar carries the
	// badge.
	s.updateInboxBadge()
}

// queuedCount is safe to call from the UI thread and the agent's
// interruption-handler goroutine.
func (s *Shell) queuedCount() int {
	s.queuedMu.Lock()
	defer s.queuedMu.Unlock()
	return len(s.queued)
}

// drainQueuedInterrupt is the agent-side queue drain. The agent calls it at
// every LLM iteration boundary (and at mid-tool checkpoints), so a queued
// follow-up is injected into the running conversation instead of waiting for
// the whole multi-step run to finish. The UI row is marked as delivered on the
// UI thread; the returned blocks are injected into the agent context here.
func (s *Shell) drainQueuedInterrupt(turn int) []provider.ContentBlock {
	if s == nil || int64(turn) != s.activeTurn.Load() {
		return nil
	}
	s.queuedMu.Lock()
	var hidden []queuedPrompt
	var next queuedPrompt
	found := false
	for len(s.queued) > 0 {
		candidate := s.queued[0]
		s.queued = s.queued[1:]
		if candidate.hidden {
			hidden = append(hidden, candidate)
			continue
		}
		next = candidate
		found = true
		break
	}
	// Hidden entries (cron prompts) wait for the next turn boundary; keep them
	// ahead of anything queued behind them without injecting them mid-turn.
	s.queued = append(hidden, s.queued...)
	s.queuedMu.Unlock()
	if !found {
		return nil
	}

	blocks := make([]provider.ContentBlock, 0, len(next.images)+1)
	for _, img := range next.images {
		if len(img.img.Data) == 0 {
			continue
		}
		fitted := ggimage.FitForModel(img.img)
		blocks = append(blocks, provider.ImageBlock(fitted.MIME, ggimage.EncodeBase64(fitted)))
	}
	if text := strings.TrimSpace(next.text); text != "" {
		blocks = append(blocks, provider.TextBlock(text))
	}
	if len(blocks) == 0 {
		// Never drop a queued item silently: put it back at the head.
		s.queuedMu.Lock()
		s.queued = append([]queuedPrompt{next}, s.queued...)
		s.queuedMu.Unlock()
		return nil
	}
	s.ui(func() {
		if next.entry != nil {
			next.entry.Queued = false
			next.entry.Cancelled = false
			s.refreshEntry(next.entry)
		}
		s.updateHeaderHint()
		s.emitQueueEvent("dequeue", next.display)
		if s.running {
			s.SetStatusf("Interrupted \u00b7 %d queued", s.queuedCount())
		}
	})
	return blocks
}

// startNextQueued promotes and starts the oldest queued follow-up, if any.
func (s *Shell) startNextQueued() bool {
	s.queuedMu.Lock()
	// A prompt queued for a session the user has since left must not fire
	// here, in a session it was never written for: the realistic case is a
	// hidden cron prompt that survived a cancel (cancelQueued keeps those)
	// followed by a session switch. Unstamped entries are never dropped. A
	// dropped visible row is marked cancelled like cancelQueued does.
	var stale []*Entry
	dropped := 0
	if s.activeSess != "" {
		kept := s.queued[:0]
		for _, q := range s.queued {
			if q.session != "" && q.session != s.activeSess {
				dropped++
				debug.Log("tui2", "queue: dropping stale prompt queued for session %s (active %s, hidden %v)", q.session, s.activeSess, q.hidden)
				if q.entry != nil {
					q.entry.Queued = false
					q.entry.Cancelled = true
					stale = append(stale, q.entry)
				}
				continue
			}
			kept = append(kept, q)
		}
		s.queued = kept
	}
	if len(s.queued) == 0 || s.running {
		s.queuedMu.Unlock()
		for _, e := range stale {
			s.refreshEntry(e)
		}
		s.updateHeaderHint()
		if dropped > 0 {
			s.emitQueueEvent("drop", "")
		}
		return false
	}
	next := s.queued[0]
	s.queued = s.queued[1:]
	s.queuedMu.Unlock()
	for _, e := range stale {
		s.refreshEntry(e)
	}
	if next.entry != nil {
		next.entry.Queued = false
		s.refreshEntry(next.entry)
	}
	if next.hidden {
		// A queued cron (or intention) prompt was announced as "firing
		// (queued)" when it was enqueued; mirror the real start now that the
		// run is actually beginning, matching SubmitCronJob's immediate path.
		tag := CronTurnInfo{}.tag()
		if next.cron != nil {
			tag = next.cron.tag()
		}
		sysMsg := fmt.Sprintf("[%s] firing (%s)", tag, time.Now().Format("15:04:05"))
		s.appendEntry(&Entry{Kind: EntrySystem, Text: sysMsg}, true)
		if s.opts.OnCronFiring != nil {
			s.opts.OnCronFiring(sysMsg)
		}
	}
	s.updateHeaderHint()
	if dropped > 0 {
		s.emitQueueEvent("drop", "")
	}
	s.emitQueueEvent("dequeue", next.display)
	s.cronTurnPending = next.cron
	s.startTurnAs(next.text, next.images, next.origin)
	return true
}

func (s *Shell) toast(msg string, fg core.Color) {
	if s.app == nil || msg == "" {
		return
	}
	s.recordToast(msg, fg)
	s.app.ShowToast(opentui.ToastOptions{
		Message:     msg,
		Duration:    3 * time.Second,
		Style:       core.Style{Fg: s.theme.Text, Bg: s.theme.Surface},
		BorderStyle: core.Style{Fg: fg},
	})
}

func (s *Shell) ui(fn func()) {
	if fn == nil {
		return
	}
	if s.closed != nil {
		select {
		case <-s.closed:
			return
		default:
		}
	}
	select {
	case <-s.app.Ready():
		if s.closed != nil {
			select {
			case <-s.closed:
				return
			default:
			}
		}
		s.app.Post(fn)
	default:
		fn()
	}
}

func (s *Shell) startSpinner() {
	if s.spinnerStop != nil {
		return
	}
	s.statusIcon.Frames = widgets.DefaultSpinnerFrames()
	s.statusIcon.Style = core.Style{Fg: s.theme.Accent, Bg: s.theme.Panel}
	s.statusIcon.Node.MarkDirty()
	s.spinnerStop = s.app.AddTicker(90*time.Millisecond, func(time.Time) {
		if s.running || s.compacting {
			s.statusIcon.Advance()
			if s.running && s.composer != nil {
				s.composer.Placeholder = s.busyPlaceholderText()
				s.composer.Node.MarkDirty()
			}
		}
	})
	// Separate ticker for the "running 12s" elapsed suffix: it refreshes only
	// still-running tool rows, so a long call does not re-render the whole
	// transcript every tick (elapsedTickInterval; 1s in production).
	interval := s.elapsedTickInterval
	if interval <= 0 {
		interval = time.Second
	}
	s.elapsedStop = s.app.AddTicker(interval, func(time.Time) {
		s.refreshRunningToolRows()
		s.refreshOpenReasoningRows()
	})
}

func (s *Shell) busyPlaceholderText() string {
	frames := widgets.DefaultSpinnerFrames()
	frame := frames[0]
	if s.statusIcon != nil && len(s.statusIcon.Frames) > 0 {
		frames = s.statusIcon.Frames
		frame = frames[s.statusIcon.Frame()%len(frames)]
	}
	return frame + " " + s.trUI(composerBusyPlaceholder)
}

func (s *Shell) stopSpinner() {
	if s.spinnerStop != nil {
		s.spinnerStop()
		s.spinnerStop = nil
	}
	if s.elapsedStop != nil {
		s.elapsedStop()
		s.elapsedStop = nil
	}
	if s.statusIcon != nil {
		s.statusIcon.Frames = []string{"\u25cf"}
		s.statusIcon.SetFrame(0)
		s.statusIcon.Style = core.Style{Fg: s.theme.Success, Bg: s.theme.Panel}
		s.statusIcon.Node.MarkDirty()
	}
}

// handleModeCycleKey dispatches Shift+Tab: with a modal open it traverses
// focus inside the dialog; otherwise it cycles the permission mode.
func (s *Shell) handleModeCycleKey() {
	if s.liveTopLayer() != nil {
		s.app.CycleFocus(-1)
		return
	}
	s.cycleMode()
}

// cycleMode switches the live permission mode (supervised <-> bypass).
func (s *Shell) cycleMode() {
	if s.liveTopLayer() != nil {
		return
	}
	if s.backend == nil {
		s.toast("No permission policy is attached", s.theme.Warning)
		return
	}
	mc, ok := s.backend.(ModeController)
	if !ok {
		s.toast("Permission mode is not switchable in this session", s.theme.Warning)
		return
	}
	mode, err := mc.CyclePermissionMode()
	if err != nil {
		s.toast(err.Error(), s.theme.Danger)
		return
	}
	s.updateInfo()
	label := strings.ToUpper(strings.TrimSpace(mode))
	if label == "" {
		label = "DEFAULT"
	}
	fg := s.theme.Success
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "bypass":
		fg = s.theme.Warning
	case "plan":
		fg = s.theme.Cyan
	}
	s.toast("Permission mode: "+label, fg)
	s.SetStatus("Permission mode: " + label)
}

// cycleReasoningEffort cycles auto/low/medium/high via the backend.
func (s *Shell) cycleReasoningEffort() {
	if s.liveTopLayer() != nil {
		return
	}
	if s.compacting {
		s.toast(s.trUI("Compacting context \u00b7 please wait"), s.theme.Warning)
		return
	}
	if s.backend == nil {
		s.toast("No model is attached", s.theme.Warning)
		return
	}
	rc, ok := s.backend.(ReasoningEffortController)
	if !ok {
		s.toast("Reasoning effort is not supported in this session", s.theme.Warning)
		return
	}
	effort, ok := rc.CycleReasoningEffort()
	if !ok {
		s.toast("Reasoning effort is not supported by this model", s.theme.Warning)
		return
	}
	label := strings.ToLower(strings.TrimSpace(effort))
	if label == "" {
		label = "auto (adaptive)"
	}
	s.toast("Reasoning effort: "+label, s.theme.Cyan)
	s.ProjectSystemLine("Reasoning effort: " + label)
	s.SetStatus("Reasoning effort: " + label)
}

// CycleSession activates the next/previous sidebar session, wrapping around.
func (s *Shell) CycleSession(delta int) bool {
	if delta == 0 || len(s.sessions) == 0 {
		return false
	}
	if s.running {
		s.toast(s.trUI("Run in progress \u00b7 esc to cancel"), s.theme.Warning)
		return false
	}
	if s.liveTopLayer() != nil || s.approval != nil {
		return false
	}
	if len(s.sessions) < 2 {
		s.toast("No other sessions", s.theme.Muted)
		return false
	}
	idx := 0
	for i, sess := range s.sessions {
		if sess.ID == s.activeSess {
			idx = i
			break
		}
	}
	next := (idx + delta) % len(s.sessions)
	if next < 0 {
		next += len(s.sessions)
	}
	return s.SelectSession(s.sessions[next].ID)
}

// ToggleLastExpandable expands or collapses the newest tool/thinking row so
// keyboard-only users get the same detail toggle as mouse clicks.
func (s *Shell) ToggleLastExpandable() bool {
	if s.liveTopLayer() != nil {
		return false
	}
	for i := len(s.entries) - 1; i >= 0; i-- {
		e := s.entries[i]
		if e.Kind != EntryTool && e.Kind != EntryReasoning && e.Kind != EntrySubagent {
			continue
		}
		expanded := false
		what := "thinking"
		if e.Kind == EntryTool {
			what = toolDisplayLabel(e.Tool.Name, e.Tool.Args)
			e.Tool.Expanded = !e.Tool.Expanded
			expanded = e.Tool.Expanded
		} else if e.Kind == EntrySubagent {
			what = "agent " + e.Agent.ID
			if e.Agent.Name != "" {
				what = "agent " + e.Agent.Name
			}
			e.Agent.Expanded = !e.Agent.Expanded
			if st := s.agents[e.Agent.ID]; st != nil {
				st.Expanded = e.Agent.Expanded
			}
			expanded = e.Agent.Expanded
		} else {
			e.Expanded = !e.Expanded
			expanded = e.Expanded
		}
		s.refreshRow(i)
		s.list.ScrollToIndex(i)
		action := "Collapsed"
		if expanded {
			action = "Expanded"
		}
		s.SetStatus(fmt.Sprintf("%s %s row", action, what))
		return true
	}
	s.toast("No tool, thinking or agent row to expand", s.theme.Muted)
	return false
}

// ToggleSidebar shows or hides the session sidebar.
func (s *Shell) ToggleSidebar() {
	if s.liveTopLayer() != nil {
		return
	}
	s.autoSidebarHidden = false
	s.sidebarShown = !s.sidebarShown
	s.sidebarWrap.Visible = s.sidebarShown
	s.sidebarWrap.MarkDirty()
	s.app.RequestRender()
}

// SetSessions replaces the sidebar entries and active session.
func (s *Shell) SetSessions(list []SessionSummary, activeID string) {
	s.sessions = append([]SessionSummary(nil), list...)
	prev := s.activeSess
	if activeID != "" {
		s.activeSess = activeID
	}
	if len(s.sessions) == 0 {
		id := s.activeSess
		if id == "" {
			id = s.opts.SessionName
		}
		title := s.opts.SessionName
		if title == "" {
			title = "default"
		}
		s.sessions = []SessionSummary{{ID: id, Title: title, Detail: s.sessionDetail(), UpdatedAt: time.Now()}}
	}
	if s.activeSess == "" {
		s.activeSess = s.sessions[0].ID
	}
	// The session-wide "allow" memory belongs to the session it was granted in
	// ("until the session ends"). Installing another active id is a session
	// switch whichever host callback asked for it (/new, a branch switch, the
	// replacement after a delete), so it starts clean exactly like
	// selectSession; a same-id refresh (list reload, pin, model switch) keeps it.
	if s.activeSess != prev {
		s.resetProjectAllows()
	}
	// A real switch changes the provider the usage row must describe; probe
	// it now rather than at the next tick (a restored session bound to another
	// vendor showed the previous one's quota for up to a minute).
	if prev != "" && prev != s.activeSess {
		s.RefreshUsage()
	}
	s.rebuildSidebar()
	s.updateHeader()
}

// SetMessages replaces the transcript with a fresh set of messages (used when
// resuming or switching sessions). It is ignored while a turn is running.
// The transcript-bound inbox items (subagent_done / leader_report) resolve
// with the transcript their open target pointed at.
// AppendSystemNote shows a host-side notice (for example the resume
// reconciliation after a task board restore) in the transcript; safe off the
// UI thread.
func (s *Shell) AppendSystemNote(text string) {
	if s == nil || strings.TrimSpace(text) == "" {
		return
	}
	s.ui(func() { s.appendEntry(&Entry{Kind: EntrySystem, Text: text}, true) })
}

func (s *Shell) SetMessages(msgs []Message) {
	if s.running {
		return
	}
	s.invalidateTranscriptTail()
	s.entries = nil
	s.currentAssistant = nil
	s.currentReasoning = nil
	s.pendingImages = nil
	s.seenImages = nil
	s.refreshComposerPlaceholder()
	s.nextEntryID = 0
	s.resetHistoryFromMessages(msgs)
	s.lastPrompt = lastUserPromptFromMessages(msgs)
	for _, m := range msgs {
		if e := restoredEntry(m); e != nil {
			e.ID = fmt.Sprintf("entry-%d", s.nextEntryID)
			s.nextEntryID++
			s.entries = append(s.entries, e)
		}
	}
	s.detectImagesInEntries(0, len(s.entries), false)
	s.reloadList(len(s.entries))
	s.updateTranscriptVisibility()
	if len(s.entries) > 0 {
		s.list.ScrollToBottom()
	}
	s.replayTodosFromMessages(msgs)
	s.refreshSidebarTodos()
	s.updateInfo()
	// Report items point at rows of the transcript just replaced (a session
	// switch, a new session, a branch); see resolveReportItemsNow.
	s.resolveReportItemsNow()
}

// SelectSession activates the sidebar entry with id, invokes OnSessionSelect,
// and updates the header/status.
func (s *Shell) SelectSession(id string) bool {
	return s.selectSession(id, false)
}

// RequestApproval shows the local approval dialog for a non-backend caller
// (ACP delegate tools) and blocks until the user answers or ctx is cancelled.
func (s *Shell) RequestApproval(ctx context.Context, toolName, input string) permission.Decision {
	if s == nil {
		return permission.Deny
	}
	return s.requestApproval(ctx, toolName, input)
}

// Restart requests the configured restart handoff from a non-UI caller.
func (s *Shell) Restart() {
	if s == nil {
		return
	}
	s.ui(func() {
		if s.opts.OnRestart != nil {
			s.opts.OnRestart(false)
		}
	})
}

// RequestSessionSwitch switches sessions from a non-UI caller (WebUI, tools)
// by marshalling onto the UI thread and waiting for the result.
func (s *Shell) RequestSessionSwitch(id string) error {
	if s == nil {
		return fmt.Errorf("shell unavailable")
	}
	ch := make(chan bool, 1)
	s.ui(func() { ch <- s.SelectSession(id) })
	select {
	case ok := <-ch:
		if !ok {
			if err := s.lastSelectErr; err != nil {
				return fmt.Errorf("session switch failed: %w", err)
			}
			return fmt.Errorf("session %q is not available", id)
		}
		return nil
	case <-time.After(10 * time.Second):
		return fmt.Errorf("session switch timed out")
	}
}

// SetPermissionModeExternal switches the permission mode on behalf of a remote
// surface (mobile tunnel, browser). The backend change and the header/status
// refresh happen on the UI thread, so the terminal never shows a stale mode
// after a remote switch. Safe to call from any goroutine.
func (s *Shell) SetPermissionModeExternal(raw string) error {
	if s == nil {
		return fmt.Errorf("shell unavailable")
	}
	type outcome struct {
		mode string
		err  error
	}
	ch := make(chan outcome, 1)
	s.ui(func() {
		setter, ok := s.backend.(PermissionModeSetter)
		if !ok {
			ch <- outcome{err: fmt.Errorf("permission mode is not switchable in this session")}
			return
		}
		mode, err := setter.SetPermissionMode(raw)
		if err != nil {
			ch <- outcome{err: err}
			return
		}
		s.updateInfo()
		s.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf("Mode changed to %s (from remote)", mode)}, true)
		s.toast("Mode: "+strings.ToUpper(mode), s.theme.Accent)
		ch <- outcome{mode: mode}
	})
	select {
	case o := <-ch:
		return o.err
	case <-time.After(5 * time.Second):
		return fmt.Errorf("mode switch timed out")
	}
}

// AgentSnapshotSync returns AgentSnapshot computed on the UI thread for a
// caller outside it: the hosted WebUI's connect-time replay runs on the
// WebSocket connection goroutine (webui.handleChatWS -> SetAgentSnapshotFn).
// s.agents and s.agentOrder are UI-thread state with no lock of their own, so
// a direct AgentSnapshot() from the reader raced with applyAgentUpdate's map
// insert and pruneTerminalAgents' delete - a runtime "concurrent map read and
// map write" under load. Mirrors SetPermissionModeExternal: the result hop
// has a 5 s deadline so a stopping or stuck loop never hangs a connection
// handshake; nil means "nothing to replay". Before the loop runs, s.ui runs
// the callback inline, so a host wiring the WebUI before Run still gets the
// current state.
func (s *Shell) AgentSnapshotSync() []AgentState {
	if s == nil {
		return nil
	}
	if s.closed != nil {
		select {
		case <-s.closed:
			return nil
		default:
		}
	}
	ch := make(chan []AgentState, 1)
	s.ui(func() { ch <- s.AgentSnapshot() })
	select {
	case out := <-ch:
		return out
	case <-time.After(5 * time.Second):
		return nil
	}
}

// SetLanguageExternal applies a language change requested from a remote
// surface (mobile tunnel) and records it in the transcript. Safe to call from
// any goroutine.
func (s *Shell) SetLanguageExternal(lang string) {
	if s == nil || strings.TrimSpace(lang) == "" {
		return
	}
	s.ui(func() {
		s.SetLanguage(lang)
		s.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf(s.trUI("Language changed to %s (from remote)"), strings.ToUpper(s.language))}, true)
	})
}

func (s *Shell) selectSession(id string, allowOverlay bool) bool {
	s.lastSelectErr = nil
	if !allowOverlay && s.liveTopLayer() != nil {
		return false
	}
	if s.compacting {
		s.toast(s.trUI("Compacting context \u00b7 please wait"), s.theme.Warning)
		return false
	}
	if s.running {
		s.toast(s.trUI("Run in progress \u00b7 esc to cancel"), s.theme.Warning)
		return false
	}
	idx := -1
	var picked SessionSummary
	for i, sess := range s.sessions {
		if sess.ID == id {
			idx = i
			picked = sess
			break
		}
	}
	if idx < 0 {
		return false
	}
	if msg, blocked := s.sessionSelectBlocked(picked); blocked {
		s.notifySessionLocked(msg)
		return false
	}
	s.flushPendingDraft()
	prev := s.activeSess
	s.activeSess = id
	s.rebuildSidebar()
	s.updateHeader()
	var err error
	if s.opts.OnSessionSelect != nil {
		err = s.opts.OnSessionSelect(id)
	} else {
		s.SetStatus("Switched to " + picked.Title)
	}
	if err != nil {
		// The backend did not switch: put the UI back on the session it still
		// serves instead of showing one session's history under another's name.
		debug.Log("tui2", "session switch %s failed: %v", id, err)
		s.lastSelectErr = err
		s.activeSess = prev
		s.rebuildSidebar()
		s.updateHeader()
		s.toast("Session switch failed: "+err.Error(), s.theme.Danger)
		s.SetStatus("Session switch failed")
		return false
	}
	s.lastSelectErr = nil
	s.restoreDraftForSession(id)
	s.clearSidebarFilter(false)
	// The session-wide "allow" memory belongs to the session it was granted
	// in ("until the session ends").
	s.resetProjectAllows()
	return true
}

// NewSession starts a fresh session or delegates to OnNewSession.
func (s *Shell) NewSession() {
	if s.liveTopLayer() != nil {
		return
	}
	s.flushPendingDraft()
	if s.compacting {
		s.toast(s.trUI("Compacting context \u00b7 please wait"), s.theme.Warning)
		return
	}
	if s.running {
		s.toast(s.trUI("Run in progress \u00b7 esc to cancel"), s.theme.Warning)
		return
	}
	if s.opts.OnNewSession != nil {
		s.pendingImages = nil
		s.composer.SetValue("")
		s.clearSidebarFilter(false)
		// The host installs the fresh session through SetSessions, which drops
		// the previous session's grants when the active id changes.
		s.opts.OnNewSession()
		return
	}
	s.newSessSeq++
	id := fmt.Sprintf("local-%d", s.newSessSeq)
	title := fmt.Sprintf("New session %d", s.newSessSeq)
	s.sessions = append(s.sessions, SessionSummary{ID: id, Title: title, Detail: s.sessionDetail(), UpdatedAt: time.Now()})
	s.activeSess = id
	s.ClearTranscript()
	s.resetProjectAllows()
	s.lastPrompt = ""
	s.history = nil
	// A fresh session owns a fresh todo list; the sidebar section hides with
	// it (the host's OnNewSession path reaches the same state via
	// SetMessages(nil)).
	s.clearTodos()
	s.composer.SetValue("")
	s.scheduleDraftSave("")
	s.clearSidebarFilter(false)
	s.rebuildSidebar()
	s.updateHeader()
	s.SetStatus("Started " + title)
}

// ClearTranscript empties the transcript without cancelling a run.
func (s *Shell) ClearTranscript() {
	if s.liveTopLayer() != nil {
		return
	}
	if s.running {
		s.toast(s.trUI("Cannot clear while running \u00b7 esc to cancel"), s.theme.Warning)
		return
	}
	s.invalidateTranscriptTail()
	s.entries = nil
	s.currentAssistant = nil
	s.currentReasoning = nil
	s.pendingImages = nil
	s.seenImages = nil
	s.refreshComposerPlaceholder()
	s.reloadList(0)
	s.updateTranscriptVisibility()
	s.SetStatus("Transcript cleared")
}

func (s *Shell) sidebarSessionDetail(sess SessionSummary) string {
	detail := sess.Detail
	if sess.Locked {
		if badge := s.sessionLockBadge(sess); badge != "" {
			if detail != "" {
				detail = badge + " · " + detail
			} else {
				detail = badge
			}
		}
	}
	if len(sess.Tags) > 0 {
		detail = "#" + strings.Join(sess.Tags, " #") + " · " + detail
	}
	return detail
}

func (s *Shell) buildSidebarRowNode(row sidebarRow, compact bool, prefix string) *core.Node {
	th := s.theme
	if row.IsHeader {
		label := row.Header
		header := core.NewNode("tui2.sidebar.header." + label)
		header.Style.Height = core.Px(1)
		if row.Trigger {
			return s.decorateHistoryTrigger(header, label)
		}
		header.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
			ctx.Fill(n.Bounds, core.Style{Bg: th.Panel})
			ctx.Text(n.Bounds.X, n.Bounds.Y, textutil.Truncate(label, n.Bounds.W, "…"), core.Style{Fg: th.Accent, Bg: th.Panel, Bold: true, Dim: true}, "")
		}
		return header
	}
	sess := row.Session
	active := sess.ID == s.activeSess
	h := 2
	if compact {
		h = 1
	}
	rowNode := core.NewNode(prefix + "." + sess.ID)
	rowNode.Style.Height = core.Px(h)
	rowNode.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		bg := th.Panel
		if active {
			bg = th.AccentSoft
		} else if n.Hovered {
			bg = th.Hover
		}
		ctx.Fill(n.Bounds, core.Style{Bg: bg})
		x := n.Bounds.X
		if active {
			ctx.Text(x, n.Bounds.Y, "▎", core.Style{Fg: th.Accent, Bg: bg, Bold: true}, "")
		}
		tx := x + 1
		tw := max(0, n.Bounds.Right()-tx)
		displayTitle := sess.Title
		if sess.Pinned {
			displayTitle = "★ " + displayTitle
		}
		if sess.Locked {
			displayTitle = sessionLockMarker + " " + displayTitle
		}
		detail := s.sidebarSessionDetail(sess)
		titleStyle := core.Style{Fg: th.Muted, Bg: bg, Dim: true}
		if active {
			titleStyle = core.Style{Fg: th.Text, Bg: bg, Bold: true}
		} else if sess.Locked {
			titleStyle.Fg = th.Muted
		}
		if compact {
			line := displayTitle
			if detail != "" {
				line = displayTitle + "  " + detail
			}
			ctx.Text(tx, n.Bounds.Y, textutil.Truncate(line, tw, "…"), titleStyle, "")
			return
		}
		ctx.Text(tx, n.Bounds.Y, textutil.Truncate(displayTitle, tw, "…"), titleStyle, "")
		if n.Bounds.H < 2 {
			return
		}
		detail = textutil.Truncate(detail, tw, "…")
		if detail == "" {
			detail = "opentui"
		}
		ctx.Text(tx, n.Bounds.Y+1, detail, core.Style{Fg: th.Muted, Bg: bg, Dim: true}, "")
	}
	rowNode.EventFunc = func(n *core.Node, ev *core.Event) bool {
		if ev.Type != core.EventMouse {
			return false
		}
		switch ev.Mouse.Action {
		case core.MouseEnter:
			n.Hovered = true
			n.MarkDirty()
			return false
		case core.MouseLeave:
			n.Hovered = false
			n.MarkDirty()
			return false
		case core.MouseClick:
			s.SelectSession(sess.ID)
			return true
		}
		return false
	}
	return rowNode
}

func (s *Shell) buildSidebarRow(index int) *core.Node {
	if index < 0 || index >= len(s.sidebarRows) {
		return core.NewNode(fmt.Sprintf("tui2.sidebar.item.%d", index))
	}
	return s.buildSidebarRowNode(s.sidebarRows[index], false, "tui2.sidebar.item")
}

func (s *Shell) buildSidebarTodayRow(index int) *core.Node {
	if index < 0 || index >= len(s.sidebarTodayRows) {
		return core.NewNode(fmt.Sprintf("tui2.sidebar.today.item.%d", index))
	}
	return s.buildSidebarRowNode(s.sidebarTodayRows[index], false, "tui2.sidebar.today.item")
}

func (s *Shell) buildSidebarHistoryRow(index int) *core.Node {
	if index < 0 || index >= len(s.sidebarHistoryRows) {
		return core.NewNode(fmt.Sprintf("tui2.sidebar.history.item.%d", index))
	}
	return s.buildSidebarRowNode(s.sidebarHistoryRows[index], s.sidebarHistoryCompact, "tui2.sidebar.history.item")
}

// splitSidebarRowsForUI splits grouped rows into the Today/Pinned block (kept
// in its original two-line form) and the historical sessions (rendered in the
// scrollable five-row History viewport).
func (s *Shell) splitSidebarRowsForUI(rows []sidebarRow) (today, history []sidebarRow) {
	if s.sidebarGrouping == "project" {
		return rows, nil
	}
	pinned := s.trUI("Pinned")
	todayLabel := s.trUI("Today")
	inToday := false
	for _, row := range rows {
		if row.IsHeader {
			inToday = row.Header == pinned || row.Header == todayLabel || row.Header == "Pinned" || row.Header == "Today"
			if inToday {
				today = append(today, row)
			}
			continue
		}
		if inToday {
			today = append(today, row)
		} else {
			history = append(history, row)
		}
	}
	return today, history
}

func (s *Shell) rebuildSidebar() {
	if s.sidebarList == nil {
		return
	}
	s.sidebarSessions = s.filteredSessions()
	s.sidebarRows = s.buildSidebarRows(s.sidebarSessions)
	today, history := s.splitSidebarRowsForUI(s.sidebarRows)
	s.sidebarTodayRows = today
	s.sidebarHistoryAll = history
	if len(history) > 0 {
		if s.sidebarHistoryCollapsed() {
			// Dropdown mode: only the clickable History trigger stays inline;
			// the rows live in the anchored dropdown.
			s.sidebarHistoryRows = []sidebarRow{{Header: s.trUI("History"), IsHeader: true, Trigger: true}}
		} else {
			s.sidebarHistoryRows = make([]sidebarRow, 0, len(history)+1)
			s.sidebarHistoryRows = append(s.sidebarHistoryRows, sidebarRow{Header: s.trUI("History"), IsHeader: true})
			s.sidebarHistoryRows = append(s.sidebarHistoryRows, history...)
		}
	} else {
		s.sidebarHistoryRows = nil
	}
	if s.sidebarTodayList != nil {
		s.sidebarTodayList.Reload(len(s.sidebarTodayRows))
	}
	s.sidebarList.Reload(len(s.sidebarHistoryRows))
	if s.sidebarEmpty != nil {
		empty := s.sidebarFilterText != "" && len(s.sidebarSessions) == 0
		s.sidebarEmpty.Node.Visible = empty
		s.sidebarEmpty.Node.MarkDirty()
	}
	s.applySidebarHeights()
	if s.sidebarFilterText != "" {
		if s.sidebarTodayList != nil {
			s.sidebarTodayList.ScrollToIndex(0)
		}
		s.sidebarList.ScrollToIndex(0)
		return
	}
	todayActive := -1
	for i, row := range s.sidebarTodayRows {
		if !row.IsHeader && row.Session.ID == s.activeSess {
			todayActive = i
			break
		}
	}
	if todayActive >= 0 && s.sidebarTodayList != nil {
		s.sidebarTodayList.ScrollToIndex(todayActive)
	}
	historyActive := -1
	for i, row := range s.sidebarHistoryRows {
		if !row.IsHeader && row.Session.ID == s.activeSess {
			historyActive = i
			break
		}
	}
	if historyActive >= 0 {
		s.sidebarList.ScrollToIndex(historyActive)
	}
}

func (s *Shell) updateHeader() {
	if s.headerTitle == nil {
		return
	}
	sess := s.activeSession()
	title := sess.Title
	if title == "" {
		title = s.opts.SessionName
	}
	info := s.info()
	model := info.Model
	if model == "" {
		model = s.opts.Model
	}
	if model != "" {
		title = title + " \u00b7 " + model
	}
	s.headerTitle.SetText(title)
}

func (s *Shell) info() SessionInfo {
	if s.backend != nil {
		return s.backend.Info()
	}
	return SessionInfo{
		Vendor: s.opts.Vendor,
		Model:  s.opts.Model,
	}
}

// BackendInfo exposes the active backend's session/model info to non-UI
// integrations such as the WebUI status endpoint.
func (s *Shell) BackendInfo() SessionInfo {
	if s == nil {
		return SessionInfo{}
	}
	return s.info()
}

// Workspace returns the active backend workspace.
func (s *Shell) Workspace() string {
	return s.BackendInfo().WorkingDir
}

// TerminalTitle returns the static terminal title for a workspace and model.
// sanitizeTitlePart strips control characters (C0, DEL, C1) from a title
// component: the title reaches the terminal as an OSC 2 string, where an ESC
// or BEL inside a directory name could inject sequences (title spoofing, OSC 8
// links, OSC 52 on lenient terminals). The cell buffer is safe; this is the
// only bypass.
func sanitizeTitlePart(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return -1
		}
		return r
	}, s)
}

// The title deliberately ignores activity so terminal tabs stay stable; it
// only tracks the workspace/model context.
func TerminalTitle(workspace, model string) string {
	workspace = sanitizeTitlePart(strings.TrimSpace(workspace))
	if workspace != "" {
		workspace = strings.TrimSpace(filepath.Base(filepath.Clean(workspace)))
	}
	switch workspace {
	case "", ".", string(filepath.Separator):
		workspace = ""
	}
	model = sanitizeTitlePart(strings.TrimSpace(model))
	switch {
	case workspace != "" && model != "":
		return workspace + " [" + model + "]"
	case workspace != "":
		return workspace
	case model != "":
		return "ggcode [" + model + "]"
	default:
		return "ggcode"
	}
}

func (s *Shell) terminalTitle() string {
	info := s.info()
	model := strings.TrimSpace(info.Model)
	if model == "" {
		model = strings.TrimSpace(s.opts.Model)
	}
	title := TerminalTitle(s.workspaceRoot(info.WorkingDir), model)
	if s.running {
		title = "> " + title
	}
	return title
}

// workspaceRoot is the workspace the terminal is attached to: the directory
// ggcode was launched in (or the one picked in the workspace switcher), not
// the agent's current working directory. The agent moves into a git worktree
// when enter_worktree runs, and that must not rename the terminal tab or the
// sidebar's workspace label - the worktree shows up as the branch instead.
// The agent's directory is only the fallback when no workspace is attached.
func (s *Shell) workspaceRoot(agentDir string) string {
	if root := strings.TrimSpace(s.opts.ActiveWorkspace); root != "" {
		return root
	}
	return strings.TrimSpace(agentDir)
}

func (s *Shell) updateTerminalTitle() {
	if s.app != nil {
		s.app.SetTitle(s.terminalTitle())
	}
}

func (s *Shell) updateInfo() {
	info := s.info()
	s.updateHeader()
	if s.app != nil {
		s.app.SetTitle(s.terminalTitle())
	}
	s.updateWorkspace(info.WorkingDir)
	if s.modeText != nil {
		mode := strings.ToUpper(info.Mode)
		if mode == "" {
			mode = "DEFAULT"
		}
		s.modeText.SetText(s.trUI(mode))
	}
	if s.modelText != nil {
		// Compact trigger: the model name only (vendor/endpoint live in the
		// dropdown rows); hidden until a model is configured so the status
		// message keeps its room.
		model := strings.TrimSpace(info.Model)
		if model == "" {
			model = strings.TrimSpace(s.opts.Model)
		}
		if model == "" {
			if s.modelText.Node.Visible {
				s.modelText.Node.Visible = false
				s.modelText.Node.MarkDirty()
			}
		} else {
			if !s.modelText.Node.Visible {
				s.modelText.Node.Visible = true
			}
			s.modelText.SetText(model + " ▾")
		}
	}
	s.updateMeter(info)
	s.refreshSidebarDashboard()
	s.applySidebarHeights()
}

func (s *Shell) updateWorkspace(dir string) {
	if s.workspaceText == nil {
		return
	}
	dir = strings.TrimSpace(dir)
	root := s.workspaceRoot(dir)
	if root == "" {
		s.workspaceText.Node.Visible = false
		s.workspaceText.Node.MarkDirty()
		if s.branchText != nil {
			s.branchText.Node.Visible = false
			s.branchText.Node.MarkDirty()
		}
		return
	}
	// The label names the workspace root; the branch follows the agent's
	// current directory, so a worktree shows up as its branch.
	s.workspaceText.SetText(displayWorkspacePath(root))
	s.workspaceText.Node.Visible = true
	s.workspaceText.Node.MarkDirty()
	if s.branchText != nil {
		branch := gitBranchForDir(dir)
		s.branchText.SetText(branch)
		s.branchText.Node.Visible = branch != ""
		s.branchText.Node.MarkDirty()
	}
}

func (s *Shell) updateMeter(info SessionInfo) {
	if s.meter == nil {
		return
	}
	s.meterInfo, s.meterInfoSet = info, true
	th := s.theme
	if info.ContextWindow <= 0 {
		s.meter.SetValue(0)
		s.meter.SetText("n/a")
		s.meter.FillStyle = core.Style{Fg: th.Muted, Bg: th.Panel}
		s.meter.Node.MarkDirty()
		return
	}
	ratio := float64(info.ContextUsed) / float64(info.ContextWindow)
	if ratio < 0 {
		ratio = 0
	}
	rounded := int(math.Round(ratio * 100))
	if rounded > 999 {
		rounded = 999
	}
	text := fmt.Sprintf("%d%%", rounded)
	if !s.meterCompact {
		// The full width also shows the token usage.
		text = fmt.Sprintf("%d%% \u00b7 %s/%s", rounded, compactTokens(info.ContextUsed), compactTokens(info.ContextWindow))
	}
	s.meter.SetText(text)
	s.meter.SetValue(ratio)
	fg := th.Success
	if ratio >= 0.85 {
		fg = th.Danger
	} else if ratio >= 0.6 {
		fg = th.Warning
	}
	next := core.Style{Fg: fg, Bg: th.Panel, Bold: true}
	if s.meter.FillStyle != next {
		s.meter.FillStyle = next
		s.meter.Node.MarkDirty()
	}
}

func compactTokens(n int) string {
	if n < 0 {
		n = 0
	}
	if n >= 1000000 {
		return fmt.Sprintf("%.1fM", float64(n)/1000000)
	}
	if n >= 1000 {
		if n%1000 == 0 {
			return fmt.Sprintf("%dk", n/1000)
		}
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprintf("%d", n)
}

// --- turn stream state (kept in turn.go) ---------------------------------

func (s *Shell) resetStreamPending(turn int) {
	s.streamMu.Lock()
	s.pendingText = ""
	s.pendingReasoning = ""
	s.streamScheduled = false
	s.streamMu.Unlock()
}

func (s *Shell) queueDelta(turn int, text, reasoning string) {
	s.streamMu.Lock()
	if int64(turn) != s.activeTurn.Load() {
		s.streamMu.Unlock()
		return
	}
	s.pendingText += text
	s.pendingReasoning += reasoning
	need := !s.streamScheduled
	s.streamScheduled = true
	s.streamMu.Unlock()
	if need {
		s.ui(func() { s.flushDeltas(turn) })
	}
}

func (s *Shell) flushDeltas(turn int) {
	s.streamMu.Lock()
	if int64(turn) != s.activeTurn.Load() {
		s.streamMu.Unlock()
		return
	}
	text := s.pendingText
	reasoning := s.pendingReasoning
	s.pendingText = ""
	s.pendingReasoning = ""
	s.streamScheduled = false
	s.streamMu.Unlock()

	if reasoning != "" {
		s.currentAssistant = nil
		if s.currentReasoning == nil {
			s.currentReasoning = s.appendEntry(newReasoningEntry(reasoning), false)
		} else {
			s.currentReasoning.Text += reasoning
			s.refreshEntry(s.currentReasoning)
		}
	}
	if text != "" {
		s.applyTextWithThink(text)
	}
	if reasoning != "" || text != "" {
		s.SetStatus("Receiving response\u2026")
	}
}

// applyTextWithThink routes inline <think>...</think> markup out of the
// visible assistant text. Some providers consume the opening marker but leak
// the closing one, so a close marker also promotes text accumulated in the
// current assistant entry into a THINKING row. Partial markers are buffered
// across streaming deltas.
func (s *Shell) applyTextWithThink(text string) {
	if s.thinkPartial != "" {
		text = s.thinkPartial + text
		s.thinkPartial = ""
	}
	for text != "" {
		if s.thinkMode {
			if idx := strings.Index(text, "</think>"); idx >= 0 {
				if idx > 0 {
					s.appendReasoningText(text[:idx])
				}
				text = text[idx+len("</think>"):]
				s.thinkMode = false
				continue
			}
			keep := thinkMarkerSuffixLen(text)
			if keep > 0 {
				if len(text) > keep {
					s.appendReasoningText(text[:len(text)-keep])
				}
				s.thinkPartial = text[len(text)-keep:]
			} else {
				s.appendReasoningText(text)
			}
			return
		}

		open := strings.Index(text, "<think>")
		close := strings.Index(text, "</think>")
		if open >= 0 && (close < 0 || open < close) {
			if open > 0 {
				s.appendAssistantText(text[:open])
			}
			text = text[open+len("<think>"):]
			s.thinkMode = true
			continue
		}
		if close >= 0 {
			s.promoteAssistantToReasoning(text[:close])
			text = text[close+len("</think>"):]
			continue
		}
		keep := thinkMarkerSuffixLen(text)
		if keep > 0 {
			if len(text) > keep {
				s.appendAssistantText(text[:len(text)-keep])
			}
			s.thinkPartial = text[len(text)-keep:]
		} else {
			s.appendAssistantText(text)
		}
		return
	}
}

func (s *Shell) appendAssistantText(text string) {
	if text == "" {
		return
	}
	// Assistant text ends the thinking block: freeze its duration so the
	// header stops ticking once the answer starts.
	s.endReasoning(time.Now())
	if s.currentAssistant == nil {
		s.currentAssistant = s.appendEntry(&Entry{Kind: EntryAssistant, Text: text}, false)
		return
	}
	s.currentAssistant.Text += text
	s.refreshEntry(s.currentAssistant)
}

func (s *Shell) appendReasoningText(text string) {
	if text == "" {
		return
	}
	s.currentAssistant = nil
	if s.currentReasoning == nil {
		s.currentReasoning = s.appendEntry(newReasoningEntry(text), false)
		return
	}
	s.currentReasoning.Text += text
	s.refreshEntry(s.currentReasoning)
}

func (s *Shell) promoteAssistantToReasoning(prefix string) {
	moved := prefix
	if s.currentAssistant != nil {
		moved = s.currentAssistant.Text + moved
	}
	if strings.TrimSpace(moved) == "" {
		if s.currentAssistant != nil {
			s.removeEntry(s.currentAssistant)
			s.currentAssistant = nil
		}
		return
	}
	if s.currentReasoning != nil && s.currentReasoning != s.currentAssistant {
		s.currentReasoning.Text += moved
		s.refreshEntry(s.currentReasoning)
		if s.currentAssistant != nil {
			s.removeEntry(s.currentAssistant)
		}
	} else if s.currentAssistant != nil {
		s.currentAssistant.Kind = EntryReasoning
		s.currentAssistant.Text = moved
		s.currentAssistant.Expanded = true
		stampReasoningStart(s.currentAssistant)
		s.currentReasoning = s.currentAssistant
		s.refreshEntry(s.currentAssistant)
	} else {
		s.appendReasoningText(moved)
	}
	s.currentAssistant = nil
}

func (s *Shell) flushThinkPartial() {
	if s.thinkPartial == "" {
		return
	}
	rem := s.thinkPartial
	s.thinkPartial = ""
	if s.thinkMode {
		s.appendReasoningText(rem)
		return
	}
	s.appendAssistantText(rem)
}

func (s *Shell) removeEntry(e *Entry) {
	for i := range s.entries {
		if s.entries[i] == e {
			s.entries = append(s.entries[:i], s.entries[i+1:]...)
			s.reloadList(len(s.entries))
			return
		}
	}
}

func thinkMarkerSuffixLen(text string) int {
	max := 0
	for _, marker := range []string{"<think>", "</think>"} {
		for l := 1; l < len(marker) && l <= len(text); l++ {
			if strings.HasSuffix(text, marker[:l]) && l > max {
				max = l
			}
		}
	}
	return max
}

// onBackendEvent is called from the backend goroutine and marshals onto the UI
// loop. Text/reasoning deltas are coalesced by queueDelta.
func (s *Shell) onBackendEvent(turn int, ev provider.StreamEvent) {
	if s.opts.OnStreamEvent != nil {
		s.opts.OnStreamEvent(ev)
	}
	switch ev.Type {
	case provider.StreamEventText:
		if ev.Text != "" {
			s.queueDelta(turn, ev.Text, "")
		}
	case provider.StreamEventReasoning:
		// Anthropic emits a literal placeholder for redacted thinking blocks;
		// the legacy TUI never showed it (S1#45).
		if ev.Text != "" && ev.Text != "__redacted_thinking__" {
			s.queueDelta(turn, "", ev.Text)
		}
	case provider.StreamEventSystem:
		if ev.Text == "" {
			return
		}
		text := ev.Text
		rich := ev.SystemRich
		s.ui(func() {
			if int64(turn) != s.activeTurn.Load() {
				return
			}
			if rich {
				// A rich system event is a durable free-text row - the autopilot
				// end-of-run summary, the external-wait notice - not a status
				// line: it keeps its own row (a notice is rewritten by the next
				// status line), renders as markdown like other system rows and
				// reaches the mobile projection and late joiners.
				s.appendEntry(&Entry{Kind: EntrySystem, Text: text, Done: true}, false)
				return
			}
			s.appendSystemNotice(text)
		})
	case provider.StreamEventError:
		msg := ev.Text
		if ev.Error != nil {
			msg = ev.Error.Error()
		}
		if msg == "" {
			msg = "stream error"
		}
		s.ui(func() {
			if int64(turn) != s.activeTurn.Load() {
				return
			}
			s.appendEntry(&Entry{Kind: EntryError, Text: msg, Done: true}, false)
			s.SetStatus("Error")
		})
	case provider.StreamEventToolCallChunk:
		tc := ev.Tool
		if tc.ID == "" && tc.Name == "" && len(tc.Arguments) == 0 {
			return
		}
		s.ui(func() {
			if int64(turn) != s.activeTurn.Load() {
				return
			}
			// Render text/reasoning deltas queued before this call first, so
			// the thinking block that precedes it lands above the tool row
			// and freezes at the right moment.
			s.flushDeltas(turn)
			s.applyToolChunk(tc)
		})
	case provider.StreamEventToolCallDone:
		tc := ev.Tool
		s.ui(func() {
			if int64(turn) != s.activeTurn.Load() {
				return
			}
			s.flushDeltas(turn)
			s.applyToolCallDone(tc)
		})
	case provider.StreamEventToolResult:
		tc := ev.Tool
		result := ev.Result
		isErr := ev.IsError
		s.ui(func() {
			if int64(turn) != s.activeTurn.Load() {
				return
			}
			s.flushDeltas(turn)
			s.applyToolResult(tc, result, isErr)
		})
	case provider.StreamEventToolFinished:
		// A call of a concurrent batch returned: stop its spinner now (completion
		// order); the result arrives with the next ToolResult (call order).
		tc := ev.Tool
		isErr := ev.IsError
		s.ui(func() {
			if int64(turn) != s.activeTurn.Load() {
				return
			}
			s.applyToolFinished(tc, isErr)
		})
	case provider.StreamEventDone:
		s.ui(func() {
			if int64(turn) != s.activeTurn.Load() {
				return
			}
			s.updateInfo()
		})
	case provider.StreamEventSubagentDelta:
		if ev.Subagent != nil && (ev.Subagent.Text != "" || ev.Subagent.Kind != "") {
			sub := ev.Subagent
			s.ui(func() {
				if int64(turn) != s.activeTurn.Load() {
					return
				}
				s.applyAgentUpdate(AgentUpdate{
					ID:         sub.ID,
					Kind:       "subagent",
					Status:     "streaming",
					StreamKind: sub.Kind,
					Text:       sub.Text,
				})
			})
		}
	case provider.StreamEventSubagentDone:
		if ev.Subagent != nil {
			sub := ev.Subagent
			s.ui(func() {
				if int64(turn) != s.activeTurn.Load() {
					return
				}
				text := sub.Result
				if text == "" {
					text = "sub-agent " + sub.ID + " finished"
				}
				s.applyAgentUpdate(AgentUpdate{
					ID:      sub.ID,
					Kind:    "subagent",
					Status:  "done",
					Result:  text,
					IsError: sub.IsError,
					Done:    true,
				})
			})
		}
	case provider.StreamEventServerTool:
		if text := serverToolText(ev); text != "" {
			s.ui(func() {
				if int64(turn) != s.activeTurn.Load() {
					return
				}
				s.appendEntry(&Entry{Kind: EntrySystem, Text: text, Done: true}, false)
			})
		}
	}
}

// startTurn submits a prompt the user typed (composer, queued follow-up,
// slash command or cron firing): the turn is tagged as the user's own words.
func (s *Shell) startTurn(prompt string, images []attachedImage) {
	s.startTurnAs(prompt, images, humanTurnOrigin)
}

// startTurnAs submits a prompt with an explicit turn origin (empty for
// machine-written turns such as the idle digests; see TurnRequest.Origin).
func (s *Shell) startTurnAs(prompt string, images []attachedImage, origin string) {
	s.lastPrompt = prompt
	s.nextTurn++
	turn := s.nextTurn
	// A cron-fired turn remembers its job so finishTurn can file a
	// cron_result item (U2) for a failure or an away-time one-shot.
	if s.cronTurnPending != nil {
		s.cronTurns[turn] = *s.cronTurnPending
		s.cronTurnPending = nil
	}
	s.activeTurn.Store(int64(turn))
	s.resetStreamPending(turn)
	s.turnStartEntry = len(s.entries)
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.running = true
	s.osc.working()
	s.refreshStatusLine()
	if s.opts.OnTurnStart != nil {
		s.opts.OnTurnStart()
	}
	s.cancelRequested = false
	s.confirmAction = ""
	s.confirmUntil = time.Time{}
	s.currentAssistant = nil
	// finishTurn already froze the previous block; a leftover (aborted turn)
	// must not keep ticking into this one.
	s.endReasoning(time.Now())
	s.systemStatusEntry = nil
	s.thinkMode = false
	s.thinkPartial = ""
	s.SetStatus("Thinking…")
	s.updateTerminalTitle()
	s.startSpinner()
	s.composer.Placeholder = s.busyPlaceholderText()
	s.composer.Node.MarkDirty()
	s.list.ScrollToBottom()
	content := s.buildTurnContent(prompt, images)
	workingDir := s.info().WorkingDir
	done := make(chan struct{})
	s.turnDoneMu.Lock()
	s.turnDone = done
	s.turnDoneMu.Unlock()
	s.startTurnGoroutine(func() {
		defer close(done)
		defer func() {
			if r := recover(); r != nil {
				// A backend panic must not leave the shell stuck "running":
				// finish the turn with the error, then let safego report it.
				s.ui(func() { s.finishTurn(turn, fmt.Errorf("run panicked: %v", r)) })
				panic(r)
			}
		}()
		s.runBackendTurn(ctx, turn, prompt, content, images, workingDir, origin)
	})
}

// startTurnGoroutine runs a turn with the go=tui2-backend-turn label and,
// for a named seat, seat=<name>: the goroutines a turn spawns inherit both,
// so the observe readings can count a seat's goroutines.
func (s *Shell) startTurnGoroutine(turn func()) {
	if s.opts.SeatName != "" {
		safego.GoLabeled("tui2-backend-turn", pprof.Labels("seat", s.opts.SeatName), turn)
		return
	}
	safego.Go("tui2-backend-turn", turn)
}

// TranscriptStatsSync sizes the panel's transcript (entries and the text
// they hold) on the UI goroutine; nil-safe, 0 when the UI cannot answer in
// time. Called from outside the UI thread by the observe readings.
func (s *Shell) TranscriptStatsSync() (items int, bytes uint64) {
	if s == nil {
		return 0, 0
	}
	if s.closed != nil {
		select {
		case <-s.closed:
			return 0, 0
		default:
		}
	}
	type stats struct {
		items int
		bytes uint64
	}
	ch := make(chan stats, 1)
	s.ui(func() {
		var st stats
		for _, e := range s.entries {
			st.items++
			st.bytes += uint64(len(e.Text)) + uint64(len(e.Tool.Args)) + uint64(len(e.Tool.Result))
		}
		ch <- st
	})
	select {
	case st := <-ch:
		return st.items, st.bytes
	case <-time.After(2 * time.Second):
		return 0, 0
	}
}

// expandFileMentions is filemention.ExpandMentions behind a variable so the
// failure path (a turn that never starts) can be exercised by tests; the
// production call is the package function.
var expandFileMentions = filemention.ExpandMentions

func (s *Shell) runBackendTurn(ctx context.Context, turn int, prompt string, content []provider.ContentBlock, images []attachedImage, workingDir, origin string) {
	backend := s.backend
	// Expand @mentions off the UI thread: the transcript keeps the original
	// mention text while the model receives the referenced file contents.
	expanded := prompt
	if strings.Contains(prompt, "@") {
		var err error
		expanded, err = expandFileMentions(prompt, workingDir)
		if err != nil {
			// The images taken for the turn were never sent: put them back on the
			// composer so the human can retry with them (audit follow-up 6).
			s.ui(func() {
				s.restorePendingImages(images)
				s.finishTurn(turn, err)
			})
			return
		}
		content = s.buildTurnContent(expanded, images)
	}
	req := TurnRequest{
		Content: content,
		Origin:  origin,
		OnEvent: func(ev provider.StreamEvent) {
			s.onBackendEvent(turn, ev)
		},
		OnApproval: func(ctx context.Context, toolName, input string) permission.Decision {
			return s.requestApproval(ctx, toolName, input)
		},
		OnInterrupt: func() []provider.ContentBlock {
			return s.drainQueuedInterrupt(turn)
		},
	}
	err := backend.RunTurn(ctx, expanded, req)
	s.ui(func() { s.finishTurn(turn, err) })
}

func (s *Shell) finishTurn(turn int, err error) {
	if int64(turn) != s.activeTurn.Load() {
		// A superseded turn (the shell moved on before its backend reported
		// back) never reaches fileCronResult below; drop its cron job here so
		// cronTurns does not keep one entry per such turn for the session's life.
		delete(s.cronTurns, turn)
		return
	}
	s.flushDeltas(turn)
	canceled := false
	failed := false
	if err != nil {
		if errors.Is(err, context.Canceled) || s.cancelRequested || strings.Contains(err.Error(), "context canceled") {
			canceled = true
			s.appendEntry(&Entry{Kind: EntrySystem, Text: "Cancelled", Done: true}, false)
			s.SetStatus("Cancelled")
		} else {
			failed = true
			s.appendEntry(&Entry{Kind: EntryError, Text: s.userFacingError(err), Done: true}, false)
			if hint := providerErrorGuidance(err); hint != "" {
				s.appendEntry(&Entry{Kind: EntryError, Text: s.trUI(hint), Done: true}, false)
			}
			s.SetStatus("Error")
			if s.opts.OnTurnError != nil {
				s.opts.OnTurnError(err)
			}
		}
	} else if s.cancelRequested {
		canceled = true
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Cancelled", Done: true}, false)
		s.SetStatus("Cancelled")
	} else {
		s.SetStatus("Ready")
	}
	s.flushThinkPartial()
	if s.currentAssistant != nil {
		s.currentAssistant.Done = true
		s.refreshEntry(s.currentAssistant)
	}
	// Any tool still running when the turn ends was abandoned (user cancel,
	// turn error or a truncated event stream). It is marked cancelled with a
	// frozen duration so it never renders as a successful call.
	finishedAt := time.Now()
	// The idle wake cutoff moves with every finished turn: a report enqueued
	// before this instant is left to the next run's completion feed instead
	// of self-waking the parent (#5700).
	s.lastTurnEndedAt = finishedAt
	for _, e := range s.entries {
		if e.Kind == EntryTool && e.Tool.Running {
			e.Tool.Running = false
			e.Tool.Cancelled = true
			e.Tool.Duration = toolDurationSince(e.Tool.StartedAt, finishedAt)
			// An abandoned row stops following too: its pause snapshot and the
			// open output panel must not outlive the run they described.
			e.Tool.Paused = false
			e.Tool.PausedOutput = ""
			e.Tool.PausedLines = 0
			s.refreshEntry(e)
		}
	}
	s.refreshToolOutputPanel()
	s.appendTurnSummary(canceled, failed, finishedAt)
	s.fileCronResult(turn, failed, canceled, err)
	s.running = false
	// A report enqueued during this run keeps its in-run delivery slot for
	// the next run but must not fire an idle wake on its own (#5700).
	s.consumeIdleWake()
	// Same finished-leader silence for the inbox wake (3b).
	s.consumeLeaderWake()
	s.updateTerminalTitle()
	s.detectImagesInEntries(s.turnStartEntry, len(s.entries), true)
	s.refreshComposerPlaceholder()
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.stopSpinner()
	s.currentAssistant = nil
	s.endReasoning(finishedAt)
	s.resetStreamPending(turn)
	s.activeTurn.Store(0)
	s.updateInfo()
	s.osc.outcome(failed, canceled)
	s.refreshStatusLine()
	if s.opts.OnTurnFinished != nil {
		s.opts.OnTurnFinished(failed, canceled)
	}
	if s.opts.OnTurnComplete != nil {
		s.opts.OnTurnComplete()
	}
	// Only the screen the human looks at takes the keyboard back: a hidden
	// panel's turn finishing used to pull the focus off the Room (UX journey
	// 2026-12-29: the home agent's turn ended while the Room was shown and
	// the next keystrokes went into the hidden panel's composer).
	if s.liveTopLayer() == nil && s.keyboardSide() {
		s.app.Focus(s.composer.Node)
	}
	// A cancelled run does not auto-start the next queued prompt: the hidden
	// (scheduler-written) prompts that survive a cancel wait for the user's
	// next submission, as in the legacy TUI (update_done.go: !wasCanceled).
	if !canceled {
		s.startNextQueued()
	}
}

// Ensure Backend implementations can rely on this compile-time seam.
var _ = context.Background

// SetLanguage swaps the core chrome strings live. Full legacy i18n catalog
// parity is tracked separately; this covers composer, welcome, sidebar hint,
// panel titles/actions and status labels.
// CanonicalLanguage maps a configured or typed language code to one of the
// catalogs tui2 renders ("en", "zh", "zh-TW", "ja", "ko", "es", "fr", "de",
// "ru", "pt", "vi"); ok is false for a code tui2 cannot render at all
// (audit S5#65: "ja" used to be accepted and silently rendered as English).
// Only a code with a catalog is accepted, so cfg.Language never holds a
// language that would silently render as English.
func CanonicalLanguage(code string) (string, bool) {
	raw := strings.ToLower(strings.TrimSpace(code))
	if raw == "chinese" || raw == "中文" {
		return "zh", true
	}
	// The shared normalizer accepts the regional and underscored variants the
	// legacy TUI took (zh_CN, zh_hans, cn, zh-sg, zh-hk, ...); unknown codes
	// fall back to English there, so only real English spellings map to "en".
	switch lang := uilang.NormalizeLanguage(code); lang {
	case uilang.LangZhCN:
		return "zh", true
	case uilang.LangZhTW: // zh-tw zh-Hant zh-hk zh-mo tw
		return "zh-TW", true
	case uilang.LangJa:
		return "ja", true
	case uilang.LangKo:
		return "ko", true
	case uilang.LangEs: // es es-es spanish
		return "es", true
	case uilang.LangFr: // fr fr-fr french
		return "fr", true
	case uilang.LangDe: // de de-de german
		return "de", true
	case uilang.LangRu: // ru ru-ru russian
		return "ru", true
	case uilang.LangPt: // pt pt-br pt-pt portuguese (one Portuguese catalog)
		return "pt", true
	case uilang.LangVi: // vi vi-vn vietnamese
		return "vi", true
	case uilang.LangEnglish:
		// The normalizer strips a codeset suffix ("en_US.UTF-8" reaches it as
		// "en-us"); the raw spelling compared here must drop it too, or the
		// locale form of English was rejected as unrenderable (L9).
		if i := strings.IndexByte(raw, '.'); i >= 0 {
			raw = raw[:i]
		}
		switch strings.ReplaceAll(raw, "_", "-") {
		case "en", "en-us", "en-gb", "english":
			return "en", true
		}
	}
	return "", false
}

func (s *Shell) SetLanguage(lang string) {
	// Any zh* code (the wizard stores "zh-CN") selects the Chinese catalog;
	// zh-hk/zh-mo/tw select Traditional Chinese; anything unrenderable falls
	// back to English.
	if canon, ok := CanonicalLanguage(lang); ok {
		lang = canon
	} else {
		lang = "en"
	}
	s.languageMu.Lock()
	s.language = lang
	s.languageMu.Unlock()
	if s.composer == nil {
		return
	}
	// The placeholder and the sidebar toggle hint are catalog keys (S3#57), so
	// every language takes the same path and a live switch re-translates them.
	s.composer.Placeholder = s.trUI(composerIdlePlaceholder)
	if s.welcome != nil {
		s.welcome.MarkDirty()
	}
	if s.sidebarHint != nil {
		s.sidebarHint.SetText("ctrl+b · alt+f · ctrl+n")
	}
	if s.sidebarToggleHint != nil {
		s.sidebarToggleHint.SetText(s.trUI("ctrl+b sidebar"))
		s.sidebarToggleHint.Node.MarkDirty()
	}
	if s.sidebarFilter != nil {
		s.sidebarFilter.Placeholder = s.trUI("Filter sessions…")
	}
	if s.sidebarList != nil {
		s.rebuildSidebar()
	}
	s.refreshComposerPlaceholder()
	if s.jumpBottom != nil {
		s.jumpBottom.SetLabel(s.trUI("↓ Latest"))
	}
	s.updateInfo()
	if s.statusText != nil {
		if s.statusRaw == "" {
			// Never set through SetStatus: adopt the constructor's text ("Ready")
			// as the raw key, so the next switch re-translates that key rather
			// than the already-translated widget value.
			s.statusRaw = s.statusText.Value
		}
		s.statusText.SetText(s.statusDisplay())
		s.statusText.Node.MarkDirty()
	}
	// The header hint's queue count is a catalog key pair updateHeaderHint
	// renders (F6): rebuild it in the new language. The refresh also covers
	// the status bar's inbox badge segment, a catalog sentence of its own.
	s.updateHeaderHint()
	if w, _ := s.app.Size(); w > 0 {
		s.updateShortcutHint(w)
	}
}
