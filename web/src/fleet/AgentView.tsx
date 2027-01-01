import { agentLabel, useFleet } from "@/store/fleet";
import type { ChatSlotOpts } from "./RoomView";
import { btn, btnDanger, STATUS_LABEL, workspaceLabel } from "./styles";
import { closeCopy, useArmedClose } from "./closeConfirm";

/** An agent's panel (US10): the agent's full WebUI - the chat slot (today's chat
 *  for the home agent, the live transcript + a composer bound to the agent for the
 *  others, approvals as per-agent cards) under a header with a back button to the
 *  Room, its status / model / workspace, catch-up and close. The header wraps at
 *  narrow widths (360 px): a long reason or notice never pushes the actions off
 *  screen. The close of a working agent is two-step (P1-2): 关闭 arms it, 再点一次关闭
 *  (within 5 s) closes. */
export default function AgentView({ name, chat }: { name: string; chat: (o: ChatSlotOpts) => React.ReactNode }) {
  const agent = useFleet((s) => s.agents[name]);
  const hostWorkspace = useFleet((s) => s.hostWorkspace);
  const setFocus = useFleet((s) => s.setFocus);
  const close = useFleet((s) => s.close);
  const catchUp = useFleet((s) => s.catchUp);
  const ack = useFleet((s) => s.ack);
  const err = useFleet((s) => s.error);
  const { armed, click } = useArmedClose(close);
  const working = agent?.status === "working";
  // The panel names the agent the way humans read it: its seat id (its LAN
  // identity) when the host sent one, its name otherwise.
  const label = agentLabel(agent) || name;
  // Armed by the first click here (while it still works), or the fleet asked it
  // in the Room (pending).
  const armedClose = (armed === name && working) || (ack?.action === "agent_close" && ack.agent === name && !!ack.pending);
  const copy = closeCopy(working, armedClose);
  const notice =
    err?.action === "agent_close" && err.agent === name
      ? err.error
      : armed === name
        ? `${label} 正在工作——5 秒内再点一次「关闭」确认`
        : ack?.action === "agent_close" && ack.agent === name && ack.pending
          ? `${label} 正在工作,已在 Room 询问它;再点一次关闭`
          : ack?.action === "catch_up" && (ack.agent === name || (ack.asked ?? []).includes(name))
            ? "已请它汇报进展(回答会出现在 Room 和这里)"
            : "";

  return (
    <div className="flex h-full flex-col">
      <header className="flex flex-wrap items-center gap-x-2 gap-y-1 border-b border-border px-3 py-1.5 text-ui-sm">
        <button className={`${btn} shrink-0`} onClick={() => setFocus("")} title="回到 Room">
          ← Room
        </button>
        <span className="min-w-0 truncate font-medium text-foreground">{label}</span>
        <span className="min-w-0 truncate text-foreground-subtle">· {agent?.role || ""}</span>
        {agent && (
          <span
            className={`min-w-0 max-w-full truncate text-ui-xs ${agent.status === "failed" ? "text-[var(--color-destructive)]" : "text-foreground-subtle"}`}
            title={[STATUS_LABEL[agent.status] ?? agent.status, agent.inflight, agent.reason].filter(Boolean).join(" · ")}
          >
            {STATUS_LABEL[agent.status] ?? agent.status}
            {working && agent.inflight && <span className="font-[family-name:var(--font-mono)]"> · {agent.inflight}</span>}
            {agent.reason && <span> · {agent.reason}</span>}
          </span>
        )}
        {agent?.model && <span className="min-w-0 max-w-full truncate text-ui-xs text-foreground-subtlest">{agent.model}</span>}
        {agent?.workspace && (
          <span className="text-ui-xs hidden min-w-0 max-w-full truncate font-[family-name:var(--font-mono)] text-foreground-subtlest md:inline" title={agent.workspace}>
            {workspaceLabel(agent.workspace, hostWorkspace)}
          </span>
        )}
        <span className="flex min-w-0 flex-1 flex-wrap items-center justify-end gap-1">
          {notice && (
            <span className={`text-ui-xs min-w-0 max-w-full break-words ${armed === name ? "text-[var(--color-warning)]" : "text-foreground-subtle"}`} title={notice}>
              {notice}
            </span>
          )}
          <button className={`${btn} shrink-0`} onClick={() => catchUp(name)} title="让该 agent 汇报进展">
            Catch up
          </button>
          {!agent?.home && (
            <button className={`${btnDanger} shrink-0 ${armedClose ? "bg-[var(--color-destructive-surface)] font-medium" : ""}`} onClick={() => click(name, working)} title={copy.title} data-armed={armedClose ? "1" : undefined}>
              {copy.label}
            </button>
          )}
        </span>
      </header>
      <div className="min-h-0 flex-1">{chat({ agent: name, key: name })}</div>
    </div>
  );
}
