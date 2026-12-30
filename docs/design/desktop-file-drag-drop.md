# Desktop file drag-and-drop

Code: `desktop/ggcode-desktop-wails/main.go` (Wails options), `app.go` (`OnFileDrop`),
`frontend/src/components/ChatView.tsx` (`file:drop` listener).

1. `main.go` enables Wails' native drop handling:
   `DragAndDrop: &options.DragAndDrop{EnableFileDrop: true, DisableWebViewDrop: true,
   CSSDropProperty: "--wails-drop-target", CSSDropValue: "drop"}` - the webview no longer
   opens dropped files itself and the drop target can be styled through the CSS variable.
2. `App.startup` registers `wailsruntime.OnFileDrop(ctx, func(x, y int, paths []string))`,
   which ignores empty lists and otherwise calls
   `enqueueUIEvent("file:drop", {"x", "y", "paths"})`.
3. `ChatView.tsx` subscribes with `EventsOn('file:drop', ...)` and appends the paths to the
   composer as backtick-quoted references (one per line, a newline separator added when the
   input already ends with text), then focuses the input. The user edits the message and sends
   it; the agent reads the files with `read_file`.

All file types are handled the same way (a path reference is inserted). Images pasted or
dropped onto the webview itself are a separate HTML5 path (`handleDrop` in `ChatView.tsx`)
that attaches them as base64 content.

Debug log: `desktop` (`file-drop: %d file(s) dropped at (%d,%d)`).
