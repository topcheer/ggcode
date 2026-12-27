import { useEffect, useState, type ReactNode } from "react";
import { useFleet } from "@/store/fleet";
import RoomView, { type ChatSlotOpts } from "./RoomView";
import BoardView from "./BoardView";
import AgentView from "./AgentView";
import ConsoleStatus from "./ConsoleStatus";
import SpawnDialog from "./SpawnDialog";
import { btn, btnPrimary } from "./styles";

/** The fleet console (US10, peer-agents tasks.md #20): one URL for the whole process.
 *  The Room is the landing view (stream + compose as the human, the agents list), the
 *  Board a tab; opening an agent shows that agent's full WebUI (the chat slot) with a
 *  back button - the focus is the fleet's own (fleet_focus), so the TUI and every
 *  browser follow each other. Spawn / close / catch-up live here. Mounted only once a
 *  fleet frame arrived: without a fleet the single-agent chat is unchanged.
 *  While a (re)connect's replay runs the body says 同步中… instead of flashing the
 *  rows of the previous connection (P1-1); the status strip (P1-3) is the console's
 *  one place for "连接断开" and the latest action error. */
export default function FleetConsole({ chat }: { chat: (o: ChatSlotOpts) => ReactNode }) {
  const focus = useFleet((s) => s.focus);
  const order = useFleet((s) => s.order);
  const loadSnapshot = useFleet((s) => s.loadSnapshot);
  const catchUp = useFleet((s) => s.catchUp);
  const replayDone = useFleet((s) => s.replayDone);
  const [tab, setTab] = useState<"room" | "board">("room");
  const [spawnOpen, setSpawnOpen] = useState(false);

  useEffect(() => {
    void loadSnapshot();
  }, [loadSnapshot, replayDone]);

  if (!replayDone) {
    return (
      <div className="flex h-full flex-col">
        <ConsoleStatus />
        <div className="text-ui-sm flex flex-1 items-center justify-center text-foreground-subtlest" role="status">
          同步中…
        </div>
      </div>
    );
  }

  if (focus) {
    return (
      <div className="flex h-full flex-col">
        <ConsoleStatus />
        <div className="min-h-0 flex-1">
          <AgentView name={focus} chat={chat} />
        </div>
      </div>
    );
  }

  return (
    <div className="flex h-full flex-col">
      <ConsoleStatus />
      <header className="flex items-center gap-2 border-b border-border px-3 py-1.5 text-ui-sm">
        <button className={`rounded-lg px-2.5 py-1 ${tab === "room" ? "bg-selected font-medium text-foreground" : "text-foreground-subtle hover:bg-hover"}`} onClick={() => setTab("room")}>
          Room
        </button>
        <button className={`rounded-lg px-2.5 py-1 ${tab === "board" ? "bg-selected font-medium text-foreground" : "text-foreground-subtle hover:bg-hover"}`} onClick={() => setTab("board")}>
          Board
        </button>
        <span className="text-ui-xs text-foreground-subtlest">{order.length} 个 agent</span>
        <span className="ml-auto flex items-center gap-1">
          <button className={btn} onClick={() => catchUp()} title="让 Room 主持人(没有则每个 agent)汇报进展">
            Catch up
          </button>
          <button className={btnPrimary} onClick={() => setSpawnOpen(true)} title="新建 agent(工作区 + 会话选择)">
            + 新建 agent
          </button>
        </span>
      </header>
      <div className="min-h-0 flex-1">
        {tab === "room" ? <RoomView chat={chat} single={order.length <= 1} /> : <BoardView />}
      </div>
      {spawnOpen && <SpawnDialog onClose={() => setSpawnOpen(false)} />}
    </div>
  );
}
