package observe

import (
	"bytes"
	"context"
	"runtime"
	"runtime/pprof"
	"strings"
	"testing"
	"time"
)

func TestReadMemIsTakenAtRequestTime(t *testing.T) {
	// A GC cycle guarantees the pause histogram has at least one bucket.
	runtime.GC()
	m1 := ReadMem(0)
	if m1.Goroutines == 0 || m1.MemStats.Sys == 0 {
		t.Fatalf("empty reading: %+v", m1.MemStats)
	}
	if m1.HeapSites != nil {
		t.Fatalf("topSites=0 must not read the heap profile")
	}
	if m1.GC.MemLimitBytes <= 0 || m1.GC.GCOff {
		t.Fatalf("gc knobs not read: %+v", m1.GC)
	}
	// Every runtime metric is present, with its kind.
	if !hasMetric(m1.Metrics, "/gc/heap/allocs:bytes", "uint64") {
		t.Fatalf("runtime/metrics set incomplete: %d metrics", len(m1.Metrics))
	}
	if !hasMetric(m1.Metrics, "/sched/gomaxprocs:threads", "uint64") {
		t.Fatalf("sched metrics missing")
	}
	// A histogram comes with its buckets.
	h := findMetric(m1.Metrics, "/gc/pauses:seconds")
	if h == nil || h.Kind != "histogram" || len(h.Buckets) == 0 {
		t.Fatalf("gc pause histogram not read: %+v", h)
	}
	var total uint64
	for _, b := range h.Buckets {
		total += b.Count
	}
	if total == 0 {
		t.Fatalf("no GC pause recorded yet in a test process")
	}
	// Nothing is cached: a second read is a fresh timestamp.
	time.Sleep(2 * time.Millisecond)
	m2 := ReadMem(0)
	if !m2.At.After(m1.At) {
		t.Fatalf("second reading not newer: %v vs %v", m2.At, m1.At)
	}
}

func hasMetric(ms []Metric, name, kind string) bool {
	m := findMetric(ms, name)
	return m != nil && m.Kind == kind
}

func findMetric(ms []Metric, name string) *Metric {
	for i := range ms {
		if ms[i].Name == name {
			return &ms[i]
		}
	}
	return nil
}

func TestReadMemTopSitesIncludesHeapProfile(t *testing.T) {
	m := ReadMem(5)
	if m.HeapSites == nil {
		t.Fatalf("topSites=5 must read the heap profile")
	}
	if m.HeapSites.SampleRate == 0 {
		t.Fatalf("sample rate missing from the profile")
	}
	if len(m.HeapSites.Top) == 0 || len(m.HeapSites.Top) > 5 {
		t.Fatalf("top cut not honoured: %d sites", len(m.HeapSites.Top))
	}
	for i, s := range m.HeapSites.Top {
		if s.Site == "" || s.Function == "" {
			t.Fatalf("site %d unnamed: %+v", i, s)
		}
		if i > 0 && s.InuseBytes > m.HeapSites.Top[i-1].InuseBytes {
			t.Fatalf("top not sorted by in-use bytes")
		}
	}
}

func TestParseGoroutines(t *testing.T) {
	raw := []byte(`goroutine 1 [chan receive, 33 minutes]:
main.main()
	/tmp/glabels/main.go:15 +0x24
runtime/pprof.Do(...)
	/opt/go/src/runtime/pprof/runtime.go:57 +0x78
created by main.main in goroutine 1
	/tmp/glabels/main.go:14 +0x148

goroutine 5 [IO wait, 2 minutes] {go: "observe.serve", seat: ggcode}:
net.(*pollDesc).wait(...)
	/opt/go/src/net/fd_poll_runtime.go:88 +0x1a
net.(*netFD).Read(...)
	/opt/go/src/net/fd_unix.go:202 +0x50
github.com/topcheer/ggcode/internal/webui.(*Server).serve(0xc0001a2000)
	/src/internal/webui/server.go:400 +0x1c
created by github.com/topcheer/ggcode/internal/webui.NewServer in goroutine 1
	/src/internal/webui/server.go:120 +0x5a

goroutine 7 [runnable]:
runtime.Gosched(...)
	/opt/go/src/runtime/proc.go:367 +0x1d

goroutine 9 [select] {seat: alpha}:
runtime.gopark(...)
	/opt/go/src/runtime/proc.go:424 +0xd6
created by github.com/topcheer/ggcode/internal/x.Run in goroutine 1
	/src/internal/x/x.go:10 +0x1a

goroutine 11 [IO wait, 90 seconds] {go: "lanchat.sendPresence"}:
internal/poll.runtime_pollWait(...)
	/opt/go/src/internal/poll/fd_unix.go:84 +0x27
net/http.(*persistConn).readLoop(...)
	/opt/go/src/net/http/transport.go:2145 +0x1c5
created by net/http.(*Transport).dialConn in goroutine 5
	/opt/go/src/net/http/transport.go:1672 +0x1a5
`)
	s := ParseGoroutines(raw)
	if s.Total != 5 {
		t.Fatalf("total = %d, want 5", s.Total)
	}
	if s.ByState["chan receive"] != 1 || s.ByState["IO wait"] != 2 || s.ByState["select"] != 1 || s.ByState["runnable"] != 1 {
		t.Fatalf("states = %v", s.ByState)
	}
	if s.ByLabel["seat=ggcode"] != 1 || s.ByLabel["seat=alpha"] != 1 || s.ByLabel["go=observe.serve"] != 1 {
		t.Fatalf("labels = %v", s.ByLabel)
	}
	// The persistConn loop is an HTTP keep-alive socket, counted under its
	// inherited label but reported apart from the workers.
	if s.KeepAlive != 1 || s.KeepAliveByLabel["go=lanchat.sendPresence"] != 1 || s.ByLabel["go=lanchat.sendPresence"] != 1 {
		t.Fatalf("keep-alive = %d %v, labels = %v", s.KeepAlive, s.KeepAliveByLabel, s.ByLabel)
	}
	// Wait times are in nanoseconds; the chan receiver waited 33 minutes.
	if len(s.Waits) == 0 || s.Waits[0].WaitNs != uint64(33*time.Minute) || s.Waits[0].ID != 1 {
		t.Fatalf("waits not parsed: %+v", s.Waits)
	}
	if s.Waits[1].WaitNs != uint64(2*time.Minute) {
		t.Fatalf("second wait wrong: %+v", s.Waits[1])
	}
	// The labelled goroutine's family skips runtime frames, keeps the first
	// user frame with file:line, and the labels travel with it.
	var fam *GoroutineFamily
	for i := range s.Stacks {
		for _, fr := range s.Stacks[i].Frames {
			if strings.HasPrefix(fr, "github.com/topcheer/ggcode/internal/webui.(*Server).serve @ /src/internal/webui/server.go:400") {
				fam = &s.Stacks[i]
			}
		}
	}
	if fam == nil {
		t.Fatalf("serve family not found: %+v", s.Stacks)
	}
	// The runtime's own net/poll frames stay (they are not runtime.*), the
	// file:line is on the innermost frame, and the labels travel with it.
	if fam.Frames[0] != "net.(*pollDesc).wait @ /opt/go/src/net/fd_poll_runtime.go:88" {
		t.Fatalf("innermost frame wrong: %v", fam.Frames)
	}
	if len(fam.Labels) != 2 {
		t.Fatalf("labels lost from the family: %+v", fam)
	}
	// A pure-runtime goroutine keeps its runtime frame as the key.
	found := false
	for _, f := range s.Stacks {
		if len(f.Frames) > 0 && strings.HasPrefix(f.Frames[0], "runtime.Gosched @ ") {
			found = true
		}
	}
	if !found {
		t.Fatalf("pure-runtime goroutine has no key: %+v", s.Stacks)
	}
}

func TestGoroutinesLiveCountsLabeledGoroutine(t *testing.T) {
	done := make(chan struct{})
	go pprof.Do(context.Background(), pprof.Labels("seat", "observe-test"), func(context.Context) { <-done })
	defer close(done)
	time.Sleep(20 * time.Millisecond)
	s := Goroutines()
	if s.Total == 0 || s.ByLabel["seat=observe-test"] != 1 {
		t.Fatalf("labelled goroutine not counted: total=%d labels=%v", s.Total, s.ByLabel)
	}
	// The labelled goroutine's family carries the label too (from the text
	// dump on a Go 1.27 runtime, from the protobuf form on an older one).
	found := false
	for _, f := range s.Stacks {
		for _, l := range f.Labels {
			if l == "seat=observe-test" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("label missing from the stack families: %+v", s.Stacks)
	}
	raw, err := GoroutineDump(2)
	if err != nil || !strings.Contains(string(raw), "goroutine ") {
		t.Fatalf("debug=2 dump unreadable: err=%v", err)
	}
	// Labels print in the text form only while the runtime's tracebacklabels
	// knob is on: Go 1.27 defaults to it, the Go 1.26 runtime the module is
	// pinned to reads it at process start only (then Goroutines takes the
	// labels from the protobuf profile instead, see TestGoroutineProtoSummary).
	if (strings.Contains(string(raw), "{go:") || strings.Contains(string(raw), "{seat:")) && !strings.Contains(string(raw), "observe-test") {
		t.Fatalf("debug=2 dump prints labels but lost ours: %s", raw)
	}
}

// The protobuf goroutine profile carries labels on every Go version; it is
// the fallback the summary uses when the text dump prints none.
func TestGoroutineProtoSummary(t *testing.T) {
	done := make(chan struct{})
	go pprof.Do(context.Background(), pprof.Labels("seat", "proto-test", "go", "proto-worker"), func(context.Context) { <-done })
	defer close(done)
	time.Sleep(20 * time.Millisecond)
	pg, ok := goroutineProtoSummary()
	if !ok {
		t.Fatal("protobuf goroutine profile unreadable")
	}
	if pg.byLabel["seat=proto-test"] != 1 || pg.byLabel["go=proto-worker"] != 1 {
		t.Fatalf("labels not counted from the protobuf form: %v", pg.byLabel)
	}
	found := false
	for _, f := range pg.stacks {
		if len(f.Frames) == 0 {
			t.Fatalf("a protobuf family has no frame key: %+v", f)
		}
		for _, l := range f.Labels {
			if l == "seat=proto-test" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("label missing from the protobuf families: %+v", pg.stacks)
	}
}

func TestRegistrySeatsSurvivesAPanickingMeasurer(t *testing.T) {
	r := NewRegistry()
	r.Register("alpha", MeasurerFunc(func() Seat { return Seat{Name: "alpha", Role: "member"} }))
	r.Register("broken", MeasurerFunc(func() Seat { panic("shell gone") }))
	r.Register("omega", MeasurerFunc(func() Seat { return Seat{} }))
	seats := r.Seats()
	if len(seats) != 3 || seats[0].Name != "alpha" || seats[2].Name != "omega" {
		t.Fatalf("order not kept: %+v", seats)
	}
	if seats[1].Name != "broken" || !strings.Contains(seats[1].Status, "panicked") {
		t.Fatalf("panic not reported: %+v", seats[1])
	}
	r.Unregister("broken")
	if got := r.Seats(); len(got) != 2 || got[1].Name != "omega" {
		t.Fatalf("unregister broken: %+v", got)
	}
}

func TestTakeSnapshotCountsSeatGoroutines(t *testing.T) {
	done := make(chan struct{})
	go pprof.Do(context.Background(), pprof.Labels("seat", "alpha"), func(context.Context) { <-done })
	defer close(done)
	time.Sleep(20 * time.Millisecond)
	snap := Take(true, []Seat{{Name: "alpha"}})
	if snap.PID == 0 || snap.Goroutine == nil {
		t.Fatalf("snapshot incomplete: %+v", snap)
	}
	if snap.Seats[0].Goroutines != 1 {
		t.Fatalf("seat goroutines = %d, want 1", snap.Seats[0].Goroutines)
	}
	fast := Take(false, []Seat{{Name: "alpha"}})
	if fast.Goroutine != nil {
		t.Fatalf("withGoroutines=false must skip the goroutine profile")
	}
}

func TestWriteProfiles(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteProfile(&buf, "goroutine", 1); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "goroutine ") {
		t.Fatalf("goroutine text profile empty")
	}
	buf.Reset()
	if err := WriteProfile(&buf, "nope", 0); err == nil {
		t.Fatalf("unknown profile accepted")
	}
	buf.Reset()
	if err := WriteCPUProfile(&buf, 0); err != nil { // clamped to 1s
		t.Fatal(err)
	}
	if buf.Len() == 0 {
		t.Fatalf("cpu profile empty")
	}
}

func TestSetMemLimit(t *testing.T) {
	// The runtime rounds a limit to the page size, so use page multiples.
	const page = 64 << 10
	prev := int64(1<<40 + 32*page)
	orig, _ := SetMemLimit(prev)
	got, now := SetMemLimit(prev + 8*page)
	if now != prev+8*page || got != prev {
		t.Fatalf("limit round-trip: got=%d now=%d", got, now)
	}
	_, restored := SetMemLimit(orig)
	if restored != orig {
		t.Fatalf("limit not restored: %d", restored)
	}
}
