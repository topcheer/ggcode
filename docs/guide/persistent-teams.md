# Persistent Teams

Team state survives process and host restarts. A team created in one ggcode session can be restored in a later one with its task board, membership and each teammate's conversation memory intact.

## Session namespace

The confirmed session id is the namespace. Teams live at `~/.ggcode/swarm/teams/<sessionID>/<teamID>/` - the directory layout is the ownership; there is no separate ownership record, lease or adoption path.

- **Binding**: a resumed session passes its id to the swarm manager at construction; a fresh session binds once via `ConfirmSession` (wired from the session-created callback). Re-confirming with a *different* id panics - a session has exactly one namespace.
- **Own session resuming** (same session id, new process): teams are rebuilt automatically at startup (`AutoRestoreSessionTeams`); no manual `team_restore` is needed.
- **A different session** in the same workspace: the team is outside its namespace, invisible and unrestorable. Cross-session isolation is structural (a different directory), not a policy check.
- **Before the session is confirmed** (a fresh instance that has not sent its first message) the namespace is empty: every team tool answers `session not confirmed yet: team tools unlock after the first message`, nothing is listed, restored or deleted, and the shared root `~/.ggcode/swarm/teams/` (which holds every session's namespace) is never scanned.
- **Team IDs are single-use and exist only after `team_create` returns** (`team-<6 hex>`). `teammate_spawn` needs the ID from a completed `team_create` (or `team_list`) in an earlier turn; the ID of a `team_delete`d team is invalid forever and a fresh create never reuses it. Naming an unknown or stale ID returns an actionable error from every team-scoped tool (`teammate_*`, `swarm_task_*`, `team_delete`): when that team was deleted in this session, the live teams to use instead, or - with no live team - the create-then-spawn ordering.

The pre-namespace single-level layout (`~/.ggcode/swarm/teams/<teamID>/` with an `owner.json` lease) is no longer read; such directories are inert and can be archived.

## What persists

| Layer | Location | Notes |
|---|---|---|
| Task board | `~/.ggcode/swarm/teams/<sessionID>/<teamID>/board.json` | file-locked JSON |
| Team manifest | `~/.ggcode/swarm/teams/<sessionID>/<teamID>/manifest.json` | identity + members + last-result digest |
| Teammate journals | `~/.ggcode/sessions/<ts>-<rand>-tm-<teamID>-<name>.jsonl` | real session files, one per teammate |

## Discovering teams

The system prompt's `## Persistent Teams` section lists the persisted teams known at prompt build time (name, team id, member count, last active) - a snapshot, so a team created or restored mid-session is not in it. For the live picture call `team_list`:

```
team_list {"description": "list teams"}
```

It prints every team visible to this session: live teams with each member's status and current task, and persisted-but-not-restored teams with their manifest roster (name, id, role, last active) plus the exact `team_restore` call to revive each one. `teammate_list` only addresses a team that is already live.

## Restoring a team

Use `team_restore` (by team name or team ID):

```
team_restore {"name": "build-squad", "description": "resume yesterday's squad"}
```

Restore scans this session's namespace only:

1. loads the manifest and re-creates the team (members keep their original teammate IDs, so board task ownership is continuous),
2. replays each member's journal through the session loader (the code path `--resume` uses; over-threshold journals compact with the existing thresholds),
3. restarts the idle loops; board tasks that were `in_progress` roll back to `pending` as usual.

Every board change persists to `board.json` immediately (synchronous flush on each mutation, including a teammate's own claim / complete / rollback), so a task a teammate finished before the restart comes back with the status it was persisted at - `pending_review` for a delivery the leader has not reviewed yet, `approved` once accepted - and is never re-claimed. Review-gate state is durable too: dependents of a task that is not yet approved stay blocked. Only `in_progress` work rolls back.

Liveness does not wait for a restart: a `teammate_shutdown` or teammate panic reassigns the `pending` / `in_progress` / rework tasks that teammate still owns back to unowned `pending` (metadata `reassigned_from` / `reassigned_at` / `reassign_reason`), leaving `pending_review` for the leader. A 1-minute watchdog additionally reclaims `in_progress` tasks whose owner stopped working or has not updated the task for 30 minutes. See [multi-agent-modes.md](multi-agent-modes.md) for the full semantics.

A member whose journal file is missing comes back with fresh memory (plus a WARN). A journal without a clean shutdown footer (process crash, `kill -9`) WARNs as crashed and is replayed best-effort.

## Concurrency

Team IDs are random, so two ggcode instances cannot collide on a team directory. The per-team `board.lock` (advisory flock taken while persisting board state) serializes two processes of the same session writing one board. Between sessions there is nothing to guard - they see different directories.

## Teammate journals and session lists

Teammate journals are ordinary session files with the `-tm-` infix in their IDs. They are machine-owned restore artifacts: session listers (`/session`, workspace lists, latest-resume selection) filter them out, so they never appear as user sessions.

## Lifecycle

- Journals are written through on every turn (the same persist path as the main conversation loop).
- Graceful shutdown (`teammate_shutdown`, `team_delete`, process exit) flushes a `clean` footer; a panic flushes `crashed`.
- `team_delete` removes the whole team directory (board, manifest) - a deleted team is not restorable.

## Completion notifications

A teammate's task result lands on the board / `teammate_results`, and the one-line `[done <name>] task <id>: <first line>` note goes to the team leader's inbox when `team.LeaderID` is a teammate in that team. When the leader is the session agent, the manager hands the note to the host's done-summary sink, which the TUI wires to the session-scoped leader inbox, so the lead turn picks it up at the next turn start. A note is delivered exactly once.

Every teammate prompt includes its `team_id`, so a restored or freshly spawned teammate can address the board and its peers without probing.
