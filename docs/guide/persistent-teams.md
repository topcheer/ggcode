# Persistent Teams

Team state survives process and host restarts: a team created in one session can be restored in a later one with its task board, membership and each teammate's conversation memory intact.

## Session namespace

The confirmed session id is the namespace. Teams live at `~/.ggcode/swarm/teams/<sessionID>/<teamID>/` - the directory layout is the ownership; there is no ownership record, lease or adoption path.

- **Binding**: a resumed session passes its id to the swarm manager at construction, a fresh session binds once via `ConfirmSession`; re-confirming with a different id panics.
- **Same session, new process**: teams are rebuilt automatically at startup (`AutoRestoreSessionTeams`); no `team_restore` needed.
- **Another session** in the same workspace: the team is outside its namespace, invisible and unrestorable.
- **Before the first message** the namespace is empty: every team tool answers `session not confirmed yet: team tools unlock after the first message`, and the shared root `~/.ggcode/swarm/teams/` is never scanned.
- **Team IDs** (`team-<6 hex>`) exist only after `team_create` returns and are single-use: `teammate_spawn` needs the ID of a completed `team_create` (or `team_list`) from an earlier turn, and the ID of a `team_delete`d team stays invalid. An unknown or stale ID gets an actionable error from every team-scoped tool (`teammate_*`, `swarm_task_*`, `team_delete`): when it was deleted, the live teams to use, or the create-then-spawn ordering.

The single-level layout `~/.ggcode/swarm/teams/<teamID>/` with an `owner.json` lease is not read; such directories are inert.

## What persists

| Layer | Location | Notes |
|---|---|---|
| Task board | `~/.ggcode/swarm/teams/<sessionID>/<teamID>/board.json` | file-locked JSON, flushed synchronously on every mutation |
| Team manifest | `~/.ggcode/swarm/teams/<sessionID>/<teamID>/manifest.json` | identity, members, last-result digest |
| Teammate journals | `~/.ggcode/sessions/<ts>-<rand>-tm-<teamID>-<name>.jsonl` | real session files, one per teammate |

Teammate journals are machine-owned restore artifacts: session listers (`/session`, workspace lists, latest-resume selection) filter the `-tm-` infix out, so they never appear as user sessions. Journals are written through on every turn; a graceful shutdown (`teammate_shutdown`, `team_delete`, process exit) flushes a `clean` footer, a panic `crashed`.

## Discovering and restoring

The system prompt's `## Persistent Teams` section is a snapshot taken at prompt build time. `team_list` gives the live picture: live teams with each member's status and current task, plus persisted-but-not-restored teams with their manifest roster and the `team_restore` call to revive each (`teammate_list` only addresses a live team).

```
team_list {"description": "list teams"}
team_restore {"name": "build-squad", "description": "resume yesterday's squad"}
```

`team_restore` (by name or ID) scans this session's namespace only: it loads the manifest and re-creates the team with the original teammate IDs (board ownership stays continuous), replays each member's journal through the session loader (the `--resume` path; over-threshold journals compact), and restarts the idle loops. A member whose journal is missing comes back with fresh memory (WARN); a journal without a clean footer is replayed best-effort (WARN). Board tasks that were `in_progress` roll back to `pending`; everything else keeps its persisted status - a delivery the leader had not reviewed is still `pending_review`, accepted work stays `approved`, dependents of an unapproved task stay blocked - and is never re-claimed. Liveness (shutdown reassignment, the 30-minute stale watchdog) is described in [multi-agent-modes.md](multi-agent-modes.md#liveness).

## Concurrency and deletion

Team IDs are random, so two instances cannot collide on a directory; the per-team `board.lock` (advisory flock) serializes two processes of the same session writing one board. `team_delete` removes the team directory (board, manifest) - a deleted team is not restorable.

## Completion notifications

A teammate's result lands on the board and in `teammate_results`; the `[done <name>] task <id>: <first line>` note goes to the team leader's inbox when the leader is a teammate, otherwise to the session leader inbox through the host sink - exactly once. Every teammate prompt carries its `team_id`, so a restored teammate can address the board and its peers directly.
