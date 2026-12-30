/** Shared class strings of the fleet console (peer-agents #20). */

export const btn =
  "rounded-lg border border-border px-2.5 py-1 text-ui-xs text-foreground-subtle transition-colors hover:bg-hover hover:text-foreground disabled:cursor-not-allowed disabled:opacity-50";
export const btnPrimary =
  "rounded-lg bg-brand px-2.5 py-1 text-ui-xs font-medium text-background transition-opacity hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-50";
export const btnDanger =
  "rounded-lg border border-[var(--color-destructive-surface)] px-2.5 py-1 text-ui-xs text-[var(--color-destructive-surface-fg)] transition-colors hover:bg-[var(--color-destructive-surface)] disabled:cursor-not-allowed disabled:opacity-50";
export const inputCls =
  "rounded-lg border border-border bg-input px-2.5 py-1 text-ui-sm text-foreground placeholder:text-foreground-subtlest focus:outline-none";

/** The status dot colour of an agent row (idle / working / failed / unavailable). */
export function statusColor(status: string | undefined): string {
  switch (status) {
    case "working":
      return "var(--color-trajectory-tool-call)";
    case "failed":
      return "var(--color-destructive)";
    case "unavailable":
      return "var(--color-warning)";
    default:
      return "var(--color-success)";
  }
}

export const STATUS_LABEL: Record<string, string> = {
  idle: "空闲",
  working: "工作中",
  failed: "失败",
  unavailable: "不可用",
};

export const TASK_LABEL: Record<string, string> = {
  unassigned: "待认领",
  assigned: "已指派",
  active: "进行中",
  delivered: "待验收",
  accepted: "已验收",
  declined: "已拒绝",
};

export const PLAN_LABEL: Record<string, string> = { active: "进行中", done: "已完成", dropped: "已放弃" };

/** The workspace as a person reads it: "." for the host workspace, the path
 *  relative to it when inside, the absolute path otherwise (the title keeps
 *  the full path). The Room's agent cards used to print the whole temp dir. */
export function workspaceLabel(ws: string | undefined, host: string | undefined): string {
  if (!ws) return "";
  if (host) {
    if (ws === host) return ".";
    if (ws.startsWith(host + "/") || ws.startsWith(host + "\\")) return ws.slice(host.length + 1);
  }
  return ws;
}

export function fmtTime(iso: string | undefined): string {
  if (!iso) return "";
  const d = new Date(iso);
  return isNaN(d.getTime()) ? "" : d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
}
