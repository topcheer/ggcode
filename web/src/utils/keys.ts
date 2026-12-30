/** Platform-aware key labels for shortcut hints.
 *
 * Every keyboard handler in the WebUI accepts metaKey OR ctrlKey, so a hint
 * must name the key the user actually has: "⌘" on Apple platforms, "Ctrl+"
 * elsewhere (docs/guide/webui.md documents every chord as ⌘/Ctrl+). The
 * platform is read on each call so tests (and a user agent that changes,
 * e.g. the desktop shell) see the right label. */
function platform(): string {
  if (typeof navigator === "undefined") return "";
  return (navigator.platform ?? "") + " " + (navigator.userAgent ?? "");
}

export const isMac = (): boolean => /mac/i.test(platform());

/** Prefix for a letter: modKey("B") → "⌘B" / "Ctrl+B". */
export const modKey = (k: string) => (isMac() ? "⌘" + k : "Ctrl+" + k);

/** The send chord: ⌘⏎ / Ctrl+Enter. */
export const sendLabel = (): string => (isMac() ? "⌘⏎" : "Ctrl+Enter");

/** The newline chord: Shift+⏎ / Shift+Enter. */
export const newlineLabel = (): string => (isMac() ? "Shift+⏎" : "Shift+Enter");
