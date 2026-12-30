# Getting Started

## 1. Install ggcode

See the [Installation Guide](./install.md) for all available methods.

## 2. Configure your API key

On first run, ggcode starts the setup wizard:

```bash
ggcode
```

The wizard:

- asks for the interface language, then the provider (Z.ai, OpenAI, Anthropic, ... or a custom endpoint) and its endpoint,
- prompts for the API key - required for any provider that needs one (the step does not advance on an empty field unless the key's environment variable is already set; OAuth, keyless and loopback endpoints need none),
- picks the model and the permission mode (the `--plain` wizard also asks whether to enable A2A),
- writes `~/.ggcode/ggcode.yaml` and stores the key in `~/.ggcode/keys.env`; the vendor file keeps only a `${VAR}` reference.

If `ANTHROPIC_BASE_URL` together with `ANTHROPIC_AUTH_TOKEN` / `ANTHROPIC_API_KEY` is already exported and points at a known relay, the first launch pre-selects that vendor/endpoint instead of asking. When the wizard ends without a usable key it says so and names the fix; a headless start prints the same remediation before the first message instead of failing with 401. Re-run the wizard at any time with `ggcode onboard`. Onboarding does not re-open once a config file exists unless the active endpoint lacks its credential; `GGCODE_SKIP_AUTOCONFIG` disables every automatic configuration decision.

### Manual setup

Create `~/.ggcode/ggcode.yaml` (the endpoint id must exist under the vendor - the built-in OpenAI endpoint is `api`):

```yaml
vendor: openai
endpoint: api
model: gpt-4o
```

Then add the key to `~/.ggcode/keys.env` (`OPENAI_API_KEY=sk-...`) or export `OPENAI_API_KEY` in your shell. See [Configuration](./configuration.md).

## 3. Start chatting

```bash
ggcode
```

Type a message and press Enter. ggcode sends it to the configured model, streams the response, runs tool calls with your approval where the mode asks for it, and closes the turn with a system line such as `Finished at 2026-11-24 09:08:07` (`Canceled at` / `Failed at` for the other outcomes). The terminal title follows the session: `> <workspace> [model]` while the agent works, `<workspace> [model]` when idle.

### Input modes

- **Normal** (`❯`): chat with the agent (default).
- **Shell** (`$` or `!`): run a shell command inline; exits after each command.
- **Chat** (`#`): send a LAN Chat message to other ggcode instances; stays active until `Esc`.

## 4. Essential slash commands

| Command | Description |
|---------|-------------|
| `/help` | Shortcuts and the full command list |
| `/sessions` | Browse and resume sessions |
| `/model [name]` | Switch model |
| `/mode [mode]` | Switch permission mode (`supervised` / `bypass`; `auto` / `autopilot` are legacy aliases) |
| `/compact` | Summarize older messages to free context |
| `/exit` | Exit ggcode |

The agent can also reclaim context itself with the `compact_context` tool. Compaction is lossy, so what it removes (summarized turns, superseded tool results) is kept in a session-scoped archive (~1 MB, oldest first) that the agent reads back verbatim with `recall_compacted`.

## 5. Next steps

- [Configuration](./configuration.md) - config reference
- [Providers](./providers.md) - set up multiple providers
- [Slash Commands](./slash-commands.md) - all commands and input modes
- [Permission Modes](./modes.md) - control agent autonomy
- [LAN Chat](./lan-chat.md) - real-time messaging between instances
- [CLI Reference](./cli-reference.md) - all CLI flags and subcommands
