import { useEffect, useState } from "react";
import { useChat } from "@/store/chat";
import { agentLabelOf, useFleet } from "@/store/fleet";
import type { ChatWS, InteractionAnswer } from "@/ws/client";

/** 待应答的 ask-type gate 横幅 (#5865):工具审批 或 ask_user 问卷。
 *  任一前端(TUI 键盘/IM/移动端/本页)应答后,服务端 interaction_resolved 清除。
 *  agent(#20 fleet 面板范围):只显示该 agent 的卡片(宿主未标注 agent 的卡片到处可见);
 *  缺省显示全部。应答回显卡片所属的 agent。 */
export default function InteractionBanner({ ws, agent }: { ws: ChatWS | null; agent?: string }) {
  const all = useChat((s) => s.interactions);
  const interactions = agent ? all.filter((i) => !i.agent || i.agent === agent) : all;
  const first = interactions[0];
  if (!first) return null;
  const respond = (id: string, decision: "allow" | "always_allow" | "deny") =>
    ws?.sendInteractionResponse(id, decision, undefined, first.agent);
  return (
    <div className="border-b border-[var(--color-warning-surface)] bg-[var(--color-warning-surface)] px-4 py-2 text-ui-sm text-[var(--color-warning-surface-fg)]">
      {interactions.length > 1 && (
        <div className="text-ui-xs text-foreground-subtle">还有 {interactions.length - 1} 个待处理</div>
      )}
      {first.kind === "approval" ? (
        <ApprovalCard id={first.id} agent={first.agent} tool={first.tool_name ?? "tool"} input={first.input ?? ""} onRespond={respond} />
      ) : (
        <AskUserCard ws={ws} id={first.id} agent={first.agent} request={first.request ?? { questions: [] }} />
      )}
    </div>
  );
}

function pretty(input: string): string {
  try {
    return JSON.stringify(JSON.parse(input), null, 2);
  } catch {
    return input;
  }
}

/** The card's agent tag: the agent's seat id (its LAN identity) when the fleet
 *  roster knows it, the name the host stamped otherwise. The response still
 *  names the agent by the stamp (the key the host resolves the card by). */
function AgentTag({ agent }: { agent?: string }) {
  const agents = useFleet((s) => s.agents);
  if (!agent) return null;
  return <span className="text-ui-xs mr-2 rounded bg-[var(--color-surface)] px-1.5 py-0.5 font-[family-name:var(--font-mono)] text-foreground-subtle">{agentLabelOf(agents, agent)}</span>;
}

function ApprovalCard({
  id, agent, tool, input, onRespond,
}: { id: string; agent?: string; tool: string; input: string; onRespond: (id: string, d: "allow" | "always_allow" | "deny") => void }) {
  const [open, setOpen] = useState(false);
  const body = pretty(input);
  return (
    <div className="flex flex-col gap-1.5">
      <div className="font-medium"><AgentTag agent={agent} />需要审批:{tool}</div>
      <pre className="max-h-24 overflow-auto whitespace-pre-wrap text-ui-xs opacity-80">{open ? body : body.slice(0, 200)}</pre>
      {body.length > 200 && (
        <button className="self-start text-ui-xs underline" onClick={() => setOpen((v) => !v)}>
          {open ? "收起" : "展开全部"}
        </button>
      )}
      <div className="flex gap-2">
        <button className="rounded bg-[var(--color-success-surface)] px-3 py-1 text-ui-sm text-[var(--color-success-surface-fg)]" onClick={() => onRespond(id, "allow")}>
          允许
        </button>
        <button className="rounded border border-border px-3 py-1 text-ui-sm" onClick={() => onRespond(id, "always_allow")}>
          总是允许
        </button>
        <button className="rounded border border-[var(--color-destructive-surface)] px-3 py-1 text-ui-sm text-[var(--color-destructive-surface-fg)]" onClick={() => onRespond(id, "deny")}>
          拒绝
        </button>
      </div>
    </div>
  );
}

type Draft = Record<string, { choices: string[]; text: string }>;

function AskUserCard({ ws, id, agent, request }: { ws: ChatWS | null; id: string; agent?: string; request: { title?: string; questions: import("@/ws/client").AskUserQuestion[] } }) {
  const [draft, setDraft] = useState<Draft>({});
  useEffect(() => setDraft({}), [id]);
  const toggle = (qid: string, cid: string, multi: boolean) =>
    setDraft((d) => {
      const cur = d[qid] ?? { choices: [], text: "" };
      const has = cur.choices.includes(cid);
      const choices = multi ? (has ? cur.choices.filter((c) => c !== cid) : [...cur.choices, cid]) : has ? [] : [cid];
      return { ...d, [qid]: { ...cur, choices } };
    });
  const submit = () => {
    const answers: InteractionAnswer[] = (request.questions ?? []).map((q) => ({
      question_id: q.id,
      choice_ids: draft[q.id]?.choices ?? [],
      freeform_text: draft[q.id]?.text ?? "",
    }));
    ws?.sendInteractionResponse(id, "submitted", answers, agent);
  };
  return (
    <div className="flex flex-col gap-2">
      <div className="font-medium"><AgentTag agent={agent} />{request.title?.trim() ? request.title : "需要你的回答"}</div>
      {(request.questions ?? []).map((q) => (
        <div key={q.id} className="flex flex-col gap-1">
          <div className="text-ui-xs">{q.prompt?.trim() ? q.prompt : q.title}</div>
          {q.choices?.map((c) => (
            <label key={c.id} className="flex items-center gap-2 text-ui-sm">
              <input
                type={q.kind === "multi" ? "checkbox" : "radio"}
                name={`${id}-${q.id}`}
                checked={(draft[q.id]?.choices ?? []).includes(c.id)}
                onChange={() => toggle(q.id, c.id, q.kind === "multi")}
              />
              {c.label}
            </label>
          ))}
          {(q.kind === "text" || q.allow_freeform) && (
            <textarea
              className="rounded border border-border bg-background px-2 py-1 text-ui-sm text-foreground"
              rows={2}
              placeholder={q.placeholder ?? "自由输入…"}
              value={draft[q.id]?.text ?? ""}
              onChange={(e) => setDraft((d) => ({ ...d, [q.id]: { choices: d[q.id]?.choices ?? [], text: e.target.value } }))}
            />
          )}
        </div>
      ))}
      <div className="flex gap-2">
        <button className="rounded bg-[var(--color-success-surface)] px-3 py-1 text-ui-sm text-[var(--color-success-surface-fg)]" onClick={submit}>
          提交
        </button>
        <button className="rounded border border-border px-3 py-1 text-ui-sm" onClick={() => ws?.sendInteractionResponse(id, "cancelled", undefined, agent)}>
          取消
        </button>
      </div>
    </div>
  );
}
