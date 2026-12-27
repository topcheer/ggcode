import { useEffect, useMemo, useRef } from "react";
import { useFleet, type AgentTextItem } from "@/store/fleet";
import type { ToolInvocation } from "@/store/chat";
import { MarkdownLite } from "@/chat/MessageBubble";
import ReasoningBlock from "@/chat/ReasoningBlock";
import ToolCallCard from "@/chat/ToolCallCard";

type Block =
  | { kind: "text"; key: string; text: string }
  | { kind: "reasoning"; key: string; text: string }
  | { kind: "tool"; key: string; tool: ToolInvocation };

/** Folds the agent's ring items (agent_text frames: deltas of one transcript) into
 *  renderable blocks: consecutive text / reasoning items join, a tool_call opens a
 *  card its tool_result (by tool_id) closes - the same shape the chat stream uses. */
export function foldTranscript(items: AgentTextItem[]): Block[] {
  const blocks: Block[] = [];
  for (const it of items) {
    const key = `${it.cursor}`;
    if (it.kind === "text" || it.kind === "reasoning") {
      const last = blocks[blocks.length - 1];
      if (last && last.kind === it.kind) {
        last.text += it.text;
        continue;
      }
      blocks.push(it.kind === "text" ? { kind: "text", key, text: it.text } : { kind: "reasoning", key, text: it.text });
      continue;
    }
    if (it.kind === "tool_call") {
      blocks.push({
        kind: "tool",
        key,
        tool: {
          id: it.tool_id || key,
          name: it.tool ?? "tool",
          argsText: it.text,
          displayName: it.tool || undefined,
          done: false,
          startedAt: it.at ? Date.parse(it.at) : 0,
        },
      });
      continue;
    }
    if (it.kind === "tool_result") {
      let target: ToolInvocation | undefined;
      for (let i = blocks.length - 1; i >= 0 && !target; i--) {
        const b = blocks[i];
        if (b.kind !== "tool" || b.tool.done) continue;
        if (it.tool_id ? b.tool.id === it.tool_id : b.tool.name === it.tool) target = b.tool;
      }
      if (target) {
        target.result = it.text;
        target.isError = !!it.is_error;
        target.done = true;
        target.endedAt = it.at ? Date.parse(it.at) : Date.now();
      } else {
        blocks.push({
          kind: "tool",
          key,
          tool: { id: it.tool_id || key, name: it.tool ?? "tool", argsText: "", result: it.text, isError: !!it.is_error, done: true, startedAt: 0, endedAt: it.at ? Date.parse(it.at) : 0 },
        });
      }
    }
  }
  return blocks;
}

/** The transcript blocks (presentational): reasoning aside, tool cards, markdown text. */
export function TranscriptBlocks({ blocks }: { blocks: Block[] }) {
  return (
    <div className="mx-auto flex max-w-[860px] flex-col gap-4 px-6 py-6">
      {blocks.map((b) => {
        if (b.kind === "reasoning") return <ReasoningBlock key={b.key} text={b.text} />;
        if (b.kind === "tool") return <ToolCallCard key={b.key} tool={b.tool} />;
        return <MarkdownLite key={b.key} text={b.text} />;
      })}
    </div>
  );
}

/** The live transcript of one fleet agent (its agent_text ring): what the agent
 *  says, thinks and runs, newest last. The composer below it talks to the agent
 *  directly (never through the Room). */
export default function AgentTranscript({ agent }: { agent: string }) {
  const items = useFleet((s) => s.transcripts[agent]);
  const blocks = useMemo(() => foldTranscript(items ?? []), [items]);
  const elRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const el = elRef.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [items]);
  if (blocks.length === 0) {
    return (
      <div className="text-ui-sm mt-24 text-center text-foreground-subtlest">
        {agent} 还没有输出——在下面发一条消息,或回到 Room @它
      </div>
    );
  }
  return (
    <div ref={elRef} className="h-full overflow-y-auto">
      <TranscriptBlocks blocks={blocks} />
    </div>
  );
}
