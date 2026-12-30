# Hooks

Hooks run shell commands or HTTP webhooks on agent lifecycle events - security policies, auto-formatting, CI triggers, audit logging, notifications.

## Events

| Event | Trigger | Sync/Async | Can block |
|-------|---------|------------|-----------|
| `on_user_message` | User submits a message, before the LLM call | Sync | Yes |
| `pre_tool_use` | After the permission check, before the tool executes | Sync | Yes |
| `post_tool_use` | After the tool executes, before the result returns to the LLM | Sync | No |
| `pre_compact` | Before a context compaction begins | Sync | No |
| `on_compaction` | After a compaction is applied | Async | No |
| `on_agent_stop` | Agent loop ends (completed / cancelled / error) | Async | No |
| `on_stream_stop` | One LLM stream response completes | Async | No |
| `on_session_start` | First user turn of a session (startup or resume) | Sync | Yes |
| `on_session_end` | Agent close / shutdown | Sync | No |

Execution order: `on_session_start` -> (`on_user_message` -> LLM stream -> `on_stream_stop` -> [`pre_tool_use` -> tool -> `post_tool_use`]...) -> [`pre_compact` -> summarization -> `on_compaction`] -> `on_agent_stop`; `on_session_end` at agent close.

### Compaction events

`pre_compact` runs synchronously before the summarization request, while the full context still exists (persist todo lists, notes, audit trails); it cannot veto the compaction (exit 2 / HTTP 403 are logged and ignored). `on_compaction` reports the before/after token counts. `compaction.trigger` is `auto` (token threshold), `reactive` (prompt-too-long recovery) or `manual` (`/compact`).

### Session lifecycle

`on_session_start` fires once per agent before the first LLM call of the first user turn; `session.source` is `startup` or `resume`. stdout of non-blocking hooks is injected as a system context message, so hooks can preload project context. `on_session_end` fires synchronously in `Close()` with `session.reason: exit`, bounded by each hook's timeout. The processes also get `GGCODE_SESSION_SOURCE` and `GGCODE_SESSION_END_REASON`.

## Hook types

`type: command` (default) runs a shell command through the user's default shell; `type: http` POSTs the JSON payload.

```yaml
- match: "write_file"
  command: "gofmt -w ${FILE_PATH}"
  inject_output: true           # post_tool_use only: stdout is appended to the tool result
- match: "write_file"
  type: http
  url: "https://security.example.com/scan"
  method: POST                  # default POST
  timeout: "5s"                 # default 10s
  secret: "my-hmac-key"         # HMAC-SHA256 of the body in X-GGCode-Signature: sha256=<hex>
  headers: {Authorization: "Bearer token123"}
```

| Field | Applies to | Description |
|-------|-----------|-------------|
| `match` | all | Glob (default) or regex pattern, see below; required |
| `match_mode` | all | `glob` (default) or `regex` |
| `type` | all | `command` (default) or `http` |
| `command` | command | Shell command string; `${...}` templates are expanded, unknown `$VAR` is left to the shell |
| `url`, `method`, `timeout`, `secret`, `headers` | http | Webhook URL, method (POST), timeout (10s), HMAC key, custom headers |
| `inject_output` | post_tool_use | Append stdout to the tool result (default false; invalid on other events) |

### Blocking

| Type | Blocks with | Non-blocking failure |
|------|-------------|----------------------|
| command | exit code 2 (stderr is the block reason) | other non-zero exit: allow, log a warning |
| http | HTTP 403 (response body is the block reason) | connection error, timeout, other status: allow, log a warning |

Only `on_user_message`, `pre_tool_use` and `on_session_start` can block; the other events ignore block responses.

## Payload

Every hook (command via `${PAYLOAD}`, `GGCODE_HOOK_PAYLOAD` and stdin; http as the POST body with `Content-Type: application/json`, `X-GGCode-Event: <event>` and the optional `X-GGCode-Signature`) receives one JSON object:

```json
{
  "event": "pre_tool_use",
  "session_id": "abc123",
  "workspace": "/Users/me/project",
  "timestamp": "2026-06-30T16:00:00Z",
  "tool": {"name": "write_file", "input": {"file_path": "/path/file.go", "content": "..."}, "file_path": "/path/file.go"},
  "result": {"success": true, "error": "", "output": "File written successfully", "duration_ms": 12},
  "message": {"role": "user", "content": "fix the bug"},
  "stop_reason": "completed", "stop_error": "",
  "compaction": {"token_before": 180000, "token_after": 42000, "reclaimed": 138000, "trigger": "auto"}
}
```

| Event | Populated fields |
|-------|------------------|
| `on_user_message` | `message` |
| `pre_tool_use` | `tool` |
| `post_tool_use` | `tool` + `result` |
| `pre_compact` | `compaction` (`token_before`, `trigger`) |
| `on_compaction` | `compaction` (`token_before`, `token_after`, `reclaimed`, `trigger`) |
| `on_agent_stop` | `stop_reason`, `stop_error` |
| `on_stream_stop` | `stop_reason` |
| `on_session_start` | `session` (`source`: `startup` / `resume`) |
| `on_session_end` | `session` (`reason`: `exit`) |

### Command-hook environment

| Variable | Content |
|----------|---------|
| `GGCODE_HOOK_EVENT` | Event name |
| `GGCODE_HOOK_PAYLOAD` | Payload, truncated to 64 KiB as an env value (`stdin` and `${PAYLOAD}` carry the complete payload) |
| `GGCODE_TOOL_NAME` | Tool name (tool events) |
| `GGCODE_RAW_INPUT` | Raw tool arguments, truncated to 64 KiB (`GGCODE_RAW_INPUT_TRUNCATED=1` when cut) |
| `GGCODE_TOOL_SUCCESS` / `GGCODE_TOOL_ERROR` / `GGCODE_TOOL_RESULT` / `GGCODE_TOOL_DURATION` | `true`/`false`, error message, output (4 KB max), duration string (post_tool_use) |
| `GGCODE_SESSION_SOURCE` / `GGCODE_SESSION_END_REASON` | `startup`/`resume`; `exit` |

Templates such as `${TOOL_NAME}` and `${FILE_PATH}` expand in the command string.

Command hooks do not inherit the process environment. API keys, tokens and cloud credentials set for ggcode (`GITHUB_TOKEN`, `OPENAI_API_KEY`, `AWS_SECRET_ACCESS_KEY`, ...) never reach hook scripts, including project-level hooks that arrive with a cloned repository. Hooks receive only:

- an allowlist of non-secret variables: `PATH`, `HOME`, `SHELL`, `USER`, `LOGNAME`, `TERM*`, `COLORTERM`, `LANG`, `LANGUAGE`, `LC_*`, `TZ`, `TMPDIR`/`TMP`/`TEMP`, `PWD`, `XDG_*`, the standard proxy variables (`HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY`/`ALL_PROXY`/`FTP_PROXY`, any case), `SSH_AUTH_SOCK`, `DOCKER_HOST`, toolchain locations (`GOPATH`, `GOROOT`, `CARGO_HOME`, `JAVA_HOME`, `NODE_PATH`, `NVM_DIR`, ...) and the Windows variables needed to start a process;
- `GGCODE_*` variables whose name does not look like a credential (`KEY`, `TOKEN`, `SECRET`, `PASSWORD`, `CREDENTIAL`, `AUTH` in the name are withheld);
- the hook variables above.

Forward anything else with `hooks.pass_env` (exact name or `NAME*` prefix; an instance-level `pass_env` applies only while the global config has none). Withheld names are logged once in the `hooks` debug category.

```yaml
hooks:
  pass_env: [GITHUB_TOKEN, MY_TOOL_*]
```

## Match patterns

Patterns apply to the tool events; the other events use `*`.

| Mode | Examples |
|------|----------|
| `glob` (default) | `write_file` (exact name), `write_*`, `write_file\|edit_file` (OR), `run_command(git commit*)` (argument substring), `run_command(*)`, `*` |
| `regex` | matched against `toolName + " " + rawInput`: `^run_command\s+git\s+(push\|force)`, `delete\|remove\|drop`, `.*`; an invalid pattern fails validation at startup |

## Configuration

```yaml
hooks:
  pass_env: [GITHUB_TOKEN]
  on_user_message:
    - {match: "*", type: http, url: "https://audit.example.com/log"}
  pre_tool_use:
    - match: "run_command(rm -rf *)"
      command: "echo 'blocked' >&2; exit 2"
    - match: "^run_command\\s+git\\s+(push|force)"
      match_mode: regex
      command: "echo 'git push/force blocked' >&2; exit 2"
  post_tool_use:
    - {match: "write_file|edit_file", command: "gofmt -w ${FILE_PATH}", inject_output: true}
  pre_compact:
    - {match: "*", command: "echo compact $(date -u +%FT%TZ) ${PAYLOAD} >> ~/.ggcode/compact-audit.log"}
  on_session_start:
    - {match: "*", command: "git status --short --branch"}
  on_agent_stop:
    - {match: "*", type: http, url: "https://ci.example.com/agent-done"}
```

Instance hooks (`~/.ggcode/instances/<hash>/ggcode.yaml`) are appended to the global hooks of the same event and run after them. Hooks work in every frontend (TUI, daemon, desktop, pipe, ACP).

## Debugging

`GGCODE_DEBUG=1 ggcode` logs every hook in the `hooks` category: `hooks: pre-tool-use hook 0: tool=run_command match=run_command(rm *) BLOCKED`, `hooks: post-tool-use hook 0: tool=write_file success=true`.
