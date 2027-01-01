import { useEffect } from "react";
import { agentLabelOf, useFleet, type AgentRow, type FleetError } from "@/store/fleet";

/** How long the latest action error stays in the strip before it dismisses itself. */
export const ERROR_DISMISS_MS = 8000;

/** One line for an action error: the agent it addressed (if any - named by its
 *  seat id when the roster knows it) and the fleet's words. */
export function errorLine(e: FleetError, agents: Record<string, AgentRow> = {}): string {
  const who = e.agent ? `@${agentLabelOf(agents, e.agent)} ` : "";
  return `${who}${e.error}`;
}

/** The console status strip (P1-3): the one place the console speaks about
 *  itself. The connection badge whenever the chat socket is not open ("连接断开",
 *  reconnecting) and the latest action error (room_post / fleet_focus / session_search
 *  / board_action / agent_close ...), dismissed after ERROR_DISMISS_MS or by the next
 *  fleet_ack. Silent (renders nothing) while connected without an error. */
export default function ConsoleStatus() {
  const conn = useFleet((s) => s.conn);
  const error = useFleet((s) => s.error);
  const agents = useFleet((s) => s.agents);
  const dismissError = useFleet((s) => s.dismissError);

  useEffect(() => {
    if (!error) return;
    const t = setTimeout(dismissError, ERROR_DISMISS_MS);
    return () => clearTimeout(t);
  }, [error, dismissError]);

  if (conn === "open" && !error) return null;
  return (
    <div role="status" data-testid="console-status" className="flex items-center gap-3 border-b border-border bg-sidebar px-4 py-1 text-ui-xs">
      {conn !== "open" && (
        <span className="shrink-0 text-[var(--color-warning-surface-fg)]">{conn === "connecting" ? "连接断开,正在重连…" : "连接断开,自动重连中…"}</span>
      )}
      {error && (
        <span className="min-w-0 flex-1 truncate text-[var(--color-destructive)]" title={errorLine(error, agents)}>
          {errorLine(error, agents)}
        </span>
      )}
    </div>
  );
}
