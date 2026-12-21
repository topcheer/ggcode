package memreclaim

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

// idleOf must discount spans already returned to the OS: HeapIdle counts
// them too, so a seat that just released 900 MB of a 1 GB idle heap has
// 124 MB reclaimable, not 1 GB (which would re-run FreeOSMemory every tick).
func TestIdleOfSubtractsReleased(t *testing.T) {
	cases := []struct {
		idle, released, want uint64
	}{
		{1 << 30, 900 << 20, (1 << 30) - (900 << 20)},
		{1 << 30, 0, 1 << 30},
		{100 << 20, 200 << 20, 0},
	}
	for _, c := range cases {
		ms := runtime.MemStats{HeapIdle: c.idle, HeapReleased: c.released}
		if got := idleOf(&ms); got != c.want {
			t.Fatalf("idleOf(idle=%d released=%d) = %d, want %d", c.idle, c.released, got, c.want)
		}
	}
}

// ReclaimIfIdle fires only above the threshold the caller passes.
func TestReclaimIfIdleThreshold(t *testing.T) {
	var calls int32
	savedForce, savedStats := *forceFn.Load(), *statsFn.Load()
	t.Cleanup(func() { forceFn.Store(&savedForce); statsFn.Store(&savedStats) })
	f := func() { atomic.AddInt32(&calls, 1) }
	forceFn.Store(&f)
	idle128 := func(ms *runtime.MemStats) { ms.HeapIdle = 128 << 20 }
	statsFn.Store(&idle128)

	if !ReclaimIfIdle(64 << 20) {
		t.Fatal("128 MB idle over a 64 MB threshold should reclaim")
	}
	if ReclaimIfIdle(256 << 20) {
		t.Fatal("128 MB idle under a 256 MB threshold must not reclaim")
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("FreeOSMemory ran %d times, want 1", got)
	}
}

// The snapshot summary names the native side where the platform reports it;
// that line is what makes a framework leak visible from /mem.
func TestTakeSummaryNamesNative(t *testing.T) {
	s := Take()
	if s.HeapInuse == 0 {
		t.Fatal("a running test has heap in use")
	}
	if s.Goroutines == 0 {
		t.Fatal("goroutine count should be reported")
	}
	if s.Native.FootprintBytes == 0 && s.Native.MallocBytes == 0 {
		t.Skip("no native hook on this platform")
	}
	if !strings.Contains(s.Summary(), "process footprint") || !strings.Contains(s.Summary(), "C allocator") {
		t.Fatalf("summary should name the native side:\n%s", s.Summary())
	}
	if s.Native.FootprintBytes < s.Native.MallocBytes {
		t.Fatalf("footprint %d below C allocator bytes %d", s.Native.FootprintBytes, s.Native.MallocBytes)
	}
}

// Every sampled record carries the native block so the attribution gap is
// explainable after the fact.
func TestStatsRecordCarriesNative(t *testing.T) {
	if nativeStatsFn() == (NativeMemory{}) {
		t.Skip("no native hook on this platform")
	}
	dir := t.TempDir()
	t.Setenv("GGCODE_MEM_SAMPLE_JSONL_DIR", dir)
	var ms runtime.MemStats
	ms.HeapInuse = 7 << 20
	ms.HeapIdle = 9 << 20
	writeStatsLine(&ms, true)
	for _, r := range readIssue5751Records(t, dir) {
		if r.HeapInuseB == 7<<20 && r.HeapIdleB == 9<<20 {
			if r.Native == nil || r.Native.FootprintBytes == 0 {
				t.Fatalf("synthetic record lacks the native block: %+v", r.Native)
			}
			return
		}
	}
	t.Fatal("synthetic record missing")
}

func TestMiBFormatting(t *testing.T) {
	cases := []struct {
		b    uint64
		want string
	}{
		{1 << 30, "1.00 GB"},
		{1536 << 20, "1.50 GB"},
		{200 << 20, "200 MB"},
		{512 << 10, "512 KB"},
		{7, "7 B"},
	}
	for _, c := range cases {
		if got := MiB(c.b); got != c.want {
			t.Fatalf("MiB(%d) = %q, want %q", c.b, got, c.want)
		}
	}
}

// The JSON names are the documented contract (configuration guide): the
// sampler record and /mem dump's snapshot.json carry mallocBytes /
// mallocNodes / footprintBytes, never the Go field names.
func TestNativeMemoryJSONKeys(t *testing.T) {
	b, err := json.Marshal(NativeMemory{MallocBytes: 1, MallocNodes: 2, FootprintBytes: 3})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"mallocBytes", "mallocNodes", "footprintBytes"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("native block lacks the documented key %q: %s", k, b)
		}
	}
	for _, k := range []string{"MallocBytes", "MallocNodes", "FootprintBytes"} {
		if _, ok := m[k]; ok {
			t.Fatalf("Go field name %q leaked into the native JSON: %s", k, b)
		}
	}
	if nativeStatsFn() == (NativeMemory{}) {
		t.Skip("no native hook on this platform")
	}
	dir := t.TempDir()
	t.Setenv("GGCODE_MEM_SAMPLE_JSONL_DIR", dir)
	t.Setenv("GGCODE_MEM_SAMPLE", "1")
	var ms runtime.MemStats
	ms.HeapInuse = 11 << 20
	ms.HeapIdle = 13 << 20
	writeStatsLine(&ms, true)
	raw, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("memstats-%d.jsonl", os.Getpid())))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, `"heapInuseBytes":11534336`) {
			if !strings.Contains(line, `"native":{"mallocBytes":`) || !strings.Contains(line, `"mallocNodes":`) || !strings.Contains(line, `"footprintBytes":`) {
				t.Fatalf("sampler record does not carry the documented native keys: %s", line)
			}
			return
		}
	}
	t.Fatal("synthetic record missing")
}
