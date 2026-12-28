/** Window-level Escape listeners, stacked so only the top-most one acts.
 *
 * ⌘K opens the command palette over a PanelModal or the SpawnDialog; three
 * independent `window.addEventListener("keydown")` listeners used to fire on
 * the same Escape, closing the palette AND the dialog beneath it (silently
 * discarding a half-filled form). Each overlay registers through
 * `useEscLayer`; a listener that is not on top ignores the key. */
type Entry = { onEsc: () => void };

const stack: Entry[] = [];

/** Registers onEsc for Escape while the caller is the top-most layer. Returns
 * the unsubscribe function (use as the effect's cleanup). */
export function pushEscLayer(onEsc: () => void): () => void {
  const entry: Entry = { onEsc };
  stack.push(entry);
  const onKey = (e: KeyboardEvent) => {
    if (e.key !== "Escape") return;
    if (stack[stack.length - 1] !== entry) return; // a layer above owns Esc
    e.stopImmediatePropagation();
    entry.onEsc();
  };
  window.addEventListener("keydown", onKey);
  return () => {
    window.removeEventListener("keydown", onKey);
    const i = stack.indexOf(entry);
    if (i >= 0) stack.splice(i, 1);
  };
}

/** True while at least one layer is registered (tests, diagnostics). */
export function escLayers(): number {
  return stack.length;
}
