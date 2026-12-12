// Hosting the embedded WebUI inside VS Code.
//
// The WebUI (the same React app the daemon serves) runs in an iframe pointing
// at the backend on loopback; the bearer token travels in the URL fragment,
// which is never sent to the server. This module renders the small host page
// around that iframe, relays messages between the frame and the extension
// host, and follows the editor theme.
import * as vscode from "vscode";
import { classifyHref } from "./links";
import type { BackendManager } from "./manager";
import type { Log } from "./log";

export type FrameTheme = "dark" | "light";
export type FrameView = "chat" | "settings";

// `source` tells the two postMessage peers apart (must match web/src/embed.ts).
const HOST_SOURCE = "ggcode-vscode";
const FRAME_SOURCE = "ggcode-webui";

interface HostMessage {
  /** Present when the message originated inside the WebUI frame. */
  frame?: boolean;
  type: string;
  href?: string;
}

export function frameTheme(setting: string | undefined, kind: vscode.ColorThemeKind): FrameTheme {
  if (setting === "dark") return "dark";
  if (setting === "light") return "light";
  return kind === vscode.ColorThemeKind.Light || kind === vscode.ColorThemeKind.HighContrastLight ? "light" : "dark";
}

export function currentTheme(): FrameTheme {
  return frameTheme(
    vscode.workspace.getConfiguration("ggcode").get<string>("theme"),
    vscode.window.activeColorTheme.kind,
  );
}

function nonce(): string {
  return [...crypto.getRandomValues(new Uint8Array(16))].map((b) => b.toString(16).padStart(2, "0")).join("");
}

function esc(text: string): string {
  return text.replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
}

const BASE_STYLE = [
  "html,body{margin:0;padding:0;height:100%;overflow:hidden}",
  "body{background:var(--vscode-editor-background);color:var(--vscode-foreground);font-family:var(--vscode-font-family);font-size:var(--vscode-font-size)}",
  "iframe{display:block;width:100%;height:100%;border:0}",
  ".placeholder{box-sizing:border-box;height:100%;display:flex;flex-direction:column;align-items:center;justify-content:center;gap:10px;padding:24px;text-align:center}",
  ".placeholder h2{margin:0;font-size:1.05em;font-weight:600}",
  ".placeholder pre{box-sizing:border-box;max-width:100%;max-height:40vh;overflow:auto;white-space:pre-wrap;text-align:left;background:var(--vscode-textCodeBlock-background);padding:8px;border-radius:4px;font-size:0.9em}",
  ".placeholder button{padding:4px 14px;background:var(--vscode-button-background);color:var(--vscode-button-foreground);border:none;border-radius:2px;cursor:pointer;font:inherit}",
].join("");

/**
 * The host page. CSP: nothing loads except the frame from the backend's
 * loopback origin and this page's own nonce'd inline script and style.
 */
export function frameHtml(opts: { origin: string; token: string; theme: FrameTheme; view: FrameView }): string {
  const n = nonce();
  const embedPath = opts.view === "settings" ? "/?embed=vscode&view=settings" : "/?embed=vscode";
  const src = `${opts.origin}${embedPath}&theme=${opts.theme}#token=${encodeURIComponent(opts.token)}`;
  const csp = `default-src 'none'; frame-src ${opts.origin}; style-src 'nonce-${n}'; script-src 'nonce-${n}';`;
  const bridge = [
    `const vscode = acquireVsCodeApi();`,
    `const frame = document.getElementById("frame");`,
    `const origin = ${JSON.stringify(opts.origin)};`,
    `const HOST = ${JSON.stringify(HOST_SOURCE)}, FRAME = ${JSON.stringify(FRAME_SOURCE)};`,
    `window.addEventListener("message", (event) => {`,
    `  const data = event.data;`,
    `  if (!data || typeof data !== "object" || typeof data.type !== "string") return;`,
    `  if (event.source === frame.contentWindow) {`,
    `    if (data.source === FRAME) vscode.postMessage({ frame: true, type: data.type, href: typeof data.href === "string" ? data.href : undefined });`,
    `    return;`,
    `  }`,
    `  if (data.source === HOST) frame.contentWindow.postMessage(data, origin);`,
    `});`,
    `frame.addEventListener("load", () => {`,
    `  vscode.postMessage({ frame: true, type: "loaded" });`,
    `  frame.contentWindow.postMessage({ source: HOST, type: "ping" }, origin);`,
    `});`,
  ].join("\n");
  return `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<meta http-equiv="Content-Security-Policy" content="${esc(csp)}">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<style nonce="${n}">${BASE_STYLE}</style>
</head>
<body>
<iframe id="frame" title="ggcode" sandbox="allow-scripts allow-same-origin allow-forms allow-downloads" allow="clipboard-read; clipboard-write" src="${esc(src)}"></iframe>
<script nonce="${n}">${bridge}</script>
</body>
</html>`;
}

export function placeholderHtml(title: string, detail?: string, actionLabel?: string): string {
  const n = nonce();
  const csp = `default-src 'none'; style-src 'nonce-${n}'; script-src 'nonce-${n}';`;
  return `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<meta http-equiv="Content-Security-Policy" content="${esc(csp)}">
<style nonce="${n}">${BASE_STYLE}</style>
</head>
<body>
<div class="placeholder">
<h2>${esc(title)}</h2>
${detail ? `<pre>${esc(detail)}</pre>` : ""}
${actionLabel ? `<button id="action">${esc(actionLabel)}</button>` : ""}
</div>
<script nonce="${n}">
const vscode = acquireVsCodeApi();
const button = document.getElementById("action");
if (button) button.addEventListener("click", () => vscode.postMessage({ type: "retry" }));
</script>
</body>
</html>`;
}

/** Opens a link clicked in the WebUI: files in the editor, http(s) in the browser. */
export async function openHref(href: string, extraRoot: string, log: Log): Promise<void> {
  const roots = (vscode.workspace.workspaceFolders ?? []).map((f) => f.uri.fsPath);
  if (!roots.includes(extraRoot)) roots.push(extraRoot);
  const target = classifyHref(href, roots);
  if (target.kind === "url") {
    void vscode.env.openExternal(vscode.Uri.parse(target.url));
    return;
  }
  if (target.kind !== "file") {
    log.warn(`ignored link: ${href}`);
    return;
  }
  for (const candidate of target.candidates) {
    const uri = vscode.Uri.file(candidate);
    let type: vscode.FileType;
    try {
      type = (await vscode.workspace.fs.stat(uri)).type;
    } catch {
      continue; // not this candidate
    }
    if (type & vscode.FileType.Directory) {
      await vscode.commands.executeCommand("revealInExplorer", uri);
      return;
    }
    const position = target.line
      ? new vscode.Position(Math.max(1, target.line) - 1, Math.max(1, target.column ?? 1) - 1)
      : new vscode.Position(0, 0);
    await vscode.window.showTextDocument(uri, { selection: new vscode.Range(position, position), viewColumn: vscode.ViewColumn.Beside });
    return;
  }
  await vscode.window.showInformationMessage(`ggcode: file not found: ${target.candidates[0] ?? href}`);
}

/** One embedded WebUI (sidebar view or settings panel). */
export class FrameHost implements vscode.Disposable {
  private renderedKey?: string;
  private pongSeen = false;
  private readonly disposables: vscode.Disposable[] = [];

  constructor(
    private readonly webview: vscode.Webview,
    private readonly view: FrameView,
    private readonly manager: BackendManager,
    private readonly log: Log,
  ) {
    webview.options = { enableScripts: true };
    this.disposables.push(
      webview.onDidReceiveMessage((message: unknown) => void this.onMessage(message)),
      manager.onDidChange(() => this.render()),
      vscode.window.onDidChangeActiveColorTheme(() => this.pushTheme()),
      vscode.workspace.onDidChangeConfiguration((e) => {
        if (e.affectsConfiguration("ggcode.theme")) this.pushTheme();
      }),
    );
  }

  /** True once the WebUI inside the frame answered the ping: its JavaScript is running in this webview. */
  get bridgeReady(): boolean {
    return this.pongSeen;
  }

  render(): void {
    const snap = this.manager.snapshot();
    if (snap.state === "ready" && snap.ready) {
      const key = `${snap.ready.url}|${snap.ready.token}|${this.view}`;
      if (key === this.renderedKey) return;
      this.renderedKey = key;
      this.webview.html = frameHtml({
        origin: snap.ready.url,
        token: snap.ready.token,
        theme: currentTheme(),
        view: this.view,
      });
      return;
    }
    const key = `placeholder:${snap.state}:${snap.error ?? ""}`;
    if (key === this.renderedKey) return;
    this.renderedKey = key;
    this.webview.html =
      snap.state === "error"
        ? placeholderHtml("ggcode could not start", snap.error, "Restart backend")
        : placeholderHtml("Starting ggcode...");
  }

  dispose(): void {
    for (const d of this.disposables) d.dispose();
  }

  private pushTheme(): void {
    if (!this.renderedKey || this.renderedKey.startsWith("placeholder:")) return;
    void this.webview.postMessage({ source: HOST_SOURCE, type: "theme", theme: currentTheme() });
  }

  private async onMessage(raw: unknown): Promise<void> {
    const message = raw as HostMessage | undefined;
    if (!message || typeof message.type !== "string") return;
    if (!message.frame) {
      if (message.type === "retry") {
        try {
          await this.manager.restart();
        } catch (err) {
          this.log.error("restart failed", err);
        }
      }
      return;
    }
    if (message.type === "loaded") {
      this.log.info(`${this.view} view: WebUI frame loaded`);
      return;
    }
    if (message.type === "pong") {
      this.pongSeen = true;
      this.log.info(`${this.view} view: WebUI bridge answered`);
      return;
    }
    if (message.type === "open" && typeof message.href === "string") {
      await openHref(message.href, this.manager.workspaceDir(), this.log);
    }
  }
}

/** The Chat view in the Activity Bar. */
export class ChatViewProvider implements vscode.WebviewViewProvider, vscode.Disposable {
  static readonly viewType = "ggcode.chat";
  private host?: FrameHost;

  constructor(
    private readonly manager: BackendManager,
    private readonly log: Log,
  ) {}

  get bridgeReady(): boolean {
    return this.host?.bridgeReady ?? false;
  }

  async resolveWebviewView(view: vscode.WebviewView): Promise<void> {
    this.host?.dispose();
    this.host = new FrameHost(view.webview, "chat", this.manager, this.log);
    this.host.render();
    try {
      await this.manager.ensureStarted();
    } catch (err) {
      // State is already shown in the view; the output channel has the detail.
      this.log.error("backend failed to start", err);
    }
  }

  dispose(): void {
    this.host?.dispose();
  }
}

let settingsPanel: vscode.WebviewPanel | undefined;
let settingsHost: FrameHost | undefined;

/** The full settings UI (model, providers, MCP, IM, A2A, cron) in an editor tab. One per window. */
export function openSettings(manager: BackendManager, log: Log): vscode.WebviewPanel {
  if (settingsPanel) {
    settingsPanel.reveal(vscode.ViewColumn.Beside);
    return settingsPanel;
  }
  const panel = vscode.window.createWebviewPanel("ggcode.settings", "ggcode Settings", vscode.ViewColumn.Beside, {
    enableScripts: true,
    retainContextWhenHidden: true,
  });
  settingsHost = new FrameHost(panel.webview, "settings", manager, log);
  settingsHost.render();
  panel.onDidDispose(() => {
    settingsHost?.dispose();
    settingsHost = undefined;
    settingsPanel = undefined;
  });
  settingsPanel = panel;
  return panel;
}
