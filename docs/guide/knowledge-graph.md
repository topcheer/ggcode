# Knowledge Graph

`knowledge_graph` keeps a persistent, project-scoped graph of structured facts about the codebase: typed nodes, typed relationships, status lifecycle and traversal - unlike flat memory ([memory.md](memory.md)). Stored at `<project>/.ggcode/knowledge-graph.json` (loaded lazily, cached in memory, written atomically via temp file + rename).

## Nodes and edges

| Node type | Use |
|---|---|
| `decision` | Architectural or technical choice (`status`: `proposed`, `accepted`, `superseded`, `rejected`) |
| `pattern` | Design pattern or convention |
| `entity` | Module, file or component |
| `issue` | Known issue and workaround |
| `note` | Anything else |

Edge types: `depends-on`, `supersedes`, `relates-to`, `implements`, `contradicts`, `evolves-from`.

## Actions

| Action | Description |
|--------|-------------|
| `add` | Create or update a node (`title`, `content`, `tags`, `type`, `status`) |
| `link` | Create a typed edge (`id`, `to`, `type`; optional `valid_from` RFC3339 backdating) |
| `invalidate` | Mark matching edges as no-longer-true (soft; history preserved) |
| `query` | Search nodes by text (title / content / tags) or filter by type |
| `list` | All nodes grouped by type |
| `delete` | Remove a node and its edges |
| `trace` | BFS over outgoing relationships (optional `as_of`) |
| `stats` | Nodes and edges by type, status and validity |

```json
{"action": "add", "type": "decision", "title": "Use repository pattern for data access",
 "content": "All data access goes through repository structs, not direct DB calls",
 "status": "accepted", "tags": ["architecture", "data-layer"]}
{"action": "link", "id": "repository-pattern", "to": "user-service", "type": "implements"}
{"action": "trace", "id": "auth-module"}
```

`trace` prints the chain:

```
[entity] Auth Module
  --[depends-on]--> [entity] OAuth Provider
    --[relates-to]--> [entity] Session Manager
```

## Temporal validity

Each edge carries two time axes: `recorded_at` (when the fact was recorded) and `valid_from` / `valid_until` (its real-world validity). `invalidate` closes the interval without deleting it, so `trace` with `as_of` (RFC3339) traverses only the edges whose interval covers that instant and reports the others as hidden. Linking again appends a fresh interval. Graph files without temporal fields load as always-valid.

## Limits

500 nodes and 1000 edges per project; 8 tags per node; 200 characters for a title, 4000 for content; `trace` stops at depth 5 or 50 nodes.
