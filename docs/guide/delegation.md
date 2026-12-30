# Delegation

`delegate` hands a task to another AI coding agent on your system (Copilot, Claude, Codex, ...). Each agent runs autonomously over ACP (stdio) in the current working directory with full access to your project, on its own API key and billing - nothing to configure beyond the agent's own login. The tool is registered only when at least one supported agent is found on `$PATH`.

## Supported agents

Discovery is the built-in registry of `ggcode-acp-go` (see [ggcode-acp-go integration](acp-go-integration.md)); an agent is offered only when its check binary is on `PATH`. Several adapters are launched through `npx`, so having `npx` installed is enough for them to appear.

| Agent | Check binary | Launched as |
|-------|--------------|-------------|
| GitHub Copilot (`copilot`) | `copilot` | `copilot --acp --stdio` |
| Claude (`claude`) | `npx` | `npx -y @agentclientprotocol/claude-agent-acp` |
| Cursor (`cursor`) | `agent` / `cursor-agent` | `agent acp` |
| Codex (`codex`) | `npx` | `npx -y @agentclientprotocol/codex-acp` |
| Gemini (`gemini`) | `gemini` | `gemini --acp` |
| Kimi (`kimi`) | `kimi` | `kimi acp` |
| Qwen (`qwen`) | `qwen` | `qwen --acp` |
| Droid (`droid`; aliases `factory-droid`, `factorydroid`) | `droid` | `droid exec --input-format stream-jsonrpc --output-format stream-jsonrpc` |
| OpenCode (`opencode`) | `npx` / `opencode` | `npx -y opencode-ai acp` |
| KiloCode (`kilocode`) | `npx` | `npx -y @kilocode/cli@rc acp` |
| Trae (`trae`) | `traecli` | `traecli acp serve` |
| Kiro (`kiro`) | `kiro-cli` / `kiro-cli-chat` | `kiro-cli acp` |
| Qoder (`qoder`) | `qodercli` | `qodercli --acp` |
| Pi (`pi`) | `npx` | `npx pi-acp` |
| Fast Agent (`fast-agent`) | `uvx` | `uvx fast-agent-mcp acp` |
| ggcode (`ggcode`) | `ggcode` | `ggcode acp` |

Every agent must support ACP mode.

## Usage

Mention the agent by name (`ask claude to review the security of src/auth/`) or call the tool directly:

- `agent` (required) - the agent name (`copilot`, `claude`, ...).
- `prompt` (required) - the task with all its context; the agent may not accept follow-up instructions reliably.
- `description` - optional label for the live delegate panel.

## Async runs

Some agents run asynchronously as sub-agents: `delegate` returns immediately and the run is tracked like any sub-agent run.

- `list_agents` - every run with its status and a live snapshot (`Executing <tool> for <age>` while a tool runs, `Last activity <age> ago` when quiet).
- `wait_agent` - waits up to `wait_seconds` (default 30, max 1800) for one run, then returns its snapshot; progress summaries carry `(running)` / `(idle <age>)` so a stuck run is distinguishable from a working one.
- `task_output` - the accumulated output, including the partial text kept when a run fails or is cancelled; a run with no text reports `[failed] <error>`.
- A run that finishes while the main agent is still working is pushed into its context at the next turn boundary with its full result (or error text); simultaneous finishes arrive as one notice.

Guarantees: the run is bounded by `subagents.timeout` (180 min default) and streamed text refreshes its activity timestamp (1 s throttle), so the 5-minute inactivity watchdog - which only fails a `pending` entry whose `Run` never started - does not reap an active delegation; text received before a failure is kept as the result and echoed in the error; a run the sub-agent manager refuses (concurrent limit, lifetime budget, shutdown) is returned as an error, never as a started delegation. Team deliveries are read with `teammate_results` and accepted through the review gate (`team_review_digest` / `team_review_decide`); nothing merges teammate outputs automatically.

## Isolated worktree delivery

Worktree isolation, auto-commit (`subagent <id>: <task summary>`), `merge_worktree` and `worktree_gc` behave exactly as for ggcode sub-agents - see [Multi-Agent Modes](multi-agent-modes.md#workspace-and-worktree-isolation).

## `delegate` vs `a2a_remote`

| | `delegate` | `a2a_remote` |
|---|---|---|
| Protocol | ACP (stdio) | A2A (HTTP, JSON-RPC) |
| Target | Local CLI agents | Remote ggcode instances |
| Discovery | `ggcode-acp-go` registry checked against `$PATH` | mDNS + roster |
| Use case | Second opinion, agent-specific capabilities | Cross-project collaboration |

See [A2A Protocol](a2a.md) for remote instances.
