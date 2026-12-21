# Persistent Teams

Team state survives process and host restarts. A team created in one ggcode
session can be restored in a later one with its task board, membership, and
each teammate's conversation memory intact.

## Session namespace (#5860)

The **confirmed session id is the namespace**. Teams live at
`~/.ggcode/swarm/teams/<sessionID>/<teamID>/` — the directory layout IS the
ownership; there is no separate ownership record, lease, or adoption path.

- **Binding**: a resumed session passes its id to the swarm manager at
  construction; a fresh session binds once via `ConfirmSession` (wired from
  the session-created callback in `cmd/ggcode/root.go`). Re-confirming with
  a *different* id panics — a session has exactly one namespace, forever.
- **Own session resuming** (same session id, new process): teams are rebuilt
  automatically at startup (`AutoRestoreSessionTeams`, a plain listdir of
  the namespace) — no manual `team_restore` needed.
- **A different session** in the same workspace: the team is outside its
  namespace, invisible and unrestorable. Cross-session isolation is
  structural (it's a different directory), not a policy check.
- Creating a team before the session is confirmed fails at the tool layer
  (`team_create` reports the session is not confirmed).
- **Team IDs are single-use and only exist after `team_create` returns.**
  `teammate_spawn` needs the ID from a *completed* `team_create` (or
  `team_list`) in an earlier turn - the two cannot be batched in one model
  message, and the ID of a `team_delete`d team is invalid forever (a fresh
  create never reuses it). Naming an unknown or stale ID returns an
  actionable error instead of a bare "not found": it says when that team was
  deleted in this session (if it was), lists the live teams to use instead
  (`did you mean team-…?` when there is exactly one), or - with no live
  team - spells out the create-then-spawn ordering. The same message comes
  from every team-scoped tool (`teammate_*`, `swarm_task_*`, `team_delete`),
  and `team_delete`'s result states that the ID is now invalid.
- **Before the session is confirmed** (a fresh instance that has not sent its
  first message yet) the namespace is empty and nothing is listed, restored
  or deleted: `AutoRestoreSessionTeams` returns nothing, and `RestoreTeam` /
  `team_restore` / `findTeamManifestByName` fail with "no confirmed session".
  This matters because an empty namespace would otherwise resolve to the
  **shared** root `~/.ggcode/swarm/teams/`, which also holds every other
  session's namespace and the pre-#5863 legacy layout. Field incident
  2026-11-26: a new instance started in a parent directory came up with five
  foreign teams (legacy boards of other workspaces) and re-persisted them
  under its own new session id. Pinned by
  `TestUnconfirmedSessionNeverScansSharedRoot` and
  `TestConfirmedFreshSessionDoesNotAdoptLegacyTeams`.

## What persists

| Layer | Location | Notes |
|---|---|---|
| Task board | `~/.ggcode/swarm/teams/<sessionID>/<teamID>/board.json` | file-locked JSON |
| Team manifest | `~/.ggcode/swarm/teams/<sessionID>/<teamID>/manifest.json` | identity + members + last-result digest |
| Teammate journals | `~/.ggcode/sessions/<ts>-<rand>-tm-<teamID>-<name>.jsonl` | real session files, one per teammate |

The legacy single-level store (`~/.ggcode/swarm/teams/<teamID>/`, plus the
`owner.json` lease and manifest `ownerSessionID` field) was removed in #5863.
Pre-#5863 stores should be archived (e.g. `teams.legacy-<date>`); there is no
in-place migration and current binaries never adopt a `teams/<teamID>/`
directory — only an instance running a pre-#5863 binary can read them, so
they are inert after the upgrade. Archive with:

```bash
dest=~/.ggcode/swarm/teams.legacy-$(date +%Y%m%d); mkdir -p "$dest"
find ~/.ggcode/swarm/teams -mindepth 2 -maxdepth 2 -name manifest.json -print0 |
  while IFS= read -r -d '' mf; do mv "$(dirname "$mf")" "$dest"/; done
```


## Discovering teams

The system prompt's `## Persistent Teams` section lists the persisted teams
known **at prompt build time** (name, team id, member count, last active) -
it is a snapshot, so a team created or restored mid-session is not in it.
For the live picture call `team_list` (leader-only):

```
team_list {"description": "list teams"}
```

It prints every team visible to this session: live teams with each
member's status / current task, and persisted-but-not-restored teams with
their manifest roster (name, id, role, last active) plus the exact
`team_restore` call to revive each one. `teammate_list` only addresses a
team that is already live.

## Restoring a team

Use the `team_restore` tool (by team name or team ID):

```
team_restore {"name": "build-squad", "description": "resume yesterday's squad"}
```

Restore scans **this session's namespace** only:

1. loads the manifest and re-creates the team (members keep their original
   teammate IDs, so board task ownership is continuous),
2. replays each member's journal through the session loader (the same code
   path as `--resume`; over-threshold journals compact with the existing
   thresholds),
3. restarts the idle loops; board tasks that were `in_progress` roll back to
   `pending` as usual.

Every board change persists to `board.json` immediately (synchronous flush
on each mutation, including the teammate's own claim / complete / rollback
transitions), so a task a teammate finished before the restart comes back
with the status it was persisted at — `pending_review` for a delivery the
leader has not reviewed yet, `approved` once accepted — and is never
re-claimed. Review-gate state is durable too: dependents of a task that is
not yet approved stay blocked (`pending_review`, rework, and permanently
failed all keep them parked; legacy `completed` boards keep their accepted
meaning). Only `in_progress` work - by definition unfinished - rolls back.

Liveness does not wait for a restart: a `teammate_shutdown` or teammate
panic reassigns the `pending`/`in_progress`/rework tasks that teammate still
owns back to an unowned `pending` state (metadata `reassigned_from` /
`reassigned_at` / `reassign_reason`), leaving `pending_review` for the leader.
A 1-minute watchdog additionally reclaims `in_progress` tasks whose owner
stopped working or has not updated the task for 30 minutes. See
`multi-agent-modes.md` for the full semantics; both are constants and add no
config.

A member whose journal file is missing comes back with fresh memory (plus a
WARN). A journal without a clean shutdown footer (process crash, kill -9)
WARNs as crashed and is replayed best-effort.

## Same-session double-open guard

Team IDs are random (`team-<6hex>`), so two ggcode instances can never
collide on a team directory. The remaining concurrency guard is the
per-team `board.lock` (advisory flock taken while persisting board state),
which serializes two processes of the **same** session writing one board.
Between sessions there is nothing to guard — they see different
directories.

## Teammate journals and session lists

Teammate journals are ordinary session files with the `-tm-` infix in their
IDs. They are machine-owned restore artifacts: session listers
(`/session`, workspace lists, latest-resume selection) filter them out, so
they never appear as user sessions.

## Lifecycle

- Journals are written through on every turn (the same persist path as the
  main conversation loop).
- Graceful shutdown (`teammate_shutdown`, `team_delete`, or process exit)
  flushes a `clean` footer; a panic flushes `crashed`.
- `team_delete` removes the whole team directory (board, manifest) —
  a deleted team is not restorable.

## Completion notifications

A teammate's task result still lands on the board / `teammate_results`, and
the one-line `[done <name>] task <id>: <first line>` note goes to the team
leader's inbox when `team.LeaderID` is a teammate in that team. In the
default team the leader is the session agent, not a teammate: the manager
then hands the note to the host's done-summary sink, which TUI2 wires to the
session-scoped leader inbox, so the lead turn picks it up (automatically at
the next turn start). A note is delivered exactly once — the fallback is
used only when the teammate path cannot deliver.

Every teammate prompt includes its `team_id`, so a restored or freshly
spawned teammate can address the board and its peers without probing.
