# `open_editor` tool

Code: `internal/tool/open_editor.go`, `detach_unix.go` / `detach_windows.go`
(`startDetached`), executable-path guard `desktop_safety.go` (`openExecutesPath`).

Parameters: `path` (required), optional `line`, `column`, `editor`. The file must exist
(`file not found: <abs>` plus a `suggestFilePath` hint); `path` is resolved against the
working directory.

## Editor detection (`detectEditor`)

First hit wins: `$GGCODE_EDITOR`, `$GID_EDITOR`, `$VISUAL`, `$EDITOR`, then
`exec.LookPath` over `ideLaunchers()` = `code`, `cursor`, `zed`, `subl`, `idea`, `webstorm`,
`goland`, `pycharm`, `nvim`, `vim`, `emacs`, then the platform opener (`open` on macOS,
`cmd /c start` on Windows, `xdg-open` if on PATH). Nothing found -> `no editor detected. Set
$EDITOR, $VISUAL, or $GGCODE_EDITOR, or pass the 'editor' parameter.`

## Launch command (`buildEditorCommand`)

| Editor | Command with `line` (`col` only where noted) |
|---|---|
| `code`, `cursor`, `zed`, `code-insiders` | `--goto file:line[:col]` |
| `subl` | `file:line[:col]` |
| JetBrains (`idea`, `webstorm`, `goland`, `pycharm`, `phpstorm`, `rubymine`, `clion`) | `--line N file` |
| `vim` / `nvim` | `+N file` (nvim with column: `+call cursor(line,col)`) |
| `emacs`, `nano`, `micro`, `jed`, `joe` | `+N file` |
| unknown name | the editor itself; line positioning is reported as unsupported in the result |

## Safety and process handling

- The platform opener is not an editor: for a path whose extension is in
  `openExecutableExtensions` (scripts, app bundles, installers) the tool refuses with
  `refused: opening %s with the system default opener would run or install it (%s) instead of
  showing it as text. Pass a known editor ... or run it deliberately with the run_command
  tool.` (`openExecutesPath`, shared with the desktop open guard).
- The process is started detached (`Setsid` on Unix, `DETACHED_PROCESS` /
  `CREATE_NEW_PROCESS_GROUP` on Windows) with stdio closed and reaped in a goroutine, so the
  agent loop never blocks on an editor.
- `open_editor` is not in `permission.IsReadOnlyTool`, so plan mode denies it and supervised
  mode asks for confirmation.

Tests: `internal/tool/open_editor_test.go`.
