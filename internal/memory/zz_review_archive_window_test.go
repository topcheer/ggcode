package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// save_memory used to archive the outgoing version by renaming the live file
// into .history and only then renaming the new version in: between the two
// renames LoadKey saw ENOENT and returned ("", nil) for a key that exists.
// The archive is a copy now, so the live file never disappears.
func TestSaveMemoryArchiveNeverHidesLiveKey(t *testing.T) {
	am := newAutoMemory3818(t)
	if err := am.SaveMemory("live-key", "v0"); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(am.dir, "live-key.md")

	// Deterministic half: archiving keeps the live file in place and the
	// archived copy carries the old content and the version's own mtime.
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(live, old, old); err != nil {
		t.Fatal(err)
	}
	dst, err := am.archiveCopy("live-key", live)
	if err != nil || dst == "" {
		t.Fatalf("archiveCopy = (%q, %v), want a .history destination", dst, err)
	}
	if data, err := os.ReadFile(live); err != nil || string(data) != "v0" {
		t.Fatalf("live file must stay in place after archiving, got (%q, %v)", data, err)
	}
	if data, err := os.ReadFile(dst); err != nil || string(data) != "v0" {
		t.Fatalf("archived copy = (%q, %v), want v0", data, err)
	}
	if info, err := os.Stat(dst); err != nil || !info.ModTime().Equal(old) {
		t.Fatalf("archived mtime = %v (%v), want the version's own %v", info.ModTime(), err, old)
	}

	// Concurrent half: 100 saves while a reader keeps calling LoadKey; the
	// key must never read as empty.
	var wErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 1; i <= 100; i++ {
			if err := am.SaveMemory("live-key", fmt.Sprintf("v%d", i)); err != nil {
				wErr = err
				return
			}
		}
	}()
	empty, reads := 0, 0
	for i := 0; i < 4000; i++ {
		v, err := am.LoadKey("live-key")
		if err != nil {
			t.Fatalf("LoadKey: %v", err)
		}
		if v == "" {
			empty++
		}
		reads++
	}
	wg.Wait()
	if wErr != nil {
		t.Fatalf("SaveMemory: %v", wErr)
	}
	if reads < 100 {
		t.Fatalf("only %d reads ran; tighten the loop", reads)
	}
	if empty != 0 {
		t.Fatalf("LoadKey returned empty content %d of %d times while saving (archive window regression)", empty, reads)
	}
	cur, err := am.LoadKey("live-key")
	if err != nil || cur != "v100" {
		t.Fatalf("final live content = (%q, %v), want v100", cur, err)
	}
	matches, _ := filepath.Glob(filepath.Join(am.dir, historyDirName, "live-key.*.md"))
	if len(matches) < 100 {
		t.Fatalf("history versions = %d, want >= 100 archived copies", len(matches))
	}
	// History must stay usable as versions: the first archived copy holds v0
	// and the as_of view before any save still resolves to the original.
	if content, _, found, err := am.ReadMemoryAsOf("live-key", time.Now().Add(-30*time.Minute)); err != nil || !found || content != "v0" {
		t.Fatalf("ReadMemoryAsOf(old) = (%q, found=%v, %v), want v0", content, found, err)
	}
}
