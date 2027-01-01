// WS 客户端 — 契约对齐 internal/webui/server_websocket.go（已核）
// 下行: text_delta|reasoning_delta|tool_call_chunk|tool_call|tool_result|system|done{usage?}|error{error}|user_ack{text}
//       interaction{kind,id,tool_name?,input?,request?,agent?} | interaction_resolved{kind,id,decision,agent?} | interaction_ack{id,agent?}  (#5865 审批/问卷;#20 agent = 所属 fleet agent)
//       fleet 帧（peer-agents #11/#20,docs/guide/webui.md「Fleet console」）:
//       room_post | agent_spawn | agent_status | agent_text | board_update | fleet_focus | fleet_replay_done{cursor}
//       fleet_ack{action,...} | session_search_result{sessions,count,request_id?}
// 上行: {type:"user_message", text, images?, files?, agent?}  （agent = 面板范围:直送该 agent,不经宿主 chatBridge）
//       {type:"interaction_response", id, decision, answers?, agent?}  （应答待处理的审批/问卷）
//       fleet 动作: room_post | fleet_focus / agent_focus | agent_spawn | agent_close | session_search | board_action | catch_up | room_mode
// 服务端 30s ping(浏览器自动 pong), 90s 读超时, busy 时回 error;重连带 ?cursor= 只补游标之后的 fleet 帧

export type BoardPlanDigest = { id: string; subject: string; state: string; rev: number; coordinator: string; acceptance: string; tasks: Record<string, number> };
export type SessionRow = { session_id: string; title: string; workspace: string; updated: string; snippet: string };

export type StreamMsg =
  | { type: "text_delta"; text: string }
  | { type: "reasoning_delta"; text: string }
  | { type: "tool_call_chunk"; id: string; name: string; arguments: string }
  // done 事件附带服务端展示名/目标(tool.DescribeTool),卡片永不渲染裸工具名
  | { type: "tool_call"; id: string; name: string; arguments: string; display_name?: string; detail?: string }
  // 结果按 id 精确关联;summary/payload/payload_mode 为结果展示形态(tool.DescribeToolResult)
  | { type: "tool_result"; id?: string; name: string; result: string; is_error: boolean; display_name?: string; detail?: string; summary?: string; payload?: string; payload_mode?: string }
  | { type: "system"; text: string }
  | { type: "done"; usage?: { input_tokens: number; output_tokens: number } }
  // error: fleet 动作的错误附 action / agent(服务端 fleetErrorFrame)
  | { type: "error"; error: string; action?: string; agent?: string }
  | { type: "user_ack"; text: string; agent?: string }
  // 二层契约(§6.1 实时流):后端 emit 后前端自动激活;零事件=完全降级不变
  | { type: "subagent_delta"; id: string; kind: "text" | "reasoning"; text: string }
  | { type: "subagent_done"; id: string; result: string; is_error: boolean }
  // 插入消息队列三事件(append/dequeue/clear)+连接时 list 快照——镜像 TUI 排队区
  // 每个事件都附带全量 items 快照与递增 seq(以快照为准;乱序到达的旧快照按 seq 丢弃)
  | { type: "queue"; event: "append" | "dequeue" | "clear" | "list"; text?: string; items?: string[]; count?: number; seq?: number }
  // ask-type gates (#5865): approval | ask_user, replayed on connect;agent = 所属 fleet agent(宿主未标注时缺省)
  | { type: "interaction"; kind: "approval" | "ask_user"; id: string; tool_name?: string; input?: string; request?: AskUserRequest; agent?: string }
  | { type: "interaction_resolved"; kind: "approval" | "ask_user"; id: string; decision?: string; agent?: string }
  | { type: "interaction_ack"; id: string; agent?: string }
  // fleet 帧:载荷平铺在信封旁(type, agent, 游标类带 cursor, at);去重键 (type, agent, cursor)
  | { type: "room_post"; agent: string; cursor: number; at?: string; from?: string; kind?: string; text: string; mentions?: string[]; in_reply_to?: number; task?: string; urgent?: boolean }
  // seat_id: the id humans read for the agent (its LAN identity, e.g. DapperPanda_developer_agent);
  // `agent` / `name` stay the roster name the client keys and addresses it by. Absent on an older host.
  | { type: "agent_spawn"; agent: string; at?: string; name: string; seat_id?: string; role: string; model?: string; workspace: string; session_id?: string; charter?: string; spawned_by?: string; home?: boolean; status: string }
  | { type: "agent_status"; agent: string; seat_id?: string; status: string; reason?: string; inflight?: string; unread?: number; approvals?: number; role?: string; model?: string; workspace?: string }
  // agent_text 的 kind "prompt" = 人/Room 对该 agent 说的话(wake),渲染为用户侧气泡而非 agent 的发言
  | { type: "agent_text"; agent: string; cursor: number; at?: string; kind: "text" | "reasoning" | "tool_call" | "tool_result" | "prompt"; text: string; tool?: string; tool_id?: string; is_error?: boolean }
  | { type: "board_update"; reason?: string; plans: BoardPlanDigest[] }
  | { type: "fleet_focus"; agent: string }
  | { type: "room_meta"; name?: string; on?: boolean; gen: number; reset?: boolean; floor?: number; at?: string }
  | { type: "fleet_replay_done"; cursor: string }
  // fleet 动作回执 / 错误(fleet_ack 的字段随 action 而异,见 docs/guide/webui.md)
  | { type: "fleet_ack"; action: string; agent?: string; cursor?: number; pending?: boolean; op?: string; plan_id?: string; task_id?: string; rev?: number; workspace?: string; session_id?: string; status?: string; asked?: string[] }
  | { type: "session_search_result"; sessions: SessionRow[]; count: number; request_id?: string };

export type AskUserChoice = { id: string; label: string };
export type AskUserQuestion = {
  id: string; title: string; prompt: string; kind: "single" | "multi" | "text";
  choices?: AskUserChoice[]; allow_freeform?: boolean; placeholder?: string;
};
export type AskUserRequest = { title?: string; questions: AskUserQuestion[] };
export type InteractionAnswer = { question_id: string; choice_ids?: string[]; freeform_text?: string };

/** 上行动作载荷(fleet 动作 / 用户消息 / 审批应答的公共形状) */
export type OutboundAction = { type: string; [key: string]: unknown };

type Handlers = {
  onMsg: (m: StreamMsg) => void;
  onState: (s: "connecting" | "open" | "closed") => void;
  /** 重连时的 fleet 游标(room=..;agent=..):只补该游标之后的 fleet 帧;缺省从头回放 */
  getCursor?: () => string;
};

export class ChatWS {
  private ws: WebSocket | null = null;
  private retry = 0;
  private queue: string[] = []; // 断线补发队列(§4.4 乐观 UI)
  private closedByUser = false;
  private timer: ReturnType<typeof setTimeout> | null = null;

  constructor(private url: string, private h: Handlers) {
    this.connect();
  }

  private connect() {
    this.h.onState("connecting");
    // WS 握手鉴权(auth.go:WebSocket 路由接受 query token;浏览器 WS API 无法自定义
    // Authorization 头)。token 由 server_static.go authScript 在 #token= 首访时写入
    // sessionStorage——此处消费,缺失则裸连(服务器未启用鉴权时也可用)
    const tok = sessionStorage.getItem("ggcode-ws-token");
    // 游标由 store/fleet 持有并持久化在 sessionStorage(P1-1):刷新页面后首次连接也只补缺的帧
    const cursor = this.h.getCursor?.();
    const extra = new URLSearchParams();
    if (tok) extra.set("token", tok);
    if (cursor) extra.set("cursor", cursor);
    const qs = extra.toString();
    const url = this.url + (qs ? (this.url.includes("?") ? "&" : "?") + qs : "");
    const ws = new WebSocket(url);
    this.ws = ws;
    ws.onopen = () => {
      this.retry = 0;
      this.h.onState("open");
      // 补发断线期间积压消息
      while (this.queue.length) {
        ws.send(this.queue.shift()!);
      }
    };
    ws.onmessage = (ev) => {
      try {
        this.h.onMsg(JSON.parse(ev.data) as StreamMsg);
      } catch {
        /* 非 JSON 帧忽略 */
      }
    };
    ws.onclose = () => {
      this.h.onState("closed");
      if (this.closedByUser) return;
      // 指数退避重连: 1s/2s/4s/8s 上限 8s(§7 验收:≤3s 恢复靠首次快速重试)
      const delay = Math.min(1000 * 2 ** this.retry++, 8000);
      this.timer = setTimeout(() => this.connect(), delay);
    };
    ws.onerror = () => ws.close();
  }

  /** 发送一条上行消息:OPEN 直发,否则入断线补发队列 */
  private sendRaw(payload: OutboundAction) {
    const text = JSON.stringify(payload);
    if (this.ws?.readyState === WebSocket.OPEN) this.ws.send(text);
    else this.queue.push(text);
  }

  /** agent 指定时直送该 agent(fleet 面板;文本/文件,图片走 Room),缺省为单 agent 聊天 */
  sendUser(text: string, images?: unknown[], files?: unknown[], agent?: string) {
    this.sendRaw({ type: "user_message", text, images, files, ...(agent ? { agent } : {}) });
  }

  /** 应答待处理的审批/问卷 (#5865)。approval: allow|always_allow|deny;ask_user: submitted|cancelled;agent 回显卡片所属 agent */
  sendInteractionResponse(id: string, decision: string, answers?: InteractionAnswer[], agent?: string) {
    this.sendRaw({ type: "interaction_response", id, decision, answers, ...(agent ? { agent } : {}) });
  }

  /** fleet 动作(room_post / fleet_focus / agent_spawn / agent_close / session_search / board_action / catch_up) */
  sendFleetAction(action: OutboundAction) {
    this.sendRaw(action);
  }

  close() {
    this.closedByUser = true;
    if (this.timer) clearTimeout(this.timer);
    this.ws?.close();
  }
}
