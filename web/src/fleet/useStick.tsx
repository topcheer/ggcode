import { useEffect, useRef, useState } from "react";

/** How far from the bottom (px) a reader still counts as "at the end". */
export const STICK_PX = 80;

/** Follow a stream only while the reader is at its end (P1-4). The old code
 *  jumped to the bottom on every post / delta, dragging someone reading
 *  earlier messages back down. `tail` is the newest item's cursor (monotonic,
 *  0 when empty - a length would freeze once the ring is capped): when it
 *  grows and the view was within STICK_PX of the bottom, the view scrolls;
 *  otherwise the new items are counted in `unread` and the caller shows
 *  NewMessagesPill, whose click jumps down and clears the count. Attach `ref`
 *  and `onScroll` to the overflow container. */
export function useStickToBottom(tail: number) {
  const ref = useRef<HTMLDivElement>(null);
  const stick = useRef(true); // the reader was at the end before this update
  const seen = useRef(tail);
  const [unread, setUnread] = useState(0);

  useEffect(() => {
    const el = ref.current;
    const grew = tail - seen.current;
    seen.current = tail;
    if (!el) return;
    if (stick.current) {
      el.scrollTop = el.scrollHeight;
      setUnread(0);
    } else if (grew > 0) {
      setUnread((n) => n + grew);
    }
  }, [tail]);

  const nearEnd = () => {
    const el = ref.current;
    return !!el && el.scrollHeight - el.scrollTop - el.clientHeight <= STICK_PX;
  };

  const onScroll = () => {
    stick.current = nearEnd();
    if (stick.current) setUnread(0);
  };

  const jump = () => {
    const el = ref.current;
    if (el) el.scrollTop = el.scrollHeight;
    stick.current = true;
    setUnread(0);
  };

  return { ref, unread, onScroll, jump };
}

/** "↓ N 条新消息": floats over the list while items arrived below the fold. */
export function NewMessagesPill({ n, onClick }: { n: number; onClick: () => void }) {
  if (n <= 0) return null;
  return (
    <button
      type="button"
      onClick={onClick}
      className="absolute bottom-3 left-1/2 z-10 -translate-x-1/2 rounded-full border border-border bg-card px-3 py-1 text-ui-xs text-foreground shadow-md hover:bg-hover"
    >
      ↓ {n} 条新消息
    </button>
  );
}
