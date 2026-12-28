// Fleet state for the desktop Room (peer-agents US7): a pure reducer over the
// frames the Go bridge forwards ("fleet:frame" - the flattened WebUI wire
// form: type + agent + cursor + at + payload fields) plus the landing rule.
// Kept free of React so the Room view, the agent panels and the tests share it.

import type { FleetAgent, FleetFrame, FleetPlanDigest, FleetRoomMessage, FleetTranscriptItem } from '../types'

export const FLEET_FRAME_EVENT = 'fleet:frame'

/** The bridge's frame that drops the previous Room before a replay (or alone, when the fleet is gone). */
export const FLEET_RESET_FRAME = 'fleet_reset'

/** Ring size the Go side keeps per agent (agent_text frames are capped alike). */
export const TEXT_RING_SIZE = 400

/** Messages kept in the Room stream (the Go replay page is 200). */
export const ROOM_STREAM_SIZE = 400

export type FleetView = 'single' | 'room' | 'board' | 'agent'

export interface FleetState {
  /** A fleet is present: the roster named it, a replay was announced or ended, or a live frame arrived. */
  active: boolean
  /** The frames of a replay are streaming in (a fleet_reset announced them; fleet_replay_done ends it). */
  replaying: boolean
  /** The roster as the Go side orders it: `room` first, then `home`. */
  agents: FleetAgent[]
  /** The Room stream, oldest first, deduped by cursor. */
  messages: FleetRoomMessage[]
  /** Per-agent transcript ring (what the agent panels show). */
  texts: Record<string, FleetTranscriptItem[]>
  /** The board digest of the last board_update frame (counts per plan). */
  board: FleetPlanDigest[]
  /** Which agent the human looks at ("" = the Room). */
  focus: string
  /** The Room's name and mode (room_meta): on = Room mode (/room); gen is the reset generation - the stream goes when it moves. */
  room: { name: string; on: boolean; gen: number }
  /** The resume cursor of the last replay. */
  cursor: string
  /** The last action error text (an unknown action, a refused spawn...). */
  error: string | null
}

export const emptyFleetState: FleetState = {
  active: false,
  replaying: false,
  agents: [],
  messages: [],
  texts: {},
  board: [],
  focus: '',
  room: { name: '', on: false, gen: 0 },
  cursor: '',
  error: null,
}

export function isRoomAgent(a: FleetAgent): boolean {
  return a.isRoom || a.role === 'room'
}

/** nonRoomAgents lists the workers (the Room agent is infrastructure). */
export function nonRoomAgents(agents: FleetAgent[]): FleetAgent[] {
  return agents.filter(a => !isRoomAgent(a))
}

/** sortAgents orders the roster `room · host` first, then spawn order. */
export function sortAgents(agents: FleetAgent[]): FleetAgent[] {
  const rank = (a: FleetAgent) => (isRoomAgent(a) ? 0 : a.home ? 1 : 2)
  return agents
    .map((a, i) => ({ a, i, r: rank(a) }))
    .sort((x, y) => x.r - y.r || x.i - y.i)
    .map(x => x.a)
}

/**
 * roomLanding is the landing rule of US7 / US3: with two or more workers the
 * Room is the landing view; with only the home agent the desktop behaves as
 * the single-instance UI (the Room stays one keypress away). Room mode turned
 * on (/room) lands on the Room too, as the terminal and the browser do: the
 * human asked for it.
 */
export function roomLanding(state: FleetState): boolean {
  return state.active && (state.room.on || nonRoomAgents(state.agents).length >= 2)
}

/** defaultView is where the desktop lands for a state. */
export function defaultView(state: FleetState): FleetView {
  return roomLanding(state) ? 'room' : 'single'
}

/** mentionsHuman mirrors the Go rule for a highlighted Room row. */
export function mentionsHuman(text: string): boolean {
  return /(?:^|[^\w.-])@(human|you|user|人类|我)\b/i.test(text || '')
}

function upsertAgent(agents: FleetAgent[], patch: Partial<FleetAgent> & { name: string }): FleetAgent[] {
  const idx = agents.findIndex(a => a.name === patch.name)
  let next: FleetAgent[]
  if (idx === -1) {
    const base: FleetAgent = { name: patch.name, role: '', status: 'idle', isRoom: false, unread: 0, approvals: 0, canClose: false }
    next = [...agents, { ...base, ...patch, name: patch.name }]
  } else {
    next = agents.slice()
    next[idx] = { ...agents[idx], ...patch }
  }
  return sortAgents(next)
}

function pushText(texts: Record<string, FleetTranscriptItem[]>, agent: string, item: FleetTranscriptItem) {
  const ring = texts[agent] ?? []
  if (ring.some(t => t.seq === item.seq)) {
    return texts
  }
  return { ...texts, [agent]: [...ring, item].slice(-TEXT_RING_SIZE) }
}

/**
 * applyFleetFrame folds one frame into the state. Frame types the client
 * does not know are ignored, so a newer process never breaks an older UI;
 * a duplicate frame (at-least-once delivery) is dropped by its cursor.
 */
export function applyFleetFrame(state: FleetState, frame: FleetFrame): FleetState {
  if (!frame || typeof frame.type !== 'string') {
    return state
  }
  switch (frame.type) {
    case 'agent_spawn': {
      if (!frame.agent) return state
      const isRoom = frame.role === 'room'
      return {
        ...state,
        active: true,
        agents: upsertAgent(state.agents, {
          name: frame.agent, role: frame.role ?? '', model: frame.model, workspace: frame.workspace,
          session_id: frame.session_id, charter: frame.charter, home: !!frame.home, isRoom,
          status: frame.status ?? 'idle', canClose: !frame.home && !isRoom,
        }),
      }
    }
    case 'agent_status': {
      if (!frame.agent) return state
      if (frame.status === 'closed') {
        const texts = { ...state.texts }
        delete texts[frame.agent]
        return { ...state, active: true, agents: state.agents.filter(a => a.name !== frame.agent), texts }
      }
      // Only the fields the frame carries (omitempty on the wire) change - but
      // the current tool is the status frame's to clear: an idle agent's frame
      // carries no inflight (omitempty) and the header must not keep the last one.
      const patch: Partial<FleetAgent> & { name: string } = { name: frame.agent, status: frame.status ?? 'idle', unread: frame.unread ?? 0, approvals: frame.approvals ?? 0, inflight: frame.inflight ?? '' }
      if (frame.reason !== undefined) patch.reason = frame.reason
      if (frame.model !== undefined) patch.model = frame.model
      if (frame.workspace !== undefined) patch.workspace = frame.workspace
      if (frame.role !== undefined) patch.role = frame.role
      return { ...state, active: true, agents: upsertAgent(state.agents, patch) }
    }
    case 'room_post': {
      if (typeof frame.cursor !== 'number') return state
      if (state.messages.some(m => m.id === frame.cursor)) return state
      const msg: FleetRoomMessage = {
        id: frame.cursor, at: frame.at ?? '', from: frame.agent ?? '', kind: frame.kind ?? 'post', text: frame.text ?? '',
        mentions: frame.mentions, in_reply_to: frame.in_reply_to, task: frame.task, urgent: !!frame.urgent,
      }
      return { ...state, active: true, messages: [...state.messages, msg].slice(-ROOM_STREAM_SIZE) }
    }
    case 'agent_text': {
      if (!frame.agent || typeof frame.cursor !== 'number') return state
      return {
        ...state, active: true,
        texts: pushText(state.texts, frame.agent, {
          seq: frame.cursor, at: frame.at ?? '', kind: frame.kind ?? 'text', text: frame.text ?? '',
          tool: frame.tool, tool_id: frame.tool_id, is_error: !!frame.is_error,
        }),
      }
    }
    case 'room_meta': {
      // The Room's name and mode lead every replay and follow /room,
      // /room setname and /room close. The old stream goes on the reset (up to
      // its floor - the closing notice may have arrived first) and on a
      // generation learnt from a replay (the Room was closed while this app
      // was offline). A frame alone does not make a fleet present.
      const gen = frame.gen ?? 0
      const genMoved = gen !== state.room.gen
      const messages = frame.reset ? state.messages.filter(m => m.id > (frame.floor ?? 0)) : genMoved ? [] : state.messages
      return { ...state, room: { name: frame.name ?? '', on: !!frame.on, gen }, messages }
    }
    case 'board_update':
      return { ...state, active: true, board: Array.isArray(frame.plans) ? frame.plans : [] }
    case 'fleet_focus':
      return { ...state, active: true, focus: frame.agent ?? '' }
    case 'fleet_reset':
      // A new Room (a workspace switch, a replay on demand) or none at all:
      // the previous stream, roster, rings and Board go, so two Rooms whose
      // cursors both start at 1 never merge. `replay` says a fleet's frames
      // follow: the fleet is present (the shell keeps its Room) but its roster
      // is not here yet - the done frame ends that.
      return { ...emptyFleetState, active: frame.replay === true, replaying: frame.replay === true }
    case 'fleet_replay_done':
      return { ...state, active: true, replaying: false, cursor: typeof frame.cursor === 'string' ? frame.cursor : '' }
    default:
      return state
  }
}

/**
 * setAgents replaces the roster from FleetAgents (the initial load / a refresh).
 * A non-empty roster means a fleet is present: the landing rule and the Room
 * button must not wait for the first live frame (which would flip the view
 * mid-chat).
 */
export function setAgents(state: FleetState, agents: FleetAgent[]): FleetState {
  const sorted = sortAgents(agents ?? [])
  return { ...state, agents: sorted, active: sorted.length > 0 ? true : state.active }
}

/** setError records an action's error text (null clears it). */
export function setError(state: FleetState, error: string | null): FleetState {
  return { ...state, error }
}

/** errorText renders a rejected fleet action for the UI. */
export function errorText(err: unknown): string {
  if (err == null) return ''
  if (typeof err === 'string') return err
  if (typeof err === 'object' && 'message' in err && typeof (err as { message: unknown }).message === 'string') {
    return (err as { message: string }).message
  }
  return String(err)
}

/** statusDot is the CSS color of an agent's status word. */
export function statusColor(status: string): string {
  switch (status) {
    case 'working':
      return 'var(--color-success, #22c55e)'
    case 'failed':
      return 'var(--color-error, #ef4444)'
    case 'unavailable':
      return 'var(--color-warning, #f59e0b)'
    default:
      return 'var(--text-tertiary, #6b7280)'
  }
}

/** workspaceLabel shortens a path for the agents list (last two segments). */
export function workspaceLabel(path: string | undefined): string {
  if (!path) return ''
  const parts = path.split('/').filter(Boolean)
  if (parts.length <= 2) return path
  return '…/' + parts.slice(-2).join('/')
}

/** timeLabel renders a frame timestamp as HH:MM. */
export function timeLabel(at: string): string {
  if (!at) return ''
  const d = new Date(at)
  if (Number.isNaN(d.getTime())) return ''
  return d.toTimeString().slice(0, 5)
}
