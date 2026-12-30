# Run journal: crash detection and continuation notices

`internal/agent/run_journal.go`; writers in `agent.go` (`RunStreamWithContent`); readers `internal/agentruntime/sessions.go`, surfaced by `cmd/ggcode/tui2_open.go` / `tui2_session_continuity.go` when a session is opened. Best effort: a missing or corrupt journal never breaks a run.

## Journal file

One JSON file per session, `<journalDir>/<sessionID>_run_journal.json`, `journalDir` = `os.UserConfigDir()/ggcode/journals` (fallback `~/.ggcode/journals`), written atomically. Fields: `session_id`, `state` (`running` | `completed`), `start_time`, `end_time`, `pid`, `user_prompt`, `iterations`, `files_edited`, `success`, optional `interrupted` snapshot (`timestamp`, `last_tool`, `iterations`, `files_touched`, `user_prompt`).

## Lifecycle

| Hook | Call |
|---|---|
| run starts / ends | `MarkRunning(sessionID, prompt, os.Getpid())` / `MarkCompleted(sessionID, success, iterations, filesEdited)` (`success=false` on the early-error path) |
| run cancelled by the user | `MarkInterrupted(sessionID, InterruptSnapshot{Timestamp, LastTool, Iterations, FilesTouched})` after `MarkCompleted(success=false)` |
| session opened | `CheckCrashedRun(sessionID)` + `CheckContinuation(sessionID)` |
| ggcode startup | `CleanupOldJournals(24h)` (`cmd/ggcode/root.go`) |

## Crash detection (`CheckCrashedRun`)

- `state: completed` -> not a crash; deleted once `end_time` is older than 24 h.
- `state: running`, PID alive, journal younger than `crashLivePIDTrustWindow` (4 h) -> still running, nothing reported; a live PID older than that is treated as PID reuse and reported.
- Otherwise a crash: the file is removed and `CrashRecoveryInfo{SessionID, StartTime, UserPrompt, PID, AgeHours}` is returned. A corrupt journal is reported with `UserPrompt = "<journal corrupted: <file>>"` and left in place.

`FormatCrashRecoveryMessage`: `[Crash Recovery] Your previous session did not exit cleanly (aborted, crashed, or the terminal closed are all possible) approximately <duration> ago. The last task was: "<prompt>". Review any uncommitted file changes with git status or git diff before continuing, as some edits from the interrupted run may be incomplete.`

## Continuation notice (`CheckContinuation`)

An `interrupted` snapshot is consumed on read; when the run did not succeed and the interruption is younger than `continuationFreshWindow` (2 h), the session opens with `Continuation point: the previous run in this session was interrupted mid-flight after N iteration(s); last tool in flight: <tool>; N file(s) already touched. Tool results for cancelled calls show as placeholders - re-check the touched files' current state before continuing, then resume the task where it left off rather than restarting from scratch.` plus `Original task: <prompt>` when known.

## Cleanup (`CleanupOldJournals`)

Journals older than the given age (24 h at startup) are deleted, except a corrupt or still `running` one (`journalStateUncertain`), kept until `runningJournalHardDelete` (7 days). Tests: `internal/agent/run_journal_test.go`.
