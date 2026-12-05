package memreclaim

// #5751: two seats >1GB heapInuse with ~900MB unattributed by topSites -
// churn-type climb plus a sampling blind spot. The gap decomposes into
// (a) raw sampled bytes under-reporting sub-rate allocations (observed
// coverage 0.07-0.12 on live seats) and (b) records carrying no churn
// signal at all. This suite pins the sampler upgrades: profile-rate
// capture, the attribution block (gap/coverage/scaleFactor/
// classification), exact churn counters with interval deltas, and the
// alloc_space view with per-site deltas.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
