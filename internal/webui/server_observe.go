package webui

// server_observe.go: the fine-grained, real-time performance and memory
// readings of this process, for an outside poller (ggcode observe, a
// script, a dashboard). Every request is served from the live runtime at
// that instant - nothing is cached or sampled on a schedule - so the poller
// chooses its interval. All routes sit behind the server's token like the
// rest of /api.
//
// GET  /api/observe/snapshot[?goroutines=0|1&metrics=0|1] one poll's complete reading
// GET  /api/observe/stream?interval=500ms[&goroutines=1&metrics=0] the snapshot as SSE, per tick
// GET  /api/observe/mem?top=N                  MemStats + runtime/metrics + native + GC [+ top N heap sites]
// GET  /api/observe/heap?top=N                 heap by allocation site (no forced GC)
// GET  /api/observe/heap?profile=1[&gc=1]      the raw pprof heap profile (go tool pprof)
// GET  /api/observe/goroutines[?debug=1|2]     summary JSON, or the raw text dump
// GET  /api/observe/seats                      the agents hosted here, each sized
// GET  /api/observe/profile?name=cpu|block|mutex|threadcreate|allocs|goroutine|heap[&debug=N][&seconds=N]
// POST /api/observe/gc                         force a reclaim (before/after)
// POST /api/observe/memlimit?bytes=N           live GOMEMLIMIT (negative lifts)
// GET  /api/observe/urls                       the go tool pprof commands

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/memreclaim"
	"github.com/topcheer/ggcode/internal/observe"
)

// SetObserveSeatsFn installs the seat reading: every agent hosted in the
// process (the home agent, each Room member) with what it owns and sizes.
// nil reports no seats.
func (s *Server) SetObserveSeatsFn(fn func() []observe.Seat) {
	s.mu.Lock()
	s.observeSeatsFn = fn
	s.mu.Unlock()
}

func (s *Server) seats() []observe.Seat {
	s.mu.RLock()
	fn := s.observeSeatsFn
	s.mu.RUnlock()
	if fn == nil {
		return []observe.Seat{}
	}
	return fn()
}

func (s *Server) registerObserveRoutes(a func(http.HandlerFunc) http.HandlerFunc) {
	s.mux.HandleFunc("/api/observe/snapshot", a(s.handleObserveSnapshot))
	s.mux.HandleFunc("/api/observe/stream", a(s.handleObserveStream))
	s.mux.HandleFunc("/api/observe/mem", a(s.handleObserveMem))
	s.mux.HandleFunc("/api/observe/heap", a(s.handleObserveHeap))
	s.mux.HandleFunc("/api/observe/goroutines", a(s.handleObserveGoroutines))
	s.mux.HandleFunc("/api/observe/seats", a(s.handleObserveSeats))
	s.mux.HandleFunc("/api/observe/profile", a(s.handleObserveProfile))
	s.mux.HandleFunc("/api/observe/gc", a(s.handleObserveGC))
	s.mux.HandleFunc("/api/observe/memlimit", a(s.handleObserveMemLimit))
	s.mux.HandleFunc("/api/observe/urls", a(s.handleObserveURLs))
}

func requireGet(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return false
	}
	return true
}

func requirePost(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return false
	}
	return true
}

func queryInt(r *http.Request, key string, def int) int {
	v := strings.TrimSpace(r.URL.Query().Get(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func queryBool(r *http.Request, key string, def bool) bool {
	v := strings.ToLower(strings.TrimSpace(r.URL.Query().Get(key)))
	switch v {
	case "", "default":
		return def
	case "0", "false", "no", "off":
		return false
	}
	return true
}

// handleObserveSnapshot is one poll's reading. goroutines=0 (the stream's
// default) skips the goroutine profile and metrics=0 the runtime/metrics
// series: what is left is the cheap path, ReadMemStats (a ~100 µs
// stop-the-world read) plus lock-free native syscalls.
func (s *Server) handleObserveSnapshot(w http.ResponseWriter, r *http.Request) {
	if !requireGet(w, r) {
		return
	}
	writeJSON(w, observe.TakeWith(observe.SnapshotOptions{
		Goroutines: queryBool(r, "goroutines", true),
		Metrics:    queryBool(r, "metrics", true),
	}, s.seats()))
}

// handleObserveStream pushes a snapshot per tick as server-sent events; a
// poller picks any interval (250 ms to 1 h, default 1 s). The goroutine
// profile is off in the stream unless goroutines=1: it stops the world
// while every stack is rendered, too much for a fast tick on a big process.
func (s *Server) handleObserveStream(w http.ResponseWriter, r *http.Request) {
	if !requireGet(w, r) {
		return
	}
	interval := 1 * time.Second
	if v := strings.TrimSpace(r.URL.Query().Get("interval")); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			interval = d
		} else {
			writeError(w, http.StatusBadRequest, "interval must be a duration such as 500ms or 2s")
			return
		}
	}
	if interval < 250*time.Millisecond {
		interval = 250 * time.Millisecond
	}
	if interval > time.Hour {
		interval = time.Hour
	}
	withG := queryBool(r, "goroutines", false)
	withMetrics := queryBool(r, "metrics", true)
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	fmt.Fprintf(w, "retry: 2000\n\n")
	tick := time.NewTicker(interval)
	defer tick.Stop()
	opts := observe.SnapshotOptions{Goroutines: withG, Metrics: withMetrics}
	for {
		if !writeSSE(w, flusher, observe.TakeWith(opts, s.seats())) {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-tick.C:
		}
	}
}

// writeSSE emits one event; false when the client is gone.
func writeSSE(w http.ResponseWriter, flusher http.Flusher, snap observe.Snapshot) bool {
	if _, err := fmt.Fprint(w, "data: "); err != nil {
		return false
	}
	if err := json.NewEncoder(w).Encode(snap); err != nil {
		return false
	}
	if _, err := fmt.Fprint(w, "\n"); err != nil {
		return false
	}
	flusher.Flush()
	return true
}

func (s *Server) handleObserveMem(w http.ResponseWriter, r *http.Request) {
	if !requireGet(w, r) {
		return
	}
	top := queryInt(r, "top", 0)
	if top < 0 || top > 10000 {
		writeError(w, http.StatusBadRequest, "top must be 0..10000")
		return
	}
	writeJSON(w, observe.ReadMem(top))
}

// handleObserveHeap serves the heap by allocation site (top=N, N<=0 every
// site) or, with profile=1, the raw pprof heap profile for go tool pprof.
// Neither forces a GC unless gc=1 (the stdlib /debug/pprof/heap handler
// runs one on every request).
func (s *Server) handleObserveHeap(w http.ResponseWriter, r *http.Request) {
	if !requireGet(w, r) {
		return
	}
	if queryBool(r, "profile", false) {
		if queryBool(r, "gc", false) {
			observe.GCNow()
		}
		s.serveProfile(w, "heap", 0, 0)
		return
	}
	top := queryInt(r, "top", 20)
	if top < 0 || top > 100000 {
		writeError(w, http.StatusBadRequest, "top must be 0..100000")
		return
	}
	writeJSON(w, memreclaim.HeapSites(top))
}

// handleObserveGoroutines is the summary JSON (states, labels, the common
// stacks, the longest waits) or, with debug=1|2, the raw text dump.
func (s *Server) handleObserveGoroutines(w http.ResponseWriter, r *http.Request) {
	if !requireGet(w, r) {
		return
	}
	if d := queryInt(r, "debug", 0); d > 0 {
		if d > 2 {
			d = 2
		}
		raw, err := observe.GoroutineDump(d)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write(raw)
		return
	}
	writeJSON(w, observe.Goroutines())
}

func (s *Server) handleObserveSeats(w http.ResponseWriter, r *http.Request) {
	if !requireGet(w, r) {
		return
	}
	writeJSON(w, s.seats())
}

// handleObserveProfile writes a raw profile for go tool pprof: name is one
// of cpu (needs seconds, 1..300), block, mutex, threadcreate, allocs,
// goroutine, heap; debug>0 writes the text form instead.
func (s *Server) handleObserveProfile(w http.ResponseWriter, r *http.Request) {
	if !requireGet(w, r) {
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		writeError(w, http.StatusBadRequest, "name is required: cpu, block, mutex, threadcreate, allocs, goroutine, heap")
		return
	}
	debugLevel := queryInt(r, "debug", 0)
	if debugLevel < 0 || debugLevel > 2 {
		debugLevel = 0
	}
	seconds := queryInt(r, "seconds", 30)
	s.serveProfile(w, name, debugLevel, seconds)
}

func (s *Server) serveProfile(w http.ResponseWriter, name string, debugLevel, seconds int) {
	if name == "cpu" {
		if seconds < 1 {
			seconds = 1
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", "attachment; filename=\"ggcode-cpu.pb\"")
		if err := observe.WriteCPUProfile(w, seconds); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	known := false
	for _, n := range observe.ProfileNames {
		if n == name {
			known = true
		}
	}
	if !known {
		writeError(w, http.StatusBadRequest, "unknown profile "+name)
		return
	}
	if debugLevel > 0 {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"ggcode-%s.pb\"", name))
	}
	if err := observe.WriteProfile(w, name, debugLevel); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

// handleObserveGC forces a GC and FreeOSMemory and returns the reading
// before and after. An operator action: it stops the world twice.
func (s *Server) handleObserveGC(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	before, after := observe.GCNow()
	writeJSON(w, map[string]any{"before": before, "after": after})
}

// handleObserveMemLimit changes GOMEMLIMIT live: bytes=N sets it (the
// runtime rounds to a page), a negative value lifts the limit.
func (s *Server) handleObserveMemLimit(w http.ResponseWriter, r *http.Request) {
	if !requirePost(w, r) {
		return
	}
	v := strings.TrimSpace(r.URL.Query().Get("bytes"))
	if v == "" {
		writeError(w, http.StatusBadRequest, "bytes is required")
		return
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bytes must be an integer")
		return
	}
	prev, now := observe.SetMemLimit(n)
	writeJSON(w, map[string]any{"previous": prev, "memLimitBytes": now})
}

func (s *Server) handleObserveURLs(w http.ResponseWriter, r *http.Request) {
	if !requireGet(w, r) {
		return
	}
	base := r.Host
	if base == "" {
		base = "127.0.0.1"
	}
	writeJSON(w, observe.URLs(base))
}
