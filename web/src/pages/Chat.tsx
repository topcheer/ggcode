import { useEffect, useRef, useState } from "react";
import { useChat } from "@/store/chat";
import { ChatWS } from "@/ws/client";
import MessageList from "@/chat/MessageList";
import ChatControls, { ModeToggle } from "@/chat/ChatControls";
import Composer from "@/chat/Composer";
import InteractionBanner from "@/chat/InteractionBanner";
import WelcomeScreen from "@/pages/WelcomeScreen";
import PanelModal from "@/panels/PanelModal";
import { submitCommand, type PanelDirective } from "@/panels/types";

/** 排队条最多列出的最近条数;更早的只计数 */
const QUEUE_PREVIEW_LIMIT = 5;

/** Chat 页:TUI session 镜像(WS 增量+/api/chat/history 初始全量);ws=/api/chat/ws 同源提供 */
export default function Chat() {
  const messages = useChat((s) => s.messages);
  const conn = useChat((s) => s.conn);
  const lastError = useChat((s) => s.lastError);
  const queueItems = useChat((s) => s.queueItems);
  const applyMsg = useChat((s) => s.applyMsg);
  const setConn = useChat((s) => s.setConn);
  const loadHistory = useChat((s) => s.loadHistory);
  const pushOptimistic = useChat((s) => s.pushOptimistic);
  const wsRef = useRef<ChatWS | null>(null);
  const historyLoaded = useRef(false);

  useEffect(() => {
    const proto = location.protocol === "https:" ? "wss" : "ws";
    const ws = new ChatWS(`${proto}://${location.host}/api/chat/ws`, {
      onMsg: applyMsg,
      onState: (s) => {
        setConn(s);
        // 连接建立后拉一次当前 TUI session 全量(镜像语义);重连时仅在首次未成时补拉
        if (s === "open" && !historyLoaded.current) {
          historyLoaded.current = true;
          void loadHistory();
        }
      },
    });
    wsRef.current = ws;
    return () => ws.close();
    // applyMsg/setConn/loadHistory 来自 zustand 稳定引用
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const [panel, setPanel] = useState<PanelDirective | null>(null);

  // 斜杠命令分流(#5672 webui 面板系统):/ 开头走 commands 端点直通链,
  // 面板类无参命令返回面板指令→渲染 PanelModal;带参命令直通 TUI 命令层。
  const send = (text: string, images?: string[], files?: { name: string; mime: string; data: string }[]) => {
    if (text.startsWith("/") && !images?.length && !files?.length) {
      submitCommand(text)
        .then((r) => {
          if (r.status === "panel" && r.kind && r.title && r.dataUrl) setPanel(r as PanelDirective);
        })
        .catch((e: Error) => useChat.setState({ lastError: e.message || String(e) }));
      return;
    }
    pushOptimistic(text);
    wsRef.current?.sendUser(text, images, files);
  };

  const hasMessages = messages.length > 0;

  return (
    <div className="flex h-full flex-col">
      <div className="flex items-center justify-end gap-2 border-b border-border px-4 py-1.5">
        <ChatControls />
      </div>
      {lastError && (
        <div className="text-ui-sm border-b border-[var(--color-destructive-surface)] bg-[var(--color-destructive-surface)] px-6 py-2 text-center text-[var(--color-destructive-surface-fg)]">
          {lastError}
        </div>
      )}
      {conn !== "open" && (
        <div className="text-ui-xs bg-[var(--color-warning-surface)] px-6 py-1.5 text-center text-[var(--color-warning-surface-fg)]">
          连接断开,自动重连中…(已输入消息将在恢复后补发)
        </div>
      )}
      <InteractionBanner ws={wsRef.current} />
      {hasMessages ? (
        <>
          <div className="min-h-0 flex-1">
            <MessageList />
          </div>
          {queueItems.length > 0 && (
            // 排队条:居中的窄条(与阅读列同宽),不横跨整个窗口;最多列出最近 5 条,每条单行截断。
            // 条目由 tui2 宿主镜像(Shell.QueueSnapshot):调度器排入的隐藏 cron 提示词不显示、也不计入条数。
            <div
              className="border-t border-border px-4 py-1.5"
              title={`最多显示最近 ${QUEUE_PREVIEW_LIMIT} 条;调度器排入的隐藏 cron 提示词不计入、不显示`}
            >
              <div className="mx-auto flex max-w-[48rem] flex-col gap-0.5 text-ui-xs text-foreground-subtle">
                <div className="flex items-center gap-2">
                  <span className="shrink-0">排队中 {queueItems.length} 条</span>
                  {queueItems.length > QUEUE_PREVIEW_LIMIT && (
                    <span className="min-w-0 flex-1 truncate text-foreground-subtlest">
                      …前 {queueItems.length - QUEUE_PREVIEW_LIMIT} 条已省略
                    </span>
                  )}
                  <span className="ml-auto shrink-0 text-foreground-subtlest">本轮结束后依次发送</span>
                </div>
                {queueItems.slice(-QUEUE_PREVIEW_LIMIT).map((item, i) => {
                  const index = queueItems.length - Math.min(queueItems.length, QUEUE_PREVIEW_LIMIT) + i + 1;
                  return (
                    <div key={`${index}-${item}`} className="flex items-center gap-2">
                      <span className="shrink-0 text-foreground-subtlest">{index}.</span>
                      <span className="min-w-0 flex-1 truncate text-foreground-subtlest" title={item}>
                        {item}
                      </span>
                    </div>
                  );
                })}
              </div>
            </div>
          )}
          <Composer onSend={send} />
          <ModeToggle />
        </>
      ) : (
        <>
          <div className="min-h-0 flex-1">
            <WelcomeScreen embedded onSend={send} />
          </div>
        </>
      )}
      {panel && <PanelModal panel={panel} onClose={() => setPanel(null)} />}
    </div>
  );
}
