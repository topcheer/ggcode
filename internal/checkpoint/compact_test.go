package checkpoint

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/util"
)

// ---- helpers -------------------------------------------------------------

// setCompactThresholds lowers the compaction thresholds for one test and
// restores them afterwards. Tests in this package never run in parallel.
func setCompactThresholds(t *testing.T, size int64, events, minDead int) {
	t.Helper()
	oldSize, oldEvents, oldDead := compactSizeThreshold, compactEventThreshold, compactMinDeadEvents
	compactSizeThreshold, compactEventThreshold, compactMinDeadEvents = size, events, minDead
	t.Cleanup(func() {
		compactSizeThreshold, compactEventThreshold, compactMinDeadEvents = oldSize, oldEvents, oldDead
	})
}

// disableCompaction keeps every journal as is for a reference open.
func disableCompaction(t *testing.T) {
	t.Helper()
	setCompactThresholds(t, 1<<62, 1<<30, 1<<30)
}

func resetReplayCache() {
	replayCache.mu.Lock()
	replayCache.m = map[string]replayEntry{}
	replayCache.order = nil
	replayCache.mu.Unlock()
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

// writeBusyJournal fills path with more history than the Manager keeps: saves
// edits of f under capacity max, a new file g, then three undos so the redo
// stack and the corrections list are populated too. Returns the writer and
// the ids of every r1 checkpoint in order.
func writeBusyJournal(t *testing.T, path, f, g string, max, saves int) (*Manager, []string) {
	t.Helper()
	w := openPersistentManagerAt(max, path)
	w.StartRun("r1")
	var ids []string
	for i := 1; i <= saves; i++ {
		cp := w.SaveWithExistence(f, fmt.Sprintf("v%d", i-1), fmt.Sprintf("v%d", i), "edit_file", true)
		ids = append(ids, cp.ID)
	}
	w.StartRun("r2")
	w.SaveWithExistence(g, "", "g1", "write_file", false)
	w.SaveWithExistence(g, "g1", "g2", "edit_file", true)
	for i := 0; i < 3; i++ {
		if _, err := w.Undo("user"); err != nil {
			t.Fatalf("undo %d: %v", i, err)
		}
	}
	return w, ids
}

// assertSameState fails when got differs from want in anything a replay
// rebuilds. Times are compared by instant: the writer's time.Time values carry
// a monotonic reading that the JSON round trip strips.
func assertSameState(t *testing.T, want, got *Manager) {
	t.Helper()
	want.mu.Lock()
	w := snapshotLocked(want)
	want.mu.Unlock()
	got.mu.Lock()
	g := snapshotLocked(got)
	got.mu.Unlock()

	if len(g.checkpoints) != len(w.checkpoints) {
		t.Fatalf("live checkpoints = %d, want %d", len(g.checkpoints), len(w.checkpoints))
	}
	for i := range w.checkpoints {
		a, b := w.checkpoints[i], g.checkpoints[i]
		if a.ID != b.ID || a.FilePath != b.FilePath || a.OldContent != b.OldContent ||
			a.NewContent != b.NewContent || a.Existed != b.Existed || a.ToolCall != b.ToolCall ||
			a.RunID != b.RunID || a.Intent != b.Intent || !a.Timestamp.Equal(b.Timestamp) {
			t.Fatalf("checkpoint %d differs:\n want %+v\n got  %+v", i, a, b)
		}
	}
	if len(g.redoStack) != len(w.redoStack) {
		t.Fatalf("redo stack = %d entries, want %d", len(g.redoStack), len(w.redoStack))
	}
	for i := range w.redoStack {
		if w.redoStack[i].ID != g.redoStack[i].ID {
			t.Fatalf("redo[%d] = %s, want %s", i, g.redoStack[i].ID, w.redoStack[i].ID)
		}
	}
	if fmt.Sprint(g.evictedRuns) != fmt.Sprint(w.evictedRuns) {
		t.Fatalf("evictedRuns = %v, want %v", g.evictedRuns, w.evictedRuns)
	}
	if fmt.Sprint(g.fileExisted) != fmt.Sprint(w.fileExisted) {
		t.Fatalf("fileExisted = %v, want %v", g.fileExisted, w.fileExisted)
	}
	if g.currentRunID != w.currentRunID {
		t.Fatalf("currentRunID = %q, want %q", g.currentRunID, w.currentRunID)
	}
	if len(g.corrections) != len(w.corrections) {
		t.Fatalf("corrections = %d entries, want %d", len(g.corrections), len(w.corrections))
	}
	for i := range w.corrections {
		a, b := w.corrections[i], g.corrections[i]
		if fmt.Sprint(a.Files) != fmt.Sprint(b.Files) || a.ToolCall != b.ToolCall || a.RunID != b.RunID ||
			a.Source != b.Source || !a.Time.Equal(b.Time) {
			t.Fatalf("correction %d differs:\n want %+v\n got  %+v", i, a, b)
		}
	}
}

// ---- compaction keeps exactly the live events ----------------------------

func TestCompactKeepsLiveEvents(t *testing.T) {
	resetReplayCache()
	base := t.TempDir()
	path := filepath.Join(base, "journal", "j.jsonl")
	f := filepath.Join(base, "a.txt")
	g := filepath.Join(base, "g.txt")
	if err := os.WriteFile(f, []byte("v0"), 0644); err != nil {
		t.Fatal(err)
	}
	w, ids := writeBusyJournal(t, path, f, g, 10, 40)
	before := fileSize(t, path)

	// 2 start_runs + 42 saves + 3 undos = 47 events, 19 of them live (7 r1
	// checkpoints, 3 redo entries, 3 corrections, the r2 run).
	setCompactThresholds(t, 1<<62, 20, 10)
	replays := JournalReplays()
	m := openPersistentManagerAt(10, path)
	if JournalReplays()-replays != 1 {
		t.Fatalf("replays = %d, want 1", JournalReplays()-replays)
	}
	after := fileSize(t, path)
	if after >= before {
		t.Fatalf("compacted journal = %d bytes, want < %d", after, before)
	}
	assertSameState(t, w, m)

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Capacity 10 evicted the oldest r1 edits (and two more when the r2 saves
	// arrived): those are the dead weight that must be gone, while every id the
	// writer still serves (its checkpoints and its redo stack) stays.
	live := map[string]bool{}
	for _, cp := range w.List() {
		live[cp.ID] = true
	}
	w.mu.Lock()
	for _, cp := range w.redoStack {
		live[cp.ID] = true
	}
	w.mu.Unlock()
	dead := 0
	for i, id := range ids {
		want := live[id]
		if !want {
			dead++
		}
		if got := strings.Contains(string(content), id); got != want {
			t.Fatalf("checkpoint %d (%s) present in compacted file = %v, want %v", i, id, got, want)
		}
	}
	if dead != 32 {
		t.Fatalf("evicted r1 edits = %d, want 32 (the fixture must have dead weight)", dead)
	}
	if n := strings.Count(string(content), "\n"); n != 19 {
		t.Fatalf("compacted file has %d lines, want 19 (the live event sequence)", n)
	}
	if _, err := os.Stat(path + ".compact-tmp"); !os.IsNotExist(err) {
		t.Fatalf("temp file left behind: %v", err)
	}

	// The compacted file is what the next open reads: drop the cache so the
	// reopen really replays it (m itself was built from the original events)
	// and must land in the same state; the open after that is a cache hit.
	resetReplayCache()
	replays = JournalReplays()
	again := openPersistentManagerAt(10, path)
	if JournalReplays()-replays != 1 {
		t.Fatalf("reopen of the compacted file replayed %d times, want 1", JournalReplays()-replays)
	}
	assertSameState(t, w, again)
	replays = JournalReplays()
	openPersistentManagerAt(10, path)
	if JournalReplays()-replays != 0 {
		t.Fatalf("third open replayed %d times, want 0 (cache)", JournalReplays()-replays)
	}

	// Every live undo step is still served: undoing the surviving r1 edits
	// rolls f back to their baselines (ids[32] = {old v32, new v33}); the new
	// file g was already removed by the fixture's undos.
	for i := 0; i < 6; i++ {
		if _, err := again.Undo("user"); err != nil {
			t.Fatalf("undo %d after compaction: %v", i, err)
		}
	}
	if b, _ := os.ReadFile(f); string(b) != "v33" {
		t.Fatalf("f = %q after 6 undos, want %q", b, "v33")
	}
	if _, err := os.Stat(g); !os.IsNotExist(err) {
		t.Fatalf("g should be removed by undoing its creation, stat err=%v", err)
	}
	// The evicted-run guard survives compaction: r1 is the tail run and its
	// baseline was evicted, so undo-run must still refuse.
	if _, err := again.UndoRun(); err == nil || !strings.Contains(err.Error(), "evicted") {
		t.Fatalf("UndoRun on a run with evicted baselines = %v, want the evicted refusal", err)
	}
	if _, err := again.Undo("user"); err != nil {
		t.Fatalf("7th undo: %v", err)
	}
	if b, _ := os.ReadFile(f); string(b) != "v32" {
		t.Fatalf("f = %q after 7 undos, want %q", b, "v32")
	}
	// Redo survives too, all the way back to the latest state.
	redos := 0
	for again.CanRedo() {
		if _, err := again.Redo(); err != nil {
			t.Fatalf("redo %d: %v", redos, err)
		}
		redos++
	}
	if redos != 10 {
		t.Fatalf("redos = %d, want 10 (3 pre-compaction + 7 just undone)", redos)
	}
	if b, _ := os.ReadFile(g); string(b) != "g2" {
		t.Fatalf("g = %q after redoing everything, want %q", b, "g2")
	}
	if b, _ := os.ReadFile(f); string(b) != "v40" {
		t.Fatalf("f = %q after redoing everything, want %q (the newest r1 edit)", b, "v40")
	}
}

// A journal that is entirely live (50 big checkpoints right under the
// capacity) is not rewritten on every open.
func TestCompactLeavesAllLiveJournalAlone(t *testing.T) {
	resetReplayCache()
	path := filepath.Join(t.TempDir(), "j.jsonl")
	w := openPersistentManagerAt(50, path)
	w.StartRun("r1")
	for i := 0; i < 50; i++ {
		w.SaveWithExistence(filepath.Join(t.TempDir(), fmt.Sprintf("f%d.txt", i)), "old", "new", "edit_file", true)
	}
	before := fileSize(t, path)
	setCompactThresholds(t, 1, 1<<30, 0) // size threshold 1 byte: size alone triggers
	resetReplayCache()
	openPersistentManagerAt(50, path)
	if after := fileSize(t, path); after != before {
		t.Fatalf("all-live journal rewritten: %d -> %d bytes", before, after)
	}
}

// ---- concurrent opens of one workspace compact once ----------------------

func TestConcurrentOpensReplayOnceAndCompactOnce(t *testing.T) {
	resetReplayCache()
	base := t.TempDir()
	path := filepath.Join(base, "j.jsonl")
	f := filepath.Join(base, "a.txt")
	w, _ := writeBusyJournal(t, path, f, filepath.Join(base, "g.txt"), 50, 80)
	before := fileSize(t, path)
	setCompactThresholds(t, 1<<62, 20, 10)

	replays := JournalReplays()
	const openers = 16
	managers := make([]*Manager, openers)
	var wg sync.WaitGroup
	for i := range managers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			managers[i] = openPersistentManagerAt(50, path)
		}(i)
	}
	wg.Wait()
	if got := JournalReplays() - replays; got != 1 {
		t.Fatalf("concurrent openers replayed %d times, want 1", got)
	}
	after := fileSize(t, path)
	if after >= before {
		t.Fatalf("journal = %d bytes after concurrent opens, want < %d", after, before)
	}
	if _, err := os.Stat(path + ".compact-tmp"); !os.IsNotExist(err) {
		t.Fatalf("temp file left behind: %v", err)
	}
	for i, m := range managers {
		assertSameState(t, w, m)
		if i > 0 && fmt.Sprint(managers[0].List()) != fmt.Sprint(m.List()) {
			t.Fatalf("opener %d got a different state", i)
		}
	}
	// The file they produced replays to the same state.
	resetReplayCache()
	assertSameState(t, w, openPersistentManagerAt(50, path))
}

// Another live process holding the compaction lock means: never rewrite, just
// replay.
func TestCompactSkippedWhenAnotherProcessHoldsLock(t *testing.T) {
	resetReplayCache()
	base := t.TempDir()
	path := filepath.Join(base, "j.jsonl")
	w, _ := writeBusyJournal(t, path, filepath.Join(base, "a.txt"), filepath.Join(base, "g.txt"), 50, 80)
	before := fileSize(t, path)
	setCompactThresholds(t, 1<<62, 20, 10)

	release, err := util.TryFileLock(path + ".lock")
	if err != nil {
		t.Fatalf("holding the compaction lock: %v", err)
	}
	defer release()

	replays := JournalReplays()
	m := openPersistentManagerAt(50, path)
	if JournalReplays()-replays != 1 {
		t.Fatalf("replays = %d, want 1", JournalReplays()-replays)
	}
	if after := fileSize(t, path); after != before {
		t.Fatalf("journal rewritten while another process holds the lock: %d -> %d bytes", before, after)
	}
	assertSameState(t, w, m)
}

// The first opener compacts; one that was waiting on the lock re-checks the
// file under the lock and reads the already compacted journal instead of
// rewriting it again.
func TestOpenerWaitingForLockSeesCompactedFile(t *testing.T) {
	resetReplayCache()
	base := t.TempDir()
	path := filepath.Join(base, "j.jsonl")
	w, _ := writeBusyJournal(t, path, filepath.Join(base, "a.txt"), filepath.Join(base, "g.txt"), 50, 80)
	before := fileSize(t, path)
	// Size threshold 1 byte: the opener takes the blocking lock before replay.
	setCompactThresholds(t, 1, 1<<30, 0)

	release, err := util.TryFileLock(path + ".lock")
	if err != nil {
		t.Fatalf("holding the compaction lock: %v", err)
	}
	defer release()

	done := make(chan *Manager, 1)
	go func() { done <- openPersistentManagerAt(50, path) }()
	// Wait for the opener to be parked on the lock (it retries every 10 ms).
	time.Sleep(300 * time.Millisecond)

	// "Another process" compacts while the opener waits.
	ref := NewManager(50)
	events, _, complete, err := replayJournal(path, ref)
	if err != nil || !complete {
		t.Fatalf("reference replay: %d events, complete=%v, %v", events, complete, err)
	}
	id, err := identOf(path)
	if err != nil {
		t.Fatal(err)
	}
	id2, ok := compactJournal(path, ref, id, events, func() {})
	if !ok {
		t.Fatal("reference compaction did not swap the file")
	}
	if id2.size >= before {
		t.Fatalf("compacted = %d bytes, want < %d", id2.size, before)
	}
	release()

	select {
	case m := <-done:
		assertSameState(t, w, m)
		id3, err := identOf(path)
		if err != nil {
			t.Fatal(err)
		}
		if !id3.same(id2) {
			t.Fatalf("waiting opener rewrote the file again: %d bytes, compacted was %d", id3.size, id2.size)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("opener still blocked on the lock 15s after it was released")
	}
}

// ---- one replay per process per workspace -------------------------------

func TestOneReplayPerProcessPerWorkspace(t *testing.T) {
	resetReplayCache()
	path := filepath.Join(t.TempDir(), "j.jsonl")
	f := filepath.Join(t.TempDir(), "a.txt")
	w := openPersistentManagerAt(50, path)
	w.StartRun("r1")
	w.SaveWithExistence(f, "a", "b", "edit_file", true)

	replays := JournalReplays()
	for i := 0; i < 20; i++ {
		m := openPersistentManagerAt(50, path)
		if len(m.checkpoints) != 1 || m.currentRunID != "r1" {
			t.Fatalf("open %d: %d checkpoints, run %q", i, len(m.checkpoints), m.currentRunID)
		}
	}
	if got := JournalReplays() - replays; got != 1 {
		t.Fatalf("20 seat builds replayed %d times, want 1", got)
	}

	// A change to the file invalidates the cached replay.
	w.StartRun("r-late")
	m := openPersistentManagerAt(50, path)
	if got := JournalReplays() - replays; got != 2 {
		t.Fatalf("replays after an append = %d, want 2", got)
	}
	if m.currentRunID != "r-late" {
		t.Fatalf("currentRunID = %q, want r-late", m.currentRunID)
	}

	// A different capacity replays under its own entry.
	openPersistentManagerAt(10, path)
	if got := JournalReplays() - replays; got != 3 {
		t.Fatalf("replays after a capacity change = %d, want 3", got)
	}
}

// ---- ListPersisted answers from memory -----------------------------------

func TestListPersistedServesFromReplayCache(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	ws := t.TempDir()
	resetReplayCache()

	mgr := NewPersistentManager(50, ws)
	mgr.StartRun("run-1")
	mgr.Save(filepath.Join(ws, "a.go"), "old-a", "new-a", "edit_file")
	mgr.Save(filepath.Join(ws, "b.go"), "old-b", "new-b", "write_file")

	replays := JournalReplays()
	for i := 0; i < 5; i++ {
		if got := ListPersisted(50, ws); len(got) != 2 {
			t.Fatalf("ListPersisted #%d = %d checkpoints, want 2", i, len(got))
		}
	}
	if got := JournalReplays() - replays; got != 1 {
		t.Fatalf("5 listings replayed %d times, want 1 (first call only)", got)
	}
	if _, err := mgr.Undo("user"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if got := ListPersisted(50, ws); len(got) != 1 {
			t.Fatalf("ListPersisted after undo #%d = %d checkpoints, want 1", i, len(got))
		}
	}
	if got := JournalReplays() - replays; got != 2 {
		t.Fatalf("listings after an append replayed %d times, want exactly 1 more", got)
	}
	// The seat-build path shares the same entry.
	open := NewPersistentManager(50, ws)
	if got := JournalReplays() - replays; got != 2 {
		t.Fatalf("seat build after the listing replayed again (%d), want a cache hit", got)
	}
	if len(open.checkpoints) != 1 {
		t.Fatalf("seat build saw %d checkpoints, want 1", len(open.checkpoints))
	}
}

// ---- replay allocations ---------------------------------------------------

// A replay allocates about the journal's own bytes (the content strings the
// live checkpoints own) and nothing proportional on top: the previous reader
// copied every line with string(line) before decoding it.
func TestReplayAllocationsTrackFileSize(t *testing.T) {
	resetReplayCache()
	path := filepath.Join(t.TempDir(), "j.jsonl")
	w := openPersistentManagerAt(50, path)
	w.StartRun("r1")
	big := strings.Repeat("x", 128*1024)
	for i := 0; i < 24; i++ {
		w.SaveWithExistence(filepath.Join(t.TempDir(), fmt.Sprintf("f%d.txt", i)), big, big+"tail", "edit_file", true)
	}
	size := fileSize(t, path)

	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	m := NewManager(50)
	if n, _, complete, err := replayJournal(path, m); err != nil || !complete || n != 25 {
		t.Fatalf("replay: %d events, %v (want 1 start_run + 24 saves)", n, err)
	}
	runtime.ReadMemStats(&after)
	alloc := after.TotalAlloc - before.TotalAlloc
	if limit := uint64(size) * 13 / 10; alloc > limit {
		t.Fatalf("replay allocated %d bytes for a %d-byte journal, want <= %d (1.3x)", alloc, size, limit)
	}
	// The frozen pre-change reader on the same file, for the before/after.
	runtime.GC()
	runtime.ReadMemStats(&before)
	if _, err := legacyReplay(path, 50); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	legacyAlloc := after.TotalAlloc - before.TotalAlloc
	if alloc >= legacyAlloc {
		t.Fatalf("replay allocates %d bytes, the pre-change reader %d: the copy-per-line saving is gone", alloc, legacyAlloc)
	}
	t.Logf("journal %d bytes: replay allocated %d bytes (%.2fx), pre-change reader %d bytes (%.2fx)",
		size, alloc, float64(alloc)/float64(size), legacyAlloc, float64(legacyAlloc)/float64(size))
}

// ---- format: a pre-compaction reader still reads a compacted file ---------

// legacyEvent / legacyState / legacyReplay are the journal reader frozen
// verbatim from before compaction existed (Scanner + json.Unmarshal per line,
// the old event switch without compact/correction handling). A binary built
// from that code must read a file this build compacted and end up with the
// same checkpoints, redo stack and current run.
type legacyEvent struct {
	Type   string      `json:"type"`
	Cp     *Checkpoint `json:"cp,omitempty"`
	RunID  string      `json:"run_id,omitempty"`
	ID     string      `json:"id,omitempty"`
	Source string      `json:"source,omitempty"`
	Files  []string    `json:"files,omitempty"`
	Time   time.Time   `json:"time"`
}

type legacyState struct {
	max          int
	checkpoints  []Checkpoint
	redoStack    []Checkpoint
	evictedRuns  map[string]bool
	fileExisted  map[string]bool
	corrections  []Correction
	currentRunID string
}

func legacyReplay(path string, max int) (*legacyState, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s := &legacyState{max: max}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		var ev legacyEvent
		if jerr := json.Unmarshal(line, &ev); jerr != nil {
			break
		}
		s.apply(ev)
	}
	return s, nil
}

func (s *legacyState) apply(ev legacyEvent) {
	switch ev.Type {
	case "start_run":
		s.currentRunID = ev.RunID
	case "save":
		if ev.Cp == nil {
			return
		}
		s.checkpoints = append(s.checkpoints, *ev.Cp)
		if s.fileExisted == nil {
			s.fileExisted = make(map[string]bool)
		}
		if _, seen := s.fileExisted[ev.Cp.FilePath]; !seen {
			s.fileExisted[ev.Cp.FilePath] = ev.Cp.Existed
		}
		for len(s.checkpoints) > s.max {
			evictIdx := 0
			for i, c := range s.checkpoints {
				if c.RunID != s.currentRunID {
					evictIdx = i
					break
				}
			}
			if s.evictedRuns == nil {
				s.evictedRuns = make(map[string]bool)
			}
			s.evictedRuns[s.checkpoints[evictIdx].RunID] = true
			s.checkpoints = append(s.checkpoints[:evictIdx], s.checkpoints[evictIdx+1:]...)
		}
		s.redoStack = nil
	case "undo":
		if len(s.checkpoints) == 0 {
			return
		}
		cp := s.checkpoints[len(s.checkpoints)-1]
		s.checkpoints = s.checkpoints[:len(s.checkpoints)-1]
		s.redoStack = append(s.redoStack, cp)
	case "redo":
		if len(s.redoStack) == 0 {
			return
		}
		cp := s.redoStack[len(s.redoStack)-1]
		s.redoStack = s.redoStack[:len(s.redoStack)-1]
		s.checkpoints = append(s.checkpoints, cp)
	case "revert":
		idx := -1
		for i, c := range s.checkpoints {
			if c.ID == ev.ID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return
		}
		s.checkpoints = s.checkpoints[:idx]
		s.redoStack = nil
	case "undo_run":
		var indices []int
		for i := len(s.checkpoints) - 1; i >= 0; i-- {
			if s.checkpoints[i].RunID != ev.RunID {
				break
			}
			indices = append(indices, i)
		}
		if len(indices) == 0 {
			return
		}
		cutoff := indices[len(indices)-1]
		removed := make([]Checkpoint, len(s.checkpoints[cutoff:]))
		copy(removed, s.checkpoints[cutoff:])
		s.checkpoints = s.checkpoints[:cutoff]
		delete(s.evictedRuns, ev.RunID)
		for i := len(removed) - 1; i >= 0; i-- {
			s.redoStack = append(s.redoStack, removed[i])
		}
	case "drop_run_files":
		for _, f := range ev.Files {
			for j := len(s.checkpoints) - 1; j >= 0; j-- {
				if s.checkpoints[j].FilePath == f && s.checkpoints[j].RunID == ev.RunID {
					s.checkpoints = append(s.checkpoints[:j], s.checkpoints[j+1:]...)
				}
			}
		}
	case "clear":
		s.checkpoints = nil
		s.redoStack = nil
		s.corrections = nil
		s.evictedRuns = nil
		s.fileExisted = nil
	case "clear_corrections":
		s.corrections = nil
	}
}

// idsOf renders a checkpoint sequence by id (times carry monotonic readings
// on the writer side that a JSON round trip strips, so Sprint would differ).
func idsOf(cps []Checkpoint) string {
	ids := make([]string, len(cps))
	for i, cp := range cps {
		ids[i] = cp.ID
	}
	return strings.Join(ids, ",")
}

func TestCompactedJournalRoundTripsWithLegacyReader(t *testing.T) {
	resetReplayCache()
	base := t.TempDir()
	path := filepath.Join(base, "j.jsonl")
	w, _ := writeBusyJournal(t, path, filepath.Join(base, "a.txt"), filepath.Join(base, "g.txt"), 50, 80)

	// Sanity: the frozen reader and this build agree on the uncompacted file.
	legacyBefore, err := legacyReplay(path, 50)
	if err != nil {
		t.Fatal(err)
	}
	if idsOf(legacyBefore.checkpoints) != idsOf(w.List()) {
		t.Fatal("frozen reader disagrees with this build on the uncompacted journal")
	}

	setCompactThresholds(t, 1<<62, 20, 10)
	m := openPersistentManagerAt(50, path)

	legacy, err := legacyReplay(path, 50)
	if err != nil {
		t.Fatal(err)
	}
	if idsOf(legacy.checkpoints) != idsOf(m.List()) {
		t.Fatalf("legacy reader checkpoints differ:\n got  %s\n want %s", idsOf(legacy.checkpoints), idsOf(m.List()))
	}
	if idsOf(legacy.redoStack) != idsOf(m.redoStack) {
		t.Fatalf("legacy reader redo stack differs:\n got  %s\n want %s", idsOf(legacy.redoStack), idsOf(m.redoStack))
	}
	if legacy.currentRunID != m.currentRunID {
		t.Fatalf("legacy reader currentRunID = %q, want %q", legacy.currentRunID, m.currentRunID)
	}
	if idsOf(legacy.checkpoints) == "" || len(legacy.redoStack) != 3 {
		t.Fatalf("legacy reader state degenerate: %d checkpoints, %d redo", len(legacy.checkpoints), len(legacy.redoStack))
	}
}

// ---- torn tails, long lines and the writer after a rename -----------------

func TestReplayTruncatesTornTail(t *testing.T) {
	resetReplayCache()
	path := filepath.Join(t.TempDir(), "j.jsonl")
	f := filepath.Join(t.TempDir(), "a.txt")
	w := openPersistentManagerAt(50, path)
	w.SaveWithExistence(f, "a", "b", "edit_file", true)
	w.SaveWithExistence(f, "b", "c", "edit_file", true)
	torn, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := torn.WriteString(`{"type":"save","cp":{"id":"torn","file_path":"x","old_content`); err != nil {
		t.Fatal(err)
	}
	torn.Close()

	m := openPersistentManagerAt(50, path)
	if len(m.checkpoints) != 2 {
		t.Fatalf("checkpoints after torn tail = %d, want 2", len(m.checkpoints))
	}
	content, _ := os.ReadFile(path)
	if strings.Contains(string(content), "torn") {
		t.Fatal("torn tail still in the journal")
	}
	if !strings.HasSuffix(string(content), "\n") {
		t.Fatal("journal does not end on a line boundary after truncation")
	}
	// The writer keeps appending to the truncated file and the next replay
	// sees the new event on its own line.
	w.SaveWithExistence(f, "c", "d", "edit_file", true)
	if got := len(openPersistentManagerAt(50, path).checkpoints); got != 3 {
		t.Fatalf("checkpoints after append past a truncation = %d, want 3", got)
	}
}

func TestWriterAppendsToCompactedFile(t *testing.T) {
	resetReplayCache()
	base := t.TempDir()
	path := filepath.Join(base, "j.jsonl")
	f := filepath.Join(base, "a.txt")
	w, _ := writeBusyJournal(t, path, f, filepath.Join(base, "g.txt"), 50, 80)
	setCompactThresholds(t, 1<<62, 20, 10)
	m := openPersistentManagerAt(50, path)
	live := len(m.List())

	// w predates the rename; its next event must land in the new file.
	cp := w.SaveWithExistence(f, "x", "y", "edit_file", true)
	after := openPersistentManagerAt(50, path)
	if len(after.List()) != live+1 {
		t.Fatalf("checkpoints after a save past a compaction = %d, want %d", len(after.List()), live+1)
	}
	if last := after.Last(); last == nil || last.ID != cp.ID {
		t.Fatalf("last checkpoint after compaction = %+v, want %s", last, cp.ID)
	}
}

func TestLineReader(t *testing.T) {
	long := strings.Repeat("a", 300*1024)
	cases := []struct {
		name string
		in   string
		want []string
	}{
		{name: "jsonl", in: "{\"a\":1}\n{\"b\":2}\n", want: []string{`{"a":1}`, `{"b":2}`}},
		{name: "blank lines kept as empty tokens", in: "\n\nx\n", want: []string{"", "", "x"}},
		{name: "crlf", in: "a\r\nb\r\n", want: []string{"a", "b"}},
		{name: "unterminated last line", in: "a\nb", want: []string{"a", "b"}},
		{name: "empty", in: "", want: nil},
		{name: "line larger than the reader buffer", in: long + "\n" + long + "\n", want: []string{long, long}},
	}
	for _, tc := range cases {
		lr := newLineReader(strings.NewReader(tc.in))
		var got []string
		for {
			line, err := lr.next()
			if err != nil {
				break
			}
			got = append(got, string(line))
			if len(got) > len(tc.want)+1 {
				break
			}
		}
		if fmt.Sprint(got) != fmt.Sprint(tc.want) {
			t.Errorf("%s: lines = %d %q, want %d %q", tc.name, len(got), got, len(tc.want), tc.want)
		}
	}

	// Offsets drive torn-tail truncation: lineStart is where each line begins.
	lr := newLineReader(strings.NewReader("ab\n\ncdef\n"))
	var starts []int64
	for {
		if _, err := lr.next(); err != nil {
			break
		}
		starts = append(starts, lr.lineStart)
	}
	if fmt.Sprint(starts) != "[0 3 4]" {
		t.Errorf("line starts = %v, want [0 3 4]", starts)
	}
}
