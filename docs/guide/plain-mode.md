# Plain Mode (Linear Frontend)

`--plain` starts ggcode in a line-oriented frontend with no full-screen TUI: line-buffered stdin, linear streaming output, no raw mode, no frame refresh. It exists for environments the full-screen TUI cannot serve - dumb terminals, screen readers, restricted SSH sessions, or anyone who prefers plain line IO.

The same frontend is **auto-selected** when `TERM=dumb` or `TERM` is unset, so those environments never see garbled frames.

```bash
ggcode --plain          # explicit
TERM=dumb ggcode        # automatic
```

It rides the same interactive runtime core as the TUI — agent, tools, sessions, and config hot-swap all work; only the visual panels are absent. A2A server, LAN chat, and other TUI-shaped services are not started on this path.

## Output Format

LLM text streams to the terminal as it arrives. Each tool call prints one boundary line with its result status:

```
[tool] glob (ok)
[tool] run_command (error)
```

Tool arguments and raw results are not echoed (they would drown the prose); `(ok)`/`(error)` is the per-call verdict. A call whose result never arrives still gets its line closed when the turn ends.

Reasoning/thinking deltas stream as a prefixed line, closed by the next text/tool boundary:

```
[think] The user asks for md files - one glob call at the root should do.
[tool] glob (ok)
```

Providers that carry the tool-turn narration in the reasoning stream (glm via OpenAI-compatible relays, DeepSeek) show it here; providers without reasoning output simply skip the line.

## Slash Commands

Anything not starting with `/` or `!` is sent to the agent as a conversation turn; `! <command>` runs a shell command directly (agent idle).

| Command | Description |
|---------|-------------|
| `/status` | Show active vendor/endpoint/model |
| `/model <name>` | Hot-switch model (persists) |
| `/provider <vendor> [endpoint]` | Switch vendor (optionally endpoint) |
| `/provider --list [--all]` | List endpoints grouped by vendor, up to 10 models each (`+N more` hint). Default shows only endpoints with an API key **and** a configured model list; `--all` includes the rest, annotated `(no api key)` / `(no models configured)`. The active endpoint is marked `*` |
| `/provider --add-endpoint ...` | Add an endpoint to the **active vendor** (see below) |
| `/endpoint <id>` | Switch endpoint on the current vendor |
| `/endpoint --show-models` | All models on the active endpoint (static config merged with live discovery) |
| `/endpoint --refresh-models` | Force a model refetch, bypassing the 6h discovery cache, then show |
| `/endpoint --add-model ...` | Add a model to the **active endpoint** (see below) |
| `/endpoint --set-apikey --apikey <key>` | Set the API key on the active endpoint |
| `/lang <en\|zh-CN>` | Switch interface language (persists globally; plain mode ships `en` and `zh-CN` only - the other nine TUI codes (`zh-TW` / `ja` / `ko` / `es` / `fr` / `de` / `ru` / `pt` / `vi`), saved from the TUI, fall back to English here) |
| `/help`, `/exit` (also `/quit`, `/q`) | Command list; leave the REPL (Ctrl-D also works) |

### /provider --add-endpoint

```bash
/provider --add-endpoint \
  --endpoint-name my-relay \
  --endpoint-type openai \
  --endpoint-url https://relay.example.com/v1 \
  --endpoint-model gpt-x \
  --context-window 200000 \
  --max-output 32768 \
  --endpoint-apikey sk-...
```

`--endpoint-type` must be one of `openai`, `openai-responses`, `anthropic`, `gemini`, `copilot`. Duplicate endpoint ids are refused. The endpoint lands on the currently active vendor.

### /endpoint --add-model

```bash
/endpoint --add-model --model glm-5.3 [--apikey sk-...]
```

Appends a model to the **active endpoint** (deduplicated; optional `--apikey` updates the endpoint key at the same time). Unlike `/provider --add-endpoint`, this never creates an endpoint — the active one is the target by definition. Switch to the new model afterwards with `/model <name>`.

## First-run Setup and Session Picking

- **Setup is a line-oriented wizard.** When no provider is configured yet (or you run `ggcode onboard`) on `--plain` or `TERM=dumb` with a terminal, setup asks numbered questions - language, provider, endpoint, API key (hidden on a terminal, echoed when stdin is a pipe; empty keeps the existing key), model (a number from the list or any model id), permission mode, A2A - and writes the same config the full-screen wizards write, except that it does not configure IM adapters (add them in `ggcode.yaml` or with `/im` afterwards). `Enter` keeps the default shown in brackets, `q` cancels. The screen wizards never launch on these terminals; without a terminal (a pipe or closed stdin) the first run prints the `export X_API_KEY` guidance instead of asking questions.
- **`--resume-picker` is a numbered list.** Sessions are grouped as *Current workspace* and *Other workspaces*, printed once; answer with the number to resume, or press `Enter` / `q` to start a new session.

## Behavior Differences

- **No autopilot injections.** Even when the global default mode is `bypass`/`autopilot`, the linear frontend skips the goal-collection meta-instruction and the end-of-turn strategist prompt — a text answer ends the run and returns to the prompt. The permission surface itself is unchanged (still bypass if configured); only the behavioral injections are suppressed.
- **Approvals default to Accept.** There is no dialog UI; set `GGCODE_PLAIN_APPROVE=deny` to reject instead.
- **ask_user is disabled.** The agent ends its turn and waits; your next typed line is the answer — multi-turn conversation is the native pause point.
- **HOME-directory warning is line-oriented**: the same localized warning text as the TUI, confirmed with a `y/N` prompt instead of a full-screen dialog.
- **Language is global.** `/lang` persists to the `language` config field shared with the TUI (see [Configuration](configuration.md)); the session picks it up at startup, `en` when unset. The plain frontend ships `en` and `zh-CN`; a `zh-TW` / `ja` / `ko` / `es` / `fr` / `de` / `ru` / `pt` / `vi` value saved from the TUI renders English here until plain mode gets its own catalogs.
- **Sessions are memory-only by default.** Conversations live in memory and are lost on exit. Pass `--persist-session` to append every message to the session store instead (the id is printed at startup). Persistence is write-only by design: auto-resume and the session picker ignore these files, so the next plain start is always fresh; explicit `--resume <id>` can still read them.

## Related

- [CLI Reference](cli-reference.md) — global flags
- [Configuration](configuration.md) — `vendors`/`endpoints`/`language` schema
