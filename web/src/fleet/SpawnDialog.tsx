import { useEffect, useRef, useState } from "react";
import { useFleet } from "@/store/fleet";
import { btn, btnPrimary, inputCls } from "./styles";

/** Spawn dialog (US10): role (= the agent's name), charter, workspace (relative to
 *  the host workspace; empty = a fresh worktree), model, and the session picker -
 *  keyword search over the persisted sessions of every workspace (session_search),
 *  "new session" on top. The spawn is answered by a fleet_ack (the dialog closes)
 *  or an error line (the fleet's words). */
export default function SpawnDialog({ onClose }: { onClose: () => void }) {
  const hostWorkspace = useFleet((s) => s.hostWorkspace);
  const spawn = useFleet((s) => s.spawn);
  const searchSessions = useFleet((s) => s.searchSessions);
  const results = useFleet((s) => s.sessionResults);
  const ack = useFleet((s) => s.ack);
  const err = useFleet((s) => s.error);
  const [role, setRole] = useState("");
  const [charter, setCharter] = useState("");
  const [workspace, setWorkspace] = useState("");
  const [model, setModel] = useState("");
  const [sessionId, setSessionId] = useState("");
  const [query, setQuery] = useState("");
  const [sentAt, setSentAt] = useState<number | null>(null);
  const reqRef = useRef<{ id: string; at: number } | null>(null);
  const roleRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    roleRef.current?.focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  // Search: on open (the workspace's recent sessions) and on every keyword change.
  useEffect(() => {
    const t = setTimeout(() => {
      reqRef.current = { id: searchSessions(query, workspace.trim() || undefined), at: Date.now() };
    }, 250);
    return () => clearTimeout(t);
  }, [query, workspace, searchSessions]);

  const rows = results && results.id === reqRef.current?.id ? results.rows : [];
  const spawnError = sentAt && err?.action === "agent_spawn" && err.at >= sentAt ? err.error : "";
  useEffect(() => {
    if (sentAt && ack?.action === "agent_spawn" && ack.at >= sentAt) onClose();
  }, [ack, sentAt, onClose]);

  const submit = () => {
    const r = role.trim();
    if (!r) return;
    spawn({ role: r, charter: charter.trim() || undefined, workspace: workspace.trim() || undefined, model: model.trim() || undefined, session_id: sessionId || undefined });
    setSentAt(Date.now());
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4" onClick={onClose}>
      <div className="flex max-h-[90vh] w-full max-w-[36rem] flex-col overflow-hidden rounded-xl border border-border bg-sidebar shadow-xl" onClick={(e) => e.stopPropagation()}>
        <div className="flex items-center border-b border-border px-4 py-3">
          <h3 className="text-ui-base font-semibold text-foreground">新建 agent</h3>
          <button className={`${btn} ml-auto`} onClick={onClose}>
            ✕
          </button>
        </div>
        <div className="flex flex-col gap-2 overflow-y-auto px-4 py-3 text-ui-sm">
          <label className="flex flex-col gap-1">
            <span className="text-ui-xs text-foreground-subtle">角色(即 agent 名字:字母、数字、- 和 _)</span>
            <input ref={roleRef} className={inputCls} value={role} placeholder="reviewer" onChange={(e) => setRole(e.target.value)} onKeyDown={(e) => e.key === "Enter" && submit()} />
          </label>
          <label className="flex flex-col gap-1">
            <span className="text-ui-xs text-foreground-subtle">Charter(长期指令,可空)</span>
            <textarea className={`${inputCls} resize-y`} rows={2} value={charter} placeholder="审查 PR、只读不改…" onChange={(e) => setCharter(e.target.value)} />
          </label>
          <div className="grid grid-cols-1 gap-2 md:grid-cols-2">
            <label className="flex flex-col gap-1">
              <span className="text-ui-xs text-foreground-subtle">工作区(相对宿主;空 = 新建 worktree)</span>
              <input className={inputCls} value={workspace} placeholder="../other-repo" onChange={(e) => setWorkspace(e.target.value)} />
            </label>
            <label className="flex flex-col gap-1">
              <span className="text-ui-xs text-foreground-subtle">模型(空 = 默认)</span>
              <input className={inputCls} value={model} placeholder="glm-5" onChange={(e) => setModel(e.target.value)} />
            </label>
          </div>
          {hostWorkspace && <div className="text-ui-xs truncate font-[family-name:var(--font-mono)] text-foreground-subtlest" title={hostWorkspace}>宿主工作区:{hostWorkspace}</div>}
          <div className="flex flex-col gap-1">
            <span className="text-ui-xs text-foreground-subtle">会话(关键字搜索所有工作区的持久化会话;标题命中优先)</span>
            <input className={inputCls} value={query} placeholder="搜索会话…(留空列出最近会话)" onChange={(e) => setQuery(e.target.value)} />
            <div className="max-h-48 overflow-y-auto rounded-lg border border-border">
              <button
                className={`flex w-full flex-col px-3 py-1.5 text-left hover:bg-hover ${sessionId === "" ? "bg-selected" : ""}`}
                onClick={() => setSessionId("")}
              >
                <span className="text-ui-sm text-foreground">新会话</span>
                <span className="text-ui-xs text-foreground-subtlest">在这个工作区从头开始</span>
              </button>
              {rows.map((r) => (
                <button
                  key={r.session_id}
                  className={`flex w-full flex-col border-t border-border px-3 py-1.5 text-left hover:bg-hover ${sessionId === r.session_id ? "bg-selected" : ""}`}
                  onClick={() => {
                    setSessionId(r.session_id);
                    if (!workspace.trim()) setWorkspace(r.workspace);
                  }}
                  title={r.workspace}
                >
                  <span className="text-ui-sm truncate text-foreground">{r.title || r.session_id}</span>
                  <span className="text-ui-xs truncate font-[family-name:var(--font-mono)] text-foreground-subtlest">{r.workspace}</span>
                  {r.snippet && <span className="text-ui-xs truncate text-foreground-subtle">{r.snippet}</span>}
                </button>
              ))}
              {rows.length === 0 && query.trim() && <div className="text-ui-xs border-t border-border px-3 py-2 text-foreground-subtlest">没有匹配「{query}」的会话</div>}
            </div>
            {sessionId && <div className="text-ui-xs text-foreground-subtle">已选会话:<span className="font-[family-name:var(--font-mono)]">{sessionId}</span></div>}
          </div>
          {sentAt && !spawnError && <div className="text-ui-xs text-foreground-subtle">正在创建 {role} …(构建运行时需要几秒)</div>}
          {spawnError && <div className="text-ui-xs text-[var(--color-destructive)]">创建失败:{spawnError}</div>}
        </div>
        <div className="flex justify-end gap-2 border-t border-border px-4 py-2">
          <button className={btn} onClick={onClose}>
            取消
          </button>
          <button className={btnPrimary} onClick={submit} disabled={!role.trim() || (!!sentAt && !spawnError)}>
            创建
          </button>
        </div>
      </div>
    </div>
  );
}
