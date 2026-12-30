# Session Recall

## What It Does

`session_recall` lets the agent keyword-search the full transcript history of
its own and sibling sessions in this workspace — including messages and tool
results that were compacted out of the live context long ago.

Long sessions get compressed; after enough rounds, details like an early user
instruction, a decision, or a file dump from a `read_file` call may only exist
in the raw session JSONL files. This tool reaches that history without
re-reading and re-parsing multi-hundred-megabyte files on every query.

## Usage

```
session_recall(query, session_id?, role?, limit?)
```

| Parameter | Description |
|-----------|-------------|
| `query` | Space-separated keywords. All terms must appear in the same message (AND semantics). |
| `session_id` | Restrict the search to one session. Omit to search all sessions in the workspace. |
| `role` | Filter by message role: `user`, `assistant`, or `tool`. |
| `limit` | Max results (default 10, max 50). Results are newest-first with role and timestamp. |

## How It Works

- A **trigram inverted index** is maintained per session file (under
  `~/.ggcode/sessions/idx/<session-id>.idx`). Postings store byte offsets into
  the append-only JSONL, so a query seeks straight to matching lines instead
  of scanning the file.
- **Storage format (v2, grouped)**: postings are grouped per source line on
  disk — line metadata (offset/length/role/timestamp) is stored once per
  line and trigrams become dictionary IDs. Measured ~8x smaller than the
  legacy per-posting format (937MB session: 938MB → ~120MB idx). Indexes
  in a foreign (older) format are treated as not-yet-reindexed and rebuilt
  by their owner's next refresh — no migration step.
- **Dead-index cleanup**: a persisted idx past the decode-skip threshold
  (64 MB) is permanently frozen (loads capped, never rewritten); Load
  deletes it on sight. Its session still recalls via the bounded source
  scan — only derived data is reclaimed.
- **Ownership**: each ggcode instance writes the index for its own live
  session only (incrementally, as messages are appended). Sibling sessions'
  indexes are written by their own instances. When a shared host is alive,
  instances become **pure clients**: they skip the local live-session
  index entirely (the host's 30s tail owns every session, including the
  live one) and recall flows through the host socket, falling back to the
  local path whenever the host is unreachable.
- **Refresh**: the own index tails new messages on each query; sibling
  indexes are checked every 30 minutes and reloaded when they change.
- **Size gates**: if the own index exceeds 500 MB, sibling indexes are not
  loaded (self-only mode). Any sibling index larger than 200 MB is skipped.
  The host tail never builds an index for a session whose JSONL exceeds
  200 MB — recall for those serves from the bounded source scan.
- The first query against a large never-indexed history pays a one-time
  index build; queries afterwards are posting-list lookups.
- **Memory bounds**: the per-instance budget for its own live-session index
  defaults to 256 MB (`GGCODE_SESSIONIDX_SELF_BUDGET`, bytes; the total
  decoded cap is `GGCODE_SESSIONIDX_TOTAL_BUDGET`). Past the cap a live
  session stops ingesting trigrams and recall degrades to the bounded source
  scan, which still returns correct results at the cost of per-query I/O.
  The shared host is bounded by a machine-wide budget (default 1 GB,
  `GGCODE_SESSIONIDX_BUDGET`) and unloads idle sibling indexes after 30
  minutes; its socket is `~/.ggcode/idxd.sock`. `GGCODE_SESSIONIDX_DAEMON=0`
  disables the client role.

## What Gets Indexed

User and assistant text blocks plus tool-result text — the content most
likely to hold recoverable facts after compaction.
