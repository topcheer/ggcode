# Run journal: crash detection and continuation notices

Code: `internal/agent/run_journal.go`; writers in `internal/agent/agent.go`
(`RunStreamWithContent`); readers `internal/agentruntime/sessions.go`, surfaced by
`cmd/ggcode/tui2_open.go` / `tui2_session_continuity.go` when a session is opened.

## Journal file

One JSON file per session, `<journalDir>/<sessionID>_run_journal.json`, where `journalDir` is
`os.UserConfigDir()/ggcode/journals` (fallback `~/.ggcode/journals`). Writes are atomic
(temp file + rename). Fields: `session_id`, `state` (`running` | `completed`), `start_time`,
`end_time`, `pid`, `user_prompt`, `iterations`, `files_edited`, `success`, optional
`interrupted` snapshot (`timestamp`, `last_tool`, `iterations`, `files_touched`,
`user_prompt`). Everything is best effort: a missing or corrupt journal never breaks a run.

## Lifecycle

| Hook | Call |
|---|---|
| run starts (`agent.go`) | `MarkRunning(sessionID, prompt, os.Getpid())` |
| run ends | `MarkCompleted(sessionID, success, iterations, filesEdited)` (also with `success=false` on the early-error path) |
| run cancelled by the user | after `MarkCompleted(success=false)`, `MarkInterrupted(sessionID, InterruptSnapshot{Timestamp, LastTool, Iterations, FilesTouched})` records where it stopped |
| session opened | `CheckCrashedRun(sessionID)` and `CheckContinuation(sessionID)` (`agentruntime/sessions.go`) |
| ggcode startup | `CleanupOldJournals(24h)` (`cmd/ggcode/root.go`) |

## Crash detection (`CheckCrashedRun`)

- `state: completed` -> not a crash; the file is deleted once `end_time` is older than 24 h.
- `state: running` and the PID is alive and the journal is younger than
  `crashLivePIDTrustWindow` (4 h) -> the run is still going, nothing reported. A live PID
  older than that is treated as PID reuse and still reported.
- Otherwise it is a crash: the file is removed and `CrashRecoveryInfo{SessionID, StartTime,
  UserPrompt, PID, AgeHours}` is returned. A corrupt journal is reported as a crash suspect
  with `UserPrompt = "<journal corrupted: <file>>"` and left in place.

`FormatCrashRecoveryMessage` renders:

```
[Crash Recovery] Your previous session did not exit cleanly (aborted, crashed, or the terminal closed are all possible) approximately <duration> ago. The last task was: "<prompt>". Review any uncommitted file changes with git status or git diff before continuing, as some edits from the interrupted run may be incomplete.
```

## Continuation notice (`CheckContinuation`)

If the journal carries an `interrupted` snapshot, the snapshot is consumed (cleared) and, when
the run did not succeed (`success` false) and the interruption is younger than
`continuationFreshWindow` (2 h), the session opens with `Continuation point: the previous run in this session was interrupted
mid-flight after N iteration(s); last tool in flight: <tool>; N file(s) already touched. Tool
results for cancelled calls show as placeholders - re-check the touched files' current state
before continuing, then resume the task where it left off rather than restarting from scratch.`
plus `Original task: <prompt>` when known.

## Cleanup (`CleanupOldJournals`)

Journals whose mtime is older than the given age (24 h at startup) are deleted, except a
journal that is corrupt or still `running` (`journalStateUncertain`), which is kept until
`runningJournalHardDelete` (7 days).

Tests: `internal/agent/run_journal_test.go`.
