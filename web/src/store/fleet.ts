import { create } from "zustand";
import type { BoardPlanDigest, ChatWS, SessionRow, StreamMsg } from "@/ws/client";

/** Fleet console store (peer-agents #11/#20, docs/guide/webui.md「Fleet console」):
 *  the fleet frames of the chat socket folded into the roster, the Room stream,
 *  the per-agent transcripts, the board digest and the focus; the actions ride
 *  the same socket. No frame ever arrives on a host without a fleet, and with
 *  the home agent alone `present` stays false too (consolePresent): the
 *  single-agent chat is untouched. A (re)connect replays the roster and
 *  fleet_replay_done reconciles the client against it, so an agent that left
 *  while this tab was offline never lingers as a ghost (P1-1). */

export type AgentRow = {
  name: string; // the roster name: the key the client addresses the agent by
  // seat_id: the id humans read for the agent - its LAN identity (e.g.
  // DapperPanda_developer_agent), what every surface shows (seat ids, owner
  // ruling 2027-01-01); absent on an older host, then the name shows.
  seat_id?: string;
  role: string;
  status: string; // idle | working | failed | unavailable
  reason?: string;
  model?: string;
  workspace: string;
  session_id?: string;
  charter?: string;
  spawned_by?: string;
  home?: boolean;
  inflight?: string; // the tool a working agent runs now
  unread: number;
  approvals: number;
  at?: string;
};

export type RoomPost = {
  cursor: number;
  at?: string;
  agent: string; // the speaker (human / agent / system)
  from?: string;
  kind?: string; // post | assignment | declination | join | leave | notice
  text: string;
  mentions?: string[];
  in_reply_to?: number;
  task?: string;
  urgent?: boolean;
};

/** The kinds of an agent_text ring item; "prompt" is what the human (or the
 *  Room) said to the agent - rendered as the user's words, not the agent's. */
export type AgentTextKind = "text" | "reasoning" | "tool_call" | "tool_result" | "prompt";

export type AgentTextItem = {
  cursor: number;
  at?: string;
  kind: AgentTextKind;
  text: string;
  tool?: string;
  tool_id?: string;
  is_error?: boolean;
};

export type BoardTask = {
  id: string;
  title: string;
  owner?: string;
  workspace?: string;
  state: string; // unassigned | assigned | active | delivered | accepted | declined
  progress?: string;
  depends_on?: string[];
  summary?: string;
  evidence?: string;
  note?: string;
  decline_reason?: string;
  reassigned_from?: string;
  updated_at?: string;
};

export type BoardPlan = {
  id: string;
  rev: number;
  subject: string;
  goal?: string;
  coordinator: string;
  acceptance: string; // human | coordinator
  state: string; // active | done | dropped
  tasks: BoardTask[];
  created_at?: string;
  updated_at?: string;
};

export type FleetAck = Extract<StreamMsg, { type: "fleet_ack" }> & { at: number };
export type FleetError = { error: string; agent?: string; action?: string; at: number };

export type SpawnFields = { role: string; charter?: string; workspace?: string; model?: string; session_id?: string };
export type BoardActionFields = { op: "accept" | "reopen" | "reassign" | "drop_plan" | "delegate"; plan_id: string; task_id?: string; note?: string; owner?: string; rev?: number };

// Caps: the Room keeps the newest MAX_POSTS messages, a transcript the newest
// MAX_TEXT ring items (the server pages 200 / 100 on replay).
const MAX_POSTS = 500;
const MAX_TEXT = 400;

type ConnState = "connecting" | "open" | "closed";

// sessionStorage key of the replay cursor: a reload resumes after the last
// frame the tab saw instead of replaying the whole Room / every ring.
export const FLEET_CURSOR_KEY = "ggcode-fleet-cursor";

export function readCursor(): string {
  try {
    return typeof sessionStorage !== "undefined" ? (sessionStorage.getItem(FLEET_CURSOR_KEY) ?? "") : "";
  } catch {
    return ""; // storage blocked (private mode, sandboxed iframe): replay from the start
  }
}

function writeCursor(cursor: string) {
  try {
    if (typeof sessionStorage !== "undefined") sessionStorage.setItem(FLEET_CURSOR_KEY, cursor);
  } catch {
    /* the in-memory cursor still serves this tab */
  }
}

// The roster the current replay announced (agent_spawn / agent_status names
// since the last "connecting"); fleet_replay_done drops every row it did not
// announce. null outside a replay: a replay_done without a preceding connect
// is trusted as is (nothing is dropped).
let replaySeen: Set<string> | null = null;

/** The console is on for a fleet only (P1-6): two or more agents, or any
 *  non-home agent. The home agent alone keeps the plain chat, as the docs
 *  promise; a frame alone (a Room post, a board digest) never turns it on. */
export function consolePresent(order: string[], agents: Record<string, AgentRow>): boolean {
  let named = 0;
  for (const name of order) {
    const a = agents[name];
    if (!a) continue;
    named++;
    if (!a.home) return true;
  }
  return named >= 2;
}

type FleetStore = {
  ws: ChatWS | null;
  present: boolean; // a fleet is on the host (consolePresent: two agents or a non-home one): the console is shown
  agents: Record<string, AgentRow>;
  order: string[]; // roster order (home first, then spawn order)
  posts: RoomPost[];
  transcripts: Record<string, AgentTextItem[]>;
  board: { reason?: string; plans: BoardPlanDigest[]; seq: number }; // seq bumps on every board_update
  plans: BoardPlan[] | null; // the detail of GET /api/fleet/board
  focus: string; // "" = the Room view
  // The Room's name and mode (room_meta): on = Room mode (/room: the Room host
  // runs beside home); gen is the Room's reset generation (one more per
  // /room close) - the stream is dropped when it moves.
  room: { name: string; on: boolean; gen: number };
  cursor: string; // the resume point of the last replay (kept in sessionStorage: readCursor)
  replayDone: boolean; // false while a (re)connect's replay runs: the console shows 同步中… instead of stale rows
  conn: ConnState;
  hostWorkspace: string;
  ack: FleetAck | null;
  error: FleetError | null;
  sessionResults: { id: string; rows: SessionRow[] } | null;

  attach: (ws: ChatWS | null) => void;
  /** The chat socket's state: "connecting" restarts the replay bookkeeping (P1-1). */
  setConn: (s: ConnState) => void;
  applyMsg: (m: StreamMsg) => void;
  loadSnapshot: () => Promise<void>;
  loadPlans: () => Promise<void>;
  /** Posts to the Room as the human; with an agent the text becomes an @mention. */
  post: (text: string, agent?: string) => void;
  /** Opens an agent panel ("" = back to the Room). */
  setFocus: (agent: string) => void;
  spawn: (fields: SpawnFields) => void;
  close: (agent: string, force?: boolean) => void;
  catchUp: (agent?: string) => void;
  boardAction: (a: BoardActionFields) => void;
  /** Turns Room mode on (/room) or off (/room close: the Room's persisted state goes). */
  roomMode: (on: boolean) => void;
  /** Names the Room (/room setname). */
  setRoomName: (name: string) => void;
  /** Keyword search over the persisted sessions of every workspace; returns the request id. */
  searchSessions: (query: string, workspace?: string, limit?: number) => string;
  dismissError: () => void;
};

function insertByCursor<T extends { cursor: number }>(items: T[], item: T, cap: number): T[] {
  const idx = items.findIndex((x) => x.cursor === item.cursor);
  if (idx >= 0) {
    const next = items.slice();
    next[idx] = item;
    return next;
  }
  const next = items.slice();
  let at = next.length;
  while (at > 0 && next[at - 1].cursor > item.cursor) at--;
  next.splice(at, 0, item);
  return next.length > cap ? next.slice(next.length - cap) : next;
}

export const useFleet = create<FleetStore>((set, get) => ({
  ws: null,
  present: false,
  agents: {},
  order: [],
  posts: [],
  transcripts: {},
  board: { plans: [], seq: 0 },
  plans: null,
  focus: "",
  room: { name: "", on: false, gen: 0 },
  cursor: readCursor(),
  replayDone: false,
  conn: "closed",
  hostWorkspace: "",
  ack: null,
  error: null,
  sessionResults: null,

  attach: (ws) => set({ ws }),

  // A reconnect replays from the cursor: until fleet_replay_done the console
  // shows 同步中… rather than the rows of the previous connection (P1-1).
  setConn: (conn) => {
    if (conn === "connecting") replaySeen = new Set();
    set(conn === "connecting" ? { conn, replayDone: false } : { conn });
  },

  applyMsg: (m) =>
    set((st) => {
      switch (m.type) {
        case "room_post": {
          const posts = insertByCursor(st.posts, { cursor: m.cursor, at: m.at, agent: m.agent, from: m.from, kind: m.kind, text: m.text, mentions: m.mentions, in_reply_to: m.in_reply_to, task: m.task, urgent: m.urgent }, MAX_POSTS);
          return { present: consolePresent(st.order, st.agents), posts };
        }
        case "agent_spawn": {
          const row: AgentRow = {
            name: m.name || m.agent, seat_id: m.seat_id, role: m.role, status: m.status, model: m.model, workspace: m.workspace,
            session_id: m.session_id, charter: m.charter, spawned_by: m.spawned_by, home: m.home, at: m.at,
            // the live state follows in an agent_status frame; keep what we had
            unread: st.agents[m.agent]?.unread ?? 0, approvals: st.agents[m.agent]?.approvals ?? 0,
            inflight: st.agents[m.agent]?.inflight,
          };
          const name = row.name;
          const order = st.order.includes(name) ? st.order : [...st.order, name];
          const agents = { ...st.agents, [name]: row };
          // The replay announces every live agent; fleet_replay_done drops the rest.
          replaySeen?.add(name);
          return { present: consolePresent(order, agents), agents, order };
        }
        case "agent_status": {
          if (m.status === "closed") {
            const agents = { ...st.agents };
            delete agents[m.agent];
            const transcripts = { ...st.transcripts };
            delete transcripts[m.agent];
            const focus = st.focus === m.agent ? "" : st.focus;
            const order = st.order.filter((n) => n !== m.agent);
            return { present: consolePresent(order, agents), agents, transcripts, order, focus };
          }
          const prev = st.agents[m.agent] ?? { name: m.agent, role: m.role ?? "", status: m.status, workspace: m.workspace ?? "", unread: 0, approvals: 0 };
          const row: AgentRow = {
            ...prev,
            seat_id: m.seat_id || prev.seat_id,
            status: m.status,
            reason: m.reason,
            inflight: m.inflight,
            unread: m.unread ?? prev.unread ?? 0,
            approvals: m.approvals ?? prev.approvals ?? 0,
            role: m.role || prev.role,
            model: m.model || prev.model,
            workspace: m.workspace || prev.workspace,
          };
          const order = st.order.includes(m.agent) ? st.order : [...st.order, m.agent];
          const agents = { ...st.agents, [m.agent]: row };
          // A live status names the agent as much as its spawn does.
          replaySeen?.add(m.agent);
          return { present: consolePresent(order, agents), agents, order };
        }
        case "agent_text": {
          const items = insertByCursor(st.transcripts[m.agent] ?? [], { cursor: m.cursor, at: m.at, kind: m.kind, text: m.text, tool: m.tool, tool_id: m.tool_id, is_error: m.is_error }, MAX_TEXT);
          return { present: consolePresent(st.order, st.agents), transcripts: { ...st.transcripts, [m.agent]: items } };
        }
        case "board_update":
          return { present: consolePresent(st.order, st.agents), board: { reason: m.reason, plans: m.plans ?? [], seq: st.board.seq + 1 } };
        case "fleet_focus":
          return { present: consolePresent(st.order, st.agents), focus: m.agent };
        case "room_meta": {
          // The Room's name and mode lead every replay and follow every
          // /room, /room setname and /room close. The old stream is dropped on
          // the reset itself and whenever the generation moved since this tab
          // saw it (the Room was closed while the tab was offline): up to the
          // reset's floor on the live event (the closing notice may have
          // arrived first - the frames travel separate paths), everything on a
          // generation change learnt from a replay. The message ids keep
          // growing across a reset, so the cursor stays valid.
          const gen = m.gen ?? 0;
          const genMoved = gen !== st.room.gen;
          const posts = m.reset ? st.posts.filter((p) => p.cursor > (m.floor ?? 0)) : genMoved ? [] : st.posts;
          return {
            present: consolePresent(st.order, st.agents),
            room: { name: m.name ?? "", on: !!m.on, gen },
            posts,
          };
        }
        case "fleet_replay_done": {
          // Reconcile with the roster the replay announced (P1-1): the rows and
          // transcripts it did not name are agents that left while this tab was
          // offline (the server replays the live agents only); a dropped focus
          // falls back to the Room. The cursor is persisted for the next reload.
          const seen = replaySeen;
          replaySeen = null;
          let agents = st.agents;
          let transcripts = st.transcripts;
          let order = st.order;
          let focus = st.focus;
          if (seen) {
            agents = {};
            for (const [name, row] of Object.entries(st.agents)) if (seen.has(name)) agents[name] = row;
            transcripts = {};
            for (const [name, items] of Object.entries(st.transcripts)) if (seen.has(name)) transcripts[name] = items;
            order = st.order.filter((n) => seen.has(n));
            if (focus && !seen.has(focus)) focus = "";
          }
          writeCursor(m.cursor);
          return { present: consolePresent(order, agents), agents, transcripts, order, focus, replayDone: true, cursor: m.cursor };
        }
        case "fleet_ack":
          return { present: consolePresent(st.order, st.agents), ack: { ...m, at: Date.now() }, error: null };
        case "session_search_result":
          return { present: consolePresent(st.order, st.agents), sessionResults: { id: m.request_id ?? "", rows: m.sessions ?? [] } };
        case "error":
          if (!m.action) return {};
          return { error: { error: m.error, agent: m.agent, action: m.action, at: Date.now() } };
        default:
          return {};
      }
    }),

  loadSnapshot: async () => {
    try {
      const res = await fetch("/api/fleet");
      if (!res.ok) return;
      const d = (await res.json()) as { available?: boolean; focus?: string; host_workspace?: string; agents?: Array<Partial<AgentRow> & { name: string }> };
      if (!d.available) return;
      set((st) => {
        const agents = { ...st.agents };
        const order = st.order.slice();
        for (const a of d.agents ?? []) {
          const prev = agents[a.name];
          agents[a.name] = {
            ...(prev ?? { name: a.name, role: a.role ?? "", status: a.status ?? "idle", workspace: a.workspace ?? "", unread: 0, approvals: 0 }),
            ...a,
            unread: a.unread ?? prev?.unread ?? 0,
            approvals: a.approvals ?? prev?.approvals ?? 0,
          };
          if (!order.includes(a.name)) order.push(a.name);
        }
        return { present: consolePresent(order, agents), agents, order, focus: d.focus ?? st.focus, hostWorkspace: d.host_workspace ?? st.hostWorkspace };
      });
    } catch {
      /* the frames still arrive; the snapshot is an optimisation */
    }
  },

  loadPlans: async () => {
    try {
      const res = await fetch("/api/fleet/board");
      if (!res.ok) return;
      const d = (await res.json()) as { plans?: BoardPlan[] };
      set({ plans: Array.isArray(d.plans) ? d.plans : [] });
    } catch {
      /* keep the last detail */
    }
  },

  post: (text, agent) => {
    const t = text.trim();
    if (!t) return;
    // An addressed post names the agent by what the human picked: its seat id
    // when the host sent one (the server resolves it), the roster name otherwise.
    const who = agent ? agentAddress(get().agents[agent], agent) : undefined;
    get().ws?.sendFleetAction({ type: "room_post", text: t, ...(who ? { agent: who } : {}) });
  },

  setFocus: (agent) => {
    set({ focus: agent }); // immediate; the fleet_focus event confirms (and mirrors other clients)
    get().ws?.sendFleetAction({ type: "fleet_focus", agent });
  },

  spawn: (fields) => {
    get().ws?.sendFleetAction({ type: "agent_spawn", role: fields.role.trim(), charter: fields.charter, workspace: fields.workspace, model: fields.model, session_id: fields.session_id });
  },

  close: (agent, force) => {
    get().ws?.sendFleetAction({ type: "agent_close", agent, force: !!force });
  },

  catchUp: (agent) => {
    get().ws?.sendFleetAction({ type: "catch_up", ...(agent ? { agent } : {}) });
  },

  boardAction: (a) => {
    get().ws?.sendFleetAction({ type: "board_action", ...a });
  },

  roomMode: (on) => {
    get().ws?.sendFleetAction({ type: "room_mode", on });
  },

  setRoomName: (name) => {
    get().ws?.sendFleetAction({ type: "room_mode", name });
  },

  searchSessions: (query, workspace, limit) => {
    const id = `ss-${Date.now()}-${Math.floor(Math.random() * 1e6)}`;
    get().ws?.sendFleetAction({ type: "session_search", query: query.trim(), ...(workspace ? { workspace } : {}), ...(limit ? { limit } : {}), request_id: id });
    return id;
  },

  dismissError: () => set({ error: null }),
}));

/** The roster names in order (home first, then spawn order), skipping names without a row. */
export function agentNames(order: string[], agents: Record<string, AgentRow>): string[] {
  return order.filter((n) => !!agents[n]);
}

/** The label a human reads for an agent row: its seat id when the host sent one,
 *  its roster name otherwise. */
export function agentLabel(a: AgentRow | undefined): string {
  return a?.seat_id || a?.name || "";
}

/** The label for a roster name a frame or the Board carried (a Room speaker, an
 *  owner, a spawner): the roster row's seat id when the name is a roster agent,
 *  the name itself otherwise (the human, system, a remote member, an unknown). */
export function agentLabelOf(agents: Record<string, AgentRow>, name: string | undefined): string {
  if (!name) return "";
  return agents[name]?.seat_id || name;
}

/** What an action names the agent by: the seat id when the host sent one (the
 *  server resolves it - peers.Fleet.ResolveSeat), the roster name otherwise. */
export function agentAddress(a: AgentRow | undefined, name: string): string {
  return a?.seat_id || name;
}
