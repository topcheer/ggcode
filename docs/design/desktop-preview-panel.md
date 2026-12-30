# Desktop Preview Panel

`desktop/wailskit/preview.go` (`PreviewHub`, dev-server hook), `desktop/ggcode-desktop-wails/preview.go` (Wails API + MJPEG stream), `frontend/src/components/PreviewPanel.tsx` + `previewState.ts`, `internal/tool/browser_view.go`, `internal/tool/devserver_detect.go`

One panel, two modes: **Live** (`<iframe src=<dev server URL>>`, zero latency, native input, HMR) when the agent started a web app, and **Agent** (CDP screencast of the agent's `browser` Chrome -> MJPEG -> `<img>`) when the agent drives the browser. The mode follows who is browsing; the user can pin Live. The Wails webview is not the agent's Chrome and Chrome 136+ forbids CDP on the user's default profile, so the mirror is the only way to show the agent's view.

## Frame transport

The Wails asset server serves `/__preview/stream?token=<per-process token>` as `multipart/x-mixed-replace`; the `<img>` plays it same-origin; a wrong token gets 403. Frames: `browserViewMaxFrame` 1920 (frame pixels equal CSS pixels at DPR 1), `browserViewMaxFPS` 15, `browserViewJPEGQuality` 75; Chrome emits a frame only when the page changes. A hidden window drops the `<img>` and the Go side stops when no viewer is attached. An iframe the site refuses to embed (`X-Frame-Options` / `frame-ancestors`) shows the reason plus "open in browser" instead of an empty box; the mirror starts once the agent browses that address.

## Annotation and co-browsing

- `Browser.annotateAction` runs a JS probe before click / type / scroll / hover / select / press(:focus) / drag / upload (centre of the first visible match, else the viewport centre) and emits `preview:annotate` with the real `innerWidth` / `innerHeight`, only while a viewer is attached. The frontend maps page CSS pixels through the `<img>`'s `naturalWidth` and the letterbox offset; a ripple with a short label (`click #submit`) fades after 1.5 s.
- Takeover is an explicit toggle: pointer and wheel events on the mirror are mapped back to page pixels and forwarded with `PreviewInput` -> `Input.dispatchMouseEvent` (move / down / up / wheel) to the agent's tab, with a banner saying the user controls the agent's browser. The agent stays authoritative. Viewport size is reported once per second through `Layout`.
- Device presets reuse `doResize` (`Emulation.setDeviceMetricsOverride`): Desktop 1280x800, Tablet 820x1180, Phone 390x844; later agent actions see the same width.

## Browser lifecycle (`browser_view.go`)

| Default | With a viewer attached |
|---|---|
| every tab of the profile is frozen after an action | the mirrored tab stays active (frozen pages emit no frames) |
| the browser is reaped after 3 idle minutes (`GGCODE_BROWSER_IDLE_SECS`) | the idle timer pauses; it resumes 3 minutes after the last viewer detaches |
| each action uses the current tab | the mirror follows the tab of the most recent action (`open_tab` switches the stream) |

`AttachBrowserViewer(BrowserViewer)` registers `Frame`, `Navigated`, `Active`, `Closed`, `Layout`; `Browser.Execute` consults the registry before and after actions. `PreviewHub` derives the profile name as the tool does (`sess-<session id>`), so it attaches to the Chrome the agent is about to use.

## Triggers and switching

- **Dev-server detection** (`devserver_detect.go`): only `start_command` jobs are sniffed (`sniffDev`). Banners `http://host:port` and `listening / serving ... port N` are recognised, loopback wins among hosts; two-step confirmation (TCP connect, then `GET /` returning `text/html`), async. A hit goes through `SetDevServerHook` as `{url, port, jobId, source}`; wailskit emits `preview:candidate`. One event per (job, port). The TUI/CLI does not register the hook.
- **Auto-open** (`previewState.ts`): policy `smart` (default) / `ask` / `never` in localStorage. `smart` opens each port once per session, never while the panel already shows the agent, never steals focus, and remembers ports the user closed (per workspace); `ask` prompts instead. Several servers: the first HTML candidate is shown, the rest become chips.
- **Agent following**: every `chat:stream` `tool_call_done` for `browser` switches to Agent mode and opens the panel (`browserToolCall`) unless Live is pinned; choosing Agent clears the pin. When the agent's browser was reaped or Chrome is missing, Agent mode shows the last frame with an explanation.

## Tests

`internal/tool` unit tests (`-race`): sniffing and normalisation, loopback preference, HTML-only probing, `sniffDev` gating, viewer registry, mirrored tab not frozen, idle reaping paused. `TestBrowserIntegration_ViewerMirrorsAgentTab` against a real Chrome (frames arrive, URL reported, frames continue after the action, `click` annotation at the button centre, `Layout` report, a takeover click reaching the page). Vitest: annotation overlay, `PreviewSetDevice`, pointer/wheel forwarding only during takeover, `previewState` rules.
