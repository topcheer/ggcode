# Observability

Live memory and performance data of a running ggcode instance, readable from another process at any
interval: the Go memory state, every `runtime/metrics` series, the heap by allocation site, goroutines by
state/label/stack, and each hosted agent (home agent and Room members) sized by what it owns. Nothing is
cached or sampled in the background; each request reads the live runtime. Channel: the instance's own WebUI
server, found through `~/.ggcode/run/<session>.json` and authenticated with the token in that file.
`ggcode observe` is the front end; the HTTP routes below serve the same data.

## Quick start

```bash
ggcode observe                      # every running instance, one light reading each
ggcode observe get                  # the current workspace's instance, complete reading
ggcode observe get 21090            # by PID (or workspace path prefix)
ggcode observe get 21090 -i 500ms   # streamed: one reading per tick, interval >= 250ms (default 1s)
ggcode observe get 21090 -i 1s --json   # raw JSON per tick
```

`observe` (and `observe --json`) print per instance: RSS (resident set size from `ps`), FOOTPRINT
(`phys_footprint` on macOS, what Activity Monitor shows), HEAP-INUSE / HEAP-ALLOC (`MemStats.HeapInuse`,
`HeapAlloc`), SYS (`MemStats.Sys`, a high-water mark on macOS), LIMIT (GOMEMLIMIT), GOGC (`off` = collector
not running), GOROUTINES, SEATS (home + Room members). `observe get` adds the native side (C allocator bytes
and nodes), GC history (last pauses, total pause, GC CPU fraction), the goroutine summary (states, `seat=`/
`go=` labels, most common stacks, longest waits) and a per-seat table: NAME, ROLE, STATUS, GOROUTINES,
TRANSCRIPT (entries / bytes), RING, JOBS, IMAGE CACHE, CONTEXT, SESSION.

## Cost to the observed process

| Reading | Cost | Poll |
|---|---|---|
| `snapshot`, `mem`, `stream`, `seats` | one `ReadMemStats` stop-the-world read, lock-free `runtime/metrics`, native syscalls: ~150 µs and ~46 KB garbage per reading (~0.9 ms loopback); 200 back-to-back snapshots cost two GC cycles, no goroutine growth | any interval; `metrics=0` is the lightest tick |
| `goroutines` (summary or dump) | a stop-the-world pause of a few hundred µs for a few goroutines, ~2 ms for a few hundred | on demand; off in the stream unless `goroutines=1` / `--goroutines` |
| `heap` (sites) | one heap-profile encode, no forced GC: ~2.5 ms and ~1.5 MB garbage on a small heap | on demand or slow poll |
| `heap?profile=1` | the encode; plus a GC with `gc=1` | on demand |
| `profile?name=cpu&seconds=N` | ~5 % CPU while the sampling profiler runs | on demand |

Benchmarks: `go test -bench . -run NONE ./internal/observe/`. An unobserved process does no extra work
(goroutine labels cost one small allocation per goroutine start); polling at 4 Hz adds ~0.5 MB/s of
response garbage, collected by the normal GC. The `runtime/metrics` series are ~100 series, ~50 KB
encoded, ~10 µs to read; `metrics=0` (`--no-metrics`) leaves them out, and `observe` already uses that
lightest reading. In-process alternatives: `/mem` in the TUI, `GGCODE_MEM_SAMPLE`.

## Readings

| Command | Returns |
|---|---|
| `observe mem <id> [--top N] [--json]` | `memstats` (every `runtime.MemStats` field), `metrics` (`/gc/*`, `/memory/classes/*`, `/sched/*`, `/cpuclasses/*`, `/sync/*` with every histogram bucket), `native` (C allocator bytes and nodes, OS footprint), `gc` (GOGC, `-1`/`gcOff` when off; soft limit; cycle count; last GC; total pause; GC CPU fraction; last 256 pauses), `heapSites` with `--top` (in-use and cumulative; raw sampled bytes - compare rows with each other and `inuseTotal`, not `HeapInuse`) |
| `observe heap <id> [--top N] [--profile] [--gc] [-o FILE]` | heap by allocation site (site, caller, in-use bytes, live objects); `--top` default 20, `0` = every site; `--profile` downloads the raw pprof heap profile (default stdout, `-o` to file) for `go tool pprof`; `--gc` forces a GC first |
| `observe goroutines <id> [--debug 1\|2] [--top N]` | summary of states, labels, the most common stacks (default 25 families) and longest waits; `--debug` gives the raw dump (`1` stacks, `2` stacks with wait times and labels) |
| `observe seats <id>` | per hosted agent: transcript entries and text, Room ring events, background command jobs (running, buffered output), image cache (decoded, encoded), context window as last reported, tool count, labelled goroutines. Heap bytes cannot be attributed to a goroutine - use `observe heap` for that |
| `observe profile <id> --name cpu --seconds 30 -o cpu.pb` | a raw profile for `go tool pprof`: `cpu` (needs `--seconds`, default 30, 1..300), `block`, `mutex`, `threadcreate`, `allocs`, `goroutine`, `heap`; `--debug` for text |
| `observe gc <id>` | forces a GC and returns memory to the OS; before/after |
| `observe memlimit <id> --bytes 4GiB` | changes GOMEMLIMIT live; accepts a byte count or `512MiB` / `4GiB`; negative lifts it |
| `observe pprof <id>` | the `go tool pprof` URLs |

Every goroutine ggcode starts carries a `go=<name>` label (the `safego` name, also in panic reports); a
seat's turn goroutine and the goroutines it spawns carry `seat=<name>`. The summary always has labels: from
the text dump on a Go 1.27+ observed process, or from the protobuf profile on an older runtime whose text
dump prints labels only when started with `GODEBUG=tracebacklabels=1`. HTTP keep-alive loops
(`net/http` `persistConn`) inherit the label of the goroutine that opened the socket and are two goroutines
per idle socket: `keepAlive` / `keepAliveByLabel` count them apart from the workers, so read pile-ups from
the workers total, not the label count.

## HTTP API

Routes on the instance's WebUI port (`addr` in the run file), `Authorization: Bearer <token>`.

| Route | Returns |
|---|---|
| `GET /api/observe/snapshot?goroutines=0\|1&metrics=0\|1` | one complete reading: `pid`, `at`, `goVersion`, `build`, `mem`, `seats`, `goroutines` (both default 1) |
| `GET /api/observe/stream?interval=500ms&goroutines=0\|1&metrics=0\|1` | `text/event-stream`, one JSON snapshot per tick (`data: {...}`), first line `retry: 2000`; interval 250 ms..1 h, default 1 s; goroutines default 0, metrics default 1 |
| `GET /api/observe/mem?top=N` | the `mem` reading; `top` adds heap sites |
| `GET /api/observe/heap?top=N` | heap by site (JSON); `profile=1` raw pprof protobuf; `gc=1` forces a GC first |
| `GET /api/observe/goroutines?debug=1\|2` | summary JSON; with `debug`, the raw text dump |
| `GET /api/observe/seats` | the seats array |
| `GET /api/observe/profile?name=cpu\|block\|mutex\|threadcreate\|allocs\|goroutine\|heap&debug=N&seconds=N` | raw profile (protobuf; `debug` for text) |
| `POST /api/observe/gc` | `{"before": {...}, "after": {...}}` around a forced GC |
| `POST /api/observe/memlimit?bytes=N` | `{"previous": ..., "memLimitBytes": ...}` (negative lifts) |
| `GET /api/observe/urls` | the `go tool pprof` commands |

```bash
ggcode observe get -i 1s --json | jq '.mem.memstats.heapAlloc, .mem.gc.gogc'   # every second
ggcode observe get -i 250ms --no-metrics --json | jq '.mem.memstats.heapInuse'  # lightest tick
```

## `runtime` tool and GC defaults

Inside a session the `runtime` tool reports the process's heap, footprint and GC state and points at
`GET /api/observe/snapshot` for the fine-grained reading. `ApplyGCDefaults` gives a long-lived seat a
768 MiB soft heap ceiling and GOGC 50; `HostSeats` adds 256 MiB per hosted agent and, with more than one
agent, restores Go's GOGC (100). Operator `GOMEMLIMIT` / `GOGC` win; `GGCODE_MEM_DEFAULTS=0` leaves
everything alone. `observe` shows the live values (`LIMIT`, `GOGC`).
