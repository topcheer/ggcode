package tool

import (
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type FileIntegrityTracker struct {
	mu       sync.RWMutex
	modtimes map[string]time.Time

	// vacated records tracked paths that disappeared during a run_command
	// (external mv/rm), keyed by normalized path. Writes to such paths are
	// refused until the vacancy is acknowledged via read_file (#5026,
	// #5019 ruling option 2). Stat-gated lookups keep externally recreated
	// paths frictionless.
	vacated map[string]struct{}

	// digests caches content fingerprints by path, size and mtime so an
	// unchanged file is not re-read by every snapshot (see digestCache).
	digests digestCache
}

var defaultFileTracker = NewFileIntegrityTracker()

var writePathLocks sync.Map

func LockWritePath(path string) func() {
	v, _ := writePathLocks.LoadOrStore(normalizePath(path), &sync.Mutex{})
	mu, ok := v.(*sync.Mutex)
	if !ok {
		return func() {}
	}
	mu.Lock()
	return mu.Unlock
}

func NewFileIntegrityTracker() *FileIntegrityTracker {
	return &FileIntegrityTracker{
		modtimes: make(map[string]time.Time),
		vacated:  make(map[string]struct{}),
	}
}

func normalizePath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	abs = filepath.Clean(abs)

	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}

	// The file itself may be missing (stat-gated lookups, vacated paths): a
	// bare abs fallback resolves differently than when the file existed on
	// macOS (/var -> /private/var tmpdirs), breaking key equality between
	// record-time and check-time. Resolve the parent directory instead so a
	// vanished file keeps the key it had while it existed (#5026).
	if resolvedDir, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
		return filepath.Join(resolvedDir, filepath.Base(abs))
	}
	return abs
}

func (t *FileIntegrityTracker) RecordRead(path string) {
	info, err := os.Stat(path)
	if err != nil {
		return
	}
	key := normalizePath(path)
	t.mu.Lock()
	t.modtimes[key] = info.ModTime()
	// A read that finds the file on disk supersedes any vacated marker
	// (e.g. the file was recreated externally, or the read is the ack of a
	// move hint and the path exists again).
	delete(t.vacated, key)
	t.mu.Unlock()
}

func (t *FileIntegrityTracker) RecordWrite(path string) {
	info, err := os.Stat(path)
	if err != nil {
		return
	}
	key := normalizePath(path)
	t.mu.Lock()
	t.modtimes[key] = info.ModTime()

	// The write gate only refuses paths that are still missing; once the
	// file exists again the vacancy is stale and must not block future runs.
	delete(t.vacated, key)
	t.mu.Unlock()
}

func (t *FileIntegrityTracker) CheckStale(path string) (stale bool, since time.Time) {
	info, err := os.Stat(path)
	if err != nil {
		return false, time.Time{}
	}
	key := normalizePath(path)
	t.mu.RLock()
	lastKnown, ok := t.modtimes[key]
	t.mu.RUnlock()
	if !ok {
		return false, time.Time{}
	}
	current := info.ModTime()
	if current.After(lastKnown) {
		return true, lastKnown
	}
	return false, time.Time{}
}

func (t *FileIntegrityTracker) HasBeenSeen(path string) bool {
	key := normalizePath(path)
	t.mu.RLock()
	_, ok := t.modtimes[key]
	t.mu.RUnlock()
	return ok
}

func (t *FileIntegrityTracker) SnapshotTracked() map[string]time.Time {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make(map[string]time.Time, len(t.modtimes))
	for k, v := range t.modtimes {
		out[k] = v
	}
	return out
}

// trackedFileDigest is a bounded FNV-64a content fingerprint of a tracked
// file. Only files at or under maxDigestBytes get a digest; larger files
// fall back to mtime-only so the post-command reconciliation never reads
// megabytes per candidate (#5268 item 2: the phantom files-changed advisory).
const maxDigestBytes = 512 * 1024

// digestFileReads counts the files trackedFileDigest actually read - the
// digest cache's misses. It is the read count the cache tests pin
// (TestTrackedDigestCache).
var digestFileReads atomic.Int64

func trackedFileDigest(path string) (uint64, bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	digestFileReads.Add(1)
	buf := make([]byte, maxDigestBytes)
	n, err := io.ReadFull(f, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return 0, false
	}
	h := fnv.New64a()
	if _, err := h.Write(buf[:n]); err != nil {
		return 0, false
	}
	return h.Sum64(), true
}

// digestCacheCap bounds the digest cache: the oldest entries are evicted past
// it, so a workspace with more tracked files than that degrades to re-reading
// the overflow instead of growing without limit.
const digestCacheCap = 4096

// digestCacheKey identifies a file's content as the filesystem reports it:
// absolute path, size and nanosecond mtime. Any change to size or mtime is a
// different key and therefore re-reads; a same-tick rewrite that keeps both
// is the mtime-only blind spot CheckStale already documents.
type digestCacheKey struct {
	path  string
	size  int64
	nanos int64
}

type digestCacheValue struct {
	digest uint64
	seq    uint64 // insertion order
}

// digestCacheSlot is one insertion in eviction order. It carries the seq of the
// entry it added: a key evicted and inserted again sits in the queue twice, and
// only the slot whose seq matches the live entry may evict it.
type digestCacheSlot struct {
	key digestCacheKey
	seq uint64
}

// digestCache memoizes trackedFileDigest per tracker. Entries live in memory
// only (a cache entry never outlives the process) and the key carries size and
// mtime, so invalidation is exact. The Room host profile of 2027-01-02 showed
// 15.5 GB of digest reads in 3 h: every run_command snapshot re-read up to
// maxDigestBytes per tracked file although the files had not changed.
type digestCache struct {
	mu    sync.Mutex
	cap   int
	items map[digestCacheKey]digestCacheValue
	order []digestCacheSlot // insertion order, oldest first
	next  uint64
}

func (c *digestCache) get(key digestCacheKey) (uint64, bool) {
	c.mu.Lock()
	v, ok := c.items[key]
	c.mu.Unlock()
	return v.digest, ok
}

func (c *digestCache) put(key digestCacheKey, digest uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.items[key]; ok {
		return
	}
	if c.items == nil {
		c.items = make(map[digestCacheKey]digestCacheValue)
	}
	c.next++
	c.items[key] = digestCacheValue{digest: digest, seq: c.next}
	c.order = append(c.order, digestCacheSlot{key: key, seq: c.next})
	limit := c.cap
	if limit <= 0 {
		limit = digestCacheCap
	}
	for len(c.items) > limit && len(c.order) > 0 {
		oldest := c.order[0]
		c.order = c.order[1:]
		if v, ok := c.items[oldest.key]; ok && v.seq == oldest.seq {
			delete(c.items, oldest.key)
		}
	}
}

// digestCachePath is the cache's path key: the absolute, cleaned path. The
// tracker's keys are already normalized (normalizePath); a relative path from
// another caller resolves against the process cwd for the process lifetime.
func digestCachePath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return abs
}

// trackedDigest is trackedFileDigest served through the tracker's cache: a
// file whose size and mtime match an already-computed digest is not re-read.
// A failed read is not cached.
func (t *FileIntegrityTracker) trackedDigest(path string, info os.FileInfo) (uint64, bool) {
	key := digestCacheKey{path: digestCachePath(path), size: info.Size(), nanos: info.ModTime().UnixNano()}
	if d, ok := t.digests.get(key); ok {
		return d, true
	}
	d, ok := trackedFileDigest(path)
	if !ok {
		return 0, false
	}
	t.digests.put(key, d)
	return d, true
}

// TrackedFile records the identity of one tracked file at snapshot time.
// Digest is present only for files small enough to fingerprint (see
// trackedFileDigest); zero digest means mtime-only comparison.
type TrackedFile struct {
	Modtime time.Time
	Digest  uint64
}

// SnapshotTrackedWithDigests returns tracked files with both mtime and, where
// affordable, a content digest. It is the #5268 item-2 snapshot: the
// run_command post-exec comparison confirms every mtime delta by content so
// identical-content rewrites (mtime touch, touch-identical sync tools) and
// writes that predate the command no longer emit the files-changed advisory.
// Unchanged files are served from the digest cache; the copy of modtimes is
// taken under the lock and the files are read without holding it.
func (t *FileIntegrityTracker) SnapshotTrackedWithDigests() map[string]TrackedFile {
	t.mu.RLock()
	out := make(map[string]TrackedFile, len(t.modtimes))
	for k, v := range t.modtimes {
		out[k] = TrackedFile{Modtime: v}
	}
	t.mu.RUnlock()
	for k := range out {
		info, err := os.Stat(k)
		if err != nil {
			continue
		}
		if d, ok := t.trackedDigest(k, info); ok {
			tf := out[k]
			tf.Digest = d
			out[k] = tf
		}
	}
	return out
}

// ChangedSinceDigests is the digest-confirming counterpart of ChangedSince:
// a file counts as changed only when its mtime moved AND (when a snapshot
// digest exists) its content digest differs. Identical-content mtime bumps
// are attributed to no command; the tracker's baseline advances to the new
// mtime either way so repeated no-op commands do not re-flag the file.
func (t *FileIntegrityTracker) ChangedSinceDigests(snapshot map[string]TrackedFile) []string {
	var changed []string
	for path, old := range snapshot {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if !info.ModTime().After(old.Modtime) {
			continue
		}
		if old.Digest != 0 {
			if d, ok := t.trackedDigest(path, info); ok && d == old.Digest {

				// mtime moved but content is byte-identical - not a command
				// write. Advance the baseline so the delta is not re-seen.
				t.mu.Lock()
				t.modtimes[path] = info.ModTime()
				t.mu.Unlock()
				continue
			}
		}
		changed = append(changed, path)
		t.mu.Lock()
		t.modtimes[path] = info.ModTime()
		t.mu.Unlock()
	}
	return changed
}

func (t *FileIntegrityTracker) RemoveTracking(path string) {
	key := normalizePath(path)
	t.mu.Lock()
	delete(t.modtimes, key)
	delete(t.vacated, key)
	t.mu.Unlock()
}

// RecordVacated marks the given normalized snapshot keys as vacated after a
// run_command where os.Stat now fails for them (external mv/rm). Only keys
// that were tracked before the command are considered, keeping the gate
// deterministic (#5026).
func (t *FileIntegrityTracker) recordVacatedDigests(snapshot map[string]TrackedFile) {
	plain := make(map[string]time.Time, len(snapshot))
	for k, v := range snapshot {
		plain[k] = v.Modtime
	}
	t.RecordVacated(plain)
}

func (t *FileIntegrityTracker) RecordVacated(snapshot map[string]time.Time) {
	var vacated []string
	for path := range snapshot {
		if _, err := os.Stat(path); err != nil {
			vacated = append(vacated, path)
		}
	}
	if len(vacated) == 0 {
		return
	}
	t.mu.Lock()
	for _, path := range vacated {
		t.vacated[path] = struct{}{}
	}
	t.mu.Unlock()
}

// VacancyCheck reports whether path is currently vacated: marked during this
// session AND still missing on disk. Externally recreated paths (stat
// succeeds) are not refused — normal stale/blind rules apply to them.
func (t *FileIntegrityTracker) VacancyCheck(path string) bool {
	if _, err := os.Stat(path); err == nil {
		return false
	}
	key := normalizePath(path)
	t.mu.RLock()
	_, ok := t.vacated[key]
	t.mu.RUnlock()
	return ok
}

// ClearVacated drops the vacated marker for path (ack route: read_file hits
// the not-found+hint and acknowledges the move, so a subsequent intentional
// write proceeds as fresh creation).
func (t *FileIntegrityTracker) ClearVacated(path string) {
	key := normalizePath(path)
	t.mu.Lock()
	delete(t.vacated, key)
	t.mu.Unlock()
}

func detectChangedFilesFromCommand(snapshot map[string]TrackedFile) string {

	// Vacancy recording is deterministic and stat-based: any pre-command
	// tracked key that no longer exists afterwards was vacated by the
	// command (mv/rm) — the write gate refuses it until acknowledged
	// (#5026). rm coverage comes free; file_ops moves migrate tracking
	// themselves and never reach here.
	defaultFileTracker.recordVacatedDigests(snapshot)
	changed := defaultFileTracker.ChangedSinceDigests(snapshot)
	if len(changed) == 0 {
		return ""
	}
	sort.Strings(changed)

	shown := changed
	more := ""
	if len(shown) > 20 {
		shown = shown[:20]
		more = fmt.Sprintf(" (+%d more)", len(changed)-20)
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("\n[files changed by command] %d file(s) modified on disk%s - re-read before editing:", len(changed), more))
	for _, p := range shown {
		sb.WriteString("\n  " + p)
	}
	return sb.String()
}

func staleReadHint(path string) string {
	stale, since := defaultFileTracker.CheckStale(path)
	if !stale {
		return ""
	}
	return fmt.Sprintf("file was modified externally since last read (changed after %s) — re-read with read_file to get current content", since.Format("2006-01-02 15:04:05"))
}

func blindWriteWarning(path string) string {
	if !defaultFileTracker.HasBeenSeen(path) {
		if info, err := os.Stat(path); err == nil && info.Size() > 0 {
			return fmt.Sprintf(
				"\nWarning: overwriting %s (%d bytes) without having read it in this session. "+
					"The previous content will be lost. Consider using read_file first, or edit_file for targeted changes.",
				path, info.Size(),
			)
		}
	}
	return ""
}
