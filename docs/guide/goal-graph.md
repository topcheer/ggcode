# Goal Graph

`goal_graph` keeps a persistent, project-scoped `goal -> milestone -> task` tree in `.ggcode/goal-graph.json` for long-horizon work. Unlike the session-scoped task board and todo list (the TUI saves the board with its session and restores it on resume), the goal graph is the durable layer a new session discovers with `action=resume`.

## Actions

| Action | Description |
|---|---|
| `add` | Add a node (`level`: goal / milestone / task; `parent` for nesting - strict one-rank hierarchy) |
| `update` | Partial update: `status` (pending / in_progress / done / dropped), `title`, `next_step`; reports descendant rollup |
| `tree` | The full hierarchy with status markers and progress percentages |
| `resume` | Open leaf nodes with their `next_step` - the break-point continuation entry |
| `stats` | Counts by level and status, per-goal rollup, stall flags |
| `delete` | Delete a node and its subtree |

## Finish gate

Before the agent declares a run complete, a fire-once **goal finish gate** checks the tree: `in_progress` leaves updated within the last 7 days block the completion claim with an advisory listing up to three of them (title + `next_step`). Closing them, or updating them to `done` / `dropped`, releases the gate; `pending` backlog never triggers it, and older leaves are left to stall detection.

## Limits

300 nodes per project; titles up to 200 characters, `next_step` up to 500; `resume` lists at most 30 open leaves; `stats` flags `in_progress` nodes untouched for more than 7 days as stalled.

## Typical flow

1. Start of a multi-day project: `add level=goal`, decompose into milestones and tasks with a `next_step` each.
2. As work progresses: `update status=done` (parents report rollup progress).
3. New session: `action=resume` to continue where the last session stopped.
