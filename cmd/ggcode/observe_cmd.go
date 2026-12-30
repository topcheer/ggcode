package main

// observe_cmd.go: ggcode observe - the fine-grained, real-time performance
// and memory reading of a running ggcode process, from outside.
//
// Every number is read from the live runtime at request time (the process's
// WebUI server /api/observe routes, found through ~/.ggcode/run and
// authenticated with its token), so a poller picks any interval:
//
//	ggcode observe                              every instance, one quick reading each
//	ggcode observe get [pid|workspace]          one complete reading (goroutines included)
//	ggcode observe get 21090 -i 500ms           streamed, one line per tick, any interval
//	ggcode observe get 21090 -i 1s --json       raw JSON per tick for a script
//	ggcode observe mem 21090 --top 20           MemStats + runtime/metrics + GC + top heap sites
//	ggcode observe heap 21090 --top 20          the heap by allocation site
//	ggcode observe heap 21090 --profile -o heap.pb   for go tool pprof (no forced GC)
//	ggcode observe goroutines 21090            states, labels (seat=, go=), stacks, longest waits
//	ggcode observe goroutines 21090 --debug 2  the raw dump
//	ggcode observe seats 21090                 each hosted agent, sized
//	ggcode observe profile 21090 --name cpu --seconds 30 -o cpu.pb
//	ggcode observe gc 21090                    force a reclaim (before/after)
//	ggcode observe memlimit 21090 --bytes 4GiB live GOMEMLIMIT
//
// Cost on the observed process: mem/snapshot are a ~100 µs stop-the-world
// ReadMemStats plus lock-free metrics (fine at any interval); heap sites is
// one profile encode; the goroutine summary stops the world for the stack
// render (milliseconds) - on demand, not in the stream unless --goroutines.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/topcheer/ggcode/internal/memreclaim"
	"github.com/topcheer/ggcode/internal/observe"
	"github.com/topcheer/ggcode/internal/runfile"
	"github.com/topcheer/ggcode/internal/safego"
)

func newObserveCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "observe",
		Short: "Read a running instance's live memory and performance data",
		Long: `Read a running ggcode instance's live memory and performance data from outside.

Every reading is taken by the observed process at request time and served over its
WebUI port (found in ~/.ggcode/run, authenticated with its token): nothing is cached
or sampled on a schedule, so you poll at any interval. With an interval the
reading is streamed (one JSON snapshot per tick).

  ggcode observe                              every instance, one quick reading each
  ggcode observe get [pid|workspace]          one complete reading
  ggcode observe get 21090 -i 500ms           streamed, one line per tick
  ggcode observe get 21090 -i 1s --json       raw JSON per tick
  ggcode observe mem 21090 --top 20           MemStats + runtime/metrics + GC + heap sites
  ggcode observe heap 21090 --top 20          the heap by allocation site
  ggcode observe heap 21090 --profile -o h.pb raw profile for go tool pprof
  ggcode observe goroutines 21090            states, seat=/go= labels, stacks, waits
  ggcode observe seats 21090                 each hosted agent, sized
  ggcode observe profile 21090 --name cpu --seconds 30 -o cpu.pb
  ggcode observe gc 21090                    force a reclaim
  ggcode observe memlimit 21090 --bytes 4GiB live GOMEMLIMIT
  ggcode observe pprof 21090                 the go tool pprof commands

A target is a PID or a workspace path prefix; without one, the current
workspace's instance is used, or the only one running.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObserveList(cmd.OutOrStdout(), observeJSON)
		},
	}
	cmd.AddCommand(newObserveGetCmd())
	cmd.AddCommand(newObserveMemCmd())
	cmd.AddCommand(newObserveHeapCmd())
	cmd.AddCommand(newObserveGoroutinesCmd())
	cmd.AddCommand(newObserveSeatsCmd())
	cmd.AddCommand(newObserveProfileCmd())
	cmd.AddCommand(newObserveGCCmd())
	cmd.AddCommand(newObserveMemLimitCmd())
	cmd.AddCommand(newObservePprofCmd())
	cmd.PersistentFlags().BoolVar(&observeJSON, "json", false, "raw JSON output")
	return cmd
}

var observeJSON bool

// --- instance resolution -----------------------------------------------------------

type instance struct {
	runfile.PortFile
	RSS uint64 `json:"rss"`
}

// instances lists the running instances (dead PIDs filtered) with their RSS.
func instances() ([]instance, error) {
	pfs, err := runfile.ReadAll()
	if err != nil {
		return nil, err
	}
	sort.Slice(pfs, func(i, j int) bool { return pfs[i].PID < pfs[j].PID })
	out := make([]instance, 0, len(pfs))
	for _, pf := range pfs {
		if !processAlive(pf.PID) {
			continue
		}
		out = append(out, instance{PortFile: pf, RSS: rssBytes(pf.PID)})
	}
	return out, nil
}

func processAlive(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	// Signal 0 probes existence without touching the process.
	err = p.Signal(syscall.Signal(0))
	return err == nil || runtime.GOOS == "windows"
}

// rssBytes is the resident set size from the OS (ps); 0 when unavailable.
func rssBytes(pid int) uint64 {
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	kb, err := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return 0
	}
	return kb * 1024
}

// resolveInstance picks the instance for a target: a PID, a workspace path
// prefix, the current workspace, or the only one running.
func resolveInstance(target string) (*instance, error) {
	ins, err := instances()
	if err != nil {
		return nil, err
	}
	if len(ins) == 0 {
		return nil, fmt.Errorf("no running ggcode instance found (none registered in ~/.ggcode/run, or all exited)")
	}
	target = strings.TrimSpace(target)
	if pid, err := strconv.Atoi(target); err == nil && target != "" {
		for i := range ins {
			if ins[i].PID == pid {
				return &ins[i], nil
			}
		}
		return nil, fmt.Errorf("no running instance with PID %d", pid)
	}
	if target != "" {
		var hits []instance
		for _, in := range ins {
			if in.Workspace == target || strings.HasPrefix(in.Workspace, target) || strings.HasPrefix(target, in.Workspace) {
				hits = append(hits, in)
			}
		}
		if len(hits) == 1 {
			return &hits[0], nil
		}
		if len(hits) > 1 {
			return nil, fmt.Errorf("%d instances match %q; use a PID: %s", len(hits), target, pidList(hits))
		}
		return nil, fmt.Errorf("no running instance for workspace %q", target)
	}
	if cwd, err := os.Getwd(); err == nil {
		for i := range ins {
			if ins[i].Workspace == cwd {
				return &ins[i], nil
			}
		}
	}
	if len(ins) == 1 {
		return &ins[0], nil
	}
	return nil, fmt.Errorf("%d instances running; name one by PID or workspace: %s", len(ins), pidList(ins))
}

func pidList(ins []instance) string {
	parts := make([]string, 0, len(ins))
	for _, in := range ins {
		parts = append(parts, fmt.Sprintf("%d (%s)", in.PID, shortPath(in.Workspace)))
	}
	return strings.Join(parts, ", ")
}

// --- HTTP ---------------------------------------------------------------------------

// observeClient is for one-off readings; observeStreamClient never times
// out (a stream runs as long as the poller reads).
var (
	observeClient       = &http.Client{Timeout: 15 * time.Second}
	observeStreamClient = &http.Client{}
)

// observeGet fetches an authenticated /api/observe path (stream=true keeps
// the connection open for SSE).
func (in *instance) do(method, path string, stream bool) (*http.Response, error) {
	req, err := http.NewRequest(method, "http://"+in.Addr+path, nil)
	if err != nil {
		return nil, err
	}
	if in.Token != "" {
		req.Header.Set("Authorization", "Bearer "+in.Token)
	}
	client := observeClient
	if stream {
		client = observeStreamClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("connect %s: %w", in.Addr, err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound && strings.HasPrefix(path, "/api/observe") {
			return nil, fmt.Errorf("the instance answered 404 for %s: it runs a ggcode that predates the observe readings - restart it with the current binary", path)
		}
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return resp, nil
}

func (in *instance) observeGet(path string) (*http.Response, error) {
	return in.do(http.MethodGet, path, false)
}

func (in *instance) observeJSON(path string, v any) error {
	return in.observeJSONMethod(http.MethodGet, path, v)
}

// observePostJSON is for the action routes (gc, memlimit).
func (in *instance) observePostJSON(path string, v any) error {
	return in.observeJSONMethod(http.MethodPost, path, v)
}

func (in *instance) observeJSONMethod(method, path string, v any) error {
	resp, err := in.do(method, path, false)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(v)
}

func (in *instance) quickSnapshot() (*observe.Snapshot, error) {
	var snap observe.Snapshot
	// The table needs the heap, GC and seat counts only: the lightest reading.
	if err := in.observeJSON("/api/observe/snapshot?goroutines=0&metrics=0", &snap); err != nil {
		return nil, err
	}
	return &snap, nil
}

// --- list ---------------------------------------------------------------------------

// readingErr shortens a failed reading for the table: an instance that
// predates /api/observe answers 404.
func readingErr(err error) string {
	if strings.Contains(err.Error(), "predates the observe readings") {
		return "no live readings (older instance; restart it to upgrade)"
	}
	return err.Error()
}

func runObserveList(out io.Writer, jsonOut bool) error {
	ins, err := instances()
	if err != nil {
		return err
	}
	if jsonOut {
		type row struct {
			PID       int               `json:"pid"`
			Workspace string            `json:"workspace"`
			Addr      string            `json:"addr"`
			Alive     bool              `json:"alive"`
			Error     string            `json:"error,omitempty"`
			Snapshot  *observe.Snapshot `json:"snapshot,omitempty"`
		}
		rows := make([]row, 0, len(ins))
		for i := range ins {
			r := row{PID: ins[i].PID, Workspace: ins[i].Workspace, Addr: ins[i].Addr, Alive: true}
			if s, err := ins[i].quickSnapshot(); err != nil {
				r.Error = err.Error()
			} else {
				r.Snapshot = s
			}
			rows = append(rows, r)
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rows)
	}
	if len(ins) == 0 {
		fmt.Fprintln(out, "No running ggcode instance.")
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "PID\tWORKSPACE\tRSS\tFOOTPRINT\tHEAP-INUSE\tHEAP-ALLOC\tSYS\tLIMIT\tGOGC\tGOROUTINES\tSEATS")
	for i := range ins {
		in := &ins[i]
		snap, err := in.quickSnapshot()
		if err != nil {
			fmt.Fprintf(w, "%d\t%s\t%s\t-\t-\t-\t-\t-\t-\t-\t%s\n", in.PID, shortPath(in.Workspace), memreclaim.MiB(in.RSS), readingErr(err))
			continue
		}
		gogc := strconv.Itoa(snap.Mem.GC.GOGC)
		if snap.Mem.GC.GCOff {
			gogc = "off"
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d\t%d\n", in.PID, shortPath(in.Workspace),
			memreclaim.MiB(in.RSS), memreclaim.MiB(snap.Mem.Native.FootprintBytes),
			memreclaim.MiB(snap.Mem.MemStats.HeapInuse), memreclaim.MiB(snap.Mem.MemStats.HeapAlloc),
			memreclaim.MiB(snap.Mem.MemStats.Sys), memLimitStr(snap.Mem.GC.MemLimitBytes),
			gogc, snap.Mem.Goroutines, len(snap.Seats))
	}
	return w.Flush()
}

// --- get / stream ---------------------------------------------------------------------------

func newObserveGetCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "get [pid|workspace]",
		Short: "One complete reading, or a stream at an interval",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target := ""
			if len(args) == 1 {
				target = args[0]
			}
			in, err := resolveInstance(target)
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("interval") {
				return runObserveStream(cmd.OutOrStdout(), in, streamOpts{interval: observeInterval, goroutines: observeGoroutines, metrics: !observeNoMetrics}, observeJSON)
			}
			g := 1
			if observeNoGoroutines {
				g = 0
			}
			m := 1
			if observeNoMetrics {
				m = 0
			}
			var snap observe.Snapshot
			if err := in.observeJSON(fmt.Sprintf("/api/observe/snapshot?goroutines=%d&metrics=%d", g, m), &snap); err != nil {
				return err
			}
			if observeJSON {
				return writeJSONOut(cmd.OutOrStdout(), snap)
			}
			printSnapshot(cmd.OutOrStdout(), in, &snap)
			return nil
		},
	}
	c.Flags().DurationVarP(&observeInterval, "interval", "i", 0, "stream one reading per interval (e.g. 500ms, 2s)")
	c.Flags().BoolVar(&observeGoroutines, "goroutines", false, "include the goroutine summary in each streamed tick (stops the world briefly)")
	c.Flags().BoolVar(&observeNoGoroutines, "no-goroutines", false, "skip the goroutine summary in a single reading")
	c.Flags().BoolVar(&observeNoMetrics, "no-metrics", false, "omit the runtime/metrics series (the bulk of the JSON) - the lightest reading")
	return c
}

var (
	observeInterval     time.Duration
	observeGoroutines   bool
	observeNoGoroutines bool
	observeNoMetrics    bool
)

// streamOpts is what a stream reads per tick.
type streamOpts struct {
	interval   time.Duration
	goroutines bool // include the goroutine summary (stops the world briefly)
	metrics    bool // include the runtime/metrics series (the bulk of the JSON)
}

func runObserveStream(out io.Writer, in *instance, o streamOpts, jsonOut bool) error {
	events, stop, err := in.stream(o)
	if err != nil {
		return err
	}
	defer stop()
	for ev := range events {
		if ev.err != nil {
			return ev.err
		}
		snap := ev.snap
		if jsonOut {
			if err := json.NewEncoder(out).Encode(snap); err != nil {
				return err
			}
			continue
		}
		printSnapshotLine(out, &snap)
		if f, ok := out.(interface{ Flush() }); ok {
			f.Flush()
		}
	}
	return nil
}

type streamEvent struct {
	snap observe.Snapshot
	err  error
}

// stream reads the SSE stream on a goroutine and yields one snapshot per
// tick; stop ends the stream. The channel closes when the server does.
func (in *instance) stream(o streamOpts) (<-chan streamEvent, func(), error) {
	if o.interval < 250*time.Millisecond {
		return nil, nil, fmt.Errorf("interval must be at least 250ms (the stream clamps; pass what you want to poll at)")
	}
	path := fmt.Sprintf("/api/observe/stream?interval=%s&goroutines=%d&metrics=%d", o.interval, boolToInt(o.goroutines), boolToInt(o.metrics))
	resp, err := in.do(http.MethodGet, path, true)
	if err != nil {
		return nil, nil, err
	}
	events := make(chan streamEvent, 1)
	done := make(chan struct{})
	safego.Go("observe.stream", func() {
		defer safego.Recover("observe.stream")
		defer close(events)
		br := bufio.NewReader(resp.Body)
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				if err != io.EOF {
					select {
					case events <- streamEvent{err: err}:
					case <-done:
					}
				}
				return
			}
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			var snap observe.Snapshot
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &snap); err != nil {
				select {
				case events <- streamEvent{err: fmt.Errorf("bad event: %w", err)}:
				case <-done:
				}
				return
			}
			select {
			case events <- streamEvent{snap: snap}:
			case <-done:
				return
			}
		}
	})
	return events, func() { close(done); resp.Body.Close() }, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func writeJSONOut(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// printSnapshotLine is one streamed tick: the numbers that move.
func printSnapshotLine(out io.Writer, s *observe.Snapshot) {
	ms := &s.Mem.MemStats
	gogc := strconv.Itoa(s.Mem.GC.GOGC)
	if s.Mem.GC.GCOff {
		gogc = "off"
	}
	fmt.Fprintf(out, "%s heap %s inuse %s sys %s footprint %s goroutines %d gc #%d gogc %s",
		s.At.Local().Format("15:04:05.000"), memreclaim.MiB(ms.HeapAlloc), memreclaim.MiB(ms.HeapInuse),
		memreclaim.MiB(ms.Sys), memreclaim.MiB(s.Mem.Native.FootprintBytes), s.Mem.Goroutines, ms.NumGC, gogc)
	if s.Goroutine != nil {
		fmt.Fprintf(out, " waits>1s %d", longWaits(s.Goroutine))
	}
	for _, seat := range s.Seats {
		fmt.Fprintf(out, " | %s:%s g%d", seat.Name, seat.Status, seat.Goroutines)
	}
	fmt.Fprintln(out)
}

func longWaits(g *observe.GoroutineSummary) int {
	n := 0
	for _, w := range g.Waits {
		if w.WaitNs > uint64(time.Second) {
			n++
		}
	}
	return n
}

func printSnapshot(out io.Writer, in *instance, s *observe.Snapshot) {
	ms := &s.Mem.MemStats
	fmt.Fprintf(out, "PID:            %d\n", s.PID)
	fmt.Fprintf(out, "Workspace:      %s\n", in.Workspace)
	fmt.Fprintf(out, "Build:          %s (%s)\n", s.Build, s.GoVersion)
	fmt.Fprintf(out, "At:             %s\n", s.At.Local().Format(time.RFC3339Nano))
	fmt.Fprintf(out, "RSS:            %s\n", memreclaim.MiB(rssBytes(s.PID)))
	fmt.Fprintf(out, "Footprint:      %s (darwin phys_footprint)\n", memreclaim.MiB(s.Mem.Native.FootprintBytes))
	fmt.Fprintf(out, "Native malloc:  %s in %d nodes\n", memreclaim.MiB(s.Mem.Native.MallocBytes), s.Mem.Native.MallocNodes)
	fmt.Fprintf(out, "\nGo heap:\n")
	fmt.Fprintf(out, "  HeapAlloc     %s   HeapInuse %s   HeapIdle %s   HeapReleased %s\n",
		memreclaim.MiB(ms.HeapAlloc), memreclaim.MiB(ms.HeapInuse), memreclaim.MiB(ms.HeapIdle), memreclaim.MiB(ms.HeapReleased))
	fmt.Fprintf(out, "  HeapSys       %s   StackInuse %s   Sys %s\n", memreclaim.MiB(ms.HeapSys), memreclaim.MiB(ms.StackInuse), memreclaim.MiB(ms.Sys))
	fmt.Fprintf(out, "  Objects       %d   TotalAlloc %s   Mallocs %d   Frees %d\n", ms.HeapObjects, memreclaim.MiB(ms.TotalAlloc), ms.Mallocs, ms.Frees)
	fmt.Fprintf(out, "\nGC:\n")
	gogc := strconv.Itoa(s.Mem.GC.GOGC)
	if s.Mem.GC.GCOff {
		gogc = "off (the collector is NOT running)"
	}
	fmt.Fprintf(out, "  GOGC          %s\n", gogc)
	fmt.Fprintf(out, "  MemLimit      %s\n", memLimitStr(s.Mem.GC.MemLimitBytes))
	fmt.Fprintf(out, "  Cycles        %d   last %s   total pause %s   GC CPU %.2f%%\n",
		ms.NumGC, ago(s.Mem.GC.LastGC), time.Duration(ms.PauseTotalNs), ms.GCCPUFraction*100)
	if len(s.Mem.GC.Pauses) > 0 {
		fmt.Fprintf(out, "  Recent pauses %s\n", pausesStr(s.Mem.GC.Pauses, 8))
	}
	fmt.Fprintf(out, "  NextGC        %s   LastGCHeapLive %s\n", memreclaim.MiB(ms.NextGC), memreclaim.MiB(ms.HeapAlloc))
	fmt.Fprintf(out, "\nGoroutines:     %d\n", s.Mem.Goroutines)
	if s.Goroutine != nil {
		printGoroutineSummary(out, s.Goroutine, 10)
	}
	printSeats(out, s.Seats)
	fmt.Fprintf(out, "\nruntime/metrics: %d series (ggcode observe mem %d --json)\n", len(s.Mem.Metrics), s.PID)
}

func ago(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := time.Since(t)
	return d.Truncate(time.Second).String() + " ago"
}

func pausesStr(ps []observe.GCPause, n int) string {
	parts := make([]string, 0, min(n, len(ps)))
	for i, p := range ps {
		if i >= n {
			break
		}
		parts = append(parts, fmt.Sprintf("#%d %s", p.N, time.Duration(p.PauseNs).Truncate(time.Microsecond)))
	}
	return strings.Join(parts, "  ")
}

func printGoroutineSummary(out io.Writer, g *observe.GoroutineSummary, top int) {
	states := make([]string, 0, len(g.ByState))
	for st, n := range g.ByState {
		states = append(states, fmt.Sprintf("%s=%d", st, n))
	}
	sort.Strings(states)
	fmt.Fprintf(out, "  states:       %s\n", strings.Join(states, " "))
	labels := make([]string, 0, len(g.ByLabel))
	for l, n := range g.ByLabel {
		labels = append(labels, fmt.Sprintf("%s=%d", l, n))
	}
	sort.Strings(labels)
	if len(labels) > 0 {
		fmt.Fprintf(out, "  labels:       %s\n", strings.Join(labels, " "))
	}
	if g.KeepAlive > 0 {
		// The label counts include the HTTP keep-alive connection loops, which
		// inherit the label of the goroutine that opened the socket; say so,
		// or a 35-peer LAN looks like a leak of 140 "sendPresence" workers.
		ka := make([]string, 0, len(g.KeepAliveByLabel))
		for l, n := range g.KeepAliveByLabel {
			ka = append(ka, fmt.Sprintf("%s=%d", l, n))
		}
		sort.Strings(ka)
		fmt.Fprintf(out, "  keep-alive:   %d HTTP idle-connection loops (not workers; %d workers total)", g.KeepAlive, g.Total-g.KeepAlive)
		if len(ka) > 0 {
			fmt.Fprintf(out, ": %s", strings.Join(ka, " "))
		}
		fmt.Fprintln(out)
	}
	fmt.Fprintf(out, "  top stacks:\n")
	for i, f := range g.Stacks {
		if i >= top {
			break
		}
		fmt.Fprintf(out, "    %4d  %s\n", f.Count, strings.Join(f.Frames, " > "))
	}
	if len(g.Waits) > 0 && g.Waits[0].WaitNs > 0 {
		fmt.Fprintf(out, "  longest waits:\n")
		for i, w := range g.Waits {
			if i >= 5 || w.WaitNs == 0 {
				break
			}
			lbl := ""
			if len(w.Labels) > 0 {
				lbl = " [" + strings.Join(w.Labels, " ") + "]"
			}
			fmt.Fprintf(out, "    g%-5d %-18s %8s  %s%s\n", w.ID, w.State, (time.Duration(w.WaitNs)).Truncate(time.Second), w.Top, lbl)
		}
	}
}

func printSeats(out io.Writer, seats []observe.Seat) {
	if len(seats) == 0 {
		return
	}
	fmt.Fprintf(out, "\nSeats (%d):\n", len(seats))
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "  NAME\tROLE\tSTATUS\tGOROUTINES\tTRANSCRIPT\tRING\tJOBS\tIMAGE CACHE\tCONTEXT\tSESSION")
	for _, s := range seats {
		ctx := "-"
		if s.Context.WindowTokens > 0 {
			ctx = fmt.Sprintf("%d/%dk (%d%%)", s.Context.UsedTokens/1000, s.Context.WindowTokens/1000, 100*s.Context.UsedTokens/s.Context.WindowTokens)
		}
		jobs := "-"
		if s.Jobs.Running > 0 || s.Jobs.BufferedBytes > 0 {
			jobs = fmt.Sprintf("%d running, %s buffered", s.Jobs.Running, memreclaim.MiB(s.Jobs.BufferedBytes))
		}
		img := "-"
		if s.ImageCache.Entries > 0 {
			img = fmt.Sprintf("%d entries, %s", s.ImageCache.Entries, memreclaim.MiB(uint64(s.ImageCache.DecodedBytes+s.ImageCache.EncodedBytes)))
		}
		fmt.Fprintf(w, "  %s\t%s\t%s\t%d\t%d / %s\t%d / %s\t%s\t%s\t%s\t%s\n", s.Name, s.Role, statusLabel(s),
			s.Goroutines, s.Transcript.Items, memreclaim.MiB(s.Transcript.Bytes), s.Ring.Items, memreclaim.MiB(s.Ring.Bytes),
			jobs, img, ctx, truncate(s.SessionID, 8))
	}
	w.Flush()
}

func statusLabel(s observe.Seat) string {
	if s.Busy {
		return "working"
	}
	if s.Status != "" {
		return s.Status
	}
	return "idle"
}

// --- mem / heap / goroutines / seats ----------------------------------------------

func newObserveMemCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "mem [pid|workspace]",
		Short: "MemStats + every runtime/metrics series + GC (and top heap sites with --top)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := resolveInstance(arg(args, 0))
			if err != nil {
				return err
			}
			var mem observe.Mem
			if err := in.observeJSON(fmt.Sprintf("/api/observe/mem?top=%d", observeTop), &mem); err != nil {
				return err
			}
			if observeJSON {
				return writeJSONOut(cmd.OutOrStdout(), mem)
			}
			printSnapshot(cmd.OutOrStdout(), in, &observe.Snapshot{PID: in.PID, At: mem.At, Mem: mem})
			if mem.HeapSites != nil {
				printHeapSites(cmd.OutOrStdout(), mem.HeapSites)
			}
			return nil
		},
	}
	c.Flags().IntVar(&observeTop, "top", 0, "also report the top N heap allocation sites")
	return c
}

var observeTop int

func arg(args []string, i int) string {
	if len(args) > i {
		return args[i]
	}
	return ""
}

func printHeapSites(out io.Writer, h *memreclaim.HeapSitesResult) {
	fmt.Fprintf(out, "\nHeap by allocation site (sampled, rate %d; %d sites shown, tail %d):\n", h.SampleRate, len(h.Top), h.Tail.Sites)
	fmt.Fprintf(out, "  %12s %10s  %s\n", "IN-USE", "LIVE OBJ", "SITE")
	for i, s := range h.Top {
		if i >= 25 {
			break
		}
		fmt.Fprintf(out, "  %12s %10d  %s\n", memreclaim.MiB(s.InuseBytes), s.LiveObjects, s.Function)
		if s.Caller != "" && s.Caller != s.Function {
			fmt.Fprintf(out, "  %12s %10s      <- %s\n", "", "", s.Caller)
		}
	}
	fmt.Fprintf(out, "  (alloc-space view and the raw numbers: --json; go tool pprof: ggcode observe heap --profile)\n")
}

func newObserveHeapCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "heap [pid|workspace]",
		Short: "The heap by allocation site, or the raw profile for go tool pprof",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := resolveInstance(arg(args, 0))
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("profile") {
				return saveProfile(cmd.OutOrStdout(), in, fmt.Sprintf("/api/observe/heap?profile=1&gc=%d", boolToInt(observeForceGC)), observeOut)
			}
			var sites memreclaim.HeapSitesResult
			if err := in.observeJSON(fmt.Sprintf("/api/observe/heap?top=%d", observeTop), &sites); err != nil {
				return err
			}
			if observeJSON {
				return writeJSONOut(cmd.OutOrStdout(), sites)
			}
			printHeapSites(cmd.OutOrStdout(), &sites)
			return nil
		},
	}
	c.Flags().IntVar(&observeTop, "top", 20, "top N sites (0 = every site)")
	c.Flags().BoolVar(&observeProfile, "profile", false, "download the raw pprof heap profile instead")
	c.Flags().StringVarP(&observeOut, "out", "o", "", "write the profile to this file (default stdout)")
	c.Flags().BoolVar(&observeForceGC, "gc", false, "run a GC before taking the heap profile (default off: no forced GC)")
	return c
}

var (
	observeProfile  bool
	observeOut      string
	observeForceGC  bool
	observeProfName string
	observeSeconds  int
	observeDebug    int
)

func saveProfile(out io.Writer, in *instance, path, dest string) error {
	resp, err := in.observeGet(path)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var w io.Writer = out
	if dest != "" && dest != "-" {
		f, err := os.Create(dest)
		if err != nil {
			return err
		}
		defer f.Close()
		w = f
	}
	n, err := io.Copy(w, resp.Body)
	if err != nil {
		return err
	}
	if dest != "" && dest != "-" {
		fmt.Fprintf(out, "wrote %s (%s) for PID %d\n", dest, memreclaim.MiB(uint64(n)), in.PID)
		if strings.HasSuffix(dest, ".pb") {
			fmt.Fprintf(out, "go tool pprof -http=: %s\n", dest)
		}
	}
	return nil
}

func newObserveGoroutinesCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "goroutines [pid|workspace]",
		Short: "Goroutine states, seat=/go= labels, common stacks and longest waits",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := resolveInstance(arg(args, 0))
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if observeDebug > 0 {
				resp, err := in.observeGet(fmt.Sprintf("/api/observe/goroutines?debug=%d", observeDebug))
				if err != nil {
					return err
				}
				defer resp.Body.Close()
				_, err = io.Copy(out, resp.Body)
				return err
			}
			var g observe.GoroutineSummary
			if err := in.observeJSON("/api/observe/goroutines", &g); err != nil {
				return err
			}
			if observeJSON {
				return writeJSONOut(out, g)
			}
			fmt.Fprintf(out, "Goroutines: %d (PID %d, %s)\n", g.Total, in.PID, g.At.Local().Format(time.RFC3339))
			printGoroutineSummary(out, &g, observeTop)
			return nil
		},
	}
	c.Flags().IntVar(&observeDebug, "debug", 0, "raw dump: 1 = stacks, 2 = stacks with wait times and labels (labels print only on a Go 1.27+ observed process; the summary always has them)")
	c.Flags().IntVar(&observeTop, "top", 25, "how many stack families to show")
	return c
}

func newObserveSeatsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "seats [pid|workspace]",
		Short: "Every agent hosted in the instance, each sized",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := resolveInstance(arg(args, 0))
			if err != nil {
				return err
			}
			var seats []observe.Seat
			if err := in.observeJSON("/api/observe/seats", &seats); err != nil {
				return err
			}
			if observeJSON {
				return writeJSONOut(cmd.OutOrStdout(), seats)
			}
			printSeats(cmd.OutOrStdout(), seats)
			return nil
		},
	}
}

func newObserveProfileCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "profile [pid|workspace] --name cpu|heap|goroutine|block|mutex|threadcreate|allocs",
		Short: "Download a raw profile for go tool pprof",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := resolveInstance(arg(args, 0))
			if err != nil {
				return err
			}
			if observeProfName == "" {
				return fmt.Errorf("--name is required (cpu, heap, goroutine, block, mutex, threadcreate, allocs)")
			}
			path := fmt.Sprintf("/api/observe/profile?name=%s&debug=%d", observeProfName, observeDebug)
			if observeProfName == "cpu" {
				path += fmt.Sprintf("&seconds=%d", observeSeconds)
			}
			return saveProfile(cmd.OutOrStdout(), in, path, observeOut)
		},
	}
	c.Flags().StringVar(&observeProfName, "name", "", "profile name (cpu needs --seconds)")
	c.Flags().IntVar(&observeSeconds, "seconds", 30, "cpu profile duration (1..300)")
	c.Flags().IntVar(&observeDebug, "debug", 0, "text form (1 or 2) instead of the protobuf")
	c.Flags().StringVarP(&observeOut, "out", "o", "", "write to this file (default stdout)")
	return c
}

func newObserveGCCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "gc <pid|workspace>",
		Short: "Force a GC and return memory to the OS (before/after)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := resolveInstance(arg(args, 0))
			if err != nil {
				return err
			}
			var res struct {
				Before memreclaim.Snapshot `json:"before"`
				After  memreclaim.Snapshot `json:"after"`
			}
			if err := in.observePostJSON("/api/observe/gc", &res); err != nil {
				return err
			}
			if observeJSON {
				return writeJSONOut(cmd.OutOrStdout(), res)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "PID %d  heap %s -> %s   sys %s -> %s   footprint %s -> %s\n", in.PID,
				memreclaim.MiB(res.Before.HeapAlloc), memreclaim.MiB(res.After.HeapAlloc),
				memreclaim.MiB(res.Before.Sys), memreclaim.MiB(res.After.Sys),
				memreclaim.MiB(res.Before.Native.FootprintBytes), memreclaim.MiB(res.After.Native.FootprintBytes))
			return nil
		},
	}
}

func newObserveMemLimitCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "memlimit <pid|workspace> --bytes 4GiB",
		Short: "Change GOMEMLIMIT of a running instance (negative lifts the limit)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := resolveInstance(arg(args, 0))
			if err != nil {
				return err
			}
			bytes, err := parseBytes(observeBytes)
			if err != nil {
				return err
			}
			var res struct {
				Previous      int64 `json:"previous"`
				MemLimitBytes int64 `json:"memLimitBytes"`
			}
			if err := in.observePostJSON(fmt.Sprintf("/api/observe/memlimit?bytes=%d", bytes), &res); err != nil {
				return err
			}
			if observeJSON {
				return writeJSONOut(cmd.OutOrStdout(), res)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "PID %d  GOMEMLIMIT %s -> %s\n", in.PID, memLimitStr(res.Previous), memLimitStr(res.MemLimitBytes))
			return nil
		},
	}
	c.Flags().StringVar(&observeBytes, "bytes", "", "new soft limit: a number of bytes, or 512MiB / 4GiB; negative lifts it")
	return c
}

var observeBytes string

// parseBytes takes bytes, a KiB/MiB/GiB suffix, or a negative number.
func parseBytes(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("--bytes is required (e.g. 4GiB, 512MiB, 1073741824; negative lifts the limit)")
	}
	mult := int64(1)
	upper := strings.ToUpper(s)
	neg := strings.HasPrefix(upper, "-")
	switch {
	case strings.HasSuffix(upper, "KIB"):
		mult, upper = 1<<10, strings.TrimSuffix(upper, "KIB")
	case strings.HasSuffix(upper, "MIB"):
		mult, upper = 1<<20, strings.TrimSuffix(upper, "MIB")
	case strings.HasSuffix(upper, "GIB"):
		mult, upper = 1<<30, strings.TrimSuffix(upper, "GIB")
	case strings.HasSuffix(upper, "KB"):
		mult, upper = 1000, strings.TrimSuffix(upper, "KB")
	case strings.HasSuffix(upper, "MB"):
		mult, upper = 1000*1000, strings.TrimSuffix(upper, "MB")
	case strings.HasSuffix(upper, "GB"):
		mult, upper = 1000*1000*1000, strings.TrimSuffix(upper, "GB")
	}
	n, err := strconv.ParseInt(upper, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("bad byte count %q", s)
	}
	if neg && n > 0 {
		n = -n
	}
	return n * mult, nil
}

func newObservePprofCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "pprof [pid|workspace]",
		Short: "The go tool pprof commands for an instance",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			in, err := resolveInstance(arg(args, 0))
			if err != nil {
				return err
			}
			var urls []string
			if err := in.observeJSON("/api/observe/urls", &urls); err != nil {
				return err
			}
			for _, u := range urls {
				fmt.Fprintln(cmd.OutOrStdout(), u)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "\nThe URL needs the instance's token as a Bearer header; go tool pprof cannot send one, so fetch the file instead:\n  ggcode observe profile %d --name cpu --seconds 30 -o cpu.pb && go tool pprof -http=: cpu.pb\n", in.PID)
			return nil
		},
	}
}
