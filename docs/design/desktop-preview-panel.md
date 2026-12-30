# Desktop Preview Panel

`desktop/wailskit/preview.go` (`PreviewHub`, the dev-server hook), `desktop/ggcode-desktop-wails/preview.go` (Wails API + MJPEG stream), `frontend/src/components/PreviewPanel.tsx` + `previewState.ts`, `internal/tool/browser_view.go`, `internal/tool/devserver_detect.go`

## Goals

1. When the agent starts a web app or local site, the desktop app opens a built-in preview panel on the right by itself (without stealing focus or nagging).
2. When the agent drives the built-in `browser` tool, the user watches the tool's visual actions live in that panel (what the agent sees).
3. Both are one panel in two modes, switched by *who is browsing*; the user can pin either mode.

Not covered: keyboard forwarding to the agent's tab, a `/preview <url>` command, mobile.

## Constraints

The Wails webview (WKWebView / WebView2) is not the Chrome the agent drives, and Chrome 136+ forbids CDP on the user's default profile, so "reuse the user's Chrome" does not exist. In the desktop app the agent and the frontend bridge run in one process (`desktop/wailskit/chat.go`); tool events reach the frontend as `chat:stream` `tool_call_done` / `tool_result`. The `browser` tool runs headless Chrome through chromedp with a profile per session (`sess-<session id>`, or `system` with `shared_profile`), freezes all tabs of the profile after every action (`SetWebLifecycleState=frozen`) and reaps the browser after 3 idle minutes (`GGCODE_BROWSER_IDLE_SECS`).

## Two rendering modes

| Mode | Renders | Used when |
|---|---|---|
| **Live** | `<iframe src=<dev server URL>>` | the panel opened because a dev server was detected; zero latency, native interaction, HMR works |
| **Agent** | CDP screencast of the agent's Chrome (`Page.startScreencast` -> MJPEG stream -> `<img>`) | the agent calls `browser`; same Chrome, profile and logins, any site |

An iframe the site refuses to embed (`X-Frame-Options` / `frame-ancestors`) is not rendered as an empty box: the panel shows the reason and an "open in browser" action, and says that the mirror starts once the agent browses that address. The mirror costs 100-200 ms latency and JPEG quality.

### Frame transport

The Wails asset server serves `/__preview/stream?token=<per-process token>` (`desktop/ggcode-desktop-wails/preview.go`) as `multipart/x-mixed-replace`; the `<img>` plays it same-origin with no bridge traffic. A missing or wrong token gets 403. Frames: `maxWidth` 1920 (frame pixels equal CSS pixels at DPR 1), at most 15 fps, JPEG q~75; Chrome emits a frame only when the page changes, so a static page costs nothing. When the window is hidden the frontend drops the `<img>` and the Go side stops the stream when no viewer is attached.

### Action annotation and co-browsing

- `Browser.annotateAction` runs a JS probe before click / type / scroll / hover / select / press(:focus) / drag / upload are dispatched (centre of the first visible match, else the viewport centre) and emits `Annotate` with the real `innerWidth` / `innerHeight` - only while a viewer is attached. The frontend maps page CSS pixels onto the overlay through the `<img>`'s `naturalWidth` and the letterbox offset; a red ripple with a short label (`click #submit`) fades after 1.5 s.
- Takeover is an explicit toggle (mouse icon in the panel header): pointer and wheel events on the mirror are mapped back to page CSS pixels and forwarded with `PreviewInput` -> `Input.dispatchMouseEvent` (move / down / up / wheel) to the agent's tab, with a banner saying the user is controlling the agent's browser. The agent stays authoritative: its next action navigates or clicks as usual. The viewport size is reported once per second through the `Layout` callback.
- Device width presets reuse `doResize` (`Emulation.setDeviceMetricsOverride`): Desktop 1280x800, Tablet 820x1180, Phone 390x844; the agent's following actions see the same width.

## Browser lifecycle coupling (`internal/tool/browser_view.go`)

| Default | With a viewer attached |
|---|---|
| every tab of the profile is frozen after an action | the mirrored tab stays active (frozen pages emit no frames) |
| the browser is reaped after 3 idle minutes | the idle timer pauses while a viewer exists and resumes 3 minutes after the panel closes / the last viewer detaches |
| each action uses the current tab | the mirror follows the tab of the most recent action (an `open_tab` switches the stream) |

`AttachBrowserViewer(BrowserViewer) (*ViewDetach, error)` registers a viewer (`Frame`, `Navigated`, `Active`, `Closed`, `Layout`); `Browser.Execute` consults the viewer registry before and after actions. The desktop registers through `PreviewHub` (`desktop/wailskit/preview.go`), deriving the profile name exactly as the tool does so it attaches to the Chrome the agent is about to use.

## Triggers and switching

### Dev-server detection (`internal/tool/devserver_detect.go`)

- Only jobs started with `start_command` are sniffed (`sniffDev`): a `run_command` running tests, curl or grep never triggers a preview. Two banner shapes are recognised, `http://host:port` and `listening / serving ... port N` (covers `python -m http.server` and hand-written servers); loopback wins when several hosts share a port.
- Two-step confirmation: TCP connect, then `GET /` returning `text/html` (an API on that port is not a preview). Async, never blocks the command output.
- A hit goes through the package hook `SetDevServerHook` as `{url, port, jobId, source}`; wailskit turns it into `EmitEvent("preview:candidate")`. The TUI/CLI does not register the hook. One event per (job, port).

### Auto-open (`previewState.ts`)

- Policy `smart` (default) / `ask` / `never`, remembered in localStorage; `smart` opens each port once per session (an HMR restart does not re-open), never while the panel is already showing the agent (`agentBusy`), never steals focus, and remembers ports the user closed manually (per workspace). `ask` shows a prompt instead of opening.
- Several servers (a frontend on 5173 and an API on 3000): the first HTML candidate is shown, the rest become chips at the top of the panel.

### Agent following

- Every `chat:stream` `tool_call_done` whose tool is `browser` switches the panel to Agent mode and opens it if closed (`browserToolCall`); there is no chain heuristic - the escape hatch is the pin.
- "Pin Live" (`togglePinLive`, only while in Live mode): pinned, the panel neither switches nor auto-opens while the agent browses elsewhere; choosing Agent mode clears the pin.
- If the agent's browser was reaped or Chrome is missing, Agent mode shows the last frame with an explanation instead of an error dialog.

## Tests

`internal/tool` unit tests with `-race` (URL / port-N sniffing and normalisation, loopback preference, HTML-only probing, `sniffDev` gating, viewer registry, mirrored tab not frozen, idle reaping paused, not-initialised errors); the integration test `TestBrowserIntegration_ViewerMirrorsAgentTab` against a real Chrome (frames arrive, URL reported, frames continue after the action, `click` annotation at the button centre with real viewport, `Layout` report, a takeover click reaching the page); frontend Vitest for the annotation overlay, `PreviewSetDevice`, pointer/wheel forwarding only while takeover is on, and `previewState` (once per port, no focus steal on the mirror, dismissed memory, `ask` / `never`, following and pinning).
