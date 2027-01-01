// Render smoke test for the webui tool cards: no browser needed (the
// headless harness cannot open websockets), so the components are rendered
// with react-dom/server against representative store shapes and the output
// HTML is asserted. Run: npm run test:render
import { renderToStaticMarkup } from "react-dom/server";
import type { ToolInvocation } from "../src/store/chat";
import ToolCallCard from "../src/chat/ToolCallCard";
import { useChat } from "../src/store/chat";
import { buildDiff, parseNumberedLines, parseRunResult, parseSearchResult, parseUnifiedDiff } from "../src/chat/toolPresent";
import { AgentsList, AgentRowView, RoomRow } from "../src/fleet/AgentsList";
import AgentTranscript, { PromptBlock, TranscriptBlocks, foldTranscript, promptText } from "../src/fleet/AgentTranscript";
import AgentView from "../src/fleet/AgentView";
import { confirmDropPlan } from "../src/fleet/BoardView";
import ChatControls from "../src/chat/ChatControls";
import ConsoleStatus, { ERROR_DISMISS_MS, errorLine } from "../src/fleet/ConsoleStatus";
import RoomView from "../src/fleet/RoomView";
import FleetConsole from "../src/fleet/FleetConsole";
import { SEARCH_DEBOUNCE_MS, searchWanted } from "../src/fleet/SpawnDialog";
import { ARM_CLOSE_MS, closeCopy, closeStep } from "../src/fleet/closeConfirm";
import { NewMessagesPill, STICK_PX } from "../src/fleet/useStick";
import { FLEET_CURSOR_KEY, agentAddress, agentLabel, agentLabelOf, consolePresent, readCursor, useFleet, type AgentRow } from "../src/store/fleet";
import { escLayers, pushEscLayer } from "../src/utils/escStack";
import { isMac, modKey, newlineLabel, sendLabel } from "../src/utils/keys";

let failures = 0;
function check(name: string, cond: boolean, detail?: string) {
  if (cond) console.log(`ok   ${name}`);
  else {
    failures++;
    console.log(`FAIL ${name}${detail ? "\n     " + detail.slice(0, 400) : ""}`);
  }
}
function must(name: string, html: string, ...needles: string[]) {
  const missing = needles.filter((n) => !html.includes(n));
  check(name, missing.length === 0, `missing ${JSON.stringify(missing)} in:\n${html}`);
}
function mustNot(name: string, html: string, ...banned: string[]) {
  const present = banned.filter((n) => html.includes(n));
  check(name, present.length === 0, `unexpected ${JSON.stringify(present)}`);
}
/** 只看头部(正文之前的折叠行):原始工具名只允许出现在正文 footer */
function header(html: string): string {
  const i = html.indexOf("border-t");
  return i >= 0 ? html.slice(0, i) : html;
}

const base = (over: Partial<ToolInvocation>): ToolInvocation => ({
  id: "t1", name: "read_file", argsText: "{}", done: true, startedAt: 0, endedAt: 10, ...over,
});

// 1. 标题是展示名,不是裸工具名;目标是文件;折叠态有结果徽章
{
  const html = renderToStaticMarkup(
    <ToolCallCard tool={base({ name: "read_file", displayName: "Read", detail: "internal/webui/server.go", result: "1\tpackage main\n2\tfunc x(){}" })} />,
  );
  must("read: display name + target + line badge", html, "Read", "internal/webui/server.go", "2 行");
  mustNot("read: no raw tool name in header", header(html), ">read_file<");
}

// 2. 没有服务端展示名(旧事件)时 prettify 兜底,而不是裸名
{
  const html = renderToStaticMarkup(<ToolCallCard tool={base({ name: "list_directory", argsText: `{"path":"src"}` })} />);
  must("fallback: prettified name", html, "List Directory");
  mustNot("fallback: no raw snake_case in header", header(html), ">list_directory<");
}

// 3. MCP 工具:server › tool 标题
{
  const html = renderToStaticMarkup(<ToolCallCard tool={base({ name: "mcp__gitea__list_repos", argsText: `{"limit":5}` })} />);
  must("mcp: friendly title", html, "Gitea › List Repos");
}

// 4. 命令:标题为 description/命令,副标为工具名;展开后是 shell 块,不是 JSON
{
  const html = renderToStaticMarkup(
    <ToolCallCard tool={base({ name: "run_command", displayName: "Running tests", detail: "go test ./...", argsText: JSON.stringify({ command: "go test ./...", description: "Running tests" }), result: "ok\ngithub.com/x 0.1s" })} />,
  );
  must("run: title + sub + badge", html, "Running tests", "Run Command", "2 行");
}

// 5. 错误默认展开且红显
{
  const html = renderToStaticMarkup(
    <ToolCallCard tool={base({ name: "run_command", displayName: "go test", detail: "go test", argsText: `{"command":"go test"}`, result: "FAIL\ngo build failed\n\nCommand failed: exit status 1\nerror: undefined: x", isError: true })} />,
  );
  must("error: expanded with failure reason", html, "Command failed: exit status 1", "失败 · ", "undefined: x");
}

// 6. edit:展开后参数视图是 old→new diff(红/绿行),不是 JSON
{
  const html = renderToStaticMarkup(
    <ToolCallCard tool={base({ name: "edit_file", displayName: "Edit", detail: "a.go", argsText: JSON.stringify({ file_path: "/w/a.go", old_text: "foo()\nbar()", new_text: "foo()\nbaz()" }), result: "Replaced 1 occurrence in a.go: 2 lines -> 2 lines" })} />,
  );
  check("edit: args rendered as diff (-bar +baz)", html.includes("bar()") && html.includes("baz()") && html.includes("+") && html.includes("-"));
  must("edit: result badge from first line", html, "Replaced 1 occurrence in a.go");
  mustNot("edit: no raw old_text json", html, "&quot;old_text&quot;");
}

// 7. grep:结果按文件分组,行号 + 文本
{
  const html = renderToStaticMarkup(
    <ToolCallCard tool={base({ name: "grep", displayName: "Search", detail: "handleChatWS", argsText: `{"pattern":"handleChatWS"}`, result: "internal/webui/server.go:101:func (s *Server) handleChatWS(\ninternal/webui/server.go:140:x := handleChatWS\n--\nFound 2 matches" })} />,
  );
  must("grep: grouped + counted", html, "2 处匹配", "1 个文件", "server.go", ">101<", ">140<", "func (s *Server) handleChatWS(");
}

// 8. 原始模式入口存在
{
  const html = renderToStaticMarkup(<ToolCallCard tool={base({ name: "todo_write", argsText: `{"todos":[{"id":"a","content":"ship","status":"pending"}]}`, result: "ok" })} />);
  must("footer: raw toggle present", html, "原始 JSON", "todo_write");
  must("todo: checklist", html, "ship", "○");
}

// 9. 纯函数
{
  const d = buildDiff("a\nb\nc", "a\nB\nc", 0);
  check("buildDiff: -b +B", d.some((l) => l.kind === "del" && l.text === "b") && d.some((l) => l.kind === "add" && l.text === "B"));
  const r = parseRunResult("out\nSTDERR:\nerr1\nerr2\n\nCommand failed: exit status 2\nhint: fix it");
  check("parseRunResult: stdout/stderr/failed", r.stdout === "out" && r.stderr === "err1\nerr2" && r.failed.startsWith("Command failed: exit status 2") && r.failed.includes("hint: fix it"), JSON.stringify(r));
  check("parseRunResult: no output", parseRunResult("Command completed with no output.").noOutput);
  const s = parseSearchResult("a/b.go:12:foo\na/b.go:30:bar\nc.go:3:baz");
  check("parseSearchResult: 3 matches / 2 files", !!s && s.matches === 3 && s.files === 2 && s.byFile[0].rows.length === 2);
  const n = parseNumberedLines("1\tpackage main\n2\tfunc x(){}");
  check("parseNumberedLines", !!n && n[1].no === 2 && n[1].text === "func x(){}");
  const u = parseUnifiedDiff("@@ -1,2 +1,2 @@\n-old\n+new\n ctx");
  check("parseUnifiedDiff", !!u && u[1].kind === "del" && u[2].kind === "add" && u[3].kind === "ctx");
}

// 10. 队列镜像:事件携带全量快照时以快照为准(带图片占位前缀的文本不再依赖匹配),旧 seq 丢弃
{
  const st = useChat.getState();
  st.syncQueue([]);
  st.applyMsg({ type: "queue", event: "append", text: "[image: a.png] hi", items: ["hi"], count: 1, seq: 10 });
  const afterAppend = useChat.getState().queueItems;
  st.applyMsg({ type: "queue", event: "dequeue", text: "hi", items: [], count: 0, seq: 11 });
  const afterDequeue = useChat.getState().queueItems;
  st.applyMsg({ type: "queue", event: "append", text: "stale", items: ["stale"], count: 1, seq: 9 });
  const afterStale = useChat.getState().queueItems;
  // 旧服务端(无 items/seq)退回增量语义
  st.applyMsg({ type: "queue", event: "append", text: "legacy" });
  st.applyMsg({ type: "queue", event: "dequeue", text: "legacy" });
  const afterLegacy = useChat.getState().queueItems;
  check("queue: snapshot wins over text matching", JSON.stringify(afterAppend) === '["hi"]' && afterDequeue.length === 0, JSON.stringify({ afterAppend, afterDequeue }));
  check("queue: stale seq ignored", afterStale.length === 0, JSON.stringify(afterStale));
  check("queue: legacy incremental still works", afterLegacy.length === 0, JSON.stringify(afterLegacy));
}

// Fleet console (peer-agents #20): the agents list shows name / status / model /
// workspace and the unread ① / approval ⚠ badges (home has no close button); a Room
// row shows its speaker and text; the agent transcript folds text deltas and closes
// a tool card by tool_id.
{
  useFleet.setState({
    present: true,
    agents: {
      home: { name: "home", role: "main", status: "idle", workspace: "/host/ws", model: "glm-5", home: true, unread: 0, approvals: 0 },
      alice: { name: "alice", role: "dev", status: "working", inflight: "read_file", workspace: "/ws/alice", model: "glm-5", unread: 2, approvals: 1 },
    },
    order: ["home", "alice"],
    posts: [
      { cursor: 1, agent: "human", from: "human", kind: "post", text: "hello @alice" },
      { cursor: 2, agent: "system", from: "system", kind: "notice", text: "alice 加入" },
    ],
    transcripts: {
      alice: [
        { cursor: 1, kind: "text", text: "Let me " },
        { cursor: 2, kind: "text", text: "read it." },
        { cursor: 3, kind: "tool_call", tool: "read_file", tool_id: "tc1", text: '{"path":"a.go"}' },
        { cursor: 4, kind: "tool_result", tool: "read_file", tool_id: "tc1", text: "package main" },
        { cursor: 5, kind: "reasoning", text: "thinking" },
      ],
    },
  });
  const st = useFleet.getState();
  // zustand's server snapshot is the initial state, so the store-driven list is
  // checked through its row component and the store logic through getState.
  const noop = () => {};
  const list = renderToStaticMarkup(
    <>
      <AgentRowView a={st.agents.home} armedClose={false} onOpen={noop} onCatchUp={noop} onClose={noop} />
      <AgentRowView a={st.agents.alice} armedClose={false} onOpen={noop} onCatchUp={noop} onClose={noop} />
    </>,
  );
  must("fleet: agents list rows", list, "home", "alice", "/ws/alice", "glm-5", "read_file", "① 2", "⚠ 1");
  mustNot("fleet: home agent has no close button", list.slice(0, list.indexOf("alice")), "关闭");
  const homeRow = list.slice(0, list.indexOf("alice"));
  check("fleet: home row rendered before alice", homeRow.includes("home") && homeRow.includes("/host/ws"), homeRow.slice(0, 300));
  const rows = renderToStaticMarkup(
    <>
      <RoomRow p={{ cursor: 1, agent: "human", from: "human", kind: "post", text: "hello @alice" }} />
      <RoomRow p={{ cursor: 2, agent: "system", from: "system", kind: "notice", text: "alice 加入" }} />
    </>,
  );
  must("fleet: room rows", rows, "human", "hello @alice", "alice 加入");
  const blocks = foldTranscript(useFleet.getState().transcripts.alice ?? []);
  check("fleet: transcript folds text deltas", blocks.length === 3 && blocks[0].kind === "text" && blocks[0].text === "Let me read it.", JSON.stringify(blocks.map((b) => b.kind)));
  const tool = blocks[1];
  check("fleet: tool card closed by tool_id", tool.kind === "tool" && tool.tool.done && tool.tool.result === "package main" && tool.tool.endedAt !== undefined, JSON.stringify(tool));
  const transcript = renderToStaticMarkup(<TranscriptBlocks blocks={blocks} />);
  must("fleet: transcript renders text and the tool card", transcript, "Let me read it.", "package main");
  check("fleet: AgentTranscript is a component", typeof AgentTranscript === "function" && typeof AgentsList === "function");
  useFleet.getState().applyMsg({ type: "agent_status", agent: "alice", status: "closed" });
  check("fleet: closed agent leaves the roster", !useFleet.getState().agents.alice && useFleet.getState().order.join() === "home", JSON.stringify(useFleet.getState().order));
  useFleet.getState().applyMsg({ type: "room_post", agent: "human", cursor: 3, text: "m3" });
  useFleet.getState().applyMsg({ type: "room_post", agent: "human", cursor: 3, text: "m3" });
  useFleet.getState().applyMsg({ type: "room_post", agent: "human", cursor: 2, text: "m2" });
  const cursors = useFleet.getState().posts.map((p) => p.cursor);
  check("fleet: room posts dedupe by cursor and stay ordered", cursors.join() === "1,2,3", JSON.stringify(cursors));
}

// Seat ids (owner ruling 2027-01-01): a roster row carries seat_id - the agent's
// LAN identity, what every surface shows - the helpers name the agent by it (the
// roster name only without one), a status frame without seat_id keeps the spawn
// frame's, the agents list row shows the id, and an addressed post sends the id
// (the server resolves it to the seat).
{
  const noop = () => {};
  useFleet.setState({ present: true, agents: {}, order: [], posts: [], transcripts: {}, ws: null, ack: null, error: null, focus: "" });
  const st0 = useFleet.getState();
  st0.applyMsg({ type: "agent_spawn", agent: "init-4", name: "init-4", seat_id: "DapperPanda_developer_agent", role: "main", workspace: "/ws/init-4", status: "idle" });
  st0.applyMsg({ type: "agent_status", agent: "init-4", status: "working", inflight: "read_file" });
  const row = useFleet.getState().agents["init-4"];
  check("seat ids: the spawn frame's seat_id is kept through a status frame", !!row && row.seat_id === "DapperPanda_developer_agent" && row.status === "working", JSON.stringify(row));
  const plain: AgentRow = { name: "bob", role: "dev", status: "idle", workspace: "/ws/bob", unread: 0, approvals: 0 };
  check(
    "seat ids: helpers name the agent by its id, the name without one",
    agentLabel(row) === "DapperPanda_developer_agent" && agentLabelOf({ "init-4": row! }, "init-4") === "DapperPanda_developer_agent" && agentLabelOf({}, "human") === "human" &&
      agentAddress(row, "init-4") === "DapperPanda_developer_agent" && agentLabel(plain) === "bob" && agentAddress(plain, "bob") === "bob" && agentAddress(undefined, "x") === "x",
  );
  const html = renderToStaticMarkup(<AgentRowView a={row!} armedClose={false} onOpen={noop} onCatchUp={noop} onClose={noop} />);
  must("seat ids: the agents list row shows the seat id", html, "DapperPanda_developer_agent", "打开 DapperPanda_developer_agent 的面板");
  mustNot("seat ids: the roster name does not show in the row", html, ">init-4<");
  const sent: unknown[] = [];
  useFleet.setState({ ws: { sendFleetAction: (a: unknown) => sent.push(a) } as never });
  useFleet.getState().post("status?", "init-4");
  useFleet.getState().post("by id", "DapperPanda_developer_agent");
  check(
    "seat ids: an addressed post sends the seat id (the roster name resolves to it)",
    JSON.stringify(sent) === JSON.stringify([
      { type: "room_post", text: "status?", agent: "DapperPanda_developer_agent" },
      { type: "room_post", text: "by id", agent: "DapperPanda_developer_agent" },
    ]),
    JSON.stringify(sent),
  );
  useFleet.setState({ ws: null });
}

// Room UX review fixes (peer-agents P1/P2). The store-driven parts run through
// getState, the presentational parts through renderToStaticMarkup. zustand's
// server snapshot is the store's INITIAL state object, so a component reading
// conn / error / ack off a store would render the pre-test state; syncSSR copies
// the current state into that object right before such a render.
function syncSSR() {
  Object.assign(useFleet.getInitialState(), useFleet.getState());
  Object.assign(useChat.getInitialState(), useChat.getState());
}

// P1-1: a (re)connect replays the LIVE roster only; fleet_replay_done drops the
// rows / transcripts the replay did not announce, a dropped focus falls back to
// the Room, the cursor is persisted, and "connecting" restarts the bookkeeping.
{
  const noop = () => {};
  useFleet.setState({
    present: true,
    replayDone: true,
    cursor: "",
    focus: "ghost",
    agents: {
      home: { name: "home", role: "main", status: "idle", workspace: "/host/ws", home: true, unread: 0, approvals: 0 },
      ghost: { name: "ghost", role: "dev", status: "idle", workspace: "/ws/ghost", unread: 0, approvals: 0 },
    },
    order: ["home", "ghost"],
    transcripts: { home: [{ cursor: 1, kind: "text", text: "kept" }], ghost: [{ cursor: 1, kind: "text", text: "gone" }] },
    posts: [],
    ws: { sendFleetAction: noop } as never,
  });
  const st = useFleet.getState();
  st.setConn("connecting");
  const connecting = useFleet.getState();
  check("p1-1: connecting restarts the replay state", connecting.replayDone === false && connecting.conn === "connecting", JSON.stringify({ replayDone: connecting.replayDone, conn: connecting.conn }));
  st.applyMsg({ type: "agent_spawn", agent: "home", name: "home", role: "main", workspace: "/host/ws", status: "idle", home: true });
  check("p1-1: roster frames during the replay do not mark it done", !useFleet.getState().replayDone);
  st.applyMsg({ type: "fleet_replay_done", cursor: "room=7;home=3" });
  const after = useFleet.getState();
  check(
    "p1-1: replay reconciliation drops the missing agent, its transcript and the focus on it",
    !after.agents.ghost && !after.transcripts.ghost && after.order.join() === "home" && after.focus === "" && after.replayDone === true && after.cursor === "room=7;home=3",
    JSON.stringify({ agents: Object.keys(after.agents), order: after.order, focus: after.focus, replayDone: after.replayDone, cursor: after.cursor }),
  );
  check("p1-1: the announced agent and its transcript stay", !!after.agents.home && after.transcripts.home?.length === 1, JSON.stringify(after.transcripts));
  check("p1-6: the home agent alone does not turn the console on", after.present === false, `present=${after.present}`);
  // The cursor survives a reload through sessionStorage (polyfilled here: Node has none).
  let stored = "";
  (globalThis as { sessionStorage?: unknown }).sessionStorage = {
    getItem: () => stored,
    setItem: (_k: string, v: string) => {
      stored = v;
    },
  };
  st.setConn("connecting");
  st.applyMsg({ type: "agent_spawn", agent: "alice", name: "alice", role: "dev", workspace: "/ws/alice", status: "working" });
  st.applyMsg({ type: "agent_status", agent: "home", status: "idle", reason: "" });
  st.applyMsg({ type: "fleet_focus", agent: "alice" });
  st.applyMsg({ type: "fleet_replay_done", cursor: "room=9;alice=40" });
  const two = useFleet.getState();
  check(
    "p1-1: a replay that announces every agent keeps them, the focus and turns the console on",
    !!two.agents.home && !!two.agents.alice && two.present === true && two.replayDone === true,
    JSON.stringify({ agents: Object.keys(two.agents), present: two.present }),
  );
  check("p1-1: the cursor is written to sessionStorage", readCursor() === "room=9;alice=40" && stored === "room=9;alice=40" && FLEET_CURSOR_KEY === "ggcode-fleet-cursor", readCursor());
  delete (globalThis as { sessionStorage?: unknown }).sessionStorage;
  // A replay_done that no connect announced (a store fed outside the socket) is
  // trusted as is: nothing is dropped.
  st.applyMsg({ type: "fleet_replay_done", cursor: "room=10" });
  check("p1-1: replay_done without a connect drops nothing", !!useFleet.getState().agents.alice);
  useFleet.setState({ focus: "", transcripts: {}, posts: [], ws: null });
}

// P1-2: one click on a WORKING agent only arms the close; the second click
// within 5 s sends force; an idle agent closes at once. The copy says so.
{
  const first = closeStep(true, false);
  const second = closeStep(true, true);
  const idle = closeStep(false, false);
  check("p1-2: working agent - first click sends nothing, second click forces", first.force === null && first.armed === true && second.force === true && second.armed === false, JSON.stringify({ first, second }));
  check("p1-2: idle agent closes on the first click", idle.force === false && idle.armed === false, JSON.stringify(idle));
  check("p1-2: the arm lasts 5 s", ARM_CLOSE_MS === 5000, String(ARM_CLOSE_MS));
  const sent: unknown[] = [];
  useFleet.setState({ ws: { sendFleetAction: (a: unknown) => sent.push(a) } as never });
  useFleet.getState().close("alice", second.force ?? undefined);
  useFleet.getState().close("bob", idle.force ?? undefined);
  check("p1-2: the store sends agent_close with the step's force", JSON.stringify(sent) === JSON.stringify([{ type: "agent_close", agent: "alice", force: true }, { type: "agent_close", agent: "bob", force: false }]), JSON.stringify(sent));
  useFleet.setState({ ws: null });
  const noop = () => {};
  const working: AgentRow = { name: "alice", role: "dev", status: "working", inflight: "read_file", workspace: "/ws/alice", unread: 0, approvals: 0 };
  const idleRow: AgentRow = { ...working, status: "idle", inflight: undefined };
  const armed = renderToStaticMarkup(<AgentRowView a={working} armedClose onOpen={noop} onCatchUp={noop} onClose={noop} />);
  must("p1-2: armed row asks for the second click", armed, "再点一次关闭", "data-armed=\"1\"");
  const calm = renderToStaticMarkup(<AgentRowView a={working} armedClose={false} onOpen={noop} onCatchUp={noop} onClose={noop} />);
  mustNot("p1-2: a working agent's first click is not labelled a force", calm, "强制关闭", "再点一次关闭");
  must("p1-2: a working agent's button title promises the confirm", calm, "再点一次确认关闭");
  const idleHtml = renderToStaticMarkup(<AgentRowView a={idleRow} armedClose={false} onOpen={noop} onCatchUp={noop} onClose={noop} />);
  must("p1-2: an idle agent's button closes at once", idleHtml, "title=\"关闭该 agent\"");
  check("p1-2: copy helper", closeCopy(true, true).label === "再点一次关闭" && closeCopy(false, false).label === "关闭");
  useFleet.setState({ agents: { alice: working }, order: ["alice"], ack: { type: "fleet_ack", action: "agent_close", agent: "alice", pending: true, at: 1 } });
  syncSSR();
  const panel = renderToStaticMarkup(<AgentView name="alice" chat={() => null} />);
  must("p1-2: the panel's close is two-step too (server pending = armed)", panel, "再点一次关闭", "已在 Room 询问它");
  mustNot("p1-2: the panel never says 强制关闭 on a first click", panel, "强制关闭");
  useFleet.setState({ ack: null });
}

// P1-3: the console status strip shows 连接断开 and the latest action error
// (auto-dismissed after 8 s); the Room's 发送 is disabled while offline.
{
  useFleet.setState({ error: { error: "unknown agent \"ghost\"", agent: "ghost", action: "fleet_focus", at: 1 } });
  useFleet.getState().setConn("closed");
  syncSSR();
  const offline = renderToStaticMarkup(<ConsoleStatus />);
  must("p1-3: offline strip shows the connection badge and the action error", offline, "连接断开,自动重连中…", "@ghost", "unknown agent");
  useFleet.getState().setConn("connecting");
  syncSSR();
  must("p1-3: reconnecting strip", renderToStaticMarkup(<ConsoleStatus />), "连接断开,正在重连");
  check("p1-3: errors auto-dismiss after 8 s", ERROR_DISMISS_MS === 8000 && errorLine({ error: "boom", action: "x", at: 1 }) === "boom", String(ERROR_DISMISS_MS));
  useFleet.setState({ error: null });
  useFleet.getState().setConn("open");
  syncSSR();
  check("p1-3: the strip is silent when connected without an error", renderToStaticMarkup(<ConsoleStatus />) === "");
  useFleet.setState({
    agents: {
      home: { name: "home", role: "main", status: "idle", workspace: "/host/ws", home: true, unread: 0, approvals: 0 },
      alice: { name: "alice", role: "dev", status: "idle", workspace: "/ws/alice", unread: 0, approvals: 0 },
    },
    order: ["home", "alice"],
    posts: [{ cursor: 1, agent: "human", from: "human", kind: "post", text: "hello" }],
    present: true,
  });
  const sendButton = (html: string) => {
    const i = html.indexOf("发送</button>");
    const start = html.lastIndexOf("<button", i);
    return html.slice(start, i);
  };
  useFleet.getState().setConn("closed");
  syncSSR();
  const offlineRoom = renderToStaticMarkup(<RoomView chat={() => null} single={false} />);
  // (SSR starts with an empty composer, so `disabled` alone would not tell: the
  // offline button also carries the offline title.)
  check("p1-3: offline Room disables 发送 and says why", sendButton(offlineRoom).includes('disabled=""') && sendButton(offlineRoom).includes('title="连接断开,恢复后才能发送"'), sendButton(offlineRoom));
  must("p1-3: offline Room says why", offlineRoom, "连接断开,恢复后才能发送");
  useFleet.getState().setConn("open");
  syncSSR();
  const onlineRoom = renderToStaticMarkup(<RoomView chat={() => null} single={false} />);
  check("p1-3: online Room's 发送 is not held offline", sendButton(onlineRoom).includes('title="发到 Room"'), sendButton(onlineRoom));
  mustNot("p1-3: online Room has no offline hint", onlineRoom, "连接断开");
}

// P1-4: the stream follows only a reader at the end; otherwise a pill counts the
// new items. The pill itself:
{
  const noop = () => {};
  must("p1-4: new-messages pill counts", renderToStaticMarkup(<NewMessagesPill n={3} onClick={noop} />), "↓ 3 条新消息");
  check("p1-4: no pill without new items", renderToStaticMarkup(<NewMessagesPill n={0} onClick={noop} />) === "");
  check("p1-4: stick threshold is 80 px", STICK_PX === 80, String(STICK_PX));
}

// P1-5: kind "prompt" (and the "[wake] " fallback) renders as the human's words,
// never in the agent's voice; tool cards take their titles from the shared tool
// presentation (no raw tool name in the header).
{
  const explicit = foldTranscript([{ cursor: 1, kind: "prompt", text: "fix the login bug" }]);
  check("p1-5: kind prompt folds into a prompt block", explicit.length === 1 && explicit[0].kind === "prompt" && explicit[0].text === "fix the login bug", JSON.stringify(explicit));
  const fallback = foldTranscript([
    { cursor: 1, kind: "text", text: "[wake] fix the login bug" },
    { cursor: 2, kind: "text", text: "On it." },
  ]);
  check(
    "p1-5: a leading [wake] text becomes the prompt and the reply stays the agent's",
    fallback.length === 2 && fallback[0].kind === "prompt" && fallback[0].text === "fix the login bug" && fallback[1].kind === "text" && fallback[1].text === "On it.",
    JSON.stringify(fallback),
  );
  check("p1-5: an ordinary text is not a prompt", promptText({ cursor: 1, kind: "text", text: "plain" }) === null && promptText({ cursor: 1, kind: "reasoning", text: "[wake] no" }) === null);
  const html = renderToStaticMarkup(<TranscriptBlocks blocks={fallback} />);
  must("p1-5: prompt renders as a user-side block", html, "data-kind=\"prompt\"", "justify-end", "fix the login bug", "On it.");
  mustNot("p1-5: the prompt block carries no speaker or tool name", html.slice(0, html.indexOf("On it.")), "[wake]", "tool");
  const toolBlocks = foldTranscript([{ cursor: 3, kind: "tool_call", tool: "read_file", tool_id: "t1", text: "{}" }]);
  check("p1-5: a tool card carries no displayName", toolBlocks[0].kind === "tool" && toolBlocks[0].tool.displayName === undefined, JSON.stringify(toolBlocks));
  const toolHtml = renderToStaticMarkup(<TranscriptBlocks blocks={toolBlocks} />);
  must("p1-5: tool card title comes from the tool presentation", toolHtml, "Read File");
  mustNot("p1-5: no raw tool name in the tool card header", header(toolHtml), ">read_file<");
  // A Room digest (long, several lines) opens collapsed to its first line.
  const digest = "【Room】alice 被叫醒，以下是未读消息（@你的在前）：\n- human: fix the login bug\n- bob: doing it\n(用 room_say 回复)";
  const collapsed = renderToStaticMarkup(<PromptBlock text={digest} />);
  must("p1-5: a long digest opens collapsed with the line count", collapsed, "展开全文(4 行)", "被叫醒");
  mustNot("p1-5: the collapsed digest hides the body", collapsed, "bob: doing it");
  const short = renderToStaticMarkup(<PromptBlock text="fix it" />);
  mustNot("p1-5: a short prompt is shown whole", short, "展开全文");
}

// P1-6: the console is on only for a fleet (two agents, or a non-home one); the
// "+ 新建 agent" button stays reachable from the plain chat.
{
  const home = { name: "home", role: "main", status: "idle", workspace: "/host/ws", home: true, unread: 0, approvals: 0 };
  const alice = { name: "alice", role: "dev", status: "idle", workspace: "/ws/alice", unread: 0, approvals: 0 };
  check("p1-6: present needs two agents or a non-home one", consolePresent(["home"], { home }) === false && consolePresent(["home", "alice"], { home, alice }) === true && consolePresent(["home", "x"], { home }) === false);
  useFleet.setState({ agents: { home }, order: ["home"], present: false, replayDone: true, focus: "", transcripts: {}, posts: [], error: null });
  const st = useFleet.getState();
  st.applyMsg({ type: "room_post", agent: "human", cursor: 9, text: "a post alone" });
  st.applyMsg({ type: "board_update", reason: "replay", plans: [] });
  check("p1-6: frames alone do not turn the console on for one agent", useFleet.getState().present === false);
  st.applyMsg({ type: "agent_spawn", agent: "alice", name: "alice", role: "dev", workspace: "/ws/alice", status: "idle" });
  check("p1-6: a second agent turns it on", useFleet.getState().present === true);
  st.applyMsg({ type: "agent_status", agent: "alice", status: "closed" });
  check("p1-6: closing it turns the console off again", useFleet.getState().present === false && useFleet.getState().order.join() === "home");
  const controls = renderToStaticMarkup(<ChatControls />);
  must("p1-6: the plain chat offers Room mode and + 新建 agent", controls, "Room 模式", "+ 新建 agent");
}

// P2: the picker's search debounce (400 ms, >= 2 chars) and the drop-plan confirm.
{
  check("p2: search fires for empty or >= 2 characters only", searchWanted("") && !searchWanted("a") && searchWanted("ab") && SEARCH_DEBOUNCE_MS === 400);
  const g = globalThis as { window?: { confirm: (msg: string) => boolean } };
  let asked = "";
  g.window = { confirm: (msg) => (asked = msg, false) };
  check("p2: drop plan asks first and respects a no", confirmDropPlan("Plan X") === false && asked.includes("放弃计划「Plan X」"), asked);
  g.window = { confirm: () => true };
  check("p2: drop plan proceeds on a yes", confirmDropPlan("Plan X") === true);
  delete g.window;
}

// Room mode and the Room's name (room_meta). The replay leads with the meta:
// the name and the mode land in the store; the live reset drops the old
// stream up to its floor but keeps the closing notice that reached the tab
// first (the frames travel separate paths); a generation learnt from a replay
// wipes the stream (the Room was closed while the tab was offline). The two
// actions go out as room_mode; the header shows the name and the mode's
// button copy, with the rename box.
{
  const noop = () => {};
  useFleet.setState({
    present: true,
    replayDone: true,
    cursor: "",
    focus: "",
    conn: "open",
    agents: {
      home: { name: "home", role: "main", status: "idle", workspace: "/host/ws", home: true, unread: 0, approvals: 0 },
      room: { name: "room", role: "room", status: "idle", workspace: "/host/ws", unread: 0, approvals: 0 },
    },
    order: ["home", "room"],
    posts: [
      { cursor: 1, agent: "human", from: "human", kind: "post", text: "before" },
      { cursor: 2, agent: "system", from: "system", kind: "notice", text: "Room 模式已开启" },
    ],
    transcripts: {},
    room: { name: "", on: false, gen: 0 },
    ws: { sendFleetAction: noop } as never,
  });
  const st = useFleet.getState();
  st.applyMsg({ type: "room_meta", gen: 0 });
  let room = useFleet.getState().room;
  check("room_meta: the replay head without a name keeps the defaults and the stream", room.name === "" && !room.on && useFleet.getState().posts.length === 2, JSON.stringify(room));
  st.applyMsg({ type: "room_meta", gen: 0, name: "nova", on: true });
  room = useFleet.getState().room;
  check("room_meta: the name and the mode land without touching the stream", room.name === "nova" && room.on && useFleet.getState().posts.length === 2, JSON.stringify(room));
  // The live reset: the closing notice (cursor 3) arrived before the meta.
  st.applyMsg({ type: "room_post", agent: "system", cursor: 3, from: "system", kind: "notice", text: "Room 模式已关闭" });
  st.applyMsg({ type: "room_meta", gen: 1, reset: true, floor: 2 });
  const after = useFleet.getState();
  check(
    "room_meta: the reset drops the old stream up to the floor and keeps the closing notice",
    after.posts.map((p) => p.cursor).join() === "3" && after.room.gen === 1 && !after.room.on && after.room.name === "",
    JSON.stringify({ posts: after.posts.map((p) => p.cursor), room: after.room }),
  );
  // A moved generation learnt from a replay wipes everything shown.
  st.applyMsg({ type: "room_post", agent: "human", cursor: 4, text: "later" });
  st.applyMsg({ type: "room_meta", gen: 2 });
  check("room_meta: a moved generation from a replay wipes the stream", useFleet.getState().posts.length === 0 && useFleet.getState().room.gen === 2, JSON.stringify(useFleet.getState().posts));
  const sent: unknown[] = [];
  useFleet.setState({ ws: { sendFleetAction: (a: unknown) => { sent.push(a); } } as never });
  st.roomMode(true);
  st.setRoomName("nova");
  check("room_mode: on and name go out as the room_mode action", JSON.stringify(sent) === JSON.stringify([{ type: "room_mode", on: true }, { type: "room_mode", name: "nova" }]), JSON.stringify(sent));
  useFleet.setState({ room: { name: "nova", on: true, gen: 2 }, replayDone: true, focus: "", conn: "open" });
  syncSSR();
  const console1 = renderToStaticMarkup(<FleetConsole chat={() => null} />);
  must("fleet console: the header shows the Room's name, the rename and the mode button", console1, "Room · nova", "改名", "关闭 Room 模式");
  useFleet.setState({ room: { name: "", on: false, gen: 2 }, posts: [] });
  syncSSR();
  const console2 = renderToStaticMarkup(<FleetConsole chat={() => null} />);
  mustNot("fleet console: no name, no mode copy when Room mode is off", console2, "关闭 Room 模式", "Room ·");
  must("fleet console: Room mode can be switched on", console2, "Room 模式");
}

{
  // Shortcut hints name the key the user has: ⌘ on macOS, Ctrl+ elsewhere
  // (every handler accepts metaKey || ctrlKey).
  const navDesc = Object.getOwnPropertyDescriptor(globalThis, "navigator");
  const setNav = (platform: string, ua: string) =>
    Object.defineProperty(globalThis, "navigator", { value: { platform, userAgent: ua }, configurable: true });
  setNav("MacIntel", "Mozilla/5.0 (Macintosh; Intel Mac OS X)");
  check("key labels: macOS names ⌘", isMac() && modKey("B") === "⌘B" && sendLabel() === "⌘⏎" && newlineLabel() === "Shift+⏎", [modKey("B"), sendLabel(), newlineLabel()].join(" "));
  setNav("Win32", "Mozilla/5.0 (Windows NT 10.0; Win64; x64)");
  check("key labels: Windows names Ctrl", !isMac() && modKey("B") === "Ctrl+B" && sendLabel() === "Ctrl+Enter" && newlineLabel() === "Shift+Enter", [modKey("B"), sendLabel(), newlineLabel()].join(" "));
  if (navDesc) Object.defineProperty(globalThis, "navigator", navDesc);
  else delete (globalThis as { navigator?: unknown }).navigator;

  // Esc layers: only the top-most window listener acts, so one Esc closes
  // the ⌘K palette and not the modal beneath it.
  type L = (e: { key: string; stopImmediatePropagation: () => void }) => void;
  const listeners: L[] = [];
  (globalThis as { window?: unknown }).window = {
    addEventListener: (_: string, l: L) => listeners.push(l),
    removeEventListener: (_: string, l: L) => { const i = listeners.indexOf(l); if (i >= 0) listeners.splice(i, 1); },
  };
  const fired: string[] = [];
  const offModal = pushEscLayer(() => fired.push("modal"));
  const offPalette = pushEscLayer(() => fired.push("palette"));
  const press = () => listeners.slice().forEach((l) => l({ key: "Escape", stopImmediatePropagation() {} }));
  press();
  check("esc layers: one Esc closes only the palette over a modal", fired.join() === "palette", fired.join());
  offPalette();
  press();
  check("esc layers: with the palette gone Esc reaches the modal", fired.join() === "palette,modal", fired.join());
  offModal();
  check("esc layers: the stack empties", escLayers() === 0 && listeners.length === 0, String(escLayers()));
  delete (globalThis as { window?: unknown }).window;
}

if (failures) {
  console.log(`\n${failures} check(s) failed`);
  process.exit(1);
}
console.log("\nall render checks passed");
