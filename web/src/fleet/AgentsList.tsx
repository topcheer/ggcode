import { useFleet, agentNames, agentLabel, agentLabelOf, type AgentRow, type RoomPost } from "@/store/fleet";
import { MarkdownLite } from "@/chat/MessageBubble";
import { btn, btnDanger, fmtTime, statusColor, STATUS_LABEL, workspaceLabel } from "./styles";
import { closeCopy, useArmedClose } from "./closeConfirm";

/** Agents list of the Room (status / model / workspace, unread ① and approval ⚠ badges):
 *  click opens the agent's panel (fleet_focus); catch-up and close per agent. The list
 *  always starts with the roster order the server announced (home first). */
export function AgentsList({ className = "" }: { className?: string }) {
  const agents = useFleet((s) => s.agents);
  const order = useFleet((s) => s.order);
  const setFocus = useFleet((s) => s.setFocus);
  const close = useFleet((s) => s.close);
  const catchUp = useFleet((s) => s.catchUp);
  const ack = useFleet((s) => s.ack);
  // Two-step close (P1-2): the first click on a working agent only arms it.
  const { armed, click } = useArmedClose(close);
  const names = agentNames(order, agents);

  return (
    <aside className={`flex min-h-0 flex-col bg-sidebar ${className}`}>
      <div className="text-ui-xs px-3 py-2 text-foreground-subtlest">Agents · {names.length}</div>
      <div className="min-h-0 flex-1 overflow-y-auto px-2 pb-2">
        {names.length === 0 && <div className="px-2 py-1.5 text-ui-xs text-foreground-subtlest">(roster 为空)</div>}
        {names.map((name) => {
          const a = agents[name];
          if (!a) return null;
          // Armed by the first click here (while it still works), or the fleet asked
          // it in the Room (pending).
          const armedClose = (armed === name && a.status === "working") || (ack?.action === "agent_close" && ack.agent === name && !!ack.pending);
          return (
            <AgentRowView
              key={name}
              a={a}
              armedClose={armedClose}
              onOpen={() => setFocus(name)}
              onCatchUp={() => catchUp(name)}
              onClose={() => click(name, a.status === "working")}
            />
          );
        })}
      </div>
    </aside>
  );
}

/** One row of the agents list (presentational): status dot, the agent's id (its
 *  seat id - its LAN identity - or its name on an older host) · role, badges, the
 *  status line with the running tool or the failure reason, model and workspace,
 *  and the row's actions. The home agent cannot be closed. A working agent's close
 *  is two-step: 关闭 arms it, 再点一次关闭 (within 5 s) closes. */
export function AgentRowView({
  a,
  armedClose,
  onOpen,
  onCatchUp,
  onClose,
}: {
  a: AgentRow;
  armedClose: boolean;
  onOpen: () => void;
  onCatchUp: () => void;
  onClose: () => void;
}) {
  const hostWorkspace = useFleet((s) => s.hostWorkspace);
  const copy = closeCopy(a.status === "working", armedClose);
  const label = agentLabel(a);
  return (
    <div className="group mb-1 rounded-lg border border-transparent px-2 py-1.5 transition-colors hover:border-border hover:bg-hover">
      <button className="flex w-full items-center gap-2 text-left" onClick={onOpen} title={`打开 ${label} 的面板`}>
        <span className="inline-block h-2 w-2 shrink-0 rounded-full" style={{ background: statusColor(a.status) }} />
        <span className="text-ui-sm truncate font-medium text-foreground">
          {label}
          {a.role === "room" && <span className="text-foreground-subtlest"> · host</span>}
        </span>
        <span className="text-ui-xs ml-auto shrink-0 text-foreground-subtlest">
          {a.unread > 0 && <span title="未读">① {a.unread} </span>}
          {a.approvals > 0 && (
            <span title="待审批" className="text-[var(--color-warning)]">
              ⚠ {a.approvals}{" "}
            </span>
          )}
        </span>
      </button>
      <div className="text-ui-xs mt-0.5 pl-4 text-foreground-subtle">
        {STATUS_LABEL[a.status] ?? a.status}
        {a.status === "working" && a.inflight && <span className="font-[family-name:var(--font-mono)]"> · {a.inflight}</span>}
        {a.status !== "working" && a.reason && (
          <span className="text-[var(--color-destructive)]" title={a.reason}>
            {" "}
            · {a.reason}
          </span>
        )}
      </div>
      <div className="text-ui-xs pl-4 text-foreground-subtlest">
        {a.model && <span title="model">{a.model}</span>}
        {a.workspace && (
          <div className="truncate font-[family-name:var(--font-mono)]" title={a.workspace}>
            {workspaceLabel(a.workspace, hostWorkspace)}
          </div>
        )}
      </div>
      <div className="mt-1 flex gap-1 pl-4 opacity-70 group-hover:opacity-100">
        <button className={btn} onClick={onCatchUp} title="让该 agent 汇报进展">
          Catch up
        </button>
        {!a.home && (
          <button className={`${btnDanger} ${armedClose ? "bg-[var(--color-destructive-surface)] font-medium" : ""}`} onClick={onClose} title={copy.title} data-armed={armedClose ? "1" : undefined}>
            {copy.label}
          </button>
        )}
      </div>
    </div>
  );
}

/** One Room message: speaker, time, kind (notices are system rows), markdown text.
 *  The speaker shows as its seat id when it is a roster agent (the human, system
 *  and remote members read as they are). */
export function RoomRow({ p }: { p: RoomPost }) {
  const agents = useFleet((s) => s.agents);
  const system = p.kind && p.kind !== "post";
  if (system) {
    return (
      <div className="text-ui-xs flex items-center gap-2 py-0.5 text-center text-foreground-subtlest">
        <span className="h-px flex-1 bg-border" />
        <span className="italic">{p.text}</span>
        <span className="h-px flex-1 bg-border" />
      </div>
    );
  }
  const human = p.from === "human" || p.agent === "human";
  return (
    <div className={`flex flex-col gap-0.5 rounded-lg px-2 py-1 ${p.urgent ? "bg-[var(--color-warning-surface)]" : ""}`}>
      <div className="text-ui-xs flex items-center gap-2 text-foreground-subtle">
        <span className={`font-medium ${human ? "text-[var(--color-trajectory-user)]" : "text-brand"}`}>{agentLabelOf(agents, p.agent)}</span>
        {p.kind === "assignment" && <span className="rounded bg-[var(--color-tag)] px-1 text-[var(--color-tag-fg)]">任务</span>}
        {p.kind === "declination" && <span className="rounded bg-[var(--color-destructive-surface)] px-1">拒绝</span>}
        {p.urgent && <span className="text-[var(--color-warning)]">urgent</span>}
        <span className="ml-auto text-foreground-subtlest">{fmtTime(p.at)}</span>
      </div>
      <div className="text-ui-sm text-wrap-phrase text-foreground">
        <MarkdownLite text={p.text} />
      </div>
    </div>
  );
}
