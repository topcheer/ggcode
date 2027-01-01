# Session slimming

`loadSession` decoded every line of a session file even though a resume only
needs the records from the last compaction checkpoint onward (context =
checkpoint summary + the tail after the checkpointed message) plus a short
transcript lead-in. A 982 MB file with 386 checkpoints cost 6 s and gigabytes
of transient pages on every resume.

## What moves

`SlimSession` (`internal/session/slim.go`) rewrites `<id>.jsonl` in place once
the file is at least 2 MiB:

| Record | Before the cut line | After it |
|---|---|---|
| `message` | moved to `history/<id>.jsonl` | kept |
| `metric` | all but the last 2000 move to the history file | kept |
| `checkpoint` | dropped (old-format records carried full message copies) | the last one is kept |
| `meta` | dropped (the loader folds them; only the last matters) | the last one is kept |
| `message_remove` | dropped; the user message it popped is dropped with it | kept as is |
| `slim` | replaced by one fresh record carrying the archived count | - |
| usage, instruction, refusal, tunnel_event, cost, footer, malformed lines | kept | kept |

usage records stay because turn numbering (`TurnIndex = len(UsageHistory)+1`)
and the per-endpoint totals are rebuilt from the complete sequence.

The cut is a prefix of the message sequence: everything from the cut line on
stays in order, everything before it moves in order, so a full load that
prepends the history reproduces the original transcript byte for byte. The
cut line is the earliest of

- the 16 most recent dialogue messages before the context boundary (the
  transcript lead-in),
- the most recent user turn, when it lies within 64 lines of the cut
  (`HasUserInteractionOnDisk` reads the live file only),
- the two messages the checkpoint names (`summary_msg_id`, `last_msg_id`).

The context boundary is where the loader starts rebuilding context: with a
checkpoint it is the line of the checkpointed message (`appendPostCheckpointExtras`
replays everything after it, system notes written during compaction included);
without one it is the start `capContextTail` picks over the deduplicated last
200 messages (orphan-tool walk included). Duplicates the loader drops (later
occurrences of a message ID, `message_remove` pops) are skipped when counting
the lead-in. Only the tail window is decoded for the no-checkpoint walk, so its
leading edge can differ by a few messages; the truncation note at the head of
the windowed context counts the archived messages as well.

## What reads the history file

- Windowed load (resume, TUI, webUI detail): never. It reads the archived count
  from the `slim` record; the TUI shows it as a startup note.
- Full load (`/export`, `ExportMarkdown`, team journals): archived messages and
  metrics are prepended to `Messages` / `Metrics`, never to the checkpoint replay.
- `SearchSessions` and the degraded `sessionidx` source scan search
  `history/<id>.jsonl` under the owning id. `ggcode report` scans it into the
  same session. The trigram daemon indexes the live file only; a shrunken
  source is detected (`size < IndexedTo`) and rebuilt.
- `Delete` removes the history file with the session.

## When it runs

- **Once per machine**: `NewDefaultStore` arms `runSlimMigration` the first
  time a build with slimming opens the store. In the background it slims every
  session file at or over 2 MiB (team journals excepted), then writes the
  `.slim-migrated` marker in the sessions directory; the marker is written
  last, so an interrupted pass resumes on the next start, and a session that
  fails is left to the paths below. A session a live instance owns (its
  session lock is held: a TUI's session, a Room seat's) is skipped and keeps
  the pass unmarked, so with many instances running the next start re-checks
  the ones that were in use; the owning instance's in-flight ticker slims them
  as they grow anyway. Nothing of this is user-visible: a resume of a slimmed
  session prints no notice, and `/export`, search and recall read the archived
  history silently.
- After a resume (tui2 startup and session switch, webUI detail load) through
  `session.SlimInBackground` when the file is at least 2 MiB.
- **In flight**: the first index-updating append arms a 1-minute ticker in the
  store (`inflightSlimLoop`). It slims the sessions this process writes to once
  their file grew by a quarter of its size at the last attempt (at least 8 MiB),
  so a session that stays online for days keeps a small live file. It parks
  itself after 10 idle minutes (activity clock = last arming append or index
  update) and is re-armed by the next index-updating append.
- `ggcode session slim <id> | --all` for bulk cleanup of sessions nobody opens.
  `--all` lists the store, which schedules the background index-maintenance
  pass; the command waits for that pass (`JSONLStore.WaitMaintenance`, bounded
  at 10 s) before exiting so an index write is never left in flight when the
  process - or a test's temporary HOME - goes away.

The rewrite takes `s.mu` and the session `.flock`, the locks appends take, so
a concurrent append waits instead of racing it.

## Guarantees

- Two streaming passes; line bytes are held only for the kept set.
- History is append-only and time-ordered (the boundary only moves forward).
- Pass 1 classifies, pass 2 copies by line index; a line-count mismatch aborts
  before the atomic rename, so the live file is never half-written. The moved
  lines are staged in a temp file in the history directory and reach the
  history only after that check passed, so a failed attempt leaves the history
  exactly as it was (appending during the loop left a duplicate prefix per
  failed attempt).
- Torn tail bytes and malformed lines are preserved verbatim. An over-long
  line (past the reader's 10 MB limit) is one of those: both passes record it
  and scan on instead of aborting the slim, so a session holding one still
  slims. A history append that follows a torn tail (crash mid-append) terminates
  the tail first, so the next record never fuses onto it.
- Teammate journals (`-tm-` ids) are never slimmed, by the migration or any
  other path: restore replays them whole.

## Measured

Over copies of the 109 real session files of at least 2 MiB (11.6 GB total, the
largest 1.03 GB with 386 checkpoints): 11.6 GB -> 1.5 GB on disk, windowed
load 56 s -> 9 s summed over all sessions (max 5.8 s -> 0.8 s), 35 s spent
slimming. Every session rebuilt the identical windowed context (truncation
note count aside) and the identical full transcript after the cut.
