# Hooks

Hooks let you run shell commands or HTTP webhooks automatically on agent lifecycle events. Use them for security policies, auto-formatting, CI/CD triggers, audit logging, notifications, and custom automation.

## Events

| Event | Trigger | Sync/Async | Can Block |
|-------|---------|------------|-----------|
| `on_user_message` | User submits a message, before LLM call | Sync | Yes |
| `pre_tool_use` | After permission check, before tool executes | Sync | Yes |
| `post_tool_use` | After tool executes, before result returns to LLM | Sync | No |
| `pre_compact` | Before a context compaction begins | Sync | No |
| `on_compaction` | After a context compaction applied | Async | No |
| `on_agent_stop` | Agent loop ends (completed/cancelled/error) | Async | No |
| `on_stream_stop` | Single LLM stream response completes | Async | No |
| `on_session_start` | First user turn of a session (startup or resume) | Sync | Yes |
| `on_session_end` | Agent close/shutdown | Sync | No |

### Execution Order

```
session start (first user turn)
  → on_session_start (sync, can block; stdout injected as context)

user message
  → on_user_message (sync, can block)
  → LLM stream
    → on_stream_stop (async)
  → [tool calls]
    → pre_tool_use (sync, can block)
    → tool.Execute()
    → post_tool_use (sync, can inject output)
  → ... (loop until no more tool calls)
  → [context pressure]
    → pre_compact (sync, non-blocking) — last chance to persist state
    → summarization condenses older turns
    → on_compaction (async) — reports reclaimed tokens
  → on_agent_stop (async)

agent close
  → on_session_end (sync, cannot block)
```

### Compaction events

Two events bracket every context compaction, regardless of what triggered it:

| Trigger | Meaning |
|---------|---------|
| `auto` | Token threshold reached; background precompact scheduled and applied |
| `reactive` | Prompt-too-long recovery after a provider context-overflow error |
| `manual` | User ran `/compact` |

`pre_compact` runs synchronously BEFORE the summarization request fires, so a
hook can persist critical state (todo lists, working notes, audit trails) while
the full context still exists. It can NOT veto compaction: exit 2 / HTTP 403
are logged but ignored, because refusing to compact would strand the session in
a context-overflow error.

`on_compaction` fires after the compacted context is applied, with before/after
token counts so hooks can log how much context was reclaimed.

### Session Lifecycle

`on_session_start` fires once per agent, before the first LLM call of the
first user turn. The payload carries `session.source`: `startup` for a fresh
session or `resume` when restored context already holds messages. stdout from
non-blocking hooks is injected as a system context message, so hooks can
deterministically preload project context (git status, TODO lists, environment
notes). `on_session_end` fires synchronously in `Close()` (before process
teardown, bounded by each hook's timeout) with `session.reason: exit`, for
state flushing and cleanup. Hook processes also receive
`GGCODE_SESSION_SOURCE` (`startup`/`resume`) and `GGCODE_SESSION_END_REASON`
environment variables for scripting. (Concept parity: Claude Code session lifecycle
hooks, https://code.claude.com/docs/en/hooks.)

## Hook Types

### command (default)

Executes a local shell command via the user's default shell.

```yaml
- match: "write_file"
  command: "gofmt -w ${FILE_PATH}"
  inject_output: true  # post_tool_use only
```

### http

Sends an HTTP POST with the standardized JSON payload.

```yaml
- match: "write_file"
  type: http
  url: "https://security.example.com/scan"
  method: POST       # default: POST
  timeout: "5s"      # default: 10s
  secret: "my-hmac-key"  # HMAC-SHA256 signature in X-GGCode-Signature header
  headers:           # optional custom headers
    Authorization: "Bearer token123"
```

### Blocking Semantics

| Type | Block Method | Non-Block Error Behavior |
|------|-------------|-------------------------|
| command | exit code 2 (stderr → block reason) | Other non-zero: allow, log warning |
| http | HTTP 403 (response body → block reason) | Connection error/timeout/non-2xx: allow, log warning |

Only `on_user_message`, `pre_tool_use`, and `on_session_start` can block. `post_tool_use`, `pre_compact`, `on_compaction`, `on_agent_stop`, `on_stream_stop`, and `on_session_end` always allow — block responses are ignored (a verdict cannot un-run a tool, stop a compaction, or halt an exit).

## Standard Payload

All hooks (both command and http) receive a unified JSON payload:

```json
{
  "event": "pre_tool_use",
  "session_id": "abc123",
  "workspace": "/Users/me/project",
  "timestamp": "2026-06-30T16:00:00Z",
  "tool": {
    "name": "write_file",
    "input": {"file_path": "/path/file.go", "content": "..."},
    "file_path": "/path/file.go"
  },
  "result": {
    "success": true,
    "error": "",
    "output": "File written successfully",
    "duration_ms": 12
  },
  "message": {
    "role": "user",
    "content": "fix the bug"
  },
  "stop_reason": "completed",
  "stop_error": "",
  "compaction": {
    "token_before": 180000,
    "token_after": 42000,
    "reclaimed": 138000,
    "trigger": "auto"
  }
}
```

Fields populated per event:

| Event | Fields |
|-------|--------|
| `on_user_message` | `message` |
| `pre_tool_use` | `tool` |
| `post_tool_use` | `tool` + `result` |
| `pre_compact` | `compaction` (`token_before` + `trigger`) |
| `on_compaction` | `compaction` (`token_before` + `token_after` + `reclaimed` + `trigger`) |
| `on_agent_stop` | `stop_reason` + `stop_error` |
| `on_stream_stop` | `stop_reason` |
| `on_session_start` | `session` (`session.source`: `startup` / `resume`) |
| `on_session_end` | `session` (`session.reason`: `exit`) |

## Data Access

### command hooks

| Channel | Content |
|---------|---------|
| `${PAYLOAD}` template | Full JSON payload string |
| `GGCODE_HOOK_PAYLOAD` env var | Full JSON payload string |
| stdin | Full JSON payload |
| `GGCODE_HOOK_EVENT` env var | Event name |
| `GGCODE_TOOL_NAME` env var | Tool name (tool events) |
| `GGCODE_RAW_INPUT` env var | Raw JSON tool arguments |
| `GGCODE_TOOL_SUCCESS` | `true`/`false` (post_tool_use) |
| `GGCODE_TOOL_ERROR` | Error message (post_tool_use) |
| `GGCODE_TOOL_RESULT` | Tool output, 4KB max (post_tool_use) |
| `GGCODE_TOOL_DURATION` | Duration string (post_tool_use) |
| `GGCODE_SESSION_SOURCE` | `startup` / `resume` (on_session_start) |
| `GGCODE_SESSION_END_REASON` | `exit` (on_session_end) |
| `${TOOL_NAME}`, `${FILE_PATH}`, etc. | Template expansion in command string |
| Unknown `$VAR` | Preserved for shell expansion |

#### Inherited environment

Command hooks do **not** inherit the ggcode process environment wholesale. API keys, tokens and cloud credentials that happen to be set for ggcode (for example `GITHUB_TOKEN`, `OPENAI_API_KEY`, `AWS_SECRET_ACCESS_KEY`) never reach hook scripts, including project-level hooks that arrive with a cloned repository. Hooks receive only:

- an allowlist of non-secret variables: `PATH`, `HOME`, `SHELL`, `USER`, `LOGNAME`, `TERM*`, `COLORTERM`, `LANG`, `LANGUAGE`, `LC_*`, `TZ`, `TMPDIR`/`TMP`/`TEMP`, `PWD`, `XDG_*`, the standard proxy variables (`HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY`/`ALL_PROXY`/`FTP_PROXY`, any case), `SSH_AUTH_SOCK`, `DOCKER_HOST`, toolchain locations (`GOPATH`, `GOROOT`, `CARGO_HOME`, `JAVA_HOME`, `NODE_PATH`, `NVM_DIR`, ...) and the Windows variables needed to start a process;
- `GGCODE_*` variables whose name does not look like a credential (`KEY`, `TOKEN`, `SECRET`, `PASSWORD`, `CREDENTIAL`, `AUTH` in the name are withheld);
- the hook payload variables listed above.

To forward anything else, list it under `hooks.pass_env` (exact name or `NAME*` prefix). A per-workspace `pass_env` applies only while the global config has none:

```yaml
hooks:
  pass_env:
    - GITHUB_TOKEN     # a release hook that calls gh
    - MY_TOOL_*        # every MY_TOOL_... variable
  post_tool_use:
    - match: run_command
      command: ./scripts/notify.sh
```

Withheld names (never values) are logged once in the `hooks` debug category so you can see what to add.

### http hooks

| Channel | Content |
|---------|---------|
| POST body | Full JSON payload |
| `X-GGCode-Signature` header | `sha256=<hex>` HMAC if `secret` configured |
| `X-GGCode-Event` header | Event name |
| `Content-Type` header | `application/json` |

## Match Patterns

Match patterns apply to tool events (`pre_tool_use`, `post_tool_use`). For non-tool events (`on_user_message`, `pre_compact`, `on_compaction`, `on_agent_stop`, `on_stream_stop`, `on_session_start`, `on_session_end`), use `*` to match all.

### Match Modes

Hooks support two match modes, controlled by the optional `match_mode` field:

| Mode | Description | Default |
|------|-------------|---------|
| `glob` | Glob patterns with pipe-separated OR and argument matching | Yes |
| `regex` | Go regexp patterns matched against `toolName + " " + rawInput` | No |

### Glob Patterns (default)

| Pattern | Description |
|---------|-------------|
| `write_file` | Exact tool name |
| `write_*` | Glob |
| `write_file\|edit_file` | Pipe-separated OR |
| `run_command(git commit*)` | Tool name + argument substring |
| `run_command(*)` | Tool name + any arguments |
| `*` | Match everything |

### Regex Patterns

When `match_mode: regex`, the `match` field is compiled as a Go regexp and tested against the concatenation of the tool name and raw input (separated by a space). This allows complex matching like alternation, anchors, and character classes.

| Pattern | Description |
|---------|-------------|
| `write_file|edit_file` | Match either tool (regex alternation) |
| `^run_command\s+git\s+(push|force)` | Match git push/force commands |
| `delete|remove|drop` | Match any tool with these keywords in input |
| `.*` | Match everything (equivalent to `*` in glob) |

> **Note:** Invalid regex patterns will cause hook validation to fail at startup. The desktop UI includes a regex tester for interactive validation.

## Configuration

```yaml
hooks:
  on_user_message:
    - match: "*"
      type: http
      url: "https://audit.example.com/log"

  pre_tool_use:
    - match: "run_command(rm -rf *)"
      command: "echo 'blocked' >&2; exit 2"
    - match: "write_file"
      type: http
      url: "https://security.example.com/scan"
      timeout: "5s"
    - match: "^run_command\s+git\s+(push|force)"
      match_mode: regex
      command: "echo 'git push/force blocked' >&2; exit 2"

  post_tool_use:
    - match: "write_file|edit_file"
      command: "gofmt -w ${FILE_PATH}"
      inject_output: true

  on_agent_stop:
    - match: "*"
      type: http
      url: "https://ci.example.com/agent-done"

  on_stream_stop:
    - match: "*"
      command: "notify-send 'done'"

  pre_compact:
    # Persist working state while the full context still exists.
    - match: "*"
      command: "echo compact $(date -u +%FT%TZ) ${PAYLOAD} >> ~/.ggcode/compact-audit.log"

  on_compaction:
    - match: "*"
      command: "logger 'ggcode compacted: ${PAYLOAD}'"

  on_session_start:
    - match: "*"
      command: "git status --short --branch"
    - match: "*"
      command: "cat .ggcode/session-context.txt 2>/dev/null || true"

  on_session_end:
    - match: "*"
      type: http
      url: "https://audit.example.com/session-end"
```

### Fields

| Field | Required | Description |
|-------|----------|-------------|
| `match` | Yes | Match pattern (glob or regex) |
| `match_mode` | No | `glob` (default) or `regex` |
| `type` | No | `command` (default) or `http` |
| `command` | command | Shell command string |
| `url` | http | Webhook URL |
| `method` | http | HTTP method (default: `POST`) |
| `timeout` | http | Timeout (default: `10s`) |
| `secret` | http | HMAC signing key |
| `headers` | http | Custom HTTP headers |
| `inject_output` | post | Inject stdout into tool result (default: `false`) |
| `disabled` | no | Skip the hook without deleting it (default: `false`); set from the TUI with `/hooks disable <n>` |

### Instance Overrides

Hooks in instance config (`~/.ggcode/instances/{hash}/ggcode.yaml`) are **appended** to global hooks for the same event. Instance hooks run after global hooks.

### Editing from the TUI

`/hooks` opens the hooks panel; its Enable/Disable action flips the selected hook. The slash forms take the index `/hooks list` prints:

- `/hooks enable <n>`, `/hooks disable <n>` and `/hooks toggle <n>` set the hook's `disabled` flag; a disabled hook stays in the config and the dispatcher skips it.
- `/hooks inject <n>` flips `inject_output`.
- `/hooks edit <n> <command>` replaces a command hook's command; the hook is validated first and an invalid edit is refused.
- `/hooks delete <n>` removes the hook.

Every change is saved to `ggcode.yaml` first and applied to the live agent second (a failed save changes nothing on either side), so a hook starts or stops firing without a restart.

## All Modes Supported

Hooks work in all agent modes: TUI, daemon, desktop (Wails), pipe, and ACP (JetBrains/Zed).

## Debugging

Enable debug logging:

```bash
GGCODE_DEBUG=1 ggcode
```

Hook events are logged with the `hooks` tag:
- `hooks: on_user_message hook 0: tool=* type=http url=https://...`
- `hooks: pre-tool-use hook 0: tool=run_command match=run_command(rm *) BLOCKED`
- `hooks: post-tool-use hook 0: tool=write_file success=true`
