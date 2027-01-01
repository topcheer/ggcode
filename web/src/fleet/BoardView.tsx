import { useEffect, useState } from "react";
import { useFleet, agentLabel, agentNames, type BoardPlan, type BoardTask } from "@/store/fleet";
import { btn, btnDanger, btnPrimary, inputCls, PLAN_LABEL, TASK_LABEL } from "./styles";

/** 放弃计划 asks first (P2): the drop is irreversible for the plan's tasks, so a
 *  stray click on the red button never drops a plan. Exported for the render check. */
export function confirmDropPlan(subject: string): boolean {
  return typeof window === "undefined" || window.confirm(`放弃计划「${subject}」?它的任务将不再推进。`);
}

/** Board view (US10): the plans with their tasks (detail from GET /api/fleet/board,
 *  reloaded on every board_update frame) and the human's actions - accept / reopen
 *  with a note, reassign to an agent (woken with a Room mention), delegate the plan's
 *  acceptance to its coordinator, drop a plan. Every action is answered by a fleet_ack
 *  or an error line here. */
export default function BoardView() {
  const board = useFleet((s) => s.board);
  const plans = useFleet((s) => s.plans);
  const agents = useFleet((s) => s.agents);
  const order = useFleet((s) => s.order);
  const loadPlans = useFleet((s) => s.loadPlans);
  const boardAction = useFleet((s) => s.boardAction);
  const ack = useFleet((s) => s.ack);
  const err = useFleet((s) => s.error);
  const [reopenFor, setReopenFor] = useState<string | null>(null);
  const [note, setNote] = useState("");
  const [reassignFor, setReassignFor] = useState<string | null>(null);
  const [owner, setOwner] = useState("");
  const names = agentNames(order, agents);

  useEffect(() => {
    void loadPlans();
  }, [loadPlans, board.seq]);

  const message =
    err?.action === "board_action"
      ? { text: err.error, bad: true }
      : ack?.action === "board_action"
        ? { text: `${ack.op} ${ack.plan_id}${ack.task_id ? " / " + ack.task_id : ""} · rev ${ack.rev}`, bad: false }
        : null;

  const taskKey = (p: BoardPlan, t: BoardTask) => `${p.id}/${t.id}`;
  const startReopen = (p: BoardPlan, t: BoardTask) => {
    setReopenFor(taskKey(p, t));
    setReassignFor(null);
    setNote("");
  };
  const startReassign = (p: BoardPlan, t: BoardTask) => {
    setReassignFor(taskKey(p, t));
    setReopenFor(null);
    setOwner("");
  };

  return (
    <div className="flex h-full flex-col">
      <div className="border-b border-border px-4 py-2 text-ui-xs text-foreground-subtle">
        {board.reason === "replay" ? "回放" : board.reason === "change" ? "已更新" : ""}
        {plans ? ` · ${plans.length} 个计划` : " · 加载中…"}
        {message && <span className={`ml-3 ${message.bad ? "text-[var(--color-destructive)]" : "text-[var(--color-success)]"}`}>{message.text}</span>}
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto px-4 py-3">
        {plans && plans.length === 0 && <p className="text-ui-sm mt-16 text-center text-foreground-subtlest">Board 上还没有计划(agent 用 plan_create 创建)</p>}
        {plans?.map((p) => (
          <section key={p.id} className="mx-auto mb-4 max-w-[64rem] rounded-xl border border-border bg-[var(--color-card)]">
            <header className="flex flex-wrap items-center gap-2 border-b border-border px-3 py-2">
              <span className="text-ui-sm font-medium text-foreground">{p.subject}</span>
              <span className="text-ui-xs rounded bg-[var(--color-tag)] px-1.5 py-0.5 text-[var(--color-tag-fg)]">{PLAN_LABEL[p.state] ?? p.state}</span>
              <span className="text-ui-xs text-foreground-subtle">
                {p.id} · rev {p.rev} · 协调 {p.coordinator || "—"} · 验收 {p.acceptance === "coordinator" ? `委托给 ${p.coordinator}` : "human"}
              </span>
              <span className="ml-auto flex gap-1">
                {p.acceptance !== "coordinator" && p.coordinator && p.state === "active" && (
                  <button className={btn} onClick={() => boardAction({ op: "delegate", plan_id: p.id })} title={`把 ${p.subject} 的验收委托给 ${p.coordinator}`}>
                    委托验收
                  </button>
                )}
                {p.state !== "done" && p.state !== "dropped" && (
                  <button className={btnDanger} onClick={() => confirmDropPlan(p.subject) && boardAction({ op: "drop_plan", plan_id: p.id })} title="放弃整个计划(会先确认)">
                    放弃计划
                  </button>
                )}
              </span>
            </header>
            {p.goal && <div className="text-ui-xs border-b border-border px-3 py-1.5 text-foreground-subtle">{p.goal}</div>}
            <ul className="flex flex-col">
              {p.tasks.map((t) => {
                const k = taskKey(p, t);
                const reopen = reopenFor === k;
                const reassign = reassignFor === k;
                return (
                  <li key={t.id} className="border-b border-border px-3 py-2 last:border-b-0">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="text-ui-xs rounded border border-border px-1.5 py-0.5 text-foreground-subtle">{TASK_LABEL[t.state] ?? t.state}</span>
                      <span className="text-ui-sm text-foreground">{t.title}</span>
                      <span className="text-ui-xs text-foreground-subtle">
                        {t.id} · {t.owner ? `@${t.owner}` : "未指派"}
                        {t.progress && <span className="ml-2 text-[var(--color-trajectory-tool-call)]">{t.progress}</span>}
                      </span>
                      <span className="ml-auto flex flex-wrap gap-1">
                        {t.state === "delivered" && (
                          <>
                            <button className={btnPrimary} onClick={() => boardAction({ op: "accept", plan_id: p.id, task_id: t.id })} title="验收通过">
                              验收
                            </button>
                            <button className={btn} onClick={() => startReopen(p, t)} title="退回给 owner 继续做(附说明)">
                              重开…
                            </button>
                          </>
                        )}
                        {(t.state === "unassigned" || t.state === "assigned" || t.state === "declined") && (
                          <button className={btn} onClick={() => startReassign(p, t)} title="改派给另一个 agent(会在 Room @它)">
                            改派…
                          </button>
                        )}
                      </span>
                    </div>
                    {(t.summary || t.evidence) && (
                      <div className="text-ui-xs mt-1 pl-1 text-foreground-subtle">
                        {t.summary && <div>{t.summary}</div>}
                        {t.evidence && <div className="font-[family-name:var(--font-mono)] text-foreground-subtlest">{t.evidence}</div>}
                      </div>
                    )}
                    {t.note && <div className="text-ui-xs mt-1 pl-1 text-[var(--color-warning)]">备注:{t.note}</div>}
                    {t.decline_reason && <div className="text-ui-xs mt-1 pl-1 text-[var(--color-destructive)]">拒绝原因:{t.decline_reason}</div>}
                    {reopen && (
                      <div className="mt-2 flex items-center gap-2">
                        <input className={inputCls} value={note} placeholder="重开说明(给 owner 看)" onChange={(e) => setNote(e.target.value)} />
                        <button className={btnPrimary} onClick={() => { boardAction({ op: "reopen", plan_id: p.id, task_id: t.id, note }); setReopenFor(null); }}>重开</button>
                        <button className={btn} onClick={() => setReopenFor(null)}>取消</button>
                      </div>
                    )}
                    {reassign && (
                      <div className="mt-2 flex items-center gap-2">
                        <select className={inputCls} value={owner} onChange={(e) => setOwner(e.target.value)}>
                          <option value="">选择 agent…</option>
                          {/* Named by its seat id (what the list shows) and sent as
                              such: the server resolves it to the seat. */}
                          {names.map((n) => (
                            <option key={n} value={agents[n]?.seat_id || n}>
                              @{agentLabel(agents[n])}
                            </option>
                          ))}
                        </select>
                        <button
                          className={btnPrimary}
                          disabled={!owner}
                          onClick={() => { boardAction({ op: "reassign", plan_id: p.id, task_id: t.id, owner }); setReassignFor(null); }}
                        >
                          改派
                        </button>
                        <button className={btn} onClick={() => setReassignFor(null)}>取消</button>
                      </div>
                    )}
                  </li>
                );
              })}
            </ul>
          </section>
        ))}
      </div>
    </div>
  );
}
