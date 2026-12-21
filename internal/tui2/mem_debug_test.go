package tui2

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

// The decoded-image cache is bounded by bytes, not only by entry count. The
// budget is lowered for the test so it needs 20 small bitmaps (3 MB each)
// instead of hundreds of MB of Retina pixels on a loaded runner (#6162).
func TestImageCacheBudgetEvictsByBytes(t *testing.T) {
	t.Cleanup(setImageCacheBudget(12 << 20))
	sh := &Shell{}
	const each = 1000 * 750 * 4 // image.NewRGBA over a 1000x750 rect
	for i := 0; i < 20; i++ {
		sh.imageCachePut(fmt.Sprintf("img-%02d", i), image.NewRGBA(image.Rect(0, 0, 1000, 750)), nil)
	}
	budget := imageCacheBudget()
	sh.imageMu.Lock()
	got, n := sh.imageCacheBytesLocked(), len(sh.imageCache)
	sh.imageMu.Unlock()
	if got > budget+each {
		t.Fatalf("cache holds %d bytes over %d entries, want <= budget + one entry (%d)", got, n, budget+each)
	}
	if n >= 20 {
		t.Fatalf("all %d bitmaps stayed cached; the byte budget must evict", n)
	}
	if n != 64 && n > imageCacheLimit {
		t.Fatalf("entry count %d over the entry cap %d", n, imageCacheLimit)
	}
	for _, k := range []string{"img-00", "img-01", "img-02"} {
		if _, ok := sh.imageCache[k]; ok {
			t.Fatalf("least recently used %s should have been evicted (cache %d bytes / %d entries)", k, got, n)
		}
	}
	for _, k := range []string{"img-19", "img-18"} {
		if _, ok := sh.imageCache[k]; !ok {
			t.Fatalf("newest %s must survive the byte eviction", k)
		}
	}
	// imageEncoded (native protocols' PNG payloads) is reported alongside the
	// decoded cache, separately: it is entry-capped, not part of the budget.
	sh.imageMu.Lock()
	sh.imageEncoded = map[string][]byte{"a": make([]byte, 3000), "b": make([]byte, 500)}
	sh.imageMu.Unlock()
	entries, decoded, encoded := sh.ImageCacheStats()
	if entries != n || decoded != got || encoded != 3500 {
		t.Fatalf("ImageCacheStats = %d/%d/%d, want %d/%d/3500", entries, decoded, encoded, n, got)
	}
}

// One oversized bitmap still renders: eviction never empties the cache.
func TestImageCacheBudgetKeepsSingleEntry(t *testing.T) {
	t.Cleanup(setImageCacheBudget(1 << 20))
	sh := &Shell{}
	sh.imageCachePut("big", image.NewRGBA(image.Rect(0, 0, 1200, 1200)), nil)
	if len(sh.imageCache) != 1 {
		t.Fatalf("a single oversized bitmap must stay cached, got %d entries", len(sh.imageCache))
	}
}

// /mem answers from the running shell: a summary line, a dump directory with
// the three artifacts, and usage for anything else.
func TestMemSlashSummaryDumpAndUsage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	sim := newSim(t, 84, 40)
	app := opentui.New(opentui.Options{Screen: sim})
	sh := New(Options{App: app, SessionName: "mem", Backend: &fakeBackend{}})
	startRun(t, app)

	last := func(cmd string) string {
		return uiEval(t, app, func() string {
			sh.handleSlashCommand(cmd)
			return sh.entries[len(sh.entries)-1].Text
		})
	}
	if got := last("/mem"); !strings.Contains(got, "Go heap") || !strings.Contains(got, "image cache 0") {
		t.Fatalf("/mem summary = %q", got)
	}
	if got := last("/mem gc"); !strings.Contains(got, "Before /mem gc:") {
		t.Fatalf("/mem gc should print the pre-reclaim reading: %q", got)
	}
	// The dump runs off the UI goroutine and reports back through s.ui: the
	// command itself only acknowledges.
	if got := last("/mem dump"); !strings.Contains(got, "Writing heap.pb.gz") {
		t.Fatalf("/mem dump should acknowledge first: %q", got)
	}
	var got string
	waitForUI(t, app, "/mem dump reports its directory", func() bool {
		for i := len(sh.entries) - 1; i >= 0; i-- {
			if e := sh.entries[i].Text; strings.Contains(e, "snapshot.json to ") || strings.Contains(e, "Memory dump failed") {
				got = e
				return true
			}
		}
		return false
	})
	if !strings.Contains(got, "Wrote heap.pb.gz, goroutines.txt and snapshot.json to") {
		t.Fatalf("/mem dump = %q", got)
	}
	const marker = "snapshot.json to "
	i := strings.Index(got, marker)
	if i < 0 {
		t.Fatalf("/mem dump should name the directory: %q", got)
	}
	dir := got[i+len(marker):]
	if j := strings.Index(dir, " (go tool pprof"); j >= 0 {
		dir = dir[:j]
	}
	dir = strings.TrimSpace(dir)
	if !strings.Contains(dir, ".ggcode") {
		t.Fatalf("dump directory %q should live under ~/.ggcode", dir)
	}
	for _, f := range []string{"heap.pb.gz", "goroutines.txt", "snapshot.json"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Fatalf("dump artifact %s missing: %v", f, err)
		}
	}
	// heap.pb.gz must be exactly what `go tool pprof` reads: one gzip layer
	// over the protobuf profile (a second layer made pprof reject the file).
	// A protobuf profile opens with a length-delimited field tag (wire type
	// 2), never with another gzip header (0x1f 0x8b).
	hb, err := os.ReadFile(filepath.Join(dir, "heap.pb.gz"))
	if err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(hb))
	if err != nil {
		t.Fatalf("heap.pb.gz is not gzip: %v", err)
	}
	first, err := bufio.NewReader(zr).ReadByte()
	if err != nil || first&0x7 != 2 || first == 0x1f {
		t.Fatalf("gunzipped heap profile should be a protobuf message, got first byte 0x%02x (%v)", first, err)
	}
	snap, err := os.ReadFile(filepath.Join(dir, "snapshot.json"))
	if err != nil || !strings.Contains(string(snap), `"heapInuseBytes"`) || !strings.Contains(string(snap), `"imageCache"`) {
		t.Fatalf("snapshot.json should carry the heap and image cache readings: %v %s", err, snap)
	}
	if got := last("/mem bogus"); !strings.Contains(got, "/mem dump") {
		t.Fatalf("unknown /mem argument should print usage: %q", got)
	}
}
