# Observability: live memory and performance data from outside

Every running ggcode instance can be read, from another process, at whatever
interval you choose: the complete Go memory state, every `runtime/metrics`
series, the heap by allocation site, the goroutines grouped by state, label
and stack, and each hosted agent (the home agent and every Room member) sized
by what it owns. Nothing is cached or sampled on a schedule - a request is
served from the live runtime at that instant - and the cheap readings are
cheap enough to poll at any interval without disturbing the observed process.

The channel is the instance's own WebUI server (the one `ggcode status`
reads): found through `~/.ggcode/run/<session>.json`, authenticated with the
token in that file. `ggcode observe` is the front end; the HTTP routes below
are the same data for a script or a dashboard.

## Quick start

```bash
ggcode observe                      # every running instance, one quick reading each
ggcode observe get                  # the current workspace's instance, complete reading
ggcode observe get 21090            # by PID (or by workspace path prefix)
ggcode observe get 21090 -i 500ms   # streamed: one line per tick, any interval >= 250ms
ggcode observe get 21090 -i 1s --json   # raw JSON per tick for a script
```

`observe` (and `observe --json`) print, per instance:

| Column | Meaning |
|--------|---------|
| RSS | resident set size from the OS (`ps`) |
| FOOTPRINT | the process's physical footprint (`phys_footprint` on macOS; what Activity Monitor shows) |
| HEAP-INUSE / HEAP-ALLOC | bytes in in-use spans / bytes of live allocation (`MemStats.HeapInuse`, `HeapAlloc`) |
| SYS | bytes obtained from the OS (`MemStats.Sys`, a high-water mark on macOS) |
| LIMIT | the runtime's soft memory limit (GOMEMLIMIT) |
| GOGC | the GC growth target; `off` means the collector is not running |
| GOROUTINES | live goroutines |
| SEATS | agents hosted in the process (home + Room members) |

`observe get` (one reading) adds the native side (C allocator bytes and
nodes), the GC history (last pauses, total pause, GC CPU fraction), the
goroutine summary (states, `seat=`/`go=` labels, the most common stacks, the
longest waits) and a per-seat table:

```
Seats (4):
  NAME    ROLE    STATUS   GOROUTINES  TRANSCRIPT      RING          JOBS                     IMAGE CACHE             CONTEXT        SESSION
  home    main    working  12           842 / 6 MB      120 / 1 MB    2 running, 3 MB buffered  14 entries, 21 MB        96/200k (48%)  a1b2c3d4
  ggcode  dev     idle     0             131 / 900 KB    98 / 700 KB   -                        -                       41/200k (20%)  9f8e7d6c
```

## What each reading costs the observed process

Measured on an idle headless instance (Apple Silicon, Go 1.27), with the
benchmarks in `internal/observe` (`go test -bench . -run NONE ./internal/observe/`):

| Reading | What it does | Measured cost | Fine to poll |
|---------|--------------|---------------|--------------|
| `snapshot`, `mem`, the stream, `seats` | `runtime.ReadMemStats` (one stop-the-world read), `runtime/metrics` (lock-free), native syscalls, the seats' own counters | ~150 µs of runtime work and ~46 KB of garbage per reading, plus the JSON encoding (~0.9 ms round trip over loopback); 200 back-to-back snapshots cost the observed process two GC cycles and no goroutine growth | any interval (the stream floor is 250 ms; use `metrics=0` for the lightest tick) |
| `goroutines` (summary or dump) | the goroutine profile renders every stack | a stop-the-world pause of a few hundred µs for a few goroutines, ~2 ms for a few hundred (1.8 ms round trip on the measured instance) | on demand; off in the stream unless `goroutines=1` / `--goroutines` |
| `heap` (sites) | one heap-profile encode; no GC is forced | ~2.5 ms and ~1.5 MB of garbage on a small heap; grows with the heap | on demand or slow poll |
| `heap?profile=1` | the raw pprof heap profile; `gc=1` forces a GC first | the encode; plus a GC if asked | on demand |
| `profile?name=cpu&seconds=N` | the sampling CPU profiler for N seconds | ~5% CPU while it runs (measured) | on demand |

Nothing is collected in the background: a process nobody observes does no
extra work (the goroutine labels cost one small allocation when a goroutine
starts). Polling at 4 Hz grows the observed heap by the response garbage alone
(~0.5 MB/s, collected by the normal GC). `/mem` in the TUI and
`GGCODE_MEM_SAMPLE` are the in-process and file-based alternatives; this page
is the live, external one.

The runtime/metrics series are the bulk of the JSON (~100 series, ~50 KB
encoded, ~10 µs to read). `metrics=0` on `snapshot` / `stream` (and
`--no-metrics` on `observe get`) leaves them out for a fast poller that only
needs the heap, GC and seat numbers; `observe` (the table over every
instance) already uses that lightest reading.

## The readings

### `observe mem` - MemStats, every runtime/metrics series, GC, heap sites

```bash
ggcode observe mem 21090            # printed summary
ggcode observe mem 21090 --top 20   # plus the top 20 heap allocation sites
ggcode observe mem 21090 --json     # everything, for a script
```

The JSON carries:

- `memstats`: the complete `runtime.MemStats` (every field: heap, stacks,
  GC pause ring, malloc counters, by-size classes).
- `metrics`: every `runtime/metrics` series the Go runtime exposes -
  `/gc/*` (heap goals, pauses histogram, cycles, CPU fractions, scan
  states), `/memory/classes/*` (every class of reserved/committed memory),
  `/sched/*` (GOMAXPROCS, goroutines, latencies histogram, queue), `/
  cpuclasses/*`, `/sync/*` - each as its kind, value and, for histograms,
  every bucket.
- `native`: the C allocator's live bytes and node count, and the OS
  footprint (memory no Go profile sees).
- `gc`: GOGC (`-1`/`gcOff` when the collector is off), the soft limit, the
  cycle count, the last GC, total pause, GC CPU fraction and the last 256
  pauses.
- `heapSites` (with `--top`): the heap by allocation site, in-use and
  cumulative views. Bytes are raw sampled bytes: compare rows against each
  other and against `inuseTotal`, not against `HeapInuse`.

### `observe heap` - the heap by allocation site

```bash
ggcode observe heap 21090 --top 20           # site, caller, in-use bytes, live objects
ggcode observe heap 21090 --top 0            # every site
ggcode observe heap 21090 --profile -o heap.pb && go tool pprof -http=: heap.pb
ggcode observe heap 21090 --profile --gc     # force a GC before the profile
```

### `observe goroutines` - states, labels, stacks, waits

```bash
ggcode observe goroutines 21090             # summary
ggcode observe goroutines 21090 --debug 2   # the raw dump (every goroutine, with wait times; labels on a Go 1.27+ process)
```

Every goroutine ggcode starts carries a `go=<name>` label (the `safego`
name, shown in panic reports too), and a seat's turn goroutine and the
goroutines it spawns carry `seat=<name>`. The summary therefore tells a
seat's goroutine count, which named goroutines pile up, and which have been
waiting longest. The summary always has the labels: they come from the text
dump on a Go 1.27+ observed process (which prints them by default) and from
the protobuf form of the same profile on an older runtime, whose text dump
prints labels only when the process started with
`GODEBUG=tracebacklabels=1`.

One caveat the summary spells out: an HTTP keep-alive connection loop
(`net/http` `persistConn` read/write loops - the transport's idle pool)
inherits the label of the goroutine that opened the socket, and each idle
socket is two goroutines. A `go=lanchat.sendPresence=38` on a LAN with many
peers is 19 idle sockets, not 38 stuck workers; the `keep-alive:` line (the
`keepAlive` / `keepAliveByLabel` fields in the JSON) counts them apart from
the workers, so a pile-up is read from the workers total, not the label count.

### `observe seats` - each hosted agent, sized

Go cannot attribute heap bytes to a goroutine, so a seat is sized by what it
owns and can size exactly: the transcript panel (entries and their text),
the Room ring (events), background command jobs (running, buffered output),
the image cache (decoded and encoded), the context window as the backend
last reported it, the registered tool count, and its labelled goroutines.
The heap itself is process-wide: use `observe heap` for the by-site view.

### Profiles, actions

```bash
ggcode observe profile 21090 --name cpu --seconds 30 -o cpu.pb
ggcode observe profile 21090 --name block -o block.pb     # also: mutex, threadcreate, allocs, goroutine, heap
ggcode observe gc 21090                                   # force GC + return memory to the OS; before/after
ggcode observe memlimit 21090 --bytes 4GiB                # change GOMEMLIMIT live (negative lifts it)
ggcode observe pprof 21090                                # the go tool pprof URLs
```

## HTTP API

All routes are on the instance's WebUI port (`addr` in the run file) and
need its token as `Authorization: Bearer <token>` (as `ggcode status` does).

| Route | Returns |
|-------|---------|
| `GET /api/observe/snapshot?goroutines=0\|1&metrics=0\|1` | one complete reading: `pid`, `at`, `goVersion`, `build`, `mem`, `seats`, `goroutines` (goroutines default 1, metrics default 1; `goroutines=0` skips the goroutine profile, `metrics=0` the metrics series) |
| `GET /api/observe/stream?interval=500ms&goroutines=0\|1&metrics=0\|1` | `text/event-stream`: one JSON snapshot per tick (`data: {...}`); first line `retry: 2000`; goroutines default off, metrics default on |
| `GET /api/observe/mem?top=N` | the `mem` reading (above); `top` adds heap sites |
| `GET /api/observe/heap?top=N` | heap by allocation site (JSON); `profile=1` serves the raw pprof protobuf instead, `gc=1` forces a GC first |
| `GET /api/observe/goroutines?debug=1\|2` | the summary JSON; with `debug`, the raw text dump |
| `GET /api/observe/seats` | the seats array |
| `GET /api/observe/profile?name=cpu\|block\|mutex\|threadcreate\|allocs\|goroutine\|heap&debug=N&seconds=N` | a raw profile for `go tool pprof` (protobuf; `debug` for text) |
| `POST /api/observe/gc` | `{"before": {...}, "after": {...}}` around a forced GC |
| `POST /api/observe/memlimit?bytes=N` | `{"previous": ..., "memLimitBytes": ...}` (negative lifts) |
| `GET /api/observe/urls` | the `go tool pprof` commands |

A poller in any language:

```bash
# every second, the heap of the instance in this workspace
ggcode observe get -i 1s --json | jq '.mem.memstats.heapAlloc, .mem.gc.gogc'
# the lightest tick: no metrics series, no goroutine profile
ggcode observe get -i 250ms --no-metrics --json | jq '.mem.memstats.heapInuse'
```

```python
import json, urllib.request
req = urllib.request.Request("http://127.0.0.1:54477/api/observe/stream?interval=500ms",
                             headers={"Authorization": "Bearer <token>"})
with urllib.request.urlopen(req) as resp:           # one line per tick
    for line in resp:
        if line.startswith(b"data: "):
            s = json.loads(line[6:])
            print(s["at"], s["mem"]["memstats"]["heapInuse"], [(x["name"], x["goroutines"]) for x in s["seats"]])
```

## The `runtime` tool

Inside a session, the `runtime` tool reports the process's heap, footprint
and GC state and points at `/api/observe` for the fine-grained reading.

## GC settings of a hosted process

`ApplyGCDefaults` gives a long-lived seat a soft heap ceiling (768 MiB) and
a GOGC of 50; `HostSeats` raises the ceiling by the per-agent budget for
each agent a Room host runs and, with more than one agent, gives the process
Go's own GOGC (100) back. Operator `GOMEMLIMIT` / `GOGC` win, and
`GGCODE_MEM_DEFAULTS=0` leaves everything alone. `observe` shows the live
values (`LIMIT`, `GOGC`) - `GOGC off` would mean the collector is not
running. (Before this release `HostSeats` read GOGC with
`debug.SetGCPercent(-1)`, which is not a read but switches the collector
off; from the second roster change on, a Room host ran with GOGC=off and
collected only at the soft limit. It now reads the `runtime/metrics` gauge
and never touches the setting.)
