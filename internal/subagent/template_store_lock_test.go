package subagent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// twoStoresSameDir returns two independent TemplateStore values sharing one
// directory, the way two ggcode processes in the same workspace do.
func twoStoresSameDir(t *testing.T) (a, b *TemplateStore, dir string) {
	t.Helper()
	dir = t.TempDir()
	return &TemplateStore{dir: dir}, &TemplateStore{dir: dir}, dir
}

func assertNoLockFile(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, templateLockFileName)); !os.IsNotExist(err) {
		t.Fatalf("lock file %s left behind (stat err = %v)", filepath.Join(dir, templateLockFileName), err)
	}
}

func readTemplateJSON(t *testing.T, dir, name string) map[string]interface{} {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, sanitizeName(name)+".json"))
	if err != nil {
		t.Fatalf("read template file: %v", err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("template file is not valid JSON: %v", err)
	}
	return m
}

// Version round-trip: Save writes version 1 on disk, Load and List report it.
func TestTemplateStoreVersionRoundTrip(t *testing.T) {
	s := &TemplateStore{dir: t.TempDir()}
	if err := s.Save(NamedAgentTemplate{Name: "versioned", SystemPrompt: "p"}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	raw := readTemplateJSON(t, s.dir, "versioned")
	got, ok := raw["version"].(float64)
	if !ok || int(got) != namedAgentTemplateVersion {
		t.Fatalf("file version = %v, want %d", raw["version"], namedAgentTemplateVersion)
	}

	loaded, err := s.Load("versioned")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Version != namedAgentTemplateVersion {
		t.Fatalf("loaded version = %d, want %d", loaded.Version, namedAgentTemplateVersion)
	}

	list, err := s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 || list[0].Version != namedAgentTemplateVersion {
		t.Fatalf("List versions = %+v, want one template at version %d", list, namedAgentTemplateVersion)
	}
}

// Legacy files (no version field) load as version 1 and are upgraded by the
// next Save without losing their timestamps or content.
func TestTemplateStoreLegacyFileLoadsAsVersionOne(t *testing.T) {
	dir := t.TempDir()
	legacy := `{
  "name": "legacy",
  "description": "d",
  "system_prompt": "old prompt",
  "tools": ["read_file"],
  "created_at": "2024-01-01T00:00:00Z",
  "updated_at": "2024-01-02T00:00:00Z"
}`
	if err := os.WriteFile(filepath.Join(dir, "legacy.json"), []byte(legacy), 0644); err != nil {
		t.Fatal(err)
	}
	s := &TemplateStore{dir: dir}

	loaded, err := s.Load("legacy")
	if err != nil {
		t.Fatalf("Load legacy: %v", err)
	}
	if loaded.Version != namedAgentTemplateVersion {
		t.Fatalf("legacy version = %d, want %d", loaded.Version, namedAgentTemplateVersion)
	}
	if loaded.SystemPrompt != "old prompt" || loaded.CreatedAt.IsZero() {
		t.Fatalf("legacy content changed on load: %+v", loaded)
	}

	list, err := s.List()
	if err != nil {
		t.Fatalf("List legacy: %v", err)
	}
	if len(list) != 1 || list[0].Version != namedAgentTemplateVersion {
		t.Fatalf("legacy List version = %+v, want %d", list, namedAgentTemplateVersion)
	}

	if err := s.Save(loaded); err != nil {
		t.Fatalf("Save upgrade: %v", err)
	}
	raw := readTemplateJSON(t, dir, "legacy")
	if got, _ := raw["version"].(float64); int(got) != namedAgentTemplateVersion {
		t.Fatalf("upgraded file version = %v, want %d", raw["version"], namedAgentTemplateVersion)
	}
	if raw["system_prompt"] != "old prompt" {
		t.Fatalf("upgraded content lost: %v", raw["system_prompt"])
	}
}

// Every exit path of Save/Delete removes the lock: success, a collision
// failure, and a delete of a missing template.
func TestTemplateStoreLockReleasedOnAllPaths(t *testing.T) {
	s := &TemplateStore{dir: t.TempDir()}

	if err := s.Save(NamedAgentTemplate{Name: "reviewer", SystemPrompt: "p"}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	assertNoLockFile(t, s.dir)

	if err := s.Save(NamedAgentTemplate{Name: "code reviewer", SystemPrompt: "p"}); err != nil {
		t.Fatalf("Save collision seed: %v", err)
	}
	if err := s.Save(NamedAgentTemplate{Name: "code_reviewer", SystemPrompt: "p"}); err == nil {
		t.Fatal("expected collision error")
	}
	assertNoLockFile(t, s.dir)

	if err := s.Delete("does-not-exist"); err == nil {
		t.Fatal("expected delete error for a missing template")
	}
	assertNoLockFile(t, s.dir)

	if err := s.Delete("reviewer"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	assertNoLockFile(t, s.dir)
}

// A lock left behind by a dead process (older than the stale threshold) is
// reclaimed instead of blocking forever.
func TestTemplateStoreLockReclaimsStaleLock(t *testing.T) {
	s := &TemplateStore{dir: t.TempDir()}
	if err := os.MkdirAll(s.dir, 0755); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(s.dir, templateLockFileName)
	if err := os.WriteFile(lockPath, []byte("999999\n"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-templateLockStaleAfter - time.Second)
	if err := os.Chtimes(lockPath, old, old); err != nil {
		t.Fatal(err)
	}

	if err := s.Save(NamedAgentTemplate{Name: "after-stale", SystemPrompt: "p"}); err != nil {
		t.Fatalf("Save after stale lock: %v", err)
	}
	assertNoLockFile(t, s.dir)
	loaded, err := s.Load("after-stale")
	if err != nil || loaded.SystemPrompt != "p" {
		t.Fatalf("round-trip after stale lock: %+v err=%v", loaded, err)
	}
}

// A fresh lock (a live holder) is waited on, then reported as a timeout error;
// it is never treated as stale and never blocks indefinitely.
func TestTemplateStoreLockTimesOutOnLiveLock(t *testing.T) {
	s := &TemplateStore{dir: t.TempDir()}
	if err := os.MkdirAll(s.dir, 0755); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(s.dir, templateLockFileName)
	if err := os.WriteFile(lockPath, []byte("1\n"), 0600); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	err := s.Save(NamedAgentTemplate{Name: "blocked", SystemPrompt: "p"})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected a lock timeout error")
	}
	if !strings.Contains(err.Error(), "locked by another process") {
		t.Fatalf("timeout error = %v, want an explicit lock message", err)
	}
	if elapsed < templateLockTimeout {
		t.Fatalf("gave up after %s, want at least %s", elapsed, templateLockTimeout)
	}
	if _, statErr := os.Stat(lockPath); statErr != nil {
		t.Fatalf("a lock we do not own must not be removed on timeout: %v", statErr)
	}
	if _, loadErr := s.Load("blocked"); loadErr == nil {
		t.Fatal("timed-out Save must not write the template")
	}

	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(NamedAgentTemplate{Name: "blocked", SystemPrompt: "p"}); err != nil {
		t.Fatalf("Save once the lock is gone: %v", err)
	}
	assertNoLockFile(t, s.dir)
}

// Two stores (two processes) saving different templates concurrently keep
// every file: the lock serializes them instead of last-writer-wins.
func TestTemplateStoreCrossStoreConcurrentSaves(t *testing.T) {
	a, b, dir := twoStoresSameDir(t)

	const perStore = 8
	errs := make(chan error, 2*perStore)
	var wg sync.WaitGroup
	for i := 0; i < perStore; i++ {
		for _, job := range []struct {
			store  *TemplateStore
			prefix string
		}{{a, "a"}, {b, "b"}} {
			wg.Add(1)
			go func(store *TemplateStore, prefix string, i int) {
				defer wg.Done()
				name := fmt.Sprintf("%s-%02d", prefix, i)
				if err := store.Save(NamedAgentTemplate{Name: name, SystemPrompt: "p-" + name}); err != nil {
					errs <- err
				}
			}(job.store, job.prefix, i)
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent Save: %v", err)
	}

	list, err := a.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 2*perStore {
		t.Fatalf("templates on disk = %d, want %d (lost update)", len(list), 2*perStore)
	}
	for _, tmpl := range list {
		if tmpl.SystemPrompt != "p-"+tmpl.Name {
			t.Errorf("template %q has prompt %q (torn write)", tmpl.Name, tmpl.SystemPrompt)
		}
	}
	assertNoLockFile(t, dir)
}

// Same-name saves from two stores serialize: the surviving file is a complete
// JSON document holding exactly one writer's prompt, never a mix or a
// truncation, and the timestamps/version are consistent.
func TestTemplateStoreCrossStoreSameNameSerialized(t *testing.T) {
	a, b, dir := twoStoresSameDir(t)

	const writers = 10
	prompts := make([]string, writers)
	for i := range prompts {
		prompts[i] = fmt.Sprintf("prompt-%02d-%s", i, strings.Repeat("x", 2048))
	}
	errs := make(chan error, writers)
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		store := a
		if i%2 == 1 {
			store = b
		}
		wg.Add(1)
		go func(store *TemplateStore, prompt string) {
			defer wg.Done()
			if err := store.Save(NamedAgentTemplate{Name: "shared", SystemPrompt: prompt}); err != nil {
				errs <- err
			}
		}(store, prompts[i])
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("same-name Save: %v", err)
	}

	loaded, err := a.Load("shared")
	if err != nil {
		t.Fatalf("Load survivor: %v", err)
	}
	if loaded.Version != namedAgentTemplateVersion {
		t.Errorf("survivor version = %d, want %d", loaded.Version, namedAgentTemplateVersion)
	}
	matched := false
	for _, want := range prompts {
		if loaded.SystemPrompt == want {
			matched = true
			break
		}
	}
	if !matched {
		t.Fatalf("survivor prompt is torn: %d bytes, prefix %q", len(loaded.SystemPrompt), firstBytes(loaded.SystemPrompt, 24))
	}
	if loaded.CreatedAt.IsZero() || loaded.UpdatedAt.Before(loaded.CreatedAt) {
		t.Errorf("timestamps inconsistent: created=%v updated=%v", loaded.CreatedAt, loaded.UpdatedAt)
	}
	assertNoLockFile(t, dir)
}

func firstBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// Delete and Save of the same name from two stores serialize too: the final
// state is either a complete template or no file, never a stray artifact.
func TestTemplateStoreCrossStoreDeleteVsSave(t *testing.T) {
	a, b, dir := twoStoresSameDir(t)
	if err := a.Save(NamedAgentTemplate{Name: "racy", SystemPrompt: "y"}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	errs := make(chan error, 20)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := a.Save(NamedAgentTemplate{Name: "racy", SystemPrompt: "y"}); err != nil {
				errs <- err
			}
		}()
		go func() {
			defer wg.Done()
			// Deleting a template another writer already removed is a normal
			// race outcome; only lock/IO failures matter here.
			if err := b.Delete("racy"); err != nil && !strings.Contains(err.Error(), "delete template") {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("delete/save race: %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, entry := range entries {
		if entry.Name() != "racy.json" {
			t.Fatalf("race leaked artifact: %s", entry.Name())
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "racy.json")); err == nil {
		loaded, lerr := a.Load("racy")
		if lerr != nil {
			t.Fatalf("survivor unreadable: %v", lerr)
		}
		if loaded.SystemPrompt != "y" || loaded.Version != namedAgentTemplateVersion {
			t.Fatalf("survivor torn: %+v", loaded)
		}
	}
	assertNoLockFile(t, dir)
}

// Mixed Save/Load/Delete across two stores must finish; the file lock and the
// in-process mutex always have the same order, so no deadlock is possible.
func TestTemplateStoreCrossStoreNoDeadlock(t *testing.T) {
	a, b, _ := twoStoresSameDir(t)

	done := make(chan struct{})
	go func() {
		defer close(done)
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			store := a
			if i%2 == 1 {
				store = b
			}
			wg.Add(1)
			go func(store *TemplateStore) {
				defer wg.Done()
				for j := 0; j < 5; j++ {
					_ = store.Save(NamedAgentTemplate{Name: "mix", SystemPrompt: strings.Repeat("z", 64)})
					_, _ = store.Load("mix")
					_ = store.Delete("mix")
				}
			}(store)
		}
		wg.Wait()
	}()

	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("concurrent Save/Load/Delete across stores deadlocked")
	}
}
