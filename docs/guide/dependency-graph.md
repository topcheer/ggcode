# Dependency graph (`dep_graph`)

`dep_graph` builds the package-level import graph of the Go module that
contains the working directory (nearest `go.mod`) and answers architecture
questions about it. `internal/tool/dep_graph.go`. Read-only; no LLM cost.

## Parameters

| Parameter | Values |
|---|---|
| `action` | `overview` (default), `reverse_deps`, `cycles`, `hotspots` |
| `target` | Required for `reverse_deps`: a package import path or a path suffix. Must match exactly one package - `util` matches `github.com/x/repo/internal/util` only if no other package ends in `/util`; otherwise the result names the candidates. |
| `path` | Directory to analyse (default: working directory). |
| `max_results` | Result cap, default 30. |
| `description` | Required activity label. |

```json
{"action": "reverse_deps", "target": "internal/util", "description": "blast radius of util"}
{"action": "cycles", "description": "check import cycles"}
{"action": "hotspots", "max_results": 10, "description": "most imported packages"}
```

## Actions

- `overview`: `Dependency Graph: N packages, M edges (module: ...)`, then up
  to `max_results` packages as `path [files, deps, dependents]`; the rest is
  `... (K more packages)`.
- `reverse_deps`: transitive importers of `target`
  (`Packages that depend on '<target>':`), sorted, capped at `max_results`.
- `cycles`: `No import cycles detected.` or `Import cycles found (N):` with
  `Cycle i: a -> b -> a` lines.
- `hotspots`: packages ranked by fan-in (number of direct importers), ties by
  path.

## Scope

- Only intra-module imports are edges: an import outside `module/...` is
  ignored.
- `_test.go` files are skipped; files are parsed with `parser.ImportsOnly`
  and filtered through the current build constraints.
- `vendor`, `testdata`, `.git` and other dot-directories are skipped.
- Without a `go.mod` above the directory the tool returns
  `no go.mod found - dep_graph requires a Go module`.
