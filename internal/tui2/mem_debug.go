package tui2

// mem_debug.go: /mem, memory diagnostics reachable from the running shell.
//
// The pprof port (GGCODE_PPROF / ~/.ggcode/pprof-port) and the memreclaim
// sampler need a relaunch or a marker file, which is too late for the seat
// that is already at 5 GB. /mem answers "where is the memory" from the
// keyboard: the one-line summary includes the native side (C allocator, OS
// footprint) that Go's heap profile cannot see - the macOS screen bridge
// leaked several GB of NSError/block objects that way (#6162) while every
// Go-side number read "50 MB".

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/memreclaim"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/util"
)

// memUsage is the argument help /mem prints for anything it does not know.
const memUsage = "/mem: memory diagnostics.\n" +
	"  /mem        one-line summary (Go heap, C allocator, footprint, goroutines, image cache)\n" +
	"  /mem dump   write heap.pb.gz + goroutines.txt + snapshot.json under ~/.ggcode/debug/\n" +
	"  /mem gc     force a GC and return freed pages to the OS now"

// handleMemSlash runs /mem with its argument ("" / "dump" / "gc").
func (s *Shell) handleMemSlash(arg string) {
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case "", "show":
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.memorySummary()}, true)
	case "gc":
		before := memreclaim.Take()
		memreclaim.ReclaimNow()
		s.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf("%s\n%s %s", s.memorySummary(), s.trUI("Before /mem gc:"), before.Summary())}, true)
	case "dump", "profile":
		// The dump runs a GC, encodes the profile and writes files: off the UI
		// goroutine, which would otherwise stall for hundreds of ms on a large
		// heap. The result entry comes back through s.ui.
		transcript := len(s.entries)
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Writing heap.pb.gz, goroutines.txt and snapshot.json ...")}, true)
		safego.Go("tui2-mem-dump", func() {
			dir, err := s.dumpMemoryProfiles(transcript)
			s.ui(func() {
				if err != nil {
					debug.Log("tui2", "/mem dump: %v", err)
					s.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf("%s %v", s.trUI("Memory dump failed:"), err)}, true)
					return
				}
				s.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf("%s\n%s %s (go tool pprof -top %s)", s.memorySummary(), s.trUI("Wrote heap.pb.gz, goroutines.txt and snapshot.json to"), dir, filepath.Join(dir, "heap.pb.gz"))}, true)
			})
		})
	default:
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI(memUsage)}, true)
	}
}

// memorySummary is the one-line reading shown in the transcript. The image
// cache line names both caches: decoded pixels (budgeted) and the encoded
// payloads kept for native protocols (entry-capped only).
func (s *Shell) memorySummary() string {
	snap := memreclaim.Take()
	entries, decoded, encoded := s.ImageCacheStats()
	if encoded > 0 {
		return fmt.Sprintf("%s %s | %s %d / %s (+ %s %s)", s.trUI("Memory:"), snap.Summary(), s.trUI("decoded image cache"), entries, memreclaim.MiB(uint64(decoded)), memreclaim.MiB(uint64(encoded)), s.trUI("encoded"))
	}
	return fmt.Sprintf("%s %s | %s %d / %s", s.trUI("Memory:"), snap.Summary(), s.trUI("decoded image cache"), entries, memreclaim.MiB(uint64(decoded)))
}

// dumpMemoryProfiles writes the three artifacts an investigation needs:
// the Go heap profile, every goroutine's stack, and the snapshot JSON with
// the native side and the image cache. transcriptEntries is the entry count
// read on the UI goroutine (s.entries is UI-owned). Runs off the UI goroutine.
func (s *Shell) dumpMemoryProfiles(transcriptEntries int) (string, error) {
	home := util.HomeDir()
	if home == "" {
		return "", fmt.Errorf("home directory is unknown")
	}
	// Millisecond resolution: two dumps in the same second must not overwrite.
	dir := filepath.Join(home, ".ggcode", "debug", "mem-"+time.Now().Format("20060102-150405.000"))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := writeHeapProfile(filepath.Join(dir, "heap.pb.gz")); err != nil {
		return "", err
	}
	if f, err := os.Create(filepath.Join(dir, "goroutines.txt")); err == nil {
		if err := pprof.Lookup("goroutine").WriteTo(f, 2); err != nil {
			debug.Log("tui2", "/mem dump: goroutine profile: %v", err)
		}
		_ = f.Close()
	}
	snap := memreclaim.Take()
	entries, decoded, encoded := s.ImageCacheStats()
	blob, _ := json.MarshalIndent(map[string]any{
		"snapshot": snap,
		"imageCache": map[string]any{
			"entries": entries, "decodedBytes": decoded, "encodedBytes": encoded,
		},
		"transcript": transcriptEntries,
	}, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "snapshot.json"), blob, 0o600); err != nil {
		return "", err
	}
	debug.Log("tui2", "/mem dump: %s (heap in use %s, footprint %s)", dir, memreclaim.MiB(snap.HeapInuse), memreclaim.MiB(snap.Native.FootprintBytes))
	return dir, nil
}

// writeHeapProfile writes the gzipped protobuf the pprof tool reads
// (WriteHeapProfile already gzips; wrapping it again yields a file
// `go tool pprof` rejects as "unrecognized profile format").
func writeHeapProfile(path string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := pprof.WriteHeapProfile(f); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
