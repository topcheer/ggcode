import { useCallback, useEffect, useRef, useState } from "react";

/** How long a working agent's close stays armed after the first click (P1-2). */
export const ARM_CLOSE_MS = 5000;

/** What one click on 关闭 does (pure; the render check pins it):
 *  - an idle agent closes on the first click (force=false);
 *  - a WORKING agent only arms on the first click - nothing is sent - and the
 *    second click within ARM_CLOSE_MS sends force=true;
 *  - the server never asks a working agent in the Room for a close by the human
 *    (fleetClose passes peers.Human), so this confirm is the only one there is. */
export type CloseStep = { armed: boolean; force: boolean | null };

export function closeStep(working: boolean, armed: boolean): CloseStep {
  if (!working) return { armed: false, force: false };
  if (armed) return { armed: false, force: true };
  return { armed: true, force: null };
}

/** The button copy of the two-step close (presentational, shared by the list and the panel). */
export function closeCopy(working: boolean, armed: boolean): { label: string; title: string } {
  if (!working) return { label: "关闭", title: "关闭该 agent" };
  if (armed) return { label: "再点一次关闭", title: `正在工作中的 agent:5 秒内再点一次即关闭(会打断它正在做的事)` };
  return { label: "关闭", title: "正在工作中的 agent:再点一次确认关闭(会打断它正在做的事)" };
}

/** Per-agent armed state of the two-step close. `armed` is the name of the
 *  agent whose close waits for the second click (null = none). The arm expires
 *  after ARM_CLOSE_MS; an agent that stopped working meanwhile closes on the
 *  first click again (closeStep). */
export function useArmedClose(close: (name: string, force?: boolean) => void) {
  const [armed, setArmed] = useState<string | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(
    () => () => {
      if (timer.current) clearTimeout(timer.current);
    },
    [],
  );

  const disarm = useCallback(() => {
    if (timer.current) clearTimeout(timer.current);
    timer.current = null;
    setArmed(null);
  }, []);

  const click = (name: string, working: boolean) => {
    const step = closeStep(working, armed === name);
    if (step.force !== null) {
      close(name, step.force);
      disarm();
      return;
    }
    if (timer.current) clearTimeout(timer.current);
    setArmed(name);
    timer.current = setTimeout(() => setArmed(null), ARM_CLOSE_MS);
  };

  return { armed, click, disarm };
}
