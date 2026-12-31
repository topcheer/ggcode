// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package memreclaim

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// ---- from zz_issue5701_test.go ----

// #5720 pins (spun off #5701): the top-N cut used to drop the long tail
// with zero accounting - growth beyond the last visible row was
// indistinguishable from "no growth". Records must now carry a tailSites
// aggregation bucket plus sitesTotal, while parseHeapTopSites truncation
// semantics stay identical (the #5710 pins depend on them).

const issue5701Profile = `heap profile: 21: 2100 [21: 2100] @ heap/524288
# runtime.MemStats
# Alloc = 2100
6: 600 [6: 600] @ 0x1 0x2
#	0x1  pkg.a+0x1  /p/a.go:1
#	0x2  pkg.caller1+0x1  /p/c.go:1
5: 500 [5: 500] @ 0x3 0x4
#	0x3  pkg.b+0x1  /p/b.go:1
#	0x4  pkg.caller2+0x1  /p/c.go:2
4: 400 [4: 400] @ 0x5 0x6
#	0x5  pkg.c+0x1  /p/c.go:3
#	0x6  pkg.caller3+0x1  /p/c.go:4
3: 300 [3: 300] @ 0x7 0x8
#	0x7  pkg.d+0x1  /p/d.go:1
#	0x8  pkg.caller4+0x1  /p/c.go:5
2: 200 [2: 200] @ 0x9 0xa
#	0x9  pkg.e+0x1  /p/e.go:1
#	0xa  pkg.caller5+0x1  /p/c.go:6
1: 100 [1: 100] @ 0xb 0xc
#	0xb  pkg.f+0x1  /p/f.go:1
#	0xc  pkg.caller6+0x1  /p/c.go:7
`

// Header doc drift pin: the documented default must match the code default
// (the doc claimed 20 for a 10 default — #5701 claim-seat finding).
func TestIssue5701DefaultTopSitesDocPin(t *testing.T) {
	if defaultTopSites != 10 {
		t.Fatalf("#5720: defaultTopSites drifted from 10: %d", defaultTopSites)
	}
}

// Record-level e2e: writeStatsLine must emit JSONL carrying sitesTotal and
// (when a tail exists) tailSites, with sitesTotal == ΣtopSites + tail bytes.
func TestIssue5701RecordCarriesTailAccounting(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GGCODE_MEM_SAMPLE_JSONL_DIR", dir)
	payload := liveHeapPayload()
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	writeStatsLine(&ms, true)
	runtime.KeepAlive(payload)

	path := filepath.Join(dir, "memstats-*.jsonl")
	matches, _ := filepath.Glob(path)
	if len(matches) != 1 {
		t.Fatalf("#5720: expected one JSONL file, got %v", matches)
	}

	// Line-wise: the file is an append-only JSONL log (a reclaim loop from an
	// earlier test may add records), never a single JSON document. The reader
	// fatals when the file is missing.
	recs := readIssue5751Records(t, dir)
	sawSitesTotal := false
	for _, rec := range recs {
		var sum uint64
		for _, s := range rec.TopSites {
			sum += s.Bytes
		}
		if rec.TailSites != nil {
			sum += rec.TailSites.InuseBytes
		}
		if rec.SitesTotal != 0 {
			sawSitesTotal = true
		}
		if sum != 0 && sum != rec.SitesTotal {
			t.Fatalf("#5720: record sitesTotal(%d) != Σtop+tail(%d)", rec.SitesTotal, sum)
		}
	}
	if !sawSitesTotal {
		t.Fatalf("#5720: sitesTotal missing from record")
	}
}

// ---- from zz_issue5710_sampler_test.go ----

// #5710 sampler widening pins: topSites attribution must aggregate by
// (innermost fn, immediate caller) with +0x PC offsets stripped, so one
// function sampled at several PCs merges into one row and the caller
// context distinguishes workload paths. The pre-widening key was the raw
// "pkg.Func+0x3cf" symbol - the same addPostings showed up as two split
// rows and there was no way to tell who allocated.

const issue5710Profile = `heap profile: 6: 900 [10: 1600] @ heap/524288
# runtime.MemStats
# Alloc = 900
# HeapInuse = 900
2: 500 [2: 500] @ 0x1 0x2
#	0x1  github.com/topcheer/ggcode/internal/sessionidx.addPostings+0x3cf  /p/sessionidx.go:1
#	0x2  github.com/topcheer/ggcode/internal/sessionidx.(*Index).indexLine+0x11  /p/sessionidx.go:2
3: 300 [3: 300] @ 0x3 0x4
#	0x3  github.com/topcheer/ggcode/internal/sessionidx.addPostings+0x3a3  /p/sessionidx.go:3
#	0x4  github.com/topcheer/ggcode/internal/sessionidx.(*Index).indexLine+0x12  /p/sessionidx.go:4
1: 100 [1: 100] @ 0x5 0x6
#	0x5  github.com/topcheer/ggcode/internal/sessionidx.addPostings+0x3cf  /p/sessionidx.go:1
#	0x6  github.com/topcheer/ggcode/internal/sessionidx.(*Manager).TailMissingSources+0x55  /p/manager.go:5
1: 50 [1: 50] @ 0x7
#	0x7  runtime.mallocgc+0x0  /p/runtime.go:6
`

// stripSymOff must only strip a genuine trailing +0x suffix (function
// names containing '+' elsewhere must survive).
func TestIssue5710StripSymOff(t *testing.T) {
	if got := stripSymOff("pkg.Func+0x3cf"); got != "pkg.Func" {
		t.Fatalf("strip failed: %q", got)
	}
	if got := stripSymOff("pkg.Func"); got != "pkg.Func" {
		t.Fatalf("bare symbol mangled: %q", got)
	}
	if got := stripSymOff("weird+name"); got != "weird+name" {
		t.Fatalf("non-offset plus mangled: %q", got)
	}
}

// ---- from zz_issue5751_test.go ----

func TestIssue5751ParseProfileRate(t *testing.T) {
	prof := "heap profile: 2: 16384 [2: 16385] @ heap/524288\n" +
		"1: 2048 [1: 2048] @ 0x1 0x2\n" +
		"#\t0x1  pkg.Fn+0x10  /f.go:1\n" +
		"#\t0x2  pkg.Caller+0x20  /g.go:2\n"
	agg := parseHeapProfile(strings.NewReader(prof), 10)
	if agg.Rate != 524288 {
		t.Fatalf("rate not parsed from profile header: %d", agg.Rate)
	}
	if len(agg.Top) != 1 || agg.Top[0].Site != "pkg.Fn <- pkg.Caller" || agg.Total != 2048 {
		t.Fatalf("legacy aggregation regressed under parseHeapProfile: %+v total=%d", agg.Top, agg.Total)
	}

	// bracket pair of the same block feeds the alloc view (#5751)
	if len(agg.AllocTop) != 1 || agg.AllocTop[0].AllocBytes != 2048 || agg.AllocTotal != 2048 {
		t.Fatalf("bracket (alloc_space) pair not aggregated: %+v total=%d", agg.AllocTop, agg.AllocTotal)
	}

	// Headerless input (unsampled or hand-trimmed): rate 0, sites still
	// aggregate - the header must never gate the walk.
	prof2 := "1: 2048 [1: 2048] @ 0x1 0x2\n#\t0x1  pkg.Fn+0x10  /f.go:1\n"
	agg2 := parseHeapProfile(strings.NewReader(prof2), 10)
	if agg2.Rate != 0 || len(agg2.Top) != 1 || agg2.Total != 2048 {
		t.Fatalf("headerless profile mishandled: rate=%d top=%d total=%d", agg2.Rate, len(agg2.Top), agg2.Total)
	}
}

// Pure churn sites (zero live bytes, cumulative alloc) must surface in
// the alloc ranking and stay out of the in-use ranking - the pre-#5751
// sampler dropped them entirely, which is half the attribution blind
// spot.
func TestIssue5751ChurnSiteVisibleInAllocViewOnly(t *testing.T) {
	prof := "heap profile: 3: 8192 [900: 40000000] @ heap/524288\n" +

		// live site: 8KB in use, 8KB ever allocated
		"1: 8192 [1: 8192] @ 0x1 0x2\n" +
		"#\t0x1  pkg.Retained+0x10  /f.go:1\n" +
		"#\t0x2  pkg.Main+0x20  /g.go:2\n" +

		// churn site: nothing live, 40MB cumulative
		"0: 0 [5000: 40000000] @ 0x3 0x4\n" +
		"#\t0x3  pkg.Wave+0x10  /h.go:3\n" +
		"#\t0x4  pkg.Main+0x20  /g.go:4\n"
	agg := parseHeapProfile(strings.NewReader(prof), 10)
	if len(agg.Top) != 1 || agg.Top[0].Fn != "pkg.Retained" {
		t.Fatalf("in-use ranking must exclude zero-live churn sites: %+v", agg.Top)
	}
	if len(agg.AllocTop) != 2 {
		t.Fatalf("alloc ranking must include both sites: %+v", agg.AllocTop)
	}
	if agg.AllocTop[0].Fn != "pkg.Wave" || agg.AllocTop[0].AllocBytes != 40000000 {
		t.Fatalf("churn site must top the alloc ranking: %+v", agg.AllocTop)
	}

	// the churn row also carries its (zero) in-use numbers
	if agg.AllocTop[0].Bytes != 0 || agg.AllocTop[0].Objects != 0 {
		t.Fatalf("churn row in-use values must be zero: %+v", agg.AllocTop[0])
	}
	if agg.AllocTotal != 40008192 {
		t.Fatalf("allocSitesTotal = %d, want 40008192", agg.AllocTotal)
	}
}

func TestIssue5751ClassifyInterval(t *testing.T) {
	cases := []struct {
		first         bool
		alloc, growth uint64
		want          string
	}{
		{true, 0, 0, "first-sample"},
		{false, 0, 0, "no-alloc"},
		{false, 100, 26, "retained-growth"}, // 26*4 > 100: >25% survived
		{false, 100, 9, "churn-dominant"},   // 9*10 < 100: <10% survived
		{false, 100, 15, "steady"},          // between thresholds
		{false, 1 << 30, 0, "churn-dominant"},
		{false, 1 << 30, 60 << 20, "churn-dominant"}, // the #5751 seat shape: 900MB alloc, +60MB heap
		{false, 100, 100, "retained-growth"},
	}
	for _, c := range cases {
		if got := classifyInterval(c.first, c.alloc, c.growth); got != c.want {
			t.Fatalf("classifyInterval(first=%v, alloc=%d, growth=%d) = %q, want %q", c.first, c.alloc, c.growth, got, c.want)
		}
	}
}

func readIssue5751Records(t *testing.T, dir string) []statsRecord {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("memstats-%d.jsonl", os.Getpid())))
	if err != nil {
		t.Fatalf("no stats file: %v", err)
	}
	var recs []statsRecord
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line == "" {
			continue
		}
		var r statsRecord
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("bad JSONL record %q: %v", line, err)
		}
		recs = append(recs, r)
	}
	return recs
}

// Record-level e2e: two ticks of writeStatsLine with a forced MemStats
// shape mirroring the #5751 seats (heapInuse >> raw sampled sites,
// ~900MB allocated in the interval, small heap growth). The second
// record must carry the churn deltas and a churn-dominant attribution
// block whose gap accounts for the difference between heapInuse and the
// raw sampled total.

// Alloc-space view: allocSites must rank cumulative allocation sites and
// carry per-site allocDeltaBytes between two ticks - the JSONL
// equivalent of the issue's "alloc_space delta over 10min" ask.

// The test's own 128MB of 1MB allocations must appear in the alloc
// ranking (objects >= sampling rate are always recorded).
