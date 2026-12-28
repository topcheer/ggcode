package tunnel

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/peers"
)

type GatewayMessage struct {
	SessionID      string          `json:"session_id,omitempty"`
	EventID        string          `json:"event_id,omitempty"`
	StreamID       string          `json:"stream_id,omitempty"`
	MessageID      string          `json:"message_id,omitempty"`
	AuthorityEpoch uint64          `json:"authority_epoch,omitempty"`
	Type           string          `json:"type"`
	Data           json.RawMessage `json:"data,omitempty"`
}

const (
	EventConnected             = "connected"
	EventActiveSession         = "active_session"
	EventServerReady           = "server_ready"
	EventSessionInfo           = "session_info"
	EventActivity              = "activity"
	EventUserMessage           = "user_message"
	EventSystemMessage         = "system_message"
	EventText                  = "text"
	EventTextDone              = "text_done"
	EventReasoning             = "reasoning"
	EventReasoningDone         = "reasoning_done"
	EventStatus                = "status"
	EventToolCall              = "tool_call"
	EventToolResult            = "tool_result"
	EventApprovalRequest       = "approval_request"
	EventApprovalResult        = "approval_result"
	EventAskUserRequest        = "ask_user_request"
	EventAskUserResponse       = "ask_user_response"
	EventSubagentSpawn         = "subagent_spawn"
	EventSubagentText          = "subagent_text"
	EventSubagentReasoning     = "subagent_reasoning"
	EventSubagentReasoningDone = "subagent_reasoning_done"
	EventSubagentStatus        = "subagent_status"
	EventSubagentToolCall      = "subagent_tool_call"
	EventSubagentToolResult    = "subagent_tool_result"
	EventSubagentComplete      = "subagent_complete"
	// Fleet / Room client events (peer-agents #11). The payload structs are the
	// producers' (peers.RoomPostData ...): peers cannot import this package
	// (tunnel -> tool -> peers), so the wire names live there and are aliased
	// below next to their constants, like the Subagent*Data shapes.
	EventRoomPost    = peers.EventRoomPost
	EventAgentSpawn  = peers.EventAgentSpawn
	EventAgentStatus = peers.EventAgentStatus
	EventAgentText   = peers.EventAgentText
	EventBoardUpdate = peers.EventBoardUpdate
	EventFleetFocus  = peers.EventFleetFocus
	EventRoomMeta    = peers.EventRoomMeta
	// Fleet frames of the mobile share (peer-agents #19). agent_approval is the
	// per-agent approval card; fleet_replay_done closes a fleet replay and
	// carries the cursor a client resumes from; notification is the filtered
	// push path (mentions of the human, urgent posts, approvals - never a plain
	// agent post); session_search_result answers the session picker's search;
	// fleet_ack acknowledges a fleet action.
	EventAgentApproval       = "agent_approval"
	EventFleetReplayDone     = "fleet_replay_done"
	EventNotification        = "notification"
	EventSessionSearchResult = "session_search_result"
	EventFleetAck            = "fleet_ack"
	EventReplayMiss          = "resume_miss"
	EventSnapshotReset       = "snapshot_reset"
	EventReplayDone          = "replay_done"
	EventLanguageChange      = "language_change"
	EventError               = "error"
	EventPing                = "ping"
	EventDisconnected        = "disconnected"
	EventServerOffline       = "server_offline"
	EventSharingStopped      = "sharing_stopped"
	EventRelayAck            = "relay_ack"
	EventServerAck           = "server_ack"

	EventFileOffer = "file_offer"
	EventFileChunk = "file_chunk"
	EventFileDone  = "file_done"

	EventRTCOffer     = "rtc_offer"
	EventRTCAnswer    = "rtc_answer"
	EventRTCCandidate = "rtc_candidate"
	EventRTCConnected = "rtc_connected"
	EventRTCFailed    = "rtc_failed"
)

const ActiveSessionModeReplaceHistory = "replace_history"

const (
	CmdResumeHello      = "resume_hello"
	CmdResumeFrom       = "resume_from"
	CmdMessage          = "message"
	CmdApprovalResponse = "approval_response"
	CmdInterrupt        = "interrupt"
	CmdModeChange       = "mode_change"
	CmdAskUserResponse  = "ask_user_response"
	CmdPong             = "pong"
	CmdLanguageChange   = "language_change"
	// Fleet actions (client -> host, peer-agents #11): post to the Room as the
	// human, and tell the host which agent the client looks at. Both address
	// an agent through the `agent` field (room_post optionally: the post is
	// then an @mention of that agent); an unknown agent is answered with an
	// error frame. Dispatched by the WebUI socket; the mobile share mirrors the
	// events only.
	CmdRoomPost   = peers.EventRoomPost
	CmdFleetFocus = peers.EventFleetFocus
	// room_mode switches Room mode and names the Room (the TUI's /room,
	// /room close and /room setname): on turns it on or off, name renames.
	// The room_meta event that follows reaches every client.
	CmdRoomMode = "room_mode"
	// Fleet actions of the mobile share (peer-agents #19), answered by the
	// broker through its FleetSource (fleet_ack or error on the spot):
	// prompt is the Reply box of an agent's panel (Direct, not the Room);
	// approve / reject decide ONE agent's approval card; session_search feeds
	// the spawn sheet's session picker; agent_spawn / agent_close are the
	// spawn and close sheets; fleet_resume asks for the Room stream and the
	// per-agent text after a cursor ("" replays the newest page).
	CmdPrompt        = "prompt"
	CmdApprove       = "approve"
	CmdReject        = "reject"
	CmdSessionSearch = "session_search"
	CmdAgentSpawn    = "agent_spawn"
	CmdAgentClose    = "agent_close"
	CmdFleetResume   = "fleet_resume"
)

const (
	StatusIdle     = "idle"
	StatusBusy     = "busy"
	StatusThinking = "thinking"
	StatusRunning  = "running"
	StatusWaiting  = "waiting"
	StatusError    = "error"
)

const (
	ModeSupervised = "supervised"
	ModeAuto       = "auto"
	ModeBypass     = "bypass"
	ModeAutopilot  = "autopilot"
)

const (
	DecisionAllow       = "allow"
	DecisionDeny        = "deny"
	DecisionAlwaysAllow = "always_allow"
)

const (
	ResumeModeIncremental      = "incremental"
	ResumeModeFullHistory      = "full_history"
	ResumeModeSnapshotRequired = "snapshot_required"
)

type SessionInfoData struct {
	Workspace string `json:"workspace"`
	Model     string `json:"model"`
	Provider  string `json:"provider"`
	Mode      string `json:"mode"`
	Version   string `json:"version"`
	Title     string `json:"title,omitempty"`
	Language  string `json:"language,omitempty"`
	Theme     string `json:"theme,omitempty"`
}

type ActiveSessionData struct {
	SessionID      string `json:"session_id"`
	BarrierEventID string `json:"barrier_event_id,omitempty"`
	BarrierOrdinal int64  `json:"barrier_ordinal,omitempty"`
	ProjectionHash string `json:"projection_hash,omitempty"`
	WorkspacePath  string `json:"workspace_path,omitempty"`
	ProviderName   string `json:"provider_name,omitempty"`
	ModelName      string `json:"model_name,omitempty"`
}

type LanguageChangeData struct {
	Language string `json:"language"`
}

type ThemeChangeData struct {
	Theme string `json:"theme"`
}

const EventThemeChange = "theme_change"

const CmdThemeChange = "theme_change"

type ResumeHelloData struct {
	ClientID    string `json:"client_id"`
	SessionID   string `json:"session_id,omitempty"`
	LastEventID string `json:"last_event_id,omitempty"`
}

type ResumeFromData struct {
	ClientID    string `json:"client_id"`
	SessionID   string `json:"session_id,omitempty"`
	LastEventID string `json:"last_event_id,omitempty"`
}

type ResumeAckData struct {
	ClientID   string `json:"client_id"`
	SessionID  string `json:"session_id,omitempty"`
	ResumeMode string `json:"resume_mode"`
}

type TextData struct {
	ID    string `json:"id"`
	Chunk string `json:"chunk"`
	Done  bool   `json:"done"`
	Kind  string `json:"kind,omitempty"`
}

const (
	MessageKindCron         = "cron"
	MessageKindShellCommand = "shell_command"
	MessageKindShellOutput  = "shell_output"
)

type StatusData struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

type ActivityData struct {
	Activity string `json:"activity,omitempty"`
}

type ToolCallData struct {
	ToolID      string `json:"tool_id"`
	ToolName    string `json:"tool_name"`
	DisplayName string `json:"display_name,omitempty"`
	Args        string `json:"args,omitempty"`
	Detail      string `json:"detail,omitempty"`
}

type ToolResultData struct {
	ToolID      string `json:"tool_id"`
	ToolName    string `json:"tool_name"`
	Result      string `json:"result,omitempty"`
	Summary     string `json:"summary,omitempty"`
	Payload     string `json:"payload,omitempty"`
	PayloadMode string `json:"payload_mode,omitempty"`
	IsError     bool   `json:"is_error,omitempty"`
}

type ApprovalRequestData struct {
	ID       string `json:"id"`
	ToolName string `json:"tool_name"`
	Input    string `json:"input"`
}

type ApprovalResponseData struct {
	ID       string `json:"id"`
	Decision string `json:"decision"`
}

type ImageData struct {
	MIME string `json:"mime"`
	Data string `json:"data"`
	Name string `json:"name,omitempty"`
}

type MessageData struct {
	Text        string      `json:"text"`
	DisplayText string      `json:"display_text,omitempty"`
	Kind        string      `json:"kind,omitempty"`
	Images      []ImageData `json:"images,omitempty"`
	MessageID   string      `json:"message_id,omitempty"`
}

func NormalizeClientMessageID(messageID string) string {
	messageID = strings.TrimSpace(messageID)
	if !strings.HasPrefix(messageID, "user-") {
		return ""
	}
	return messageID
}

type AckData struct {
	MessageID string `json:"message_id"`
}

type ModeChangeData struct {
	Mode string `json:"mode"`
}

type ErrorData struct {
	Message string `json:"message"`
	Code    string `json:"code,omitempty"`
	// Agent names the agent a fleet action error is about (unknown_agent,
	// not_pending, spawn_failed ...); "" for the other errors.
	Agent string `json:"agent,omitempty"`
}

// Error codes of the fleet action errors (ErrorData.Code).
const (
	ErrCodeFleetUnavailable   = "fleet_unavailable"   // the share has no fleet (no Room on this host)
	ErrCodeUnknownAgent       = "unknown_agent"       // the agent is not in the roster
	ErrCodeInvalidAction      = "invalid_action"      // malformed or refused input
	ErrCodeNotPending         = "not_pending"         // no such pending approval for that agent
	ErrCodeSpawnFailed        = "spawn_failed"        // SpawnBuilt failed (verbatim)
	ErrCodeFeatureUnavailable = "feature_unavailable" // the host's source lacks the capability
)

type AskUserRequestData struct {
	ID        string            `json:"id"`
	Title     string            `json:"title,omitempty"`
	Questions []AskUserQuestion `json:"questions"`
}

type AskUserQuestion struct {
	ID            string          `json:"id"`
	Prompt        string          `json:"prompt"`
	Kind          string          `json:"kind"`
	Choices       []AskUserChoice `json:"choices,omitempty"`
	AllowFreeform bool            `json:"allow_freeform,omitempty"`
	Placeholder   string          `json:"placeholder,omitempty"`
}

type AskUserChoice struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type AskUserResponseData struct {
	ID      string          `json:"id"`
	Status  string          `json:"status"`
	Answers []AskUserAnswer `json:"answers,omitempty"`
}

type AskUserAnswer struct {
	QuestionID   string   `json:"question_id"`
	ChoiceIDs    []string `json:"choice_ids,omitempty"`
	FreeformText string   `json:"freeform_text,omitempty"`
}

type SubagentSpawnData struct {
	AgentID  string `json:"agent_id"`
	Name     string `json:"name"`
	Task     string `json:"task"`
	Color    string `json:"color,omitempty"`
	ParentID string `json:"parent_id,omitempty"`
}

type SubagentTextData struct {
	AgentID string `json:"agent_id"`
	ID      string `json:"id"`
	Chunk   string `json:"chunk"`
	Done    bool   `json:"done"`
}

type SubagentReasoningData struct {
	AgentID string `json:"agent_id"`
	ID      string `json:"id"`
	Chunk   string `json:"chunk"`
	Done    bool   `json:"done"`
}

type SubagentStatusData struct {
	AgentID string `json:"agent_id"`
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

type SubagentToolCallData struct {
	AgentID     string `json:"agent_id"`
	ToolID      string `json:"tool_id"`
	ToolName    string `json:"tool_name"`
	DisplayName string `json:"display_name,omitempty"`
	Args        string `json:"args,omitempty"`
	Detail      string `json:"detail,omitempty"`
}

type SubagentToolResultData struct {
	AgentID     string `json:"agent_id"`
	ToolID      string `json:"tool_id"`
	ToolName    string `json:"tool_name"`
	DisplayName string `json:"display_name,omitempty"`
	Detail      string `json:"detail,omitempty"`
	Result      string `json:"result"`
	Summary     string `json:"summary,omitempty"`
	Payload     string `json:"payload,omitempty"`
	PayloadMode string `json:"payload_mode,omitempty"`
	IsError     bool   `json:"is_error"`
}

type SubagentCompleteData struct {
	AgentID string `json:"agent_id"`
	Name    string `json:"name"`
	Summary string `json:"summary"`
	Success bool   `json:"success"`
}

// Fleet event payloads (peer-agents #11). Type aliases of the producers'
// structs in internal/peers, so the broker marshals exactly what the Fleet
// emitted and a client decodes with these names. A fleet event travels as
// GatewayMessage{Type: EventRoomPost..., StreamID: the agent ("room" for a
// Room message, "board" for the digest), Data: the payload}; the WebUI
// websocket flattens the same payload into its frame next to type / agent /
// cursor / at.
type (
	RoomPostData    = peers.RoomPostData
	AgentSpawnData  = peers.AgentSpawnData
	AgentStatusData = peers.AgentStatusData
	AgentTextData   = peers.AgentTextData
	BoardUpdateData = peers.BoardUpdateData
	BoardPlanDigest = peers.BoardPlanDigest
	FleetFocusData  = peers.FleetFocusData
	RoomMetaData    = peers.RoomMetaData
)

// RoomPostActionData is the room_post action of a client: Text is posted to
// the Room as the human; Agent, when given, must be in the roster and the
// text is delivered as an @mention of it.
type RoomPostActionData struct {
	Text  string `json:"text"`
	Agent string `json:"agent,omitempty"`
}

// FleetFocusActionData is the fleet_focus action of a client: the agent the
// client looks at ("" or "room" = the Room view). An unknown agent is an
// error.
type FleetFocusActionData struct {
	Agent string `json:"agent"`
}

// PushFleetEvent publishes one fleet event to the share's clients; it lives
// next to PushSubagent* in broker.go (broker_fleet.go holds the fleet seam).

// AgentApprovalData is the payload of the agent_approval event: the per-agent
// approval card of the phone. A request carries agent / id / tool_name /
// input; Resolved announces how a card ended - Decision allow | deny |
// always_allow, by the TUI, the IM or another client - so the phone dismisses
// it. The legacy approval_request (the home agent's dialog) keeps its shape.
type AgentApprovalData struct {
	Agent    string `json:"agent"`
	ID       string `json:"id"`
	ToolName string `json:"tool_name"`
	Input    string `json:"input"`
	Resolved bool   `json:"resolved,omitempty"`
	Decision string `json:"decision,omitempty"`
}

// Kinds of a notification frame.
const (
	NotifyMention  = "mention"  // a Room post that @mentions the human
	NotifyUrgent   = "urgent"   // a Room post flagged urgent
	NotifyApproval = "approval" // an approval is waiting (agent_approval or approval_request)
	NotifyDone     = "done"     // an agent's run ended while a tool call was open (text: its last line)
	NotifyLeft     = "left"     // an agent left the roster or failed (text: the reason)
)

// NotificationData is the payload of the notification frame: the broker's
// push path. It is emitted for a mention of the human, an urgent post, an
// approval, the end of an agent's run and an agent leaving or failing - a
// plain agent post stays in the stream - and carries the agent's name. The
// phone shows it as a local notification; a relay with APNs / FCM forwards it
// as a remote push. It is never recorded for replay.
type NotificationData struct {
	Kind   string `json:"kind"`             // mention | urgent | approval | done | left
	Agent  string `json:"agent"`            // the agent it is about ("" = the host itself)
	Text   string `json:"text"`             // one line for the banner
	ID     string `json:"id,omitempty"`     // the approval id (approval)
	Cursor int64  `json:"cursor,omitempty"` // the Room message id (mention / urgent)
}

// FleetReplayDoneData closes a fleet replay and carries the cursor a client
// resumes from (fleet_resume) after consuming every replayed frame.
type FleetReplayDoneData struct {
	Cursor string `json:"cursor"`
}

// FleetAckData acknowledges a fleet action: the action's name, the agent it
// addressed, the Room cursor a room_post got, the approval id, the workspace
// a spawn settled on, and the pending note of an agent_close that was held
// back (a working agent needs force) or that the Room must confirm.
type FleetAckData struct {
	Action    string `json:"action"`
	Agent     string `json:"agent,omitempty"`
	ID        string `json:"id,omitempty"`
	Cursor    int64  `json:"cursor,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	Pending   bool   `json:"pending,omitempty"`
	Note      string `json:"note,omitempty"`
}

// RoomModeActionData is the room_mode action: `on` turns Room mode on or
// off (absent: unchanged), `name` renames the Room (absent or empty:
// unchanged). Room mode on brings the Room host up beside the home agent;
// off closes the Room and deletes its persisted state, as /room close.
type RoomModeActionData struct {
	On   *bool  `json:"on,omitempty"`
	Name string `json:"name,omitempty"`
}

// PromptActionData is the prompt action: the Reply box of an agent's panel.
// Text goes to that agent verbatim (not through the Room); MessageID is the
// phone's optimistic id, answered with server_ack like a chat message.
type PromptActionData struct {
	Agent     string `json:"agent"`
	Text      string `json:"text"`
	MessageID string `json:"message_id,omitempty"`
}

// ApprovalActionData is the approve / reject action: the decision for ONE
// agent's pending approval card (the command name is the decision).
type ApprovalActionData struct {
	Agent string `json:"agent"`
	ID    string `json:"id"`
}

// SessionSearchActionData is the session picker's search (the session_search
// tool's arguments): keywords ANDed on titles and transcripts, title hits
// first; workspace filters by a path substring; limit caps the rows.
// RequestID is the client's own tag for the search (type-ahead): every search
// runs on its own goroutine, so results may come back out of order and each
// result echoes the id of the search it answers.
type SessionSearchActionData struct {
	Query     string `json:"query,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	Limit     int    `json:"limit,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

// SessionRow is one session of a session_search_result (the session_search
// tool's row): what the spawn sheet needs to pick a session_id.
type SessionRow struct {
	SessionID string    `json:"session_id"`
	Title     string    `json:"title"`
	Workspace string    `json:"workspace"`
	Updated   time.Time `json:"updated"`
	Snippet   string    `json:"snippet"`
}

// SessionSearchResultData answers session_search; RequestID is the echo of
// the action's ("" when the client sent none).
type SessionSearchResultData struct {
	Query     string       `json:"query,omitempty"`
	Sessions  []SessionRow `json:"sessions"`
	Count     int          `json:"count"`
	RequestID string       `json:"request_id,omitempty"`
}

// AgentSpawnActionData is the agent_spawn action (the spawn sheet). Role
// doubles as the default name (lowercase letters, digits and '-'); charter
// is required; workspace / model / session_id are the pickers' answers.
type AgentSpawnActionData struct {
	Role      string `json:"role"`
	Charter   string `json:"charter"`
	Workspace string `json:"workspace,omitempty"`
	Model     string `json:"model,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Name      string `json:"name,omitempty"`
}

// AgentCloseActionData is the agent_close action: force cancels a working
// agent's run. Without it an idle agent closes at once; a working one is
// held back - the ack is pending and asks for force, nothing is closed.
type AgentCloseActionData struct {
	Agent string `json:"agent"`
	Force bool   `json:"force,omitempty"`
}

// FleetResumeActionData asks for the Room stream and the per-agent text after
// a cursor ("room=12;alice=40", the value of the last fleet_replay_done or the
// newest cursors of the frames seen); "" replays the newest page.
type FleetResumeActionData struct {
	Cursor string `json:"cursor"`
}

type RTCOfferData struct {
	SDP  string `json:"sdp"`
	Type string `json:"type"`
}

type RTCAnswerData struct {
	SDP  string `json:"sdp"`
	Type string `json:"type"`
}

type RTCCandidateData struct {
	Candidate     string  `json:"candidate"`
	SDPMid        string  `json:"sdp_mid,omitempty"`
	SDPMLineIndex *uint16 `json:"sdp_mline_index,omitempty"`
}
