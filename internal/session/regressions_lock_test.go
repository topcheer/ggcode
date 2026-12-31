// lock regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package session

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from issue1291_test.go ----

func TestIssue1291_BackfillSkipsWhenLockFails(t *testing.T) {
	dir := t.TempDir()
	store, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	const body = `{"type":"message","role":"user","content":"hi","id":""}
{"type":"message","role":"assistant","content":"yo","id":""}
`
	const sessionID = "sess1291"
	path := filepath.Join(dir, sessionID+".jsonl")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.Mkdir(path+".flock", 0o755); err != nil {
		t.Fatal(err)
	}

	store.backfillTimestamps(sessionID)
	store.backfillIDs(sessionID, map[string]provider.Message{
		"": {Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hi"}}},
	})

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != body {
		t.Fatalf("#1291: file rewritten despite lock failure (lost-update window open):\n%s", after)
	}

	matches, _ := filepath.Glob(path + "*.tmp*")
	if len(matches) > 0 {
		t.Fatalf("rewrite left temp files despite lock failure: %v", matches)
	}

	if err := os.Remove(path + ".flock"); err != nil {
		t.Fatal(err)
	}
	store.backfillTimestamps(sessionID)
	freed, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(freed) == body {
		t.Fatalf("backfill did not run even with an acquirable lock: %s", freed)
	}
}

// ---- from zz_issue4824_reg_test.go ----

// TestIssue4824_CreationRegistryConcurrent holds both #4824 race probes on the
// creation-window registry (createdPending): the lock-free repair that ages
// entries while Save / inCreationWindow run, and Save racing the batch append
// that clears its own registry entry. The race detector is the primary
// assertion; on top of it every write must succeed, the registry must end up
// empty once every batch append cleared its entry, and every file must exist.
func TestIssue4824_CreationRegistryConcurrent(t *testing.T) {
	t.Run("LockFreeRepairRace", func(t *testing.T) {
		dir := t.TempDir()
		s, err := NewJSONLStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		stop := make(chan struct{})
		var wg sync.WaitGroup

		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				ses := &Session{ID: fmt.Sprintf("race-%06d", i), Title: "t", Workspace: "/ws"}
				ses.CreatedAt = time.Now()
				ses.UpdatedAt = time.Now()
				if err := s.Save(ses); err != nil {
					t.Errorf("Save(%s): %v", ses.ID, err)
					return
				}

				if i%7 == 0 {
					s.mu.Lock()
					s.createdPendingMu.Lock()
					for k, v := range s.createdPending {
						s.createdPending[k] = v.Add(-2 * sessionCreationWindow)
					}
					s.createdPendingMu.Unlock()
					s.mu.Unlock()
				}
			}
		}()

		for g := 0; g < 3; g++ {
			wg.Add(1)
			go func(seed int) {
				defer wg.Done()
				for j := 0; ; j++ {
					select {
					case <-stop:
						return
					default:
					}
					id := fmt.Sprintf("race-%06d", (seed*997+j)%(j+1+seed))
					_ = s.inCreationWindow(id)
				}
			}(g)
		}

		time.Sleep(400 * time.Millisecond)
		close(stop)
		wg.Wait()
	})

	t.Run("RegistryBatchClearConcurrent", func(t *testing.T) {
		dir := t.TempDir()
		s, err := NewJSONLStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		const groups, perGroup = 4, 50
		var wg sync.WaitGroup
		for g := 0; g < groups; g++ {
			wg.Add(1)
			go func(g int) {
				defer wg.Done()
				for i := 0; i < perGroup; i++ {
					ses := &Session{ID: fmt.Sprintf("bc-%d-%d", g, i), Workspace: "/ws"}
					ses.CreatedAt = time.Now()
					ses.UpdatedAt = time.Now()
					if err := s.Save(ses); err != nil {
						t.Errorf("Save(%s): %v", ses.ID, err)
						return
					}
					if err := s.AppendMessagesBatchToDisk(ses, []provider.Message{
						{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "hi"}}},
					}); err != nil {
						t.Errorf("AppendMessagesBatchToDisk(%s): %v", ses.ID, err)
						return
					}
				}
			}(g)
		}
		wg.Wait()

		s.createdPendingMu.Lock()
		left := len(s.createdPending)
		s.createdPendingMu.Unlock()
		if left != 0 {
			t.Errorf("createdPending keeps %d entr(ies) although every batch append cleared its own", left)
		}
		files, _ := filepath.Glob(filepath.Join(dir, "bc-*.jsonl"))
		if len(files) != groups*perGroup {
			t.Errorf("expected %d session files on disk, found %d", groups*perGroup, len(files))
		}
	})
}

// TestLoadWithOptionsConcurrentWithIndexRepair pins the fix for the data race
// between LoadWithOptions and List's index repair. LoadWithOptions used to
// toggle the store-wide fullLoad under s.mu, while List repairs a missing or
// stale index with s.mu released (repairIndexOutsideLock -> repairIndex ->
// loadSession), reading that field in the open; the slim migration reaches
// List from its own goroutine at startup, so a load racing the first List
// tripped -race (desktop/wailskit TestRenameSession_* reproduced it). The
// load mode is now handed to loadSession instead of living on the field.
func TestLoadWithOptionsConcurrentWithIndexRepair(t *testing.T) {
	dir := t.TempDir()
	s, err := NewJSONLStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	NoSlimMigration(s)
	ids := []string{"load-race-1", "load-race-2", "load-race-3"}
	for i, id := range ids {
		// The repair scans <id>.jsonl files, so seed them on disk directly.
		body := fmt.Sprintf(`{"type":"message","message":{"role":"user","content":[{"type":"text","text":"hi %d"}]},"ts":"2026-12-01T10:00:0%dZ"}
`, i, i)
		if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			if _, err := s.LoadWithOptions(ids[i%len(ids)], i%2 == 0); err != nil {
				t.Errorf("LoadWithOptions(%s): %v", ids[i%len(ids)], err)
			}
		}(i)
		go func() {
			defer wg.Done()
			if _, err := s.List(); err != nil {
				t.Errorf("List: %v", err)
			}
		}()
	}
	wg.Wait()

	list, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != len(ids) {
		t.Fatalf("after the storm List sees %d sessions, want %d (index repair lost entries)", len(list), len(ids))
	}
}
