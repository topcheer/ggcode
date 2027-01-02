package checkpoint

import (
	"bufio"
	"encoding/json"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/util"
)

// Journal compaction and the per-process replay cache.
//
// The journal is append-only: every save/undo/revert of every seat that shares
// a workspace lands in the same file, and nothing ever removed the entries the
// Manager had already evicted or undone. A busy workspace grew a multi-GB file
// that every seat build and every WebUI GET /api/checkpoints replayed line by
// line (the #1 allocation site of the Room host). Three changes fix that:
//
//   - loadInto streams the journal once per process per file identity: seats of
//     the same workspace share the replayed state through replayCache, keyed by
//     journal path plus the file's identity (size, mtime, head/tail bytes), so
//     any append or rewrite invalidates it.
//   - a journal over compactSizeThreshold bytes or compactEventThreshold events
//     is rewritten on open, keeping only what the Manager still serves
//     (compactJournal).
//   - ListPersisted answers from that cache instead of replaying per request.
//
// The on-disk format is unchanged (one journalEvent per line); a compacted file
// is a sequence of the same events, so binaries that predate this still read it.

var (
	// compactSizeThreshold is the journal size at or above which open compacts.
	compactSizeThreshold int64 = 64 << 20
	// compactEventThreshold bounds replay work on files of many tiny events.
	compactEventThreshold = 10_000
	// compactMinDeadEvents: a rewrite only pays for itself when at least this
	// many events are no longer live; a journal that is all live (50 big
	// checkpoints) is left alone instead of being rewritten on every open.
	compactMinDeadEvents = 128
	// compactMaxRatioDen/Num: the compacted file must be at most 9/10 of the
	// original, otherwise the rename is skipped.
	compactMaxRatioDen, compactMaxRatioNum int64 = 10, 9
)

var journalReplays atomic.Int64

// JournalReplays reports how many times this process has streamed a checkpoint
// journal from disk. Seat builds of one workspace and repeated WebUI checkpoint
// listings are expected to add one replay per journal file identity, not one
// per call; the counter is the diagnostic for that contract.
func JournalReplays() int64 { return journalReplays.Load() }

// fileIdentity pins the exact content a replay was computed from. Size and
// mtime catch appends and truncates; the head/tail hashes catch a same-size
// rewrite within one mtime tick (coarse timestamps on some filesystems), which
// is exactly what a compaction of a small journal looks like.
type fileIdentity struct {
	size    int64
	modTime time.Time
	head    uint64
	tail    uint64
}

const identSpan = 256

func identOf(path string) (fileIdentity, error) {
	f, err := os.Open(path)
	if err != nil {
		return fileIdentity{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return fileIdentity{}, err
	}
	id := fileIdentity{size: st.Size(), modTime: st.ModTime()}
	if id.size == 0 {
		return id, nil
	}
	buf := make([]byte, identSpan)
	if k, err := f.ReadAt(buf, 0); k > 0 && (err == nil || err == io.EOF) {
		id.head = hashBytes(buf[:k])
	}
	if id.size > identSpan {
		if k, err := f.ReadAt(buf, id.size-identSpan); k > 0 && (err == nil || err == io.EOF) {
			id.tail = hashBytes(buf[:k])
		}
	}
	return id, nil
}

func hashBytes(b []byte) uint64 {
	h := fnv.New64a()
	_, _ = h.Write(b)
	return h.Sum64()
}

func (a fileIdentity) same(b fileIdentity) bool {
	return a.size == b.size && a.modTime.Equal(b.modTime) && a.head == b.head && a.tail == b.tail
}

// managerState is a value copy of everything the replay rebuilds; the
// checkpoint strings are shared with the Manager, so a snapshot is cheap.
type managerState struct {
	checkpoints  []Checkpoint
	redoStack    []Checkpoint
	evictedRuns  map[string]bool
	fileExisted  map[string]bool
	corrections  []Correction
	currentRunID string
}

func snapshotLocked(m *Manager) managerState {
	return managerState{
		checkpoints:  cloneCheckpoints(m.checkpoints),
		redoStack:    cloneCheckpoints(m.redoStack),
		evictedRuns:  cloneBoolMap(m.evictedRuns),
		fileExisted:  cloneBoolMap(m.fileExisted),
		corrections:  cloneCorrections(m.corrections),
		currentRunID: m.currentRunID,
	}
}

func (s managerState) clone() managerState {
	return managerState{
		checkpoints:  cloneCheckpoints(s.checkpoints),
		redoStack:    cloneCheckpoints(s.redoStack),
		evictedRuns:  cloneBoolMap(s.evictedRuns),
		fileExisted:  cloneBoolMap(s.fileExisted),
		corrections:  cloneCorrections(s.corrections),
		currentRunID: s.currentRunID,
	}
}

func (s managerState) applyTo(m *Manager) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.checkpoints = cloneCheckpoints(s.checkpoints)
	m.redoStack = cloneCheckpoints(s.redoStack)
	m.evictedRuns = cloneBoolMap(s.evictedRuns)
	m.fileExisted = cloneBoolMap(s.fileExisted)
	m.corrections = cloneCorrections(s.corrections)
	m.currentRunID = s.currentRunID
}

// liveEvents is the number of lines the compacted form of this state takes.
func (s managerState) liveEvents() int {
	n := 1 + len(s.checkpoints) + 2*len(s.redoStack) + len(s.corrections)
	if len(s.redoStack) > 0 {
		n++
	}
	if s.currentRunID != "" {
		n++
	}
	return n
}

func cloneCheckpoints(src []Checkpoint) []Checkpoint {
	if src == nil {
		return nil
	}
	out := make([]Checkpoint, len(src))
	copy(out, src)
	return out
}

func cloneCorrections(src []Correction) []Correction {
	if src == nil {
		return nil
	}
	out := make([]Correction, len(src))
	for i := range src {
		out[i] = src[i]
		out[i].Files = cloneStrings(src[i].Files)
	}
	return out
}

func cloneStrings(src []string) []string {
	if src == nil {
		return nil
	}
	return append([]string(nil), src...)
}

func cloneBoolMap(src map[string]bool) map[string]bool {
	if src == nil {
		return nil
	}
	out := make(map[string]bool, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// replayCache: one replayed state per journal path per process, valid as long
// as the file identity matches. Bounded so a long-lived host that has seen
// many workspaces does not pin their checkpoint contents forever.
const replayCacheMax = 32

type replayEntry struct {
	max   int
	id    fileIdentity
	state managerState
}

var replayCache = struct {
	mu    sync.Mutex
	m     map[string]replayEntry
	order []string
}{m: map[string]replayEntry{}}

func cacheLookup(path string, max int, id fileIdentity) (managerState, bool) {
	replayCache.mu.Lock()
	e, ok := replayCache.m[path]
	replayCache.mu.Unlock()
	if !ok || e.max != max || !e.id.same(id) {
		return managerState{}, false
	}
	return e.state.clone(), true
}

func cacheStore(path string, max int, id fileIdentity, state managerState) {
	replayCache.mu.Lock()
	defer replayCache.mu.Unlock()
	if _, exists := replayCache.m[path]; !exists {
		replayCache.order = append(replayCache.order, path)
		for len(replayCache.order) > replayCacheMax {
			delete(replayCache.m, replayCache.order[0])
			replayCache.order = replayCache.order[1:]
		}
	}
	replayCache.m[path] = replayEntry{max: max, id: id, state: state}
}

func cacheDrop(path string) {
	replayCache.mu.Lock()
	defer replayCache.mu.Unlock()
	if _, exists := replayCache.m[path]; !exists {
		return
	}
	delete(replayCache.m, path)
	for i, p := range replayCache.order {
		if p == path {
			replayCache.order = append(replayCache.order[:i], replayCache.order[i+1:]...)
			break
		}
	}
}

// cacheLen is the diagnostics/test view of the cache size.
func cacheLen() int {
	replayCache.mu.Lock()
	defer replayCache.mu.Unlock()
	return len(replayCache.m)
}

var (
	pathLocksMu sync.Mutex
	pathLocks   = map[string]*sync.Mutex{}
)

// pathMutex serialises openers of one journal inside a process, so concurrent
// seat builds of one workspace replay (and maybe compact) once and the rest
// take the cache.
func pathMutex(path string) *sync.Mutex {
	pathLocksMu.Lock()
	defer pathLocksMu.Unlock()
	mu := pathLocks[path]
	if mu == nil {
		mu = &sync.Mutex{}
		pathLocks[path] = mu
	}
	return mu
}

// loadInto fills m with the journal state at path: from replayCache when the
// file is unchanged since this process last replayed it, otherwise by
// streaming it once under the per-path mutex (loadUncached) and compacting it
// when it is over the thresholds. It reports whether a journal existed.
// Callers own m (it is not shared), so the cache hands out clones.
func loadInto(m *Manager, path string) bool {
	id, err := identOf(path)
	if err != nil {
		if !os.IsNotExist(err) {
			debug.Log("checkpoint", "journal %s unreadable, starting fresh: %v", path, err)
		}
		return false
	}
	if st, ok := cacheLookup(path, m.maxCheckpoints, id); ok {
		st.applyTo(m)
		return true
	}

	mu := pathMutex(path)
	mu.Lock()
	defer mu.Unlock()

	// Re-check under the mutex: another seat of this workspace may have
	// replayed or compacted the file while we waited.
	id, err = identOf(path)
	if err != nil {
		cacheDrop(path)
		return false
	}
	if st, ok := cacheLookup(path, m.maxCheckpoints, id); ok {
		st.applyTo(m)
		return true
	}
	return loadUncached(m, path, id)
}

// loadUncached streams the journal identified by id into m for a caller that
// holds pathMutex(path) and has missed the cache, compacting the file when it
// is over the thresholds, and caches the resulting state under the identity
// it describes (the compacted file's after a swap). Reports whether a journal
// existed.
func loadUncached(m *Manager, path string, id fileIdentity) bool {
	// The inter-process lock (<journal>.lock, flock) serialises compaction
	// across processes: the first opener rewrites the file, the others wait
	// (bounded) and find it compacted on the re-check. A journal another live
	// process holds the lock on is never rewritten here.
	var fileUnlock func()
	if id.size >= compactSizeThreshold {
		release, err := util.FileLock(path + ".lock")
		if err != nil {
			debug.Log("checkpoint", "journal %s: compaction lock busy (%v), replaying as is", path, err)
		} else {
			fileUnlock = release
			defer release()
			id2, err := identOf(path)
			if err != nil {
				return false
			}
			id = id2
			if st, ok := cacheLookup(path, m.maxCheckpoints, id); ok {
				st.applyTo(m)
				return true
			}
		}
	}

	events, truncated, complete, err := replayJournal(path, m)
	if err != nil {
		debug.Log("checkpoint", "journal %s unreadable, starting fresh: %v", path, err)
		return false
	}
	if events > 0 {
		debug.Log("checkpoint", "journal %s: replayed %d events", path, events)
	}
	if !complete {
		// A read error cut the replay short: m keeps the events applied so
		// far (as before this change), but it is not the file's state, so it
		// is neither compacted from nor cached; the next open replays again.
		return true
	}
	if truncated {
		// The torn tail is gone; the state describes the shortened file.
		if id2, err := identOf(path); err == nil {
			id = id2
		}
	}
	if id.size >= compactSizeThreshold || events >= compactEventThreshold {
		if id2, ok := compactJournal(path, m, id, events, fileUnlock); ok {
			id = id2
		}
	}
	cacheStore(path, m.maxCheckpoints, id, snapshotLocked(m))
	return true
}

// compactJournal rewrites path from the state in m, which must be the replay
// of exactly the file identified by id, keeping only what the Manager still
// serves. fileUnlock is non-nil when the caller already holds the inter-process
// compaction lock; otherwise a try-lock is taken and a busy lock skips the
// rewrite. The swap is temp file + fsync + rename, and the file is re-checked
// under journalWriteMu right before the rename so nothing appended since the
// replay is lost. Returns the identity of the compacted file when it was
// swapped in.
func compactJournal(path string, m *Manager, id fileIdentity, events int, fileUnlock func()) (fileIdentity, bool) {
	m.mu.Lock()
	snap := snapshotLocked(m)
	m.mu.Unlock()
	if dead := events - snap.liveEvents(); dead <= compactMinDeadEvents {
		return fileIdentity{}, false
	}
	if fileUnlock == nil {
		release, err := util.TryFileLock(path + ".lock")
		if err != nil {
			debug.Log("checkpoint", "journal %s: compaction lock busy (%v), skipped", path, err)
			return fileIdentity{}, false
		}
		defer release()
	}
	// Under the lock the file may have changed (another process compacted it,
	// or a writer appended): the snapshot must describe exactly what is on disk.
	if cur, err := identOf(path); err != nil || !cur.same(id) {
		debug.Log("checkpoint", "journal %s changed during replay, compaction skipped", path)
		return fileIdentity{}, false
	}

	tmp := path + ".compact-tmp"
	newSize, err := writeCompacted(tmp, snap)
	if err != nil {
		_ = os.Remove(tmp)
		debug.Log("checkpoint", "journal %s: compaction failed: %v", path, err)
		return fileIdentity{}, false
	}
	if newSize*compactMaxRatioDen > id.size*compactMaxRatioNum {
		_ = os.Remove(tmp)
		debug.Log("checkpoint", "journal %s: compaction not worthwhile (%d -> %d bytes), skipped", path, id.size, newSize)
		return fileIdentity{}, false
	}

	journalWriteMu.Lock()
	cur, err := identOf(path)
	if err == nil && cur.same(id) {
		err = os.Rename(tmp, path)
	}
	journalWriteMu.Unlock()
	if err != nil {
		_ = os.Remove(tmp)
		debug.Log("checkpoint", "journal %s changed before the swap, compaction skipped", path)
		return fileIdentity{}, false
	}
	syncDir(filepath.Dir(path))
	id2, err := identOf(path)
	if err != nil {
		return fileIdentity{}, false
	}
	debug.Log("checkpoint", "journal %s compacted: %d events, %d -> %d bytes", path, events, id.size, newSize)
	return id2, true
}

// writeCompacted serialises snap as the minimal event sequence every reader
// (including binaries that predate compaction) replays back into the same
// state:
//
//	compact            evicted-run flags + file-existence hints (new readers)
//	start_run          the current run
//	save x L           live checkpoints, in order
//	save x R, undo x R re-pushes the redo stack in order (the synthetic undo
//	                  corrections are wiped by the clear_corrections that follows)
//	clear_corrections  only when R > 0
//	correction x C     the corrections history (new readers)
func writeCompacted(tmp string, snap managerState) (int64, error) {
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	bw := bufio.NewWriterSize(f, 64*1024)
	now := time.Now()
	emit := func(ev journalEvent) error {
		ev.Time = now
		b, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		if _, err := bw.Write(b); err != nil {
			return err
		}
		return bw.WriteByte('\n')
	}
	fail := func(err error) (int64, error) {
		_ = f.Close()
		return 0, err
	}

	if err := emit(journalEvent{Type: evCompact, RunID: snap.currentRunID, EvictedRuns: snap.evictedRuns, FileExisted: snap.fileExisted}); err != nil {
		return fail(err)
	}
	if snap.currentRunID != "" {
		if err := emit(journalEvent{Type: evStartRun, RunID: snap.currentRunID}); err != nil {
			return fail(err)
		}
	}
	for i := range snap.checkpoints {
		cp := snap.checkpoints[i]
		if err := emit(journalEvent{Type: evSave, Cp: &cp}); err != nil {
			return fail(err)
		}
	}
	// Rebuild the redo stack: undo pushes the last checkpoint first, so the
	// entries are re-saved top-first (reverse stack order) and the R undos that
	// follow pop them back in the original order. L + R never exceeds the
	// capacity (a save empties the redo stack), so no eviction interferes.
	for i := len(snap.redoStack) - 1; i >= 0; i-- {
		cp := snap.redoStack[i]
		if err := emit(journalEvent{Type: evSave, Cp: &cp}); err != nil {
			return fail(err)
		}
	}
	for range snap.redoStack {
		if err := emit(journalEvent{Type: evUndo, Source: "compact"}); err != nil {
			return fail(err)
		}
	}
	if len(snap.redoStack) > 0 {
		if err := emit(journalEvent{Type: evClearCorrections}); err != nil {
			return fail(err)
		}
	}
	for i := range snap.corrections {
		c := snap.corrections[i]
		if err := emit(journalEvent{Type: evCorrection, Cor: &c}); err != nil {
			return fail(err)
		}
	}
	if err := bw.Flush(); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		return 0, err
	}
	st, err := os.Stat(tmp)
	if err != nil {
		return 0, err
	}
	return st.Size(), nil
}

// syncDir best-effort makes the rename durable; platforms that cannot open a
// directory for sync (Windows) silently skip it.
func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}
