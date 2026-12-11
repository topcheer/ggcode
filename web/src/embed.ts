// Embed mode: the WebUI hosted inside another application's webview
// (today: the ggcode VS Code extension), selected by ?embed=<host>.
//
// What the host provides and the frame cannot do for itself:
//  - theme: ?theme=dark|light at load, later changes posted from the parent as
//    {source:"ggcode-vscode", type:"theme", theme}. The host's editor theme is
//    the authority, so the stored preference is not consulted.
//  - links: a sandboxed frame can neither open files in the host nor external
//    URLs, so anchor clicks are forwarded as
//    {source:"ggcode-webui", type:"open", href, text} for the host to resolve.
//  - view: ?view=settings starts on the settings page (deep link).
import { applyTheme, type Theme } from "./App";

const HOST_SOURCE = "ggcode-vscode";
export const FRAME_SOURCE = "ggcode-webui";
export const THEME_EVENT = "ggcode:theme";

type View = "chat" | "settings";

function params(): URLSearchParams {
  return new URLSearchParams(location.search);
}

export function isEmbedded(): boolean {
  return params().get("embed") !== null;
}

function forcedTheme(): Theme | null {
  const t = params().get("theme");
  return t === "dark" || t === "light" ? t : null;
}

/** Initial page for this load: ?view=settings deep-links into settings. */
export function initialView(): View {
  return params().get("view") === "settings" ? "settings" : "chat";
}

/**
 * Must run before React renders so the host theme is on <html> for first
 * paint. No-op outside embed mode.
 */
export function installEmbedBridge(): void {
  if (!isEmbedded()) return;

  const theme = forcedTheme();
  if (theme) applyTheme(theme);

  window.addEventListener("message", (ev: MessageEvent) => {
    const d = ev.data as { source?: string; type?: string; theme?: string } | null;
    if (!d || d.source !== HOST_SOURCE) return;
    // Handshake: the host pings on load to learn that this app is executing.
    if (d.type === "ping") {
      window.parent.postMessage({ source: FRAME_SOURCE, type: "pong" }, "*");
      return;
    }
    if (d.type !== "theme") return;
    if (d.theme !== "dark" && d.theme !== "light") return;
    applyTheme(d.theme);
    window.dispatchEvent(new CustomEvent<Theme>(THEME_EVENT, { detail: d.theme }));
  });

  document.addEventListener(
    "click",
    (e) => {
      const target = e.target;
      const anchor = target instanceof Element ? target.closest("a[href]") : null;
      if (!anchor) return;
      const href = anchor.getAttribute("href") || "";
      if (!href || href.startsWith("#")) return;
      e.preventDefault();
      e.stopPropagation();
      window.parent.postMessage({ source: FRAME_SOURCE, type: "open", href, text: anchor.textContent || "" }, "*");
    },
    true,
  );
}
