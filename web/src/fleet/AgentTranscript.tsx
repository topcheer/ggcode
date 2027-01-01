import { useMemo, useState } from "react";
import { agentLabel, useFleet, type AgentTextItem } from "@/store/fleet";
import type { ToolInvocation } from "@/store/chat";
import { MarkdownLite } from "@/chat/MessageBubble";
import ReasoningBlock from "@/chat/ReasoningBlock";
import ToolCallCard from "@/chat/ToolCallCard";
import { NewMessagesPill, useStickToBottom } from "./useStick";

type Block =
  | { kind: "text"; key: string; text: string }
  | { kind: "reasoning"; key: string; text: string }
  | { kind: "prompt"; key: string; text: string }
  | { kind: "tool"; key: string; tool: ToolInvocation };

export type TranscriptBlock = Block;

/** The prefix the TUI host put in front of a wake it mirrored into the ring
 *  before the server sent the kind "prompt" (fleet_ui.go OnWake). */
const WAKE_PREFIX = "[wake] ";

/** The human's words to the agent, when the item carries them: the explicit
 *  kind "prompt" (server side), or - fallback for a host that still mirrors a
 *  wake as a text item - a text starting with "[wake] ". null for the agent's
 *  own text. (P1-5) */
export function promptText(it: AgentTextItem): string | null {
  if (it.kind === "prompt") return it.text;
  if (it.kind === "text" && it.text.startsWith(WAKE_PREFIX)) return it.text.slice(WAKE_PREFIX.length);
  return null;
}

/** Folds the agent's ring items (agent_text frames: deltas of one transcript) into
 *  renderable blocks: consecutive text / reasoning items join, a tool_call opens a
 *  card its tool_result (by tool_id) closes - the same shape the chat stream uses.
 *  A prompt (the human's / the Room's words) is its own block: never joined with
 *  the agent's reply that follows it. Tool cards carry no displayName: the card
 *  titles come from the shared tool presentation (Read File, Gitea › …), never
 *  the raw tool name. */
export function foldTranscript(items: AgentTextItem[]): Block[] {
  const blocks: Block[] = [];
  for (const it of items) {
    const key = `${it.cursor}`;
    const prompt = promptText(it);
    if (prompt !== null) {
      blocks.push({ kind: "prompt", key, text: prompt });
      continue;
    }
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

/** A prompt longer than this (or with several lines - a Room digest) opens collapsed
 *  to its first line; 展开全文 shows the rest. */
const PROMPT_COLLAPSE_CHARS = 240;

/** What the human (or the Room) said to the agent, in the user's own style
 *  (P1-5): a right-aligned bubble like the chat's user message, no speaker and no
 *  tool name - the agent's own words stay left. Long prompts (Room digests) open
 *  collapsed to their first line. */
export function PromptBlock({ text }: { text: string }) {
  const lines = text.split("\n");
  const long = text.length > PROMPT_COLLAPSE_CHARS || lines.length > 3;
  const [open, setOpen] = useState(false);
  const showAll = !long || open;
  return (
    <div className="flex justify-end" data-kind="prompt">
      <div className="text-ui-base max-w-[85%] rounded-2xl bg-[var(--color-user-message-bubble)] px-4 py-2.5 text-wrap-phrase whitespace-pre-wrap">
        {showAll ? text : lines[0]}
        {long && (
          <button type="button" className="text-ui-xs ml-2 text-brand hover:underline" onClick={() => setOpen((o) => !o)}>
            {open ? "收起" : `展开全文(${lines.length} 行)`}
          </button>
        )}
      </div>
    </div>
  );
}

/** The transcript blocks (presentational): prompts (the human's words), reasoning
 *  aside, tool cards, markdown text. */
export function TranscriptBlocks({ blocks }: { blocks: Block[] }) {
  return (
    <div className="mx-auto flex max-w-[860px] flex-col gap-4 px-6 py-6">
      {blocks.map((b) => {
        if (b.kind === "prompt") return <PromptBlock key={b.key} text={b.text} />;
        if (b.kind === "reasoning") return <ReasoningBlock key={b.key} text={b.text} />;
        if (b.kind === "tool") return <ToolCallCard key={b.key} tool={b.tool} />;
        return <MarkdownLite key={b.key} text={b.text} />;
      })}
    </div>
  );
}

/** The live transcript of one fleet agent (its agent_text ring): what the agent
 *  says, thinks and runs, newest last. It follows new output only while the
 *  reader is at the end (P1-4). The composer below it talks to the agent
 *  directly (never through the Room). */
export default function AgentTranscript({ agent }: { agent: string }) {
  const items = useFleet((s) => s.transcripts[agent]);
  const label = useFleet((s) => agentLabel(s.agents[agent]) || agent);
  const blocks = useMemo(() => foldTranscript(items ?? []), [items]);
  const tail = items && items.length ? items[items.length - 1].cursor : 0;
  const { ref: elRef, unread, onScroll, jump } = useStickToBottom(tail);
  if (blocks.length === 0) {
    return (
      <div className="text-ui-sm mt-24 text-center text-foreground-subtlest">
        {label} 还没有输出——在下面发一条消息,或回到 Room @它
      </div>
    );
  }
  return (
    <div className="relative h-full">
      <div ref={elRef} onScroll={onScroll} className="h-full overflow-y-auto">
        <TranscriptBlocks blocks={blocks} />
      </div>
      <NewMessagesPill n={unread} onClick={jump} />
    </div>
  );
}
