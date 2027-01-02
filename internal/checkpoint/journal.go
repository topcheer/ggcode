package checkpoint

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/util"
)

const (
	evSave             = "save"
	evStartRun         = "start_run"
	evUndo             = "undo"
	evRedo             = "redo"
	evRevert           = "revert"
	evUndoRun          = "undo_run"
	evDropRunFiles     = "drop_run_files"
	evClear            = "clear"
	evClearCorrections = "clear_corrections"
	// evCompact heads a journal that was rewritten by compactJournal. It carries
	// the pieces of Manager state that the event stream alone cannot rebuild once
	// the evicted/overridden events are gone (the evicted-run flags and the
	// first-seen file existence hints). Readers that predate it ignore the line
	// (the replay switch has no default) and still get every checkpoint, redo
	// entry and the current run from the plain events that follow.
	evCompact    = "compact"
	evCorrection = "correction"
)

type journalEvent struct {
	Type   string      `json:"type"`
	Cp     *Checkpoint `json:"cp,omitempty"`
	RunID  string      `json:"run_id,omitempty"`
	ID     string      `json:"id,omitempty"`
	Source string      `json:"source,omitempty"`
	Files  []string    `json:"files,omitempty"`
	Time   time.Time   `json:"time"`
	// Cor is the payload of evCorrection (a compaction preserves the corrections
	// history with one line per entry).
	Cor *Correction `json:"cor,omitempty"`
	// EvictedRuns and FileExisted are the payload of evCompact.
	EvictedRuns map[string]bool `json:"evicted_runs,omitempty"`
	FileExisted map[string]bool `json:"file_existed,omitempty"`
}

// journalWriteMu is held for reading by every append and for writing by the
// compactor while it swaps the compacted file into place, so no in-process
// writer lands an event on the renamed-away inode between the compactor's final
// identity check and the rename.
var journalWriteMu sync.RWMutex

type journalWriter struct {
	mu       sync.Mutex
	path     string
	disabled bool
}

// openJournalWriter verifies the journal is writable and returns a writer that
// reopens the file for every append instead of holding one fd for the manager's
// lifetime: a compaction swaps the file with rename, and a long-lived fd would
// keep appending to the renamed-away inode (on Windows it would even block the
// rename outright). One open+close per event is negligible next to marshalling
// the checkpoint contents.
func openJournalWriter(path string) (*journalWriter, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	return &journalWriter{path: path}, nil
}

func (w *journalWriter) append(ev journalEvent) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.disabled {
		return
	}
	b, err := json.Marshal(ev)
	if err != nil {
		w.disableLocked(err)
		return
	}
	b = append(b, '\n')
	journalWriteMu.RLock()
	defer journalWriteMu.RUnlock()
	f, err := os.OpenFile(w.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		w.disableLocked(err)
		return
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		w.disableLocked(err)
		return
	}
	if err := f.Close(); err != nil {
		w.disableLocked(err)
	}
}

func (w *journalWriter) disableLocked(err error) {
	w.disabled = true
	debug.Log("checkpoint", "journal disabled (%s): %v", w.path, err)
}

// lineReader yields newline-terminated lines without copying them into a fresh
// buffer per line: the slice it returns is reused, so a replay of a multi-GB
// journal allocates once for the largest line instead of once per line
// (the previous `string(line)` blank check copied every line).
type lineReader struct {
	r         *bufio.Reader
	buf       []byte
	offset    int64 // file offset of the next byte to be read
	lineStart int64 // file offset of the line most recently returned by next
}

func newLineReader(r io.Reader) *lineReader {
	return &lineReader{r: bufio.NewReaderSize(r, 64*1024)}
}

// next returns the next line without its newline (and without a trailing
// carriage return). At EOF it returns the final unterminated line with a nil
// error, then (nil, io.EOF).
func (lr *lineReader) next() ([]byte, error) {
	lr.buf = lr.buf[:0]
	lr.lineStart = lr.offset
	for {
		chunk, err := lr.r.ReadSlice('\n')
		lr.buf = append(lr.buf, chunk...)
		lr.offset += int64(len(chunk))
		switch err {
		case nil:
			line := lr.buf[:len(lr.buf)-1]
			if len(line) > 0 && line[len(line)-1] == '\r' {
				line = line[:len(line)-1]
			}
			return line, nil
		case bufio.ErrBufferFull:
			continue
		default:
			if len(lr.buf) > 0 {
				return lr.buf, nil
			}
			return nil, err
		}
	}
}

// replayJournal streams path into m event by event, so evicted checkpoints
// become garbage as soon as they are evicted instead of piling up in an
// events slice until the whole file has been read. A torn trailing line (a
// crash mid-append) is truncated exactly as before: the file is cut at the
// start of the bad line and truncated reports it. Lines longer than any
// fixed limit are fine (a 16 MB bufio.Scanner token cap used to stop the
// replay with "token too long" on large edits). complete is false when a
// read error stopped the replay early; the events applied so far stay in m,
// but the caller must not treat m as the file's state (no cache, no
// compaction).
func replayJournal(path string, m *Manager) (events int, truncated, complete bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, false, true, nil
		}
		return 0, false, false, err
	}
	defer f.Close()

	journalReplays.Add(1)
	lr := newLineReader(f)
	complete = true
	for {
		line, rerr := lr.next()
		if len(line) > 0 && !isBlank(line) {
			var ev journalEvent
			if jerr := json.Unmarshal(line, &ev); jerr != nil {
				if tErr := os.Truncate(path, lr.lineStart); tErr != nil {
					debug.Log("checkpoint", "journal %s: failed to truncate torn tail: %v", path, tErr)
				} else {
					truncated = true
					debug.Log("checkpoint", "journal %s: truncated torn tail at %d bytes", path, lr.lineStart)
				}
				break
			}
			m.mu.Lock()
			m.applyJournalEventLocked(ev)
			m.mu.Unlock()
			events++
		}
		if rerr != nil {
			if rerr != io.EOF {
				complete = false
				debug.Log("checkpoint", "journal %s: read stopped after %d events: %v", path, events, rerr)
			}
			break
		}
	}
	return events, truncated, complete, nil
}

func isBlank(line []byte) bool {
	for _, c := range line {
		if c != ' ' && c != '\t' && c != '\r' && c != '\n' && c != '\v' && c != '\f' {
			return false
		}
	}
	return true
}

func journalPathFor(projectKey string) (string, error) {
	dir := defaultJournalDir()
	if dir == "" {
		return "", os.ErrInvalid
	}
	sum := sha256.Sum256([]byte(projectKey))
	name := hex.EncodeToString(sum[:8]) + ".jsonl"
	return filepath.Join(dir, string(name[:2]), name), nil
}

func defaultJournalDir() string {
	if base, err := os.UserConfigDir(); err == nil && base != "" {
		return filepath.Join(base, "ggcode", "checkpoints")
	}
	home := util.HomeDir()
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".ggcode", "checkpoints")
}

func NewPersistentManager(maxCheckpoints int, projectKey string) *Manager {
	path, err := journalPathFor(projectKey)
	if err != nil {
		debug.Log("checkpoint", "journal path unavailable, persistence off: %v", err)
		return NewManager(maxCheckpoints)
	}
	return openPersistentManagerAt(maxCheckpoints, path)
}

// ListPersisted 返回 projectKey 当前仍存活的检查点
// (save/redo 入列,undo/revert/undo_run/drop_run_files/clear 相应移除)——与 TUI 面板
// 看到的状态一致,而非简单收集所有 save 行。
// 不逐请求回放:与 openPersistentManagerAt 共用进程内回放缓存(按 journal 路径 +
// 文件身份 mtime/size/首尾字节缓存一份回放结果),文件没变就直接返回内存态,
// 变了才回放一次;WebUI 轮询 GET /api/checkpoints 因此不触发磁盘回放。
// 不打开 journal 写句柄(首个触碰者可能就地压缩超大 journal,见 loadInto)。
// maxCheckpoints 应与写入方 Manager 的容量一致(生产为 50)以对齐回放时的淘汰语义。
func ListPersisted(maxCheckpoints int, projectKey string) []Checkpoint {
	path, err := journalPathFor(projectKey)
	if err != nil {
		return nil
	}
	m := NewManager(maxCheckpoints)
	if !loadInto(m, path) {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.checkpoints) == 0 {
		return nil
	}
	out := make([]Checkpoint, len(m.checkpoints))
	copy(out, m.checkpoints)
	return out
}

func openPersistentManagerAt(maxCheckpoints int, path string) *Manager {
	m := NewManager(maxCheckpoints)
	loadInto(m, path)
	w, err := openJournalWriter(path)
	if err != nil {
		debug.Log("checkpoint", "journal %s not writable, persistence off: %v", path, err)
		return m
	}
	m.mu.Lock()
	m.journal = w
	m.mu.Unlock()
	return m
}

func (m *Manager) journalAppendLocked(ev journalEvent) {
	if m.journal == nil {
		return
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	m.journal.append(ev)
}

func (m *Manager) applyJournalEventLocked(ev journalEvent) {
	switch ev.Type {
	case evCompact:
		m.currentRunID = ev.RunID
		m.evictedRuns = ev.EvictedRuns
		m.fileExisted = ev.FileExisted

	case evCorrection:
		if ev.Cor != nil {
			m.corrections = append(m.corrections, *ev.Cor)
		}

	case evStartRun:
		m.currentRunID = ev.RunID

	case evSave:
		if ev.Cp == nil {
			return
		}
		m.applySaveLocked(*ev.Cp)

	case evUndo:
		if len(m.checkpoints) == 0 {
			return
		}
		cp := m.checkpoints[len(m.checkpoints)-1]
		m.checkpoints = m.checkpoints[:len(m.checkpoints)-1]
		m.redoStack = append(m.redoStack, cp)
		m.corrections = append(m.corrections, Correction{
			Files:    []string{cp.FilePath},
			ToolCall: cp.ToolCall,
			RunID:    cp.RunID,
			Time:     ev.Time,
			Source:   ev.Source,
		})

	case evRedo:
		if len(m.redoStack) == 0 {
			return
		}
		cp := m.redoStack[len(m.redoStack)-1]
		m.redoStack = m.redoStack[:len(m.redoStack)-1]
		m.checkpoints = append(m.checkpoints, cp)

	case evRevert:
		idx := -1
		for i, c := range m.checkpoints {
			if c.ID == ev.ID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return
		}
		cp := m.checkpoints[idx]
		m.checkpoints = m.checkpoints[:idx]
		m.redoStack = nil
		m.corrections = append(m.corrections, Correction{
			Files:    ev.Files,
			ToolCall: cp.ToolCall,
			RunID:    cp.RunID,
			Time:     ev.Time,
			Source:   ev.Source,
		})

	case evUndoRun:
		indices := m.runSegmentIndices(ev.RunID)
		if len(indices) == 0 {
			return
		}
		cutoff := indices[len(indices)-1]
		removed := make([]Checkpoint, len(m.checkpoints[cutoff:]))
		copy(removed, m.checkpoints[cutoff:])
		m.checkpoints = m.checkpoints[:cutoff]
		delete(m.evictedRuns, ev.RunID)
		for i := len(removed) - 1; i >= 0; i-- {
			m.redoStack = append(m.redoStack, removed[i])
		}
		fileSet := make(map[string]bool)
		for _, cp := range removed {
			fileSet[cp.FilePath] = true
		}
		files := make([]string, 0, len(fileSet))
		for f := range fileSet {
			files = append(files, f)
		}
		toolCall := ""
		if len(removed) > 0 {
			toolCall = removed[0].ToolCall
		}
		m.corrections = append(m.corrections, Correction{
			Files:    files,
			ToolCall: toolCall,
			RunID:    ev.RunID,
			Time:     ev.Time,
		})

	case evDropRunFiles:
		for _, f := range ev.Files {
			for j := len(m.checkpoints) - 1; j >= 0; j-- {
				if m.checkpoints[j].FilePath == f && m.checkpoints[j].RunID == ev.RunID {
					m.checkpoints = append(m.checkpoints[:j], m.checkpoints[j+1:]...)
				}
			}
		}

	case evClear:
		m.checkpoints = nil
		m.redoStack = nil
		m.corrections = nil
		m.evictedRuns = nil
		m.fileExisted = nil

	case evClearCorrections:
		m.corrections = nil
	}
}
