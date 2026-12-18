package audit

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/util"
)

const (
	StatusOK           = "ok"
	StatusError        = "error"
	StatusCancelled    = "cancelled"
	StatusInvalid      = "invalid"
	StatusUserApproved = "approved"
	StatusUserDenied   = "user_denied"
	StatusAskTimeout   = "ask_timeout"
	StatusPolicyDenied = "policy_denied"
)

const GenesisPrevHash = "0000000000000000000000000000000000000000000000000000000000000000"

const headVersion = 1

type Event struct {
	Tool        string
	Status      string
	InputHash   string
	DurationMS  int64
	Err         string
	Session     string
	InvariantID string
	Peer        string
	TaskID      string
	// Rationale carries the arg_rationale the model attached to a
	// heavy-parameter tool call (the "why" behind the decision). It is
	// stripped from the args before execution, so persisting it here is
	// the only place it survives (#decision-audit).
	Rationale string
}

type Entry struct {
	Seq         int64  `json:"seq"`
	Time        string `json:"time"`
	Session     string `json:"session,omitempty"`
	Tool        string `json:"tool"`
	Status      string `json:"status"`
	InputHash   string `json:"input_hash"`
	DurationMS  int64  `json:"duration_ms"`
	Err         string `json:"err,omitempty"`
	InvariantID string `json:"invariant_id,omitempty"`
	Peer        string `json:"peer,omitempty"`
	TaskID      string `json:"task_id,omitempty"`
	Rationale   string `json:"rationale,omitempty"`
	PrevHash    string `json:"prev_hash"`
	Hash        string `json:"hash"`
}

func hashEntry(e Entry) string {
	var b strings.Builder
	writeField := func(s string) {
		var lenBuf [8]byte
		binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(s)))
		b.Write(lenBuf[:])
		b.WriteString(s)
	}
	writeField(fmt.Sprintf("%d", e.Seq))
	writeField(e.Time)
	writeField(e.Session)
	writeField(e.Tool)
	writeField(e.Status)
	writeField(e.InputHash)
	writeField(fmt.Sprintf("%d", e.DurationMS))
	writeField(e.Err)
	if e.InvariantID != "" || e.Peer != "" || e.TaskID != "" {
		writeTagged := func(tag byte, s string) {
			b.WriteByte(tag)
			writeField(s)
		}
		writeTagged(1, e.InvariantID)
		writeTagged(2, e.Peer)
		writeTagged(3, e.TaskID)
	}
	// Tagged 4: rationale. Kept in a separate conditional so legacy
	// entries (no rationale) hash byte-identically - the chain Verify
	// over pre-existing ledgers stays valid.
	if e.Rationale != "" {
		b.WriteByte(4)
		writeField(e.Rationale)
	}
	writeField(e.PrevHash)
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// Ledger is one handle on a ledger file. Every handle this process opens on
// the same file shares a single ledgerCore, so Seq and PrevHash are computed
// from one chain head rather than one per handle.
type Ledger struct {
	core    *ledgerCore
	path    string
	session string
}

// ledgerCore is the per-file state shared by all Ledger handles of this
// process. Handles used to carry their own seq/prev: two handles on one
// ledger (one per agent in a session, say) both computed Seq+1 and PrevHash
// from their own stale head, and interleaved appends forked the chain. The
// core serializes appends in-process and, under the ledger's cross-process
// file lock, re-reads the file tail so entries written by another ggcode
// process are adopted before the next PrevHash is computed.
type ledgerCore struct {
	mu   sync.Mutex
	key  string
	path string
	f    *os.File
	seq  int64
	prev string
	size int64 // file size after the last entry this process observed
	refs int
}

var ledgerRegistry = struct {
	mu    sync.Mutex
	cores map[string]*ledgerCore
}{cores: map[string]*ledgerCore{}}

// ledgerKey canonicalises a ledger path for the registry: absolute, with the
// parent directory's symlinks resolved. The file itself may not exist yet on
// the first open, and resolving only the existing directory keeps the key
// stable across that first open (/tmp -> /private/tmp on macOS would
// otherwise hand the first and the second open of one file different keys).
func ledgerKey(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = filepath.Clean(path)
	}
	dir, base := filepath.Split(abs)
	if resolved, err := filepath.EvalSymlinks(filepath.Clean(dir)); err == nil {
		abs = filepath.Join(resolved, base)
	}
	return filepath.Clean(abs)
}

type headFile struct {
	Version int    `json:"version"`
	Seq     int64  `json:"seq"`
	Hash    string `json:"hash"`
	Time    string `json:"time"`
}

func Open(path, session string) (*Ledger, error) {
	key := ledgerKey(path)
	ledgerRegistry.mu.Lock()
	defer ledgerRegistry.mu.Unlock()
	if core, ok := ledgerRegistry.cores[key]; ok {
		core.refs++
		return &Ledger{core: core, path: path, session: session}, nil
	}

	f, err := os.OpenFile(key, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("audit: open ledger: %w", err)
	}
	core := &ledgerCore{key: key, path: key, f: f, prev: GenesisPrevHash, refs: 1}
	unlock := core.lockFile()
	_ = core.rebuild()
	unlock()
	ledgerRegistry.cores[key] = core
	return &Ledger{core: core, path: path, session: session}, nil
}

func isMalformedSentinel(e Entry) bool {
	return e.Seq == 0 && e.Tool == "malformed line"
}

func truncateTornTail(f *os.File) error {
	data, err := os.ReadFile(f.Name())
	if err != nil {
		return err
	}
	cut := len(data)
	for cut > 0 {
		end := cut
		if data[end-1] == '\n' {
			end--
		}
		if end == 0 {
			break
		}
		lineStart := bytes.LastIndexByte(data[:end], '\n') + 1
		line := bytes.TrimSpace(data[lineStart:end])
		if len(line) == 0 {
			break
		}
		var probe Entry
		if json.Unmarshal(line, &probe) == nil {
			break
		}
		cut = lineStart
	}
	if cut == len(data) {
		return nil
	}
	if err := f.Truncate(int64(cut)); err != nil {
		return err
	}
	return f.Sync()
}

func (l *Ledger) Path() string { return l.path }

// lockFile takes the ledger's cross-process lock (<ledger>.lock). Same
// fail-open posture as the config/auth stores: an unwritable directory must
// not disable auditing, and the in-process core mutex still serializes
// handles of this process.
func (c *ledgerCore) lockFile() func() {
	unlock, err := util.FileLock(c.path + ".lock")
	if err != nil {
		debug.Log("audit", "ledger lock unavailable for %s (proceeding unlocked): %v", c.path, err)
		return func() {}
	}
	return unlock
}

// rebuild re-derives the chain head from the whole file, dropping a torn
// trailing line the way Open always has. Callers hold the cross-process lock.
func (c *ledgerCore) rebuild() error {
	entries, err := scanEntries(c.path)
	if err != nil {
		return err
	}
	if len(entries) > 0 && isMalformedSentinel(entries[len(entries)-1]) {
		_ = truncateTornTail(c.f)
		if entries, err = scanEntries(c.path); err != nil {
			return err
		}
	}
	c.seq, c.prev = 0, GenesisPrevHash
	if len(entries) > 0 {
		if last := entries[len(entries)-1]; !isMalformedSentinel(last) {
			c.seq, c.prev = last.Seq, last.Hash
		}
	}
	st, err := c.f.Stat()
	if err != nil {
		return fmt.Errorf("audit: stat ledger: %w", err)
	}
	c.size = st.Size()
	return nil
}

// syncTail adopts entries appended since this process last observed the file
// - by another ggcode process sharing the ledger - so the next entry chains
// onto the real tail instead of this process's stale head. Cheap when nothing
// changed (one stat); only the new bytes are read otherwise. Callers hold the
// core mutex and the cross-process lock.
func (c *ledgerCore) syncTail() error {
	st, err := c.f.Stat()
	if err != nil {
		if errors.Is(err, os.ErrClosed) {
			return nil // the write that follows reports the closed descriptor
		}
		return fmt.Errorf("audit: stat ledger: %w", err)
	}
	size := st.Size()
	switch {
	case size == c.size:
		return nil
	case size < c.size:
		// The file shrank underneath us (truncation/rotation): start over
		// from what is there now, as a fresh Open would.
		return c.rebuild()
	}
	f, err := os.Open(c.path)
	if err != nil {
		return fmt.Errorf("audit: read ledger tail: %w", err)
	}
	defer f.Close()
	buf := make([]byte, size-c.size)
	n, err := f.ReadAt(buf, c.size)
	if n == 0 && err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("audit: read ledger tail: %w", err)
	}
	buf = buf[:n]
	var off int64
	for len(buf) > 0 {
		idx := bytes.IndexByte(buf, '\n')
		if idx < 0 {
			// Torn trailing line. The lock is held, so no cooperating writer is
			// mid-append: drop it the way Open does.
			if len(bytes.TrimSpace(buf)) > 0 {
				if err := c.f.Truncate(c.size + off); err == nil {
					_ = c.f.Sync()
				}
				debug.Log("audit", "dropped %d torn tail bytes before appending to %s", len(buf), c.path)
			}
			break
		}
		var e Entry
		if json.Unmarshal(buf[:idx], &e) == nil {
			c.seq = e.Seq
			c.prev = e.Hash
		}
		off += int64(idx) + 1
		buf = buf[idx+1:]
	}
	c.size += off
	return nil
}

func (l *Ledger) Append(e Event) (Entry, error) {
	c := l.core
	if c == nil {
		return Entry{}, fmt.Errorf("audit: ledger is closed")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.f == nil {
		return Entry{}, fmt.Errorf("audit: ledger is closed")
	}
	unlock := c.lockFile()
	defer unlock()
	if err := c.syncTail(); err != nil {
		return Entry{}, err
	}
	session := l.session
	if e.Session != "" {
		session = e.Session
	}
	entry := Entry{
		Seq:         c.seq + 1,
		Time:        time.Now().UTC().Format(time.RFC3339Nano),
		Session:     session,
		Tool:        e.Tool,
		Status:      e.Status,
		InputHash:   e.InputHash,
		DurationMS:  e.DurationMS,
		Err:         e.Err,
		InvariantID: e.InvariantID,
		Peer:        e.Peer,
		TaskID:      e.TaskID,
		Rationale:   e.Rationale,
		PrevHash:    c.prev,
	}
	entry.Hash = hashEntry(entry)
	line, err := json.Marshal(entry)
	if err != nil {
		return Entry{}, fmt.Errorf("audit: marshal entry: %w", err)
	}
	line = append(line, '\n')
	n, err := c.f.Write(line)
	if err != nil {
		return Entry{}, fmt.Errorf("audit: write entry: %w", err)
	}
	c.seq = entry.Seq
	c.prev = entry.Hash
	c.size += int64(n)
	return entry, nil
}

// Anchor records the current chain head. The tail is synced first so the head
// file reflects the real end of the ledger even when another process appended
// entries this handle has not written.
func (l *Ledger) Anchor() error {
	c := l.core
	if c == nil {
		return fmt.Errorf("audit: ledger is closed")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	unlock := c.lockFile()
	defer unlock()
	if err := c.syncTail(); err != nil {
		return err
	}
	return writeHeadFile(c.path+".head", headFile{
		Version: headVersion,
		Seq:     c.seq,
		Hash:    c.prev,
		Time:    time.Now().UTC().Format(time.RFC3339Nano),
	})
}

// Close releases this handle. The descriptor stays open while other handles
// of this process still use the ledger and is closed when the last one goes.
func (l *Ledger) Close() error {
	c := l.core
	if c == nil {
		return nil
	}
	l.core = nil
	ledgerRegistry.mu.Lock()
	defer ledgerRegistry.mu.Unlock()
	c.refs--
	if c.refs > 0 {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if ledgerRegistry.cores[c.key] == c {
		delete(ledgerRegistry.cores, c.key)
	}
	if c.f == nil {
		return nil
	}
	err := c.f.Close()
	c.f = nil
	return err
}

func writeHeadFile(path string, hf headFile) error {
	data, err := json.Marshal(hf)
	if err != nil {
		return fmt.Errorf("audit: marshal head: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("audit: write head: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("audit: rename head: %w", err)
	}
	return nil
}

type Break struct {
	Seq    int64
	Reason string
}

type Truncation struct {
	AnchoredSeq int64
	FileSeq     int64
}

type Report struct {
	Entries      int
	LastHash     string
	FirstBreak   *Break
	HeadAnchored bool
	Truncated    *Truncation
}

func (r Report) OK() bool { return r.FirstBreak == nil && r.Truncated == nil }

func Verify(path string) (Report, error) {
	entries, err := scanEntries(path)
	if err != nil {
		return Report{}, err
	}
	rep := Report{Entries: len(entries)}
	prev := GenesisPrevHash
	expect := int64(1)
	for _, e := range entries {
		switch {
		case e.Seq != expect:
			rep.FirstBreak = &Break{Seq: e.Seq, Reason: fmt.Sprintf("sequence gap: expected seq %d", expect)}
		case e.PrevHash != prev:
			rep.FirstBreak = &Break{Seq: e.Seq, Reason: "prev_hash link mismatch (entry reordered, inserted, or predecessor edited)"}
		case e.Hash != hashEntry(e):
			rep.FirstBreak = &Break{Seq: e.Seq, Reason: "hash mismatch (entry content edited after sealing)"}
		default:
			prev = e.Hash
			expect++
			rep.LastHash = e.Hash
			continue
		}
		return rep.finalize(path, int64(len(entries))), nil
	}
	return rep.finalize(path, int64(len(entries))), nil
}

func (r Report) finalize(path string, lastSeq int64) Report {
	hf, err := readHeadFile(path + ".head")
	if err != nil {
		return r
	}
	r.HeadAnchored = true
	if hf.Version != headVersion {
		return r
	}
	if hf.Seq > lastSeq {
		r.Truncated = &Truncation{AnchoredSeq: hf.Seq, FileSeq: lastSeq}
	}
	return r
}

func readHeadFile(path string) (headFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return headFile{}, err
	}
	var hf headFile
	if err := json.Unmarshal(data, &hf); err != nil {
		return headFile{}, fmt.Errorf("audit: parse head: %w", err)
	}
	return hf, nil
}

func scanEntries(path string) ([]Entry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("audit: read ledger: %w", err)
	}
	var entries []Entry
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var e Entry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			entries = append(entries, Entry{Seq: 0, Tool: "malformed line"})
			continue
		}
		entries = append(entries, e)
	}
	return entries, nil
}
