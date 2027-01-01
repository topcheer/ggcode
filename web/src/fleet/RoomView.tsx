import { useState, type ReactNode } from "react";
import { useFleet, agentLabel, agentNames } from "@/store/fleet";
import { newlineLabel, sendLabel } from "@/utils/keys";
import { AgentsList, RoomRow } from "./AgentsList";
import { btnPrimary, inputCls } from "./styles";
import { NewMessagesPill, useStickToBottom } from "./useStick";

export type ChatSlotOpts = { agent?: string; key: string };

/** Room landing view (US10): the discussion stream + a compose box posting as
 *  the human (optionally addressed: the text becomes an @mention so the Room's
 *  routing wakes that agent), the agents list beside it. With a single agent the
 *  panel you know is the landing screen (the TUI's rule) and the list sits next
 *  to it; posts still arrive live so nothing is missed. The stream follows new
 *  posts only while the reader is at the end (P1-4); while the socket is not
 *  open 发送 is disabled (P1-3 - the strip says why). */
export default function RoomView({ chat, single }: { chat: (o: ChatSlotOpts) => ReactNode; single: boolean }) {
  const posts = useFleet((s) => s.posts);
  const order = useFleet((s) => s.order);
  const agents = useFleet((s) => s.agents);
  const post = useFleet((s) => s.post);
  const conn = useFleet((s) => s.conn);
  const [text, setText] = useState("");
  const [address, setAddress] = useState("");
  const isTouch = typeof matchMedia !== "undefined" && matchMedia("(pointer: coarse)").matches;
  const names = agentNames(order, agents);
  const online = conn === "open";
  const { ref: listRef, unread, onScroll, jump } = useStickToBottom(posts.length ? posts[posts.length - 1].cursor : 0);

  const send = () => {
    const t = text.trim();
    if (!t || !online) return;
    post(t, address || undefined);
    setText("");
  };

  const compose = (
    <div className="border-t border-border px-4 py-2">
      <div className="mx-auto flex max-w-[48rem] flex-col gap-1.5">
        <div className="flex items-center gap-2">
          <select value={address} onChange={(e) => setAddress(e.target.value)} className={`${inputCls} max-w-[45%] shrink`} title="发给谁:Room 由主持人路由,选 agent 则变成 @mention">
            <option value="">发给 Room</option>
            {/* Each option names the agent by its seat id (its LAN identity) and
                sends it: the server resolves it to the seat (peers.Fleet.ResolveSeat). */}
            {names.map((n) => (
              <option key={n} value={agents[n]?.seat_id || n}>
                @{agentLabel(agents[n])}
              </option>
            ))}
          </select>
          <span className="text-ui-xs text-foreground-subtlest">{online ? `以 human 身份发送${isTouch ? "(回车发送)" : `(${sendLabel()} 发送 / ${newlineLabel()} 换行)`}` : "连接断开,恢复后才能发送"}</span>
        </div>
        <div className="flex items-end gap-2">
          <textarea
            className={`${inputCls} min-h-[40px] flex-1 resize-y`}
            rows={1}
            value={text}
            placeholder={names.length > 1 ? "发到 Room…,@name 直接叫醒某个 agent" : "发到 Room…"}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && (isTouch || e.metaKey || e.ctrlKey) && !e.shiftKey) {
                e.preventDefault();
                send();
              }
            }}
          />
          <button className={btnPrimary} onClick={send} disabled={!text.trim() || !online} title={online ? "发到 Room" : "连接断开,恢复后才能发送"}>
            发送
          </button>
        </div>
      </div>
    </div>
  );

  if (single) {
    return (
      <div className="flex h-full flex-col md:flex-row">
        <div className="min-h-0 min-w-0 flex-1">{chat({ key: "home" })}</div>
        <AgentsList className="max-h-[40%] border-t border-border md:max-h-none md:w-[300px] md:border-l md:border-t-0" />
      </div>
    );
  }

  return (
    <div className="flex h-full flex-col md:flex-row">
      <section className="flex min-h-0 min-w-0 flex-1 flex-col">
        <div className="relative min-h-0 flex-1">
          <div ref={listRef} onScroll={onScroll} className="h-full overflow-y-auto">
            <div className="mx-auto flex max-w-[48rem] flex-col gap-1.5 px-4 py-4">
              {posts.length === 0 && (
                <p className="text-ui-sm mt-16 text-center text-foreground-subtlest">Room 里还没有消息——发第一条,或 @ 某个 agent 让它开工</p>
              )}
              {posts.map((p) => (
                <RoomRow key={p.cursor} p={p} />
              ))}
            </div>
          </div>
          <NewMessagesPill n={unread} onClick={jump} />
        </div>
        {compose}
      </section>
      <AgentsList className="max-h-[45%] border-t border-border md:max-h-none md:w-[300px] md:border-l md:border-t-0" />
    </div>
  );
}
