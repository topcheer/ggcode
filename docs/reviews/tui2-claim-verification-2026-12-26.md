# tui2 external-review claim verification (functional P1s 8, 9, 12, 13, 18)

Date: 2026-12-26. Base: `main@e3674fdb9`. Method: read both sides of every claim
(cited lines plus callers and guards that decide reachability), trace control
flow, then apply the minimal fix and pin it with a test that is proven to fail
against the old code. Every pin below was run twice: green with the fix, red
with the fix temporarily reverted (then restored, checksum-verified).

| # | Claim | Verdict | Fix | Pin tests |
|---|-------|---------|-----|-----------|
| 8 | `/init` has no running guard, starts a second concurrent turn | CONFIRMED | `internal/tui2/slash.go` `handleInitSlash` guard | `TestInitSlashRefusedWhileRunning` |
| 9 | `/branch-switch` bypasses the running guard | CONFIRMED (direct/panel path only; in-list path was guarded) | `internal/tui2/branches.go` guards in both switch functions | `TestBranchSwitchRefusedWhileRunning` |
| 12 | Display image decoding bypasses the 50M-pixel budget | CONFIRMED | `internal/image.DecodeVerified`; three `image_display.go` sites | `TestDisplayImageDecodeRejectsOverBudgetImages`, `TestDecodeVerifiedEnforcesPixelBudget`, `TestDecodeVerifiedRejectsUndecodableData` |
| 13 | Palette "Quit" bypasses CancelRun | CONFIRMED | `internal/tui2/dialogs.go` `run: s.Quit` | `TestPaletteQuitCancelsRun` |
| 18 | Hidden prompts kept after cancel run in a different session | CONFIRMED | `queuedPrompt.session` + stale filter in `startNextQueued` | `TestHiddenQueueDoesNotCrossSessions`, `TestHiddenQueueFiresInItsOwnSession` |

Pin tests live in `internal/tui2/review_guards_test.go`,
`internal/tui2/image_budget_display_test.go` and
`internal/image/decode_verified_test.go`.

Shared root cause for 8 and 9: `Shell.Submit` dispatches slash commands
(`shell.go` `if strings.HasPrefix(text, "/")` ... `handleSlashCommand`) before
its `if s.running` queue path, so a slash handler that starts a turn or
switches sessions must carry its own running guard. `/retry`, `/edit`,
`/regen`, `/branch`, `/rewind` and `SubmitCronJob` all did; `/init` and
`/branch-switch` did not.

## 8. `/init` has no running guard — CONFIRMED

**Evidence.** `slash.go` `case "/init": s.handleInitSlash()` has no guard and
ends in `s.startTurn(prompt, nil)`. `startTurnAs` (`shell.go`) does
`s.nextTurn++`, `s.activeTurn.Store(turn)`, then `ctx, cancel :=
context.WithCancel(...)`, `s.cancel = cancel` - the previous cancel func is
overwritten and never called, `s.turnDone` is overwritten too. The old turn's
`finishTurn` hits `if int64(turn) != s.activeTurn.Load() { delete(s.cronTurns,
turn); return }`: no Cancelled/Error row, no turn summary, no
`OnTurnFinished`/`OnTurnComplete`, no cron result; its stream events are dropped
by the same turn guard. Nothing serializes the backend (`AgentBackend.RunTurn`
and `agent.RunStreamWithContent` have no run mutex); the second turn overwrites
the interruption handler and the first turn's `defer SetInterruptionHandler(nil)`
clears it. Both turns call `b.saveSession`.

**Over-interpretation.** None material; the superseded turn keeps executing
tools and persisting while the new one runs, which is worse than the UI
symptom.

**Fix applied.** `internal/tui2/slash.go` top of `handleInitSlash`: refuse with
the same toasts `/branch` uses (`Run in progress · esc to cancel`, `Compacting
context · please wait`) when `s.running` or `s.compacting`.

**Pin.** `TestInitSlashRefusedWhileRunning`: while a turn runs, `/init` must
not call `OnInitProject`, must not move `activeTurn`, must not queue, must not
echo `/init`; after the cancel nothing else starts; idle `/init` still starts
its turn. Red without the guard (times out waiting for the refusal toast).

## 9. `/branch-switch` bypasses the running guard — CONFIRMED

**Evidence.** `switchBranchByID`: the in-list path calls `SelectSession` ->
`selectSession`, which guards `compacting` and `running` (toast, `return
false`). The not-in-list path calls `s.opts.OnSessionSelect(id)` directly,
skipping all of that plus draft flush/restore and `activeSess` rollback. The
direct path is a production path: the sidebar comes from
`loadSessionSummaries` capped at `maxSidebarSessions = 50`
(`cmd/ggcode/tui2_open.go`) while `openTUIBranchList` walks parent/sibling/
child pointers in the store. `OnSessionSelect` -> `activateTUISession` runs
`subMgr.SetSession` (cancels the old session's sub-agent runs),
`backend.DetachSession()`, `ag.Clear()`, `RestoreSessionIntoAgent`,
`backend.AttachSession(store, ses)` - persistence rebinds to the new session
while the backend goroutine is still appending. `sh.SetMessages` is then a
no-op (`if s.running { return }`) but `SetSessions` switches `activeSess`.
`switchBranchFromPanel` (the `/branches` panel) has the identical direct path,
and `OpenBranches` has no running guard.

**Over-interpretation.** "Both paths" would be wrong: the in-list path was
already guarded. `DetachSession` only flips persist flags; the damage is
`ag.Clear()` + reattach mid-write, as claimed.

**Fix applied.** `internal/tui2/branches.go`: the same running/compacting
guard at the top of `switchBranchByID` (after the usage and "already here"
checks) and of `switchBranchFromPanel` (before the panel closes, so a refused
selection leaves the panel open).

**Pin.** `TestBranchSwitchRefusedWhileRunning`: during a run, `/branch-switch
<unlisted>`, `/branch-switch <listed>` and a panel selection must leave
`OnSessionSelect` uncalled, `activeSess` unchanged and the running turn
undisturbed; the panel stays open; idle `/branch-switch <unlisted>` switches.
Red without the guards.

## 12. Image decoding bypasses the 50M-pixel budget — CONFIRMED

**Evidence.** `ggimage.Decode` (`internal/image/image.go`) applies the byte
cap, `image.DecodeConfig`, `checkPixelBudget` (`MaxPixels = 50_000_000`) and
only then `image.Decode`; its own comment describes the 65535x65535 -> 17 GB
bomb. Attach paths use it (remote blocks via `ggimage.Decode`, files via
`ggimage.ReadFile`). The display path called stdlib `image.Decode` directly in
three places: `decodeImageRef` (transcript thumbnails and preview, reached from
`imageForRefKey`), `encodeNativeImage` (native-protocol re-encode of non-PNG
data), `transformPreviewRef` (preview zoom/rotate). The realistic input is a
path merely mentioned in assistant text or tool `Args+Result`:
`detectImagesInEntry` -> `resolveImagePath` checks regular file, `size <=
ggimage.MaxSize` (20 MB) and magic bytes only. Stdlib allocates the full
bitmap from IHDR (`$GOROOT/src/image/png/reader.go` `image.NewNRGBA(...)`), so
65535x65535 asks for ~17.2 GB before a pixel is read. No pixel guard existed
anywhere in tui2.

**Over-interpretation.** "OOM-kills" is platform dependent (Linux overcommit
heuristic makes `make` fatal; macOS may satisfy it lazily). Pasted images were
never exposed (vetted at attach); transcript-detected paths and preview
transforms were.

**Fix applied.** `internal/image/image.go`: `DecodeVerified(data)` (byte cap
-> `DecodeConfig` -> `checkPixelBudget` -> `image.Decode`); the budget is now
an atomic package value (`DecodePixelBudget()`, `SetDecodePixelBudget(n)`
returning a restore func) so tests lower it instead of decoding a real bomb.
`internal/tui2/image_display.go`: the three sites call
`ggimage.DecodeVerified`. `image.DecodeConfig` (header only) is untouched.

**Pin.** `TestDisplayImageDecodeRejectsOverBudgetImages` lowers the budget to
100 pixels and feeds ordinary 20x20 PNG/JPEG images: `decodeImageRef`,
`encodeNativeImage` (JPEG, since PNG passes through undecoded) and
`transformPreviewRef` must refuse with "pixel limit"; in budget they decode as
before. `TestDecodeVerifiedEnforcesPixelBudget` checks the same for
`DecodeVerified` and `Decode`, and that restore returns the budget to
`MaxPixels`; `TestDecodeVerifiedRejectsUndecodableData` covers garbage and the
byte cap. The display pin is red with the stdlib calls restored.

## 13. Palette "Quit" bypasses CancelRun — CONFIRMED

**Evidence.** `dialogs.go` bound `app.quit` to `s.app.Quit`; `runPalette` calls
`run` verbatim; `OpenPalette` and the `ctrl+p` binding have no running guard.
Every other exit goes through `Shell.Quit` (`ctrl+q`, `/quit`, `/exit`, SIGHUP
`RequestQuit`): `if s.running { s.CancelRun() }` then `app.Quit()`.
`CancelRun` sets `cancelRequested`, silences the idle/leader wakes,
`cancelQueued()`, `s.cancel()`, `cancelSubagents()`. `app.Quit` (go-opentui)
only closes the quit channel. The runtime's exit cleanup runs
`WaitTurnDone(3s)` and, if the turn is still running, logs "skipping final
session sync" and skips `SyncSession`; sub-agents are never cancelled and the
run journal is left open (the `WaitTurnDone` doc: a quit mid-turn "must not
look like a crash on the next start").

**Over-interpretation.** `Shell.Quit` does not "clean up" by itself; it cancels
so the cleanup fits in its grace window. `palette_hints.go` advertises
`ctrl+q` for `app.quit`, promising a parity the binding did not deliver.

**Fix applied.** `internal/tui2/dialogs.go`: `run: s.Quit`.

**Pin.** `TestPaletteQuitCancelsRun`: with a turn blocking on `ctx.Done()`,
`sh.OpenPalette(); sh.runPalette("app.quit")` must set `cancelRequested`,
cancel the backend, return from `Run`, and `WaitTurnDone` must observe the
turn returning. Red against the old `app.Quit` binding.

## 18. Hidden prompts kept after cancel run in a different session — CONFIRMED

**Evidence.** `cancelQueued` re-appends `q.hidden` entries (documented as
intentional, pinned by `TestCancelledRunDoesNotAutoStartQueuedPrompt`);
`finishTurn` skips `startNextQueued` only when cancelled. `s.queued` was never
cleared or filtered in `selectSession`, `NewSession`, `SetMessages` or
`SetSessions`. So: hidden cron prompt queued in session A, cancel, switch to B
(allowed once idle), submit anything in B -> `finishTurn` (not cancelled) ->
`startNextQueued` pops A's prompt, `startTurnAs` runs it against the backend
now attached to B (persisted into B's transcript), announced as "[cron]
firing". Also drained after any idle cron turn or compaction.

**Over-interpretation.** The inbox is shell-wide (`inboxAddNow`), not
per-session: the misfiled artefacts are the turn's transcript in B and a
global inbox item naming A's job. Only hidden entries can leak (visible ones
are drained on finish, restored to the composer on cancel, and switches are
refused while running) - as the claim says.

**Fix applied.** `internal/tui2/shell.go`: `queuedPrompt.session` stamped with
`s.activeSess` at both enqueue sites (`SubmitCronJob` hidden path, `Submit`
human path); `startNextQueued` drops entries whose stamp is set and differs
from the active session (unstamped entries are never dropped; a dropped
visible row is marked cancelled). Survival within the same session is
unchanged - `TestCancelledRunDoesNotAutoStartQueuedPrompt` passes untouched.

**Pin.** `TestHiddenQueueDoesNotCrossSessions`: enqueue through the real
`SubmitCronJob` while running in A, cancel, switch to B, submit "hello": the
stale prompt must be dropped (queue empty, backend never saw it, no "firing"
row in B). `TestHiddenQueueFiresInItsOwnSession`: same setup without the
switch - the hidden prompt still fires after "hello". The cross-session pin is
red with the filter disabled.

## Verification

```
go test -tags goolm -count=1 ./internal/tui2 ./internal/image ./cmd/ggcode
```

All new pins green; baseline tests `TestInitSlashCallsProjectMemoryInitializer`,
`TestCancelledRunDoesNotAutoStartQueuedPrompt`, `TestBranchRewindAndBranchesPanel`,
`TestQuitWhileIdleSkipsBackendAndWaitIsImmediate`, `TestRequestQuitCancelsRunAndStopsLoop`
and every existing image test unchanged and green.
