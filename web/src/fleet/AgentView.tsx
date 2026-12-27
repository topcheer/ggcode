import { useState } from "react";
import { useFleet } from "@/store/fleet";
import type { ChatSlotOpts } from "./RoomView";
import { btn, btnDanger, STATUS_LABEL } from "./styles";

/** An agent's panel (US10): the agent's full WebUI - the chat slot (today's chat
 *  for the home agent, the live transcript + a composer bound to the agent for the
 *  others, approvals as per-agent cards) under a header with a back button to the
 *  Room, its status / model / workspace, catch-up and close. */
export default function AgentView({ name, chat }: { name: string; chat: (o: ChatSlotOpts) => React.ReactNode }) {
  const agent = useFleet((s) => s.agents[name]);
  const setFocus = useFleet((s) => s.setFocus);
  const close = useFleet((s) => s.close);
  const catchUp = useFleet((s) => s.catchUp);
  const ack = useFleet((s) => s.ack);
  const err = useFleet((s) => s.error);
  const [forceClose, setForceClose] = useState(false);
  const pending = forceClose || (ack?.action === "agent_close" && ack.agent === name && !!ack.pending);
  const notice =
    err?.action === "agent_close" && err.agent === name
      ? err.error
      : ack?.action === "agent_close" && ack.agent === name && ack.pending
        ? `${name} 正在工作,已在 Room 询问它;再点一次强制关闭`
        : ack?.action === "catch_up" && (ack.agent === name || (ack.asked ?? []).includes(name))
          ? "已请它汇报进展(回答会出现在 Room 和这里)"
          : "";

  return (
    <div className="flex h-full flex-col">
      <header className="flex items-center gap-2 border-b border-border px-3 py-1.5 text-ui-sm">
        <button className={btn} onClick={() => setFocus("")} title="回到 Room">
          ← Room
        </button>
        <span className="font-medium text-foreground">{name}</span>
        <span className="text-foreground-subtle">· {agent?.role || ""}</span>
        {agent && (
          <span className={`text-ui-xs ${agent.status === "failed" ? "text-[var(--color-destructive)]" : "text-foreground-subtle"}`}>
            {STATUS_LABEL[agent.status] ?? agent.status}
            {agent.status === "working" && agent.inflight && <span className="font-[family-name:var(--font-mono)]"> · {agent.inflight}</span>}
            {agent.reason && <span title={agent.reason}> · {agent.reason}</span>}
          </span>
        )}
        {agent?.model && <span className="text-ui-xs text-foreground-subtlest">{agent.model}</span>}
        {agent?.workspace && (
          <span className="text-ui-xs hidden truncate font-[family-name:var(--font-mono)] text-foreground-subtlest md:inline" title={agent.workspace}>
            {agent.workspace}
          </span>
        )}
        <span className="ml-auto flex items-center gap-1">
          {notice && <span className="text-ui-xs mr-2 text-foreground-subtle">{notice}</span>}
          <button className={btn} onClick={() => catchUp(name)} title="让该 agent 汇报进展">
            Catch up
          </button>
          {!agent?.home && (
            <button
              className={btnDanger}
              onClick={() => {
                close(name, pending);
                setForceClose(pending ? false : true);
              }}
              title={agent?.status === "working" ? "工作中的 agent 先询问;再点一次强制关闭" : "关闭该 agent"}
            >
              {pending ? "强制关闭" : "关闭"}
            </button>
          )}
        </span>
      </header>
      <div className="min-h-0 flex-1">{chat({ agent: name, key: name })}</div>
    </div>
  );
}
