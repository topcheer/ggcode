export interface ConfigData {
  vendor: string
  endpoint: string
  model: string
  mode: string
  language: string
  theme: string
}

export interface FileInfo {
  name: string
  isDir: boolean
  size: number
  modified: number
}

export interface Session {
  id: string
  title: string
  workspace: string
  createdAt: number
  updatedAt: number
}

export interface Message {
  id: string
  role: "user" | "assistant" | "system"
  content: string
  timestamp: number
  toolCalls?: ToolCall[]
}

export interface ToolCall {
  id: string
  name: string
  status: "running" | "success" | "error"
  input?: string
  output?: string
}

export interface EndpointInfo {
  key: string
  displayName: string
}

export type ViewMode = "chat" | "settings" | "im" | "files" | "mcp" | "debug" | "lanchat" | "cron"

// --- Fleet / Room (peer-agents US7) ----------------------------------------
// The desktop's fleet API mirrors the WebUI fleet contract: one typed event
// "fleet:frame" carries the flattened frames (type + agent + cursor + at +
// payload fields); the bound methods proxy the fleet actions.

/** One roster row of the agents list (`room` first, then `home`). */
export interface FleetAgent {
  name: string
  role: string
  status: string // idle | working | failed | unavailable | closed
  reason?: string
  inflight?: string
  model?: string
  workspace?: string
  session_id?: string
  charter?: string
  home?: boolean
  isRoom: boolean
  unread: number
  approvals: number
  canClose: boolean
}

/** One Room message (room_post frame; the stream is rebuilt from frames). */
export interface FleetRoomMessage {
  id: number // the Room cursor
  at: string
  from: string
  kind: "post" | "assignment" | "declination" | "join" | "leave" | "notice" | string
  text: string
  mentions?: string[]
  in_reply_to?: number
  task?: string
  urgent?: boolean
}

/** One agent_text frame of an agent panel. */
export interface FleetTranscriptItem {
  seq: number
  at: string
  kind: "text" | "reasoning" | "tool_call" | "tool_result" | string
  text: string
  tool?: string
  tool_id?: string
  is_error?: boolean
}

/** A fleet frame as the Go side flattens it (internal/webui wire form). */
export interface FleetFrame {
  type: string
  agent?: string
  /** Room message id / ring sequence; the resume cursor string on fleet_replay_done. */
  cursor?: number | string
  at?: string
  // agent_text
  kind?: string
  text?: string
  tool?: string
  tool_id?: string
  is_error?: boolean
  // room_post
  from?: string
  mentions?: string[]
  in_reply_to?: number
  task?: string
  urgent?: boolean
  // agent_spawn / agent_status
  role?: string
  model?: string
  workspace?: string
  session_id?: string
  charter?: string
  home?: boolean
  status?: string
  reason?: string
  inflight?: string
  unread?: number
  approvals?: number
  // board_update / replay_done
  plans?: FleetPlanDigest[]
  // room_meta: the Room's name and mode (on = Room mode, /room), the reset
  // generation, the live reset itself and the id floor it dropped up to
  name?: string
  on?: boolean
  gen?: number
  reset?: boolean
  floor?: number
  // fleet_reset: a replay follows (the frames of the new Room stream in)
  replay?: boolean
}

/** What the desktop host can do for the fleet (FleetCapabilities). */
export interface FleetCapabilities {
  /** A spawn from the dialog can build the newcomer's runtime in this process. */
  canSpawn: boolean
}

export interface FleetPlanDigest {
  id: string
  subject: string
  state: string
  rev: number
  coordinator: string
  acceptance: string
  tasks: Record<string, number>
}

/** One row of the spawn dialog's session picker. */
export interface FleetSessionHit {
  id: string
  title: string
  workspace: string
  snippet?: string
  timestamp?: string
}

/** One task of a plan on the Board tab. */
export interface FleetTask {
  id: string
  title: string
  owner?: string
  workspace?: string
  state: string // unassigned | assigned | active | delivered | accepted | declined
  progress?: string
  depends_on?: string[]
  blockedBy?: string[]
  summary?: string
  evidence?: string
  note?: string
  decline_reason?: string
  reassigned_from?: string
  updated_at: string
}

export interface FleetPlan {
  id: string
  rev: number
  subject: string
  goal?: string
  coordinator: string
  acceptance: string // human | coordinator
  state: string // active | done | dropped
  tasks: FleetTask[]
  created_at: string
  updated_at: string
}

export interface FleetSpawnRequest {
  name: string
  role: string
  charter: string
  workspace: string
  model: string
  session_id: string
}

export interface FleetBoardAction {
  action: "accept" | "reopen" | "reassign" | "drop_plan" | "delegate" | string
  plan: string
  task?: string
  note?: string
  owner?: string
  mode?: string
  rev?: number
}

export interface LanChatParticipant {
  node_id: string
  human_nick: string
  agent_nick: string
  mode: string
  endpoint: string
  role: string
  team: string
  online: boolean
  last_seen: number
  workspace?: string
  project_name?: string
  languages?: string[]
  frameworks?: string[]
  has_git?: boolean
  has_tests?: boolean
  agent_busy?: boolean
}

export interface LanChatMessage {
  id: string
  from_node_id: string
  from_role: string
  from_nick: string
  to_node_id: string
  to_role: string
  content: string
  attachments?: { id: string; name: string; size: number; mime_type: string; url: string }[]
  timestamp: number
}

export interface LanChatPendingApproval {
  message: LanChatMessage
  received: string
}

export interface StatusBarData {
  vendor: string
  model: string
  mode: string
  contextUsed: number
  contextTotal: number
  usagePercent: number
  compactRemainingPercent: number
  inputTokens: number
  outputTokens: number
  cacheRead: number
  cacheWrite: number
  cacheHit: number
  pricingType: string
  planLabel: string
  status: string
}
