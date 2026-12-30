# Delegation

ggcode can delegate tasks to other AI coding agents running on your system. Each agent runs autonomously with its own API key and billing; no extra configuration is needed beyond the agent's own login.

## How It Works

When at least one supported agent is found on `$PATH`, the `delegate` tool is registered. Ask for a delegation in natural language:

```
> let copilot analyze the authentication flow in this codebase
```

ggcode invokes the agent over ACP (stdio); it runs in the current working directory with full access to your project.

## Supported Agents

Discovery is the built-in registry of `ggcode-acp-go` (see [ggcode-acp-go integration](acp-go-integration.md)). An agent is offered only when its check binary is on `PATH`; several adapters are launched through `npx`, so having `npx` installed is enough for them to appear.

| Agent | Check binary | Launched as |
|-------|--------------|-------------|
| GitHub Copilot (`copilot`) | `copilot` | `copilot --acp --stdio` |
| Claude (`claude`) | `npx` | `npx -y @agentclientprotocol/claude-agent-acp` |
| Cursor (`cursor`) | `agent` / `cursor-agent` | `agent acp` |
| Codex (`codex`) | `npx` | `npx -y @agentclientprotocol/codex-acp` |
| Gemini (`gemini`) | `gemini` | `gemini --acp` |
| Kimi (`kimi`) | `kimi` | `kimi acp` |
| Qwen (`qwen`) | `qwen` | `qwen --acp` |
| Droid (`droid`, aliases `factory-droid` / `factorydroid`) | `droid` | `droid exec --input-format stream-jsonrpc --output-format stream-jsonrpc` |
| OpenCode (`opencode`) | `npx` / `opencode` | `npx -y opencode-ai acp` |
| KiloCode (`kilocode`) | `npx` | `npx -y @kilocode/cli@rc acp` |
| Trae (`trae`) | `traecli` | `traecli acp serve` |
| Kiro (`kiro`) | `kiro-cli` / `kiro-cli-chat` | `kiro-cli acp` |
| Qoder (`qoder`) | `qodercli` | `qodercli --acp` |
| Pi (`pi`) | `npx` | `npx pi-acp` |
| Fast Agent (`fast-agent`) | `uvx` | `uvx fast-agent-mcp acp` |
| ggcode (`ggcode`) | `ggcode` | `ggcode acp` |

## Usage

### Natural Language

Simply mention the agent by name:

```
> ask claude to review the security of src/auth/
> let cursor refactor the database layer
> use codex to write tests for internal/handler/
```

### Direct Tool Call

The `delegate` tool accepts:
- **agent** (required) - the agent name (e.g., `copilot`, `claude`)
- **prompt** (required) - the task description with all necessary context; the agent may not accept follow-up instructions reliably
- **description** - optional short label for the live delegate panel

## Async Delegation

Some agents run asynchronously as sub-agents. When this happens, ggcode returns immediately and you can track progress:

- Use `list_agents` to see running delegations
- Use `wait_agent` to wait for a specific delegation to complete
- Snapshots distinguish stuck from progressing: an agent mid-tool shows `Executing <tool> for <age>`, an otherwise quiet one shows `Last activity <age> ago` (`wait_agent` progress summaries likewise carry `(running)` / `(idle <age>)`)
- Results are displayed inline when ready
- When a sub-agent finishes while the main agent is still working, a completion notice carrying the run's **full result** (or full error text) is pushed into the main agent's context at its next turn boundary, so it never has to poll blindly or spend a `wait_agent` turn to read what the child said — multiple simultaneous completions arrive as one merged notice

Reliability guarantees for async delegation:

- **Manager timeout**: the delegated run is bounded by the sub-agent manager timeout (`subagents.timeout`, 180 min by default), so an external agent that never answers cannot hang the delegation indefinitely.
- **Activity refresh**: streamed text refreshes the run's activity timestamp (throttled to 1s), so a chatty external agent is not reaped by the 5-minute inactivity watchdog.
- **Partial output on failure**: text received before a failure is kept as the run result (retrieve it with `task_output`) and a bounded excerpt is included in the error instead of being silently discarded.
- **Rejected starts are errors**: if the sub-agent manager refuses the run (concurrent limit, lifetime budget, shutdown), `delegate` returns an error with the manager's reason instead of claiming a delegation was started.

## Isolated Worktree Delivery

When the underlying agent run uses `isolation: "worktree"` (ggcode sub-agents; the isolation mode is reported with the spawn), delivery works as follows:

- The worktree is based on the parent's current `HEAD` (falling back to `origin/main` → `main` → `master` when `HEAD` is unborn), so local parent commits are visible to the worker.
- When the run ends (success, failure, or cancellation) ggcode auto-commits any dirty worktree on the agent branch (`subagent <id>: <task summary>`, no empty commits, nothing pushed). A failed auto-commit never fails the run; `wait_agent`/`list_agents` show the dirty state and the delivery note.
- Use `merge_worktree` to deliver the branch back into the parent tree. Stale, clean, already-merged agent worktrees can be cleaned with `worktree_gc` (dry run by default; `dry_run=false` removes the worktree and, unless `include_branches=false`, its merged branch).

See [Multi-Agent Modes](multi-agent-modes.md#workspace-and-worktree-isolation) for the full delivery and garbage-collection rules.

## Delegation vs A2A

| Feature | `delegate` | `a2a_remote` |
|---------|-----------|-------------|
| Protocol | ACP (Agent Client Protocol) | A2A (Agent-to-Agent) |
| Target | Local AI agents (Copilot, Claude, etc.) | Remote ggcode instances |
| Discovery | Registry of `ggcode-acp-go`, checked against `$PATH` | mDNS + roster |
| Use case | Second opinion, agent-specific capabilities | Cross-project collaboration |

See [A2A Protocol](a2a.md) for delegating to remote ggcode instances.

## Requirements

- The agent must be installed and accessible via `$PATH` (for the `npx`-launched adapters, `npx` must be present)
- Each agent uses its own API key - configure them per the agent's documentation
- Agents must support ACP (Agent Client Protocol) mode

## Reading Results

There is no automatic cross-teammate aggregation API. A delegation is read back through the same sub-agent surfaces whether it ran inline or async:

- `list_agents` — every run with its status and a live snapshot (`Executing <tool> for <age>` while a tool runs, `Last activity <age> ago` when quiet).
- `wait_agent` — waits up to `wait_seconds` (default 30, max 1800) for one run to finish, then returns its snapshot; progress summaries carry `(running)` / `(idle <age>)` so a stuck run is distinguishable from a working one.
- `task_output` — returns the accumulated output of a run, including the partial text kept when the run fails or is cancelled; a run that produced no text reports `[failed] <error>`.

The manager timeout can end a run; text streamed before that point is never discarded. The inactivity watchdog never stops a started run — a model thinking silently, a rate-limit backoff or a long tool call are all normal work — it only fails a `pending` entry whose `Run` was never invoked (a spawn queued behind `max_concurrent` keeps waiting), and such a stop is reported as "stopped by the inactivity watchdog", not as a cancel. For team work, each delivery is read with `teammate_results`, and the task board's review gate (`team_review_digest` / `team_review_decide`) is what accepts it — nothing merges teammate outputs automatically.

