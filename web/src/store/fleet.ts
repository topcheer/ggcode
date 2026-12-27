import { create } from "zustand";
import type { BoardPlanDigest, ChatWS, SessionRow, StreamMsg } from "@/ws/client";

/** Fleet console store (peer-agents #11/#20, docs/guide/webui.md「Fleet console」):
 *  the fleet frames of the chat socket folded into the roster, the Room stream,
 *  the per-agent transcripts, the board digest and the focus; the actions ride
 *  the same socket. No frame ever arrives on a host without a fleet: `present`
 *  stays false and the single-agent chat is untouched. */

export type AgentRow = {
  name: string;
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

export type AgentTextItem = {
  cursor: number;
  at?: string;
  kind: string; // text | reasoning | tool_call | tool_result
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

type FleetStore = {
  ws: ChatWS | null;
  present: boolean; // a fleet frame (or /api/fleet) arrived: the console is on
  agents: Record<string, AgentRow>;
  order: string[]; // roster order (home first, then spawn order)
  posts: RoomPost[];
  transcripts: Record<string, AgentTextItem[]>;
  board: { reason?: string; plans: BoardPlanDigest[]; seq: number }; // seq bumps on every board_update
  plans: BoardPlan[] | null; // the detail of GET /api/fleet/board
  focus: string; // "" = the Room view
  cursor: string; // the resume point of the last replay
  replayDone: boolean;
  hostWorkspace: string;
  ack: FleetAck | null;
  error: FleetError | null;
  sessionResults: { id: string; rows: SessionRow[] } | null;

  attach: (ws: ChatWS | null) => void;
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
  cursor: "",
  replayDone: false,
  hostWorkspace: "",
  ack: null,
  error: null,
  sessionResults: null,

  attach: (ws) => set({ ws }),

  applyMsg: (m) =>
    set((st) => {
      switch (m.type) {
        case "room_post": {
          const posts = insertByCursor(st.posts, { cursor: m.cursor, at: m.at, agent: m.agent, from: m.from, kind: m.kind, text: m.text, mentions: m.mentions, in_reply_to: m.in_reply_to, task: m.task, urgent: m.urgent }, MAX_POSTS);
          return { present: true, posts };
        }
        case "agent_spawn": {
          const row: AgentRow = {
            name: m.name || m.agent, role: m.role, status: m.status, model: m.model, workspace: m.workspace,
            session_id: m.session_id, charter: m.charter, spawned_by: m.spawned_by, home: m.home, at: m.at,
            // the live state follows in an agent_status frame; keep what we had
            unread: st.agents[m.agent]?.unread ?? 0, approvals: st.agents[m.agent]?.approvals ?? 0,
            inflight: st.agents[m.agent]?.inflight,
          };
          const name = row.name;
          const order = st.order.includes(name) ? st.order : [...st.order, name];
          return { present: true, agents: { ...st.agents, [name]: row }, order };
        }
        case "agent_status": {
          if (m.status === "closed") {
            const agents = { ...st.agents };
            delete agents[m.agent];
            const transcripts = { ...st.transcripts };
            delete transcripts[m.agent];
            const focus = st.focus === m.agent ? "" : st.focus;
            return { present: true, agents, transcripts, order: st.order.filter((n) => n !== m.agent), focus };
          }
          const prev = st.agents[m.agent] ?? { name: m.agent, role: m.role ?? "", status: m.status, workspace: m.workspace ?? "", unread: 0, approvals: 0 };
          const row: AgentRow = {
            ...prev,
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
          return { present: true, agents: { ...st.agents, [m.agent]: row }, order };
        }
        case "agent_text": {
          const items = insertByCursor(st.transcripts[m.agent] ?? [], { cursor: m.cursor, at: m.at, kind: m.kind, text: m.text, tool: m.tool, tool_id: m.tool_id, is_error: m.is_error }, MAX_TEXT);
          return { present: true, transcripts: { ...st.transcripts, [m.agent]: items } };
        }
        case "board_update":
          return { present: true, board: { reason: m.reason, plans: m.plans ?? [], seq: st.board.seq + 1 } };
        case "fleet_focus":
          return { present: true, focus: m.agent };
        case "fleet_replay_done":
          return { present: true, replayDone: true, cursor: m.cursor };
        case "fleet_ack":
          return { present: true, ack: { ...m, at: Date.now() }, error: null };
        case "session_search_result":
          return { present: true, sessionResults: { id: m.request_id ?? "", rows: m.sessions ?? [] } };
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
        return { present: true, agents, order, focus: d.focus ?? st.focus, hostWorkspace: d.host_workspace ?? st.hostWorkspace };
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
    get().ws?.sendFleetAction({ type: "room_post", text: t, ...(agent ? { agent } : {}) });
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
