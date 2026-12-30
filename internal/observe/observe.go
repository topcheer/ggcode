// Package observe is the fine-grained, real-time performance and memory
// reading of a running ggcode process, for an outside poller.
//
// Every reading is taken at request time - nothing is cached, sampled on a
// schedule or smoothed - so a poller chooses its own interval. The costs are
// the runtime's own and are documented per reading:
//
//   - Mem: runtime.ReadMemStats is a stop-the-world read of ~100 µs (fine at
//     1 Hz, not at 100 Hz); runtime/metrics and the native side are cheap
//     syscalls. This is what /api/observe/snapshot and the stream use.
//   - HeapSites: one heap-profile encode, no forced GC (unlike the stdlib
//     /debug/pprof/heap handler, which runs a GC on every request): a few
//     milliseconds on a large heap.
//   - Goroutines: the goroutine profile stops the world while every stack
//     is rendered - milliseconds for a few hundred goroutines; on demand.
//   - CPU profile: the runtime's sampling profiler, a few percent of CPU
//     for the seconds it runs.
//
// Per-seat attribution: Go cannot attribute heap bytes to a goroutine, so a
// seat's own numbers are what it owns and can size (transcript, ring, job
// buffers, image cache, context tokens) plus its goroutines, which carry a
// seat=<name> label (pprof.Labels) in the goroutine profile. The heap
// itself stays process-wide, by allocation site.
package observe

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"runtime/pprof"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/pprof/profile"
	"github.com/topcheer/ggcode/internal/memreclaim"
)

// enableTracebackLabels turns the runtime's tracebacklabels knob on the
// first time a goroutine dump is taken: goroutine labels (seat=<name>,
// go=<name>) print in the profile's text form only with that knob, and a
// module pinned to Go 1.26 defaults (go.mod "go 1.26") starts with it off.
// A Go 1.27 runtime picks an os.Setenv on GODEBUG up live; a 1.26 runtime
// reads the knob at process start only, and there the text dump stays
// label-less - Goroutines then takes the labels from the protobuf profile
// (goroutineProtoSummary), which carries them on every version. Existing
// settings are kept. Nothing happens in a process nobody observes.
var enableTracebackLabels sync.Once

func ensureTracebackLabels() {
	enableTracebackLabels.Do(func() {
		if strings.Contains(os.Getenv("GODEBUG"), "tracebacklabels") {
			return
		}
		cur := os.Getenv("GODEBUG")
		if cur != "" && !strings.HasSuffix(cur, ",") {
			cur += ","
		}
		_ = os.Setenv("GODEBUG", cur+"tracebacklabels=1")
	})
}

// Metric is one runtime/metrics reading: every gauge and counter the Go
// runtime exposes (/gc/*, /memory/classes/*, /sched/*, /cpuclasses/*,
// /sync/*, ...), histograms as their bucket counts.
type Metric struct {
	Name    string    `json:"name"`
	Kind    string    `json:"kind"`
	Value   float64   `json:"value,omitempty"`
	Sum     float64   `json:"sum,omitempty"`
	Count   uint64    `json:"count,omitempty"`
	Buckets []MBucket `json:"buckets,omitempty"`
}

// MBucket is one histogram bucket: the upper bound (0 = +Inf) and the
// count in it.
type MBucket struct {
	Upper float64 `json:"upper"`
	Count uint64  `json:"count"`
}

// GC is the garbage collector's knobs and recent history.
type GC struct {
	GOGC          int       `json:"gogc"` // -1 with gcOff=true means GOGC=off
	GCOff         bool      `json:"gcOff"`
	MemLimitBytes int64     `json:"memLimitBytes"`
	NumGC         uint32    `json:"numGC"`
	LastGC        time.Time `json:"lastGC"`
	PauseTotalNs  uint64    `json:"pauseTotalNs"`
	GCCPUFraction float64   `json:"gcCPUFraction"`
	Pauses        []GCPause `json:"pauses"` // the last GCs, newest first
}

// GCPause is one completed GC cycle.
type GCPause struct {
	N       uint32    `json:"n"`
	Ended   time.Time `json:"ended"`
	PauseNs uint64    `json:"pauseNs"`
}

// Mem is the complete memory reading of the process.
type Mem struct {
	At         time.Time                   `json:"at"`
	MemStats   runtime.MemStats            `json:"memstats"`
	Metrics    []Metric                    `json:"metrics,omitempty"`
	Native     memreclaim.NativeMemory     `json:"native"`
	GC         GC                          `json:"gc"`
	Goroutines int                         `json:"goroutines"`
	HeapSites  *memreclaim.HeapSitesResult `json:"heapSites,omitempty"`
}

// ReadMem takes the complete reading. topSites > 0 adds the heap profile
// by allocation site (the costlier part); 0 leaves it out.
func ReadMem(topSites int) Mem { return ReadMemOpts(topSites, true) }

// ReadMemOpts is ReadMem with the runtime/metrics series optional: the
// series are the bulk of the JSON (~100 series, ~50 KB encoded) and cost
// ~10 µs to read; a fast poller that only needs the heap numbers leaves
// them out.
func ReadMemOpts(topSites int, withMetrics bool) Mem {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	mem := Mem{
		At:         time.Now(),
		MemStats:   ms,
		Native:     memreclaim.Native(),
		GC:         gcKnobs(&ms),
		Goroutines: runtime.NumGoroutine(),
	}
	if withMetrics {
		mem.Metrics = ReadMetrics()
	}
	if topSites != 0 {
		sites := memreclaim.HeapSites(topSites)
		mem.HeapSites = &sites
	}
	return mem
}

// ReadMetrics reads every runtime/metrics sample: name, kind and value, a
// histogram as its buckets. No stop-the-world.
func ReadMetrics() []Metric {
	descs := metrics.All()
	out := make([]Metric, 0, len(descs))
	samples := make([]metrics.Sample, len(descs))
	for i := range descs {
		samples[i].Name = descs[i].Name
	}
	metrics.Read(samples)
	for i, s := range samples {
		m := Metric{Name: s.Name}
		switch samples[i].Value.Kind() {
		case metrics.KindUint64:
			m.Kind, m.Value = "uint64", float64(s.Value.Uint64())
		case metrics.KindFloat64:
			m.Kind, m.Value = "float64", s.Value.Float64()
		case metrics.KindFloat64Histogram:
			h := s.Value.Float64Histogram()
			m.Kind = "histogram"
			for j, c := range h.Counts {
				m.Count += uint64(c)
				if c == 0 {
					continue
				}
				upper := 0.0 // the bucket after the last bound is +Inf
				if j < len(h.Buckets) {
					upper = h.Buckets[j]
				}
				m.Buckets = append(m.Buckets, MBucket{Upper: upper, Count: uint64(c)})
				m.Sum += upper * float64(c)
			}
		default:
			m.Kind = "bad"
		}
		out = append(out, m)
	}
	return out
}

// gcKnobs renders the GC settings and the last cycles from MemStats' ring.
func gcKnobs(ms *runtime.MemStats) GC {
	// GCPercent is a read; debug.SetGCPercent(-1) would switch the collector
	// off (see memreclaim/gcpercent.go).
	pct := memreclaim.GCPercent()
	gc := GC{
		GOGC:          pct,
		GCOff:         pct < 0,
		MemLimitBytes: MemLimit(),
		NumGC:         ms.NumGC,
		LastGC:        time.Unix(0, int64(ms.LastGC)),
		PauseTotalNs:  ms.PauseTotalNs,
		GCCPUFraction: ms.GCCPUFraction,
	}
	n := int(ms.NumGC)
	if n > 256 {
		n = 256
	}
	gc.Pauses = make([]GCPause, 0, n)
	for i := 0; i < n; i++ {
		idx := (int(ms.NumGC) - 1 - i) % 256
		if idx < 0 {
			idx += 256
		}
		ended := time.Unix(0, int64(ms.PauseEnd[idx]))
		gc.Pauses = append(gc.Pauses, GCPause{N: ms.NumGC - uint32(i), Ended: ended, PauseNs: ms.PauseNs[idx]})
	}
	return gc
}

// GCNow forces a GC plus FreeOSMemory and returns the reading before and
// after. An operator action, not a reading: it stops the world twice.
func GCNow() (before, after memreclaim.Snapshot) {
	before = memreclaim.Take()
	memreclaim.ReclaimNow()
	after = memreclaim.Take()
	return before, after
}

// MemLimit is the live soft memory limit (GOMEMLIMIT) in bytes,
// math.MaxInt64 when unlimited. It is a read-only query: the runtime treats a
// negative input as "do not adjust" and returns the current value.
func MemLimit() int64 {
	return debug.SetMemoryLimit(-1)
}

// SetMemLimit changes the runtime's soft memory limit (GOMEMLIMIT) live.
// bytes < 0 lifts the limit (back to math.MaxInt64); the return is the
// previous and the new value as the runtime rounded it.
func SetMemLimit(bytes int64) (prev, now int64) {
	if bytes < 0 {
		bytes = int64(^uint64(0) >> 1)
	}
	prev = debug.SetMemoryLimit(bytes)
	now = MemLimit()
	return prev, now
}

// --- Goroutines -------------------------------------------------------------------

// GoroutineSummary aggregates the goroutine profile: the count, the states,
// the labels (seat=<name>, go=<name>), the most common stacks and the
// longest waits. The profile render stops the world for its duration.
type GoroutineSummary struct {
	At      time.Time      `json:"at"`
	Total   int            `json:"total"`
	ByState map[string]int `json:"byState"`
	ByLabel map[string]int `json:"byLabel"`
	// KeepAlive counts the net/http keep-alive connection loops (persistConn
	// read/write loops) - the transport's idle-connection pool, which inherits
	// the label of the goroutine that opened the connection. They are not
	// workers: a label with 38 "goroutines" may be 19 idle sockets.
	KeepAlive        int               `json:"keepAlive"`
	KeepAliveByLabel map[string]int    `json:"keepAliveByLabel,omitempty"`
	Stacks           []GoroutineFamily `json:"stacks"`
	Waits            []GoroutineWait   `json:"waits"`
}

// GoroutineFamily is a stack signature (the first non-runtime frames) with
// the goroutines that share it.
type GoroutineFamily struct {
	Frames []string `json:"frames"`
	Count  int      `json:"count"`
	Labels []string `json:"labels,omitempty"`
}

// GoroutineWait is one of the longest waits: the state, how long, the
// goroutine and its top frame.
type GoroutineWait struct {
	ID     uint64   `json:"id"`
	State  string   `json:"state"`
	WaitNs uint64   `json:"waitNs"`
	Top    string   `json:"top"`
	Labels []string `json:"labels,omitempty"`
}

var (
	goroutineHeader = regexp.MustCompile(`^goroutine (\d+) \[([^\]]*)\](?: \{(.*)\})?:`)
	waitRe          = regexp.MustCompile(`, (\d+) (minutes?|hours?|seconds?)$`)
	runtimeFrame    = regexp.MustCompile(`^(runtime\.|sync\.|internal/|net/netpoll|syscall\.)`)
	// keepAliveFrame marks a net/http keep-alive connection loop (the
	// transport's idle pool) in a goroutine's stack.
	keepAliveFrame = "net/http.(*persistConn)."
)

// GoroutineDump is the raw goroutine profile text (debug 1: stacks; 2:
// stacks with wait times). It stops the world while every stack is rendered.
func GoroutineDump(debugLevel int) ([]byte, error) {
	ensureTracebackLabels()
	var buf bytes.Buffer
	if err := pprof.Lookup("goroutine").WriteTo(&buf, debugLevel); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Goroutines summarizes the goroutine profile (see GoroutineSummary).
func Goroutines() GoroutineSummary {
	raw, err := GoroutineDump(2)
	if err != nil {
		return GoroutineSummary{At: time.Now()}
	}
	sum := ParseGoroutines(raw)
	if len(sum.ByLabel) == 0 {
		// The text dump printed no labels (a Go 1.26 runtime under the
		// module's default): the protobuf profile has them on every version.
		if pg, ok := goroutineProtoSummary(); ok {
			sum.applyProto(pg)
		}
	}
	return sum
}

// protoGoroutines is what the protobuf goroutine profile adds over a
// label-less text dump.
type protoGoroutines struct {
	byLabel          map[string]int
	keepAlive        int
	keepAliveByLabel map[string]int
	stacks           []GoroutineFamily
}

func (sum *GoroutineSummary) applyProto(pg protoGoroutines) {
	sum.ByLabel = pg.byLabel
	sum.KeepAlive = pg.keepAlive
	sum.KeepAliveByLabel = pg.keepAliveByLabel
	if len(pg.stacks) > 0 {
		sum.Stacks = pg.stacks
	}
}

// goroutineProtoSummary reads the goroutine profile in its protobuf form
// (debug=0): the one form that carries pprof labels on every Go version. The
// text form prints them only while the runtime's tracebacklabels knob is on,
// and Go 1.27 both turned it on by default and made it live, while the 1.26
// runtime the module is pinned to reads it at process start only - so under
// the go.mod toolchain (CI) the text has no labels and the per-label counts,
// the keep-alive loops and the labelled stack families come from here.
func goroutineProtoSummary() (protoGoroutines, bool) {
	var buf bytes.Buffer
	if err := pprof.Lookup("goroutine").WriteTo(&buf, 0); err != nil {
		return protoGoroutines{}, false
	}
	prof, err := profile.Parse(&buf)
	if err != nil {
		return protoGoroutines{}, false
	}
	pg := protoGoroutines{byLabel: map[string]int{}, keepAliveByLabel: map[string]int{}}
	families := map[string]*GoroutineFamily{}
	for _, s := range prof.Sample {
		frames, keepAlive := protoFrames(s.Location)
		labels := protoLabels(s.Label)
		for _, l := range labels {
			pg.byLabel[l]++
		}
		if keepAlive {
			pg.keepAlive++
			for _, l := range labels {
				pg.keepAliveByLabel[l]++
			}
		}
		key := strings.Join(frames, "|")
		f, ok := families[key]
		if !ok {
			f = &GoroutineFamily{Frames: frames, Labels: labels}
			families[key] = f
		}
		f.Count++
	}
	pg.stacks = make([]GoroutineFamily, 0, len(families))
	for _, f := range families {
		pg.stacks = append(pg.stacks, *f)
	}
	sort.Slice(pg.stacks, func(i, j int) bool {
		if pg.stacks[i].Count != pg.stacks[j].Count {
			return pg.stacks[i].Count > pg.stacks[j].Count
		}
		return pg.stacks[i].Frames[0] < pg.stacks[j].Frames[0]
	})
	if len(pg.stacks) > 40 {
		pg.stacks = pg.stacks[:40]
	}
	return pg, true
}

// protoFrames renders a protobuf sample's locations the way the text dump
// does: the innermost frame first (an inlined call is one location with its
// chain expanded), runtime frames skipped after the first, file:line on each,
// at most six - the same family key as ParseGoroutines, so the two forms
// agree. keepAlive says whether the stack is an HTTP keep-alive loop.
func protoFrames(locs []*profile.Location) (frames []string, keepAlive bool) {
	for _, loc := range locs {
		if loc == nil {
			continue
		}
		for _, ln := range loc.Line {
			if ln.Function == nil || ln.Function.Name == "" {
				continue
			}
			fn := ln.Function.Name
			if strings.HasPrefix(fn, keepAliveFrame) {
				keepAlive = true
			}
			if len(frames) >= 6 || (runtimeFrame.MatchString(fn) && len(frames) > 0) {
				continue
			}
			frame := fn
			if ln.Function.Filename != "" {
				frame += " @ " + ln.Function.Filename + ":" + strconv.FormatInt(ln.Line, 10)
			}
			frames = append(frames, frame)
		}
	}
	return frames, keepAlive
}

// protoLabels flattens a sample's label map into the "k=v" pairs the text
// form shows, keys in order.
func protoLabels(lbl map[string][]string) []string {
	if len(lbl) == 0 {
		return nil
	}
	keys := make([]string, 0, len(lbl))
	for k := range lbl {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(lbl))
	for _, k := range keys {
		for _, v := range lbl[k] {
			out = append(out, k+"="+v)
		}
	}
	return out
}

// ParseGoroutines turns the goroutine profile text (debug=2) into the
// summary. Records are separated by blank lines:
//
//	goroutine 5 [chan receive, 33 minutes] {go: "tui2-backend-turn", seat: ggcode}:
//	pkg.Func(...)
//		/file.go:15 +0x24
//	created by main.main in goroutine 1
//		/file.go:14 +0x148
func ParseGoroutines(raw []byte) GoroutineSummary {
	sum := GoroutineSummary{At: time.Now(), ByState: map[string]int{}, ByLabel: map[string]int{}, KeepAliveByLabel: map[string]int{}}
	families := map[string]*GoroutineFamily{}
	waits := make([]GoroutineWait, 0, 64)
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
	var (
		cur       *GoroutineWait
		frames    []string
		labels    []string
		lastTop   string
		decorated int
		inFrames  bool
		keepAlive bool
		flush     func()
	)
	flush = func() {
		if cur == nil {
			return
		}
		sum.Total++
		sum.ByState[cur.State]++
		for _, l := range labels {
			sum.ByLabel[l]++
		}
		if keepAlive {
			sum.KeepAlive++
			for _, l := range labels {
				sum.KeepAliveByLabel[l]++
			}
		}
		key := strings.Join(frames, "|")
		f, ok := families[key]
		if !ok {
			f = &GoroutineFamily{Frames: append([]string(nil), frames...), Labels: append([]string(nil), labels...)}
			families[key] = f
		}
		f.Count++
		cur.Top = lastTop
		waits = append(waits, *cur)
		cur, frames, labels, lastTop, keepAlive = nil, nil, nil, "", false
		decorated = -1
	}
	for sc.Scan() {
		line := sc.Text()
		if m := goroutineHeader.FindStringSubmatch(line); m != nil {
			flush()
			id, _ := strconv.ParseUint(m[1], 10, 64)
			state := m[2]
			var waitNs uint64
			if w := waitRe.FindStringSubmatch(state); w != nil {
				state = strings.TrimSuffix(state, ", "+w[1]+" "+w[2])
				n, _ := strconv.ParseFloat(w[1], 64)
				switch w[2] {
				case "minutes", "minute":
					waitNs = uint64(n * float64(time.Minute))
				case "hours", "hour":
					waitNs = uint64(n * float64(time.Hour))
				default:
					waitNs = uint64(n * float64(time.Second))
				}
			}
			cur = &GoroutineWait{ID: id, State: state, WaitNs: waitNs}
			frames, labels, lastTop, decorated, keepAlive = nil, nil, "", -1, false
			for _, kv := range splitLabels(m[3]) {
				labels = append(labels, kv)
			}
			inFrames = false
			continue
		}
		if cur == nil {
			continue
		}
		if strings.HasPrefix(line, "# labels:") || strings.HasPrefix(line, "#\t") || strings.HasPrefix(line, "# ") {
			// debug=1 aggregated form: labels and frames as "#" comment lines.
			if strings.HasPrefix(line, "# labels:") {
				labels = splitLabels(strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "# labels:")), "{}"))
			}
			continue
		}
		if strings.HasPrefix(line, "created by ") {
			inFrames = false
			continue
		}
		if trimmed := strings.TrimSpace(line); trimmed != "" && !strings.HasPrefix(line, "\t") {
			// A function line: "pkg.Func(args)". The argument list is the last
			// "(...)" (a receiver type carries its own parentheses). Keep the
			// first non-runtime frames as the family key; a pure-runtime
			// goroutine keeps its first frame so it still has a key.
			fn := trimmed
			if strings.HasPrefix(fn, keepAliveFrame) {
				keepAlive = true
			}
			if i := strings.LastIndex(fn, "("); i > 0 {
				fn = fn[:i]
			}
			if lastTop == "" {
				lastTop = fn
			}
			decorated = -1
			if len(frames) < 6 && (!runtimeFrame.MatchString(fn) || len(frames) == 0) {
				frames = append(frames, fn)
				decorated = len(frames) - 1
			}
			inFrames = true
			continue
		}
		if inFrames && strings.HasPrefix(line, "\t") {
			// The file line under a function line: file:line for the frame.
			if flds := strings.Fields(strings.TrimSpace(line)); decorated >= 0 && len(flds) >= 1 && strings.Contains(flds[0], ".go:") {
				frames[decorated] = frames[decorated] + " @ " + flds[0]
				decorated = -1
			}
		}
	}
	flush()
	// Top families by count, top waits by wait time.
	sum.Stacks = make([]GoroutineFamily, 0, len(families))
	for _, f := range families {
		sum.Stacks = append(sum.Stacks, *f)
	}
	sort.Slice(sum.Stacks, func(i, j int) bool {
		if sum.Stacks[i].Count != sum.Stacks[j].Count {
			return sum.Stacks[i].Count > sum.Stacks[j].Count
		}
		return sum.Stacks[i].Frames[0] < sum.Stacks[j].Frames[0]
	})
	if len(sum.Stacks) > 40 {
		sum.Stacks = sum.Stacks[:40]
	}
	sort.Slice(waits, func(i, j int) bool { return waits[i].WaitNs > waits[j].WaitNs })
	if len(waits) > 20 {
		waits = waits[:20]
	}
	sum.Waits = waits
	return sum
}

// splitLabels parses `{go: "tui2-backend-turn", seat: ggcode}` into
// "go=tui2-backend-turn" pairs.
func splitLabels(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	out := []string{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if i := strings.Index(part, ":"); i > 0 {
			k, v := strings.TrimSpace(part[:i]), strings.Trim(strings.TrimSpace(part[i+1:]), `"`)
			out = append(out, k+"="+v)
		} else if part != "" {
			out = append(out, strings.Trim(part, `"`))
		}
	}
	return out
}

// --- Profiles -------------------------------------------------------------------

// ProfileNames are the profiles the runtime can write on demand.
var ProfileNames = []string{"block", "goroutine", "heap", "mutex", "threadcreate", "allocs"}

// WriteProfile writes a named profile to w. debug > 0 writes the text form
// (debug=2 the most verbose), 0 the pprof protobuf (gzip when name is
// heap/allocs via WriteHeapProfile is NOT used; pprof.Lookup writes the raw
// protobuf - go tool pprof reads both).
func WriteProfile(w io.Writer, name string, debugLevel int) error {
	p := pprof.Lookup(name)
	if p == nil {
		return fmt.Errorf("unknown profile %q (have %s)", name, strings.Join(ProfileNames, ", "))
	}
	return p.WriteTo(w, debugLevel)
}

// WriteCPUProfile samples the CPU for seconds and writes the pprof protobuf
// to w. The runtime's sampling profiler runs for that long: a few percent
// of CPU. seconds is clamped to [1, 300].
func WriteCPUProfile(w io.Writer, seconds int) error {
	if seconds < 1 {
		seconds = 1
	}
	if seconds > 300 {
		seconds = 300
	}
	if err := pprof.StartCPUProfile(w); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(seconds)*time.Second)
	defer cancel()
	<-ctx.Done()
	pprof.StopCPUProfile()
	return nil
}

// --- Seats ----------------------------------------------------------------------

// Seat is one agent hosted in the process (a Room member or the home
// agent): what it is, and what it owns and can size. The heap is shared by
// every seat and is attributed by allocation site (HeapSites), not by seat;
// a seat's goroutines carry its label and are counted here.
type Seat struct {
	Name       string            `json:"name"`
	Role       string            `json:"role,omitempty"`
	Workspace  string            `json:"workspace,omitempty"`
	SessionID  string            `json:"sessionId,omitempty"`
	Model      string            `json:"model,omitempty"`
	Status     string            `json:"status,omitempty"`
	Busy       bool              `json:"busy"`
	Goroutines int               `json:"goroutines"` // goroutines labelled seat=<name>
	Transcript SeatSize          `json:"transcript"` // the panel's entries, in memory
	Ring       SeatSize          `json:"ring"`       // the agent's transcript memory (events)
	Jobs       SeatJobs          `json:"jobs"`       // background command jobs
	ImageCache SeatImageCache    `json:"imageCache"`
	Tools      int               `json:"tools"`              // registered tools
	Context    SeatContext       `json:"context"`            // the model context window as last reported
	Observed   map[string]uint64 `json:"observed,omitempty"` // anything else the seat sized (name -> bytes)
}

// SeatSize is a count of items and their bytes.
type SeatSize struct {
	Items int    `json:"items"`
	Bytes uint64 `json:"bytes"`
}

// SeatJobs is the seat's background command jobs: how many run and how
// much output they hold in memory.
type SeatJobs struct {
	Running       int    `json:"running"`
	BufferedLines int    `json:"bufferedLines"`
	BufferedBytes uint64 `json:"bufferedBytes"`
}

// SeatImageCache is the decoded-pixel and encoded-payload caches.
type SeatImageCache struct {
	Entries      int   `json:"entries"`
	DecodedBytes int64 `json:"decodedBytes"`
	EncodedBytes int64 `json:"encodedBytes"`
}

// SeatContext is the context window as the backend last reported it.
type SeatContext struct {
	UsedTokens        int `json:"usedTokens"`
	WindowTokens      int `json:"windowTokens"`
	InputTokens       int `json:"inputTokens"`
	OutputTokens      int `json:"outputTokens"`
	CacheReadTokens   int `json:"cacheReadTokens"`
	CacheWriteTokens  int `json:"cacheWriteTokens"`
	PromptTokensTotal int `json:"promptTokensTotal"`
}

// Measurer reports one seat's reading when asked. Implementations take it
// at call time from what they own (atomics, locks); nothing is cached.
type Measurer interface {
	ObserveSeat() Seat
}

// MeasurerFunc adapts a function to Measurer.
type MeasurerFunc func() Seat

func (f MeasurerFunc) ObserveSeat() Seat { return f() }

// Registry holds the process's seats by name.
type Registry struct {
	mu    sync.RWMutex
	seats map[string]Measurer
	order []string
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{seats: map[string]Measurer{}} }

// Register adds or replaces a seat's measurer; order of registration is
// kept for a stable listing.
func (r *Registry) Register(name string, m Measurer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.seats[name]; !ok {
		r.order = append(r.order, name)
	}
	r.seats[name] = m
}

// Unregister removes a seat (it left).
func (r *Registry) Unregister(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.seats, name)
	for i, n := range r.order {
		if n == name {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
}

// Seats takes every seat's reading now, in registration order. A panicking
// measurer reports the panic instead of taking the process down.
func (r *Registry) Seats() []Seat {
	r.mu.RLock()
	names := append([]string(nil), r.order...)
	ms := make([]Measurer, 0, len(names))
	for _, n := range names {
		ms = append(ms, r.seats[n])
	}
	r.mu.RUnlock()
	out := make([]Seat, 0, len(ms))
	for i, m := range ms {
		out = append(out, safeSeat(names[i], m))
	}
	return out
}

func safeSeat(name string, m Measurer) (s Seat) {
	defer func() {
		if rec := recover(); rec != nil {
			s = Seat{Name: name, Status: fmt.Sprintf("measurer panicked: %v", rec)}
		}
	}()
	s = m.ObserveSeat()
	if s.Name == "" {
		s.Name = name
	}
	return s
}

// --- Snapshot ----------------------------------------------------------------------

// Build is the ggcode version the process runs (version.Display()), set by
// the binary at startup; empty in tests and tools.
var Build string

// Snapshot is one poll's complete reading: the process memory, the seats
// and (unless skipped) the goroutine summary.
type Snapshot struct {
	PID       int               `json:"pid"`
	At        time.Time         `json:"at"`
	GoVersion string            `json:"goVersion"`
	Build     string            `json:"build,omitempty"`
	Mem       Mem               `json:"mem"`
	Seats     []Seat            `json:"seats"`
	Goroutine *GoroutineSummary `json:"goroutines,omitempty"`
}

// SnapshotOptions selects what Take reads: the two optional parts are the
// costlier ones (the goroutine profile stops the world to render stacks;
// the metrics series are the bulk of the JSON).
type SnapshotOptions struct {
	Goroutines bool
	Metrics    bool
}

// Take builds the complete snapshot (goroutines and metrics included).
func Take(withGoroutines bool, seats []Seat) Snapshot {
	return TakeWith(SnapshotOptions{Goroutines: withGoroutines, Metrics: true}, seats)
}

// TakeWith builds the snapshot with the optional parts selected.
func TakeWith(o SnapshotOptions, seats []Seat) Snapshot {
	snap := Snapshot{PID: os.Getpid(), At: time.Now(), GoVersion: runtime.Version(), Build: Build, Mem: ReadMemOpts(0, o.Metrics), Seats: seats}
	if o.Goroutines {
		g := Goroutines()
		snap.Goroutine = &g
		if snap.Seats != nil {
			for i := range snap.Seats {
				snap.Seats[i].Goroutines = g.ByLabel["seat="+snap.Seats[i].Name]
			}
		}
	}
	return snap
}

// URLs lists the pprof commands an operator runs against the server.
func URLs(base string) []string {
	var out []string
	for _, n := range ProfileNames {
		out = append(out, "go tool pprof http://"+base+"/api/observe/profile?name="+n)
	}
	out = append(out, "go tool pprof http://"+base+"/api/observe/profile?name=cpu&seconds=30")
	return out
}
