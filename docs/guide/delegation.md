# Delegation

ggcode can delegate tasks to other AI coding agents running on your system. Each agent runs autonomously with its own API key and billing — no extra configuration needed.

## How It Works

When ggcode detects supported AI agents installed on your system (via `$PATH`), a `delegate` tool becomes available. You can ask ggcode to delegate a task in natural language:

```
> let copilot analyze the authentication flow in this codebase
```

ggcode will invoke the specified agent, which runs in the current working directory with full access to your project.

## Supported Agents

ggcode auto-detects the following agents. Only agents found on your system appear in the `delegate` tool.

| Agent | Binary | Use Case |
|-------|--------|----------|
| **GitHub Copilot** | `copilot` | GitHub workflows, code explanation, refactoring |
| **Claude** (Anthropic) | `claude` | Deep reasoning, complex code generation |
| **Cursor** | `cursor` | Code-aware editing and refactoring |
| **Codex** (OpenAI) | `codex` | Code generation and debugging |
| **Gemini** (Google) | `gemini` | Multimodal analysis, code review |
| **Kimi** (Moonshot) | `kimi` | Long-context code understanding |
| **Qwen** (Alibaba) | `qwen` | Multi-language code generation |
| **Droid** (Factory) | `droid` | Autonomous multi-file refactoring |
| **OpenCode** | `opencode` | Lightweight multi-provider agent |
| **KiloCode** | `kilocode` | Code generation and transformation |
| **Trae** (ByteDance) | `trae` | Real-time coding assistance |
| **Kiro** (AWS) | `kiro` | IDE-integrated development |
| **Qoder** | `qoder` | Code generation and review |
| **Pi** (PolyMind) | `pi` | Specialized analysis |
| **Fast Agent** | `fast-agent` | MCP-native agent framework |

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
- **agent** — the agent name (e.g., `copilot`, `claude`)
- **prompt** — the task description with all necessary context
- **description** — optional short label for the live delegate panel

## Async Delegation

Some agents run asynchronously as sub-agents. When this happens, ggcode returns immediately and you can track progress:

- Use `list_agents` to see running delegations
- Use `wait_agent` to wait for a specific delegation to complete
- Snapshots distinguish stuck from progressing: an agent mid-tool shows `Executing <tool> for <age>`, an otherwise quiet one shows `Last activity <age> ago` (`wait_agent` progress summaries likewise carry `(running)` / `(idle <age>)`)
- Results are displayed inline when ready
- When a sub-agent finishes while the main agent is still working, a short completion notice (with a result summary) is pushed into the main agent's context at its next turn boundary, so it never has to poll blindly — multiple simultaneous completions arrive as one merged notice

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

See [Multi-Agent Modes](multi-agent-modes.md#filesystem-isolation-isolation-worktree) for the full delivery and garbage-collection rules.

## Delegation vs A2A

| Feature | `delegate` | `a2a_remote` |
|---------|-----------|-------------|
| Protocol | ACP (Agent Client Protocol) | A2A (Agent-to-Agent) |
| Target | Local AI agents (Copilot, Claude, etc.) | Remote ggcode instances |
| Discovery | Auto-detect from `$PATH` | mDNS + registry |
| Use case | Second opinion, agent-specific capabilities | Cross-project collaboration |

See [A2A Protocol](a2a.md) for delegating to remote ggcode instances.

## Requirements

- The agent must be installed and accessible via `$PATH`
- Each agent uses its own API key — configure them per the agent's documentation
- Agents must support ACP (Agent Client Protocol) mode

## 团队结果聚合（AggregateResults）

`swarm.AggregateResults` 将 N 个 teammate 的任务产出折叠为一份确定性聚合报告（MoA 式聚合的确定性层，P0 不含 LLM 裁决）：

1. **冲突检测**：同一文件路径被多个产出引用 → `Conflicts[]`（含各方名单）
2. **融合**：带标签拼接 + 冲突节显式标注
3. **可追溯报告**：文件并集/`NeedsAdjudication` 标志

约束：**绝不静默合并冲突编辑**——冲突只标记交由上层裁决；纯 inform-only。

## 能力协商（Capability Negotiation）

`swarm.NegotiateCapability(teamID, tmID, requiredTools)` 在**派单前**回答：该 teammate 的工具白名单是否覆盖任务所需。

- `Teammate.AllowedTools`（排序记录，nil/空=继承全量工具面）；`TeammateSnapshot`/`TeammateStatusInfo` 同步暴露
- 返回**排序缺集** `missing`（nil=覆盖 OK）；未知 teammate/team 报错
- **inform-only**：不强制拦截——调用方按缺集决定放行/告警/改派
