# Session Recall

`session_recall` keyword-searches the full transcript history of the workspace's sessions - including messages and tool results compacted out of the live context - without re-reading multi-hundred-megabyte JSONL files on every query. Indexed: user and assistant text blocks and tool-result text.

## Usage

```
session_recall(query, session_id?, role?, limit?)
```

| Parameter | Description |
|-----------|-------------|
| `query` | Space-separated keywords; all must appear in the same message (AND) |
| `session_id` | Restrict to one session; omit to search every session in the workspace |
| `role` | `user`, `assistant` or `tool` |
| `limit` | Max results (default 10, max 50); newest first, with role and timestamp |

## How it works

- A **trigram inverted index** per session file (`~/.ggcode/sessions/idx/<session-id>.idx`) stores byte offsets into the append-only JSONL, so a query seeks to the matching lines. Postings are grouped per source line (line metadata once, trigrams as dictionary IDs); an index in an older format is rebuilt by its owner's next refresh.
- **Ownership**: each instance indexes its own live session incrementally. When the shared host is alive, instances become clients (the host's 30 s tail owns every session) and recall flows through the host socket, falling back to the local path when the host is unreachable.
- **Refresh**: the own index tails new messages on each query; sibling indexes are reloaded when they change (checked every 30 minutes).
- **Size gates**: above 500 MB the own index switches to self-only mode (no sibling indexes); sibling indexes over 200 MB are skipped; the host never indexes a session whose JSONL exceeds 200 MB and serves recall from the bounded source scan instead.
- A persisted index past the decode-skip threshold (64 MB) is deleted on sight and rebuilt; its session recalls via the source scan meanwhile. The first query on a large never-indexed history pays a one-time build.
- **Memory bounds**: the own-index budget defaults to 256 MB (`GGCODE_SESSIONIDX_SELF_BUDGET`, bytes; total decoded cap `GGCODE_SESSIONIDX_TOTAL_BUDGET`). Past the cap a live session stops ingesting trigrams and recall degrades to the source scan - correct, with per-query I/O. The shared host has a machine-wide budget (default 1 GB, `GGCODE_SESSIONIDX_BUDGET`), unloads idle sibling indexes after 30 minutes and listens on `~/.ggcode/idxd.sock`; `GGCODE_SESSIONIDX_DAEMON=0` disables the client role.
