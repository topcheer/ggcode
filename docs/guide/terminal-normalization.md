# Terminal environment normalization

Shell commands run by `run_command` and `start_command` get a normalized
environment so their output is readable text rather than escape sequences.
`internal/tool/run_command.go` (`normalizedCommandEnv`).

## Environment

`TERM=dumb`, `NO_COLOR=1`, `COLUMNS=120` and `CI=true` are appended after
`os.Environ()` (minus variables registered as secrets), so they override the
user's values; every other variable is kept. Background commands use the
same environment. The override applies to every command, foreground or
backgrounded.

## Layers

1. **Source prevention** - the four variables above stop most tools from
   emitting colour, progress bars or interactive prompts.
2. **ANSI stripping** (`util.StripANSI`, `run_command.go` and
   `command_jobs.go`) - residual escape sequences in stdout/stderr are
   removed before the output reaches the model.
3. **Display sanitization** (`security.SanitizeTerminalForDisplay`,
   `internal/security/terminal_escape.go`) - applied where tool results are
   shown to the human: the chat tool-result and streaming-body renderers
   (`internal/chat/tools.go`) and IM message formatting
   (`internal/im/tool_format_helpers.go`), always followed by
   `security.RedactForDisplay`. It removes raw OSC/DCS/PM/APC string
   sequences (7-bit and C1), raw CSI sequences, other short escapes, and C0
   control characters except newline and tab; literal `\x1b[H`,
   `\u001b]0;` style spellings of cursor-movement or title-setting sequences
   become `[ansi-filtered]`, while benign literal colour codes such as
   `\x1b[31m` in code samples are kept. It changes only what is displayed:
   the transcript and the model's context are untouched.

The first two layers cover shell output only; the third is what protects the
terminal from MCP responses, file contents and web fetches.
