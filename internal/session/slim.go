package session

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/util"
)

// Session slimming. A resume needs only the records from the last compaction
// checkpoint onward (ContextMessages = checkpoint summary + the tail after the
// checkpointed message) plus a short lead-in for the transcript, yet loadSession
// decoded every line of the file. Once the dead weight is large enough,
// SlimSession rewrites the file in place:
//
//   - messages that cannot influence context reconstruction move, in order, to
//     history/<id>.jsonl (append-only; read back by full loads, the store
//     search, the degraded sessionidx scan and the report scanner);
//   - metric records older than the last SlimKeepMetrics move there too;
//   - superseded checkpoint records, superseded meta records and the
//     message_remove records whose effect is materialised on the moved
//     messages are dropped;
//   - a "slim" record carries the archived count so a windowed load can tell
//     the transcript that older history exists without reading the file.
//
// usage records stay: turn numbering (TurnIndex = len(UsageHistory)+1) and the
// per-endpoint totals are rebuilt from the complete sequence on every load.
// Every other record (instruction, refusal, tunnel_event, cost, footer,
// malformed lines) stays as well. The rewrite runs under s.mu and the session
// flock, the same locks appends take, so a concurrent appender waits instead
// of losing a line.
//
// Triggers: after a resume (SlimInBackground), periodically while a session
// stays online (inflightSlimLoop - a session open for days keeps growing past
// its last checkpoint), and `ggcode session slim`.

const (
	// SlimMinFileBytes: below this size the load is already cheap; never rewrite.
	SlimMinFileBytes int64 = 2 << 20
	// SlimMinMovedBytes: a rewrite must free at least this much, or drop a
	// superseded checkpoint record, otherwise it is a no-op.
	SlimMinMovedBytes int64 = 256 << 10
	// SlimKeepPreCheckpoint dialogue messages stay in the live file before the
	// context boundary so the transcript on resume does not start at the
	// summary with no visible lead-in.
	SlimKeepPreCheckpoint = 16
	// SlimKeepMetrics metric records stay in the live file (the per-endpoint
	// windows hold at most 200 each; turn summaries only cover recent turns).
	SlimKeepMetrics = 2000

	historyDirName = "history"
	slimRecordType = "slim"

	slimRegrowDivisor = 4       // re-attempt once the file grew by 1/4 of its last size ...
	slimRegrowFloor   = 8 << 20 // ... or 8 MiB, whichever is larger
)

// In-flight archive cadence defaults (per-store overrides are test seams).
const (
	defaultSlimInflightInterval = time.Minute
	defaultSlimInflightIdle     = 10 * time.Minute
)

// SlimResult reports one rewrite. A nil result means the file did not qualify
// (too small, nothing to move, not a user session, or attempted too recently).
type SlimResult struct {
	SessionID          string
	MovedMessages      int
	MovedMetrics       int
	DroppedCheckpoints int
	DroppedRemovals    int
	DroppedMeta        int
	ArchivedMessages   int // messages now in the history file, all runs
	BeforeBytes        int64
	AfterBytes         int64
	MovedBytes         int64
	HistoryPath        string
}

// Slimer is the optional store capability behind automatic slimming; callers
// type-assert a Store to it so other Store implementations stay unchanged.
type Slimer interface {
	NeedsSlim(id string) bool
	SlimSession(id string) (*SlimResult, error)
	HistoryPath(id string) string
}

// slimAttempt is the growth gate: a no-op scan of a 900 MB file is not free,
// so the in-flight loop only re-attempts once the file grew meaningfully.
type slimAttempt struct {
	size int64
	at   time.Time
}

// HistoryPath is where SlimSession moves a session's pre-checkpoint records.
func (s *JSONLStore) HistoryPath(id string) string {
	if !validSessionID(id) {
		return filepath.Join(s.dir, historyDirName, "_invalid_id_.jsonl")
	}
	return filepath.Join(s.dir, historyDirName, id+".jsonl")
}

// NeedsSlim is the cheap trigger: a size check only, no read.
func (s *JSONLStore) NeedsSlim(id string) bool {
	if !validSessionID(id) || isTeammateJournalID(id) {
		return false
	}
	st, err := os.Stat(s.sessionPath(id)) // codeql[go/path-injection] validSessionID above rejects separators; sessionPath validates again
	return err == nil && st.Size() >= SlimMinFileBytes
}

// SlimInBackground is the resume trigger: the file qualified by size, so the
// dead prefix moves out for the NEXT load. Off the caller's goroutine.
func SlimInBackground(store Store, id string) {
	s, ok := store.(Slimer)
	if !ok || id == "" || !s.NeedsSlim(id) {
		return
	}
	safego.Go("session-slim", func() {
		res, err := s.SlimSession(id)
		if err != nil {
			debug.Log("session", "slim %s: %v", id, err)
		} else if res != nil {
			debug.Log("session", "slim %s: moved %d messages to %s (%d -> %d bytes)", id, res.MovedMessages, res.HistoryPath, res.BeforeBytes, res.AfterBytes)
		}
	})
}

// slimMigrationFile marks a store directory where the one-time migration
// ran. Written last, so an interrupted pass resumes on the next start.
const slimMigrationFile = ".slim-migrated"

// slimMigrationArmed remembers which directories this process already armed,
// so several stores over the same directory (a Room host's seats, the daemon
// and the TUI) run the pass once between them.
var slimMigrationArmed sync.Map

// armSlimMigration starts the one-time pass off the caller's goroutine. The
// first build with slimming that runs on a machine trims the backlog in the
// background; from then on the resume trigger and the in-flight ticker keep
// files small.
func (s *JSONLStore) armSlimMigration() {
	if s.dir == "" {
		return
	}
	if _, loaded := slimMigrationArmed.LoadOrStore(s.dir, true); loaded {
		return
	}
	safego.Go("session.slim-migration", func() { s.runSlimMigration() })
}

// runSlimMigration slims every qualifying session once per directory. A
// session that fails stays for the resume and in-flight paths; the marker is
// written regardless so one broken file cannot re-run the pass on every start.
// A session owned by a live instance (its session lock is held) is skipped
// and keeps the pass unmarked, so the next start re-checks it.
func (s *JSONLStore) runSlimMigration() {
	marker := filepath.Join(s.dir, slimMigrationFile)
	if _, err := os.Stat(marker); err == nil {
		return
	}
	list, err := s.List()
	if err != nil {
		debug.Log("session", "slim migration: listing sessions: %v", err)
		return
	}
	slimmed, inUse, failed := 0, 0, 0
	for _, ses := range list {
		if !s.NeedsSlim(ses.ID) {
			continue
		}
		// A session a live instance owns - the TUI's session lock, a Room
		// seat's - is that instance's business: its in-flight ticker slims it
		// as it grows, and a rewrite under a loaded session would only race
		// its appends. Leave it for a start that finds it free.
		if IsSessionLocked(s.dir, ses.ID) {
			inUse++
			continue
		}
		res, err := s.SlimSession(ses.ID)
		switch {
		case err != nil && IsSessionLocked(s.dir, ses.ID):
			inUse++ // an instance opened it between the probe and the rewrite
		case err != nil:
			failed++
			debug.Log("session", "slim migration %s: %v", ses.ID, err)
		case res != nil:
			slimmed++
			debug.Log("session", "slim migration %s: moved %d messages (%d -> %d bytes)", ses.ID, res.MovedMessages, res.BeforeBytes, res.AfterBytes)
		}
	}
	if inUse > 0 {
		// No marker yet: the next start re-checks the sessions that were in
		// use (the slimmed ones are under the gate by then and cost a stat).
		debug.Log("session", "slim migration: %d slimmed, %d in use (re-checked on the next start), %d failed", slimmed, inUse, failed)
		return
	}
	// The marker is renamed into place: a process that dies mid-pass must not
	// leave a torn marker that would skip the pass on the next start.
	tmp := marker + ".tmp"
	if err := os.WriteFile(tmp, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		debug.Log("session", "slim migration: writing marker: %v", err)
	} else if err := os.Rename(tmp, marker); err != nil {
		debug.Log("session", "slim migration: placing marker: %v", err)
	}
	debug.Log("session", "slim migration done: %d slimmed, %d failed", slimmed, failed)
}

// noteSlimCandidateLocked arms the in-flight archive ticker the first time
// this process appends to a session. Called with s.mu held from the append
// paths that also maintain lastIndexUpdate.
func (s *JSONLStore) noteSlimCandidateLocked(id string) {
	if isTeammateJournalID(id) {
		return
	}
	// Refresh the activity clock even when the ticker is already up: index
	// updates are debounced (5 s), so lastIndexUpdate alone would look idle
	// during a long append burst.
	s.slimArmedAt = time.Now()
	if s.slimTickerRunning {
		return
	}
	s.slimTickerRunning = true
	safego.Go("session.inflight-slim", func() { s.inflightSlimLoop() })
}

// inflightSlimLoop is the in-flight archive: every minute it looks at the
// sessions this process wrote to and slims the ones whose file grew past the
// gate. It exits after slimInflightIdle without writes so short-lived
// processes and tests do not keep a ticker alive.
func (s *JSONLStore) inflightSlimLoop() {
	s.mu.Lock()
	interval, idle := s.inflightCadence()
	s.mu.Unlock()
	t := time.NewTicker(interval)
	defer t.Stop()
	for range t.C {
		s.mu.Lock()
		ids := make([]string, 0, len(s.lastIndexUpdate))
		lastWrite := s.slimArmedAt
		for id, ts := range s.lastIndexUpdate {
			ids = append(ids, id)
			if ts.After(lastWrite) {
				lastWrite = ts
			}
		}
		if time.Since(lastWrite) > idle {
			s.slimTickerRunning = false
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		for _, id := range ids {
			if _, err := s.maybeSlim(id); err != nil {
				debug.Log("session", "inflight slim %s: %v", id, err)
			}
		}
	}
}

// inflightCadence returns the ticker interval and idle timeout, defaulting
// when a store was built without them (tests build &JSONLStore{} directly).
func (s *JSONLStore) inflightCadence() (time.Duration, time.Duration) {
	interval, idle := s.slimInterval, s.slimIdle
	if interval <= 0 {
		interval = defaultSlimInflightInterval
	}
	if idle <= 0 {
		idle = defaultSlimInflightIdle
	}
	return interval, idle
}

// maybeSlim is the growth-gated form used by background triggers: an attempt
// is skipped until the file grew by a quarter of its size at the last attempt
// (at least 8 MiB). Caller must not hold s.mu.
func (s *JSONLStore) maybeSlim(id string) (*SlimResult, error) {
	if !s.NeedsSlim(id) {
		return nil, nil
	}
	st, err := os.Stat(s.sessionPath(id))
	if err != nil {
		return nil, nil
	}
	s.mu.Lock()
	prev, tried := s.slimAttempts[id]
	s.mu.Unlock()
	if tried {
		grown := st.Size() - prev.size
		if grown < slimRegrowFloor && grown < prev.size/slimRegrowDivisor {
			return nil, nil
		}
	}
	return s.SlimSession(id)
}

type slimLineKind uint8

const (
	slimKeep slimLineKind = iota
	slimMove
	slimDrop
)

type slimLine struct {
	kind slimLineKind
	size int64
	typ  string
}

type slimMsgRef struct {
	line    int
	role    byte // 'u' user, 'a' assistant, 's' system/other
	id      string
	removed bool // popped by a later message_remove record
	dup     bool // ID already seen earlier in the file (the loader drops it)
}

type slimHeader struct {
	Type    string `json:"type"`
	Message *struct {
		ID   string `json:"id"`
		Role string `json:"role"`
	} `json:"message"`
	CheckpointSummaryMsgID string `json:"checkpoint_summary_msg_id"`
	CheckpointLastMsgID    string `json:"checkpoint_last_msg_id"`
	ArchivedMessages       int    `json:"archived_messages"`
}

// SlimSession rewrites id's file as described in the package note. It returns
// (nil, nil) when nothing qualified.
func (s *JSONLStore) SlimSession(id string) (*SlimResult, error) {
	if !validSessionID(id) {
		return nil, fmt.Errorf("slim %q: invalid session id", id)
	}
	if isTeammateJournalID(id) {
		return nil, nil // team journals are restored by full replay; leave them whole
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	path := s.sessionPath(id)
	unlock, err := lockWithBackoff(func() (func(), error) { return lockSessionFile(path) }, "SlimSession", "session")
	if err != nil {
		return nil, err
	}
	defer unlock()

	f, err := os.Open(path) // codeql[go/path-injection] path is sessionPath(id) behind the validSessionID check at the top of SlimSession
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if s.slimAttempts == nil {
		s.slimAttempts = make(map[string]slimAttempt)
	}
	s.slimAttempts[id] = slimAttempt{size: st.Size(), at: time.Now()}
	if st.Size() < SlimMinFileBytes {
		return nil, nil
	}

	lines, msgs, lastCp, cpSummary, cpLast, lastMeta, prevArchived, err := scanForSlim(f)
	if err != nil {
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	boundary, err := s.contextBoundary(f, msgs, lastCp)
	if err != nil {
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	// With a checkpoint the context is the summary plus everything after the
	// checkpointed message (appendPostCheckpointExtras) - messages between
	// that message and the checkpoint record included - so the boundary is
	// that message's line, not the record's. Fallbacks mirror the loader's:
	// after the summary when the checkpointed message was removed, else after
	// the record.
	if lastCp >= 0 {
		boundary = lastCp + 1
		for _, want := range []string{cpLast, cpSummary} {
			if want == "" {
				continue
			}
			found := false
			for i := range msgs {
				if msgs[i].id == want && !msgs[i].removed && !msgs[i].dup {
					boundary = msgs[i].line
					found = true
					break
				}
			}
			if found {
				break
			}
		}
	}

	res := &SlimResult{SessionID: id, BeforeBytes: st.Size(), HistoryPath: s.HistoryPath(id), ArchivedMessages: prevArchived}

	// The cut is a prefix of the message sequence: everything from cutLine on
	// stays (in order), everything before it moves (in order), so a full load
	// that prepends the history reproduces the original transcript exactly.
	// cutLine is the earliest of: the SlimKeepPreCheckpoint most recent
	// dialogue messages before the context boundary (transcript lead-in), the
	// most recent user turn (HasUserInteractionOnDisk reads the live file
	// only; honoured only when it sits within 64 lines of the cut so a long
	// assistant-only stretch cannot pin the whole prefix) and the two messages
	// the checkpoint names. The walk runs backwards, so the first K dialogue
	// lines seen are the K most recent.
	cutLine := boundary
	kept := 0
	lastUserLine := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		m := &msgs[i]
		if m.removed || m.dup || m.line >= boundary {
			continue
		}
		if m.role == 'u' && lastUserLine < 0 {
			lastUserLine = m.line
		}
		if (cpSummary != "" && m.id == cpSummary) || (cpLast != "" && m.id == cpLast) {
			cutLine = m.line
			continue
		}
		if m.role == 'u' || m.role == 'a' {
			if kept < SlimKeepPreCheckpoint {
				kept++
				cutLine = m.line
			}
		}
	}
	if lastUserLine >= 0 && lastUserLine < cutLine && cutLine-lastUserLine <= 64 {
		cutLine = lastUserLine
	}

	for i := range msgs {
		m := &msgs[i]
		if m.removed {
			lines[m.line].kind = slimDrop
			res.DroppedRemovals++
			continue
		}
		if m.line < cutLine {
			lines[m.line].kind = slimMove
			res.MovedMessages++
			res.MovedBytes += lines[m.line].size
		}
	}
	var metrics []int
	for i := range lines {
		switch lines[i].typ {
		case "checkpoint":
			if i != lastCp {
				lines[i].kind = slimDrop
				res.DroppedCheckpoints++
			}
		case "meta":
			if i != lastMeta {
				lines[i].kind = slimDrop
				res.DroppedMeta++
			}
		case "metric":
			metrics = append(metrics, i)
		case slimRecordType, "message_remove":
			lines[i].kind = slimDrop
		}
	}
	// Older metrics archive with the messages they belong to.
	if len(metrics) > SlimKeepMetrics {
		for _, ln := range metrics[:len(metrics)-SlimKeepMetrics] {
			lines[ln].kind = slimMove
			res.MovedMetrics++
			res.MovedBytes += lines[ln].size
		}
	}
	if res.MovedBytes < SlimMinMovedBytes && res.DroppedCheckpoints == 0 {
		return nil, nil
	}

	after, err := s.rewriteSlimmed(f, path, res.HistoryPath, lines, id, prevArchived+res.MovedMessages)
	if err != nil {
		return nil, err
	}
	res.AfterBytes = after
	res.ArchivedMessages = prevArchived + res.MovedMessages
	debug.Log("session", "slim %s: moved %d messages + %d metrics (%d bytes) to %s, dropped %d checkpoint(s), %d meta, %d removal record(s), %d -> %d bytes",
		id, res.MovedMessages, res.MovedMetrics, res.MovedBytes, res.HistoryPath, res.DroppedCheckpoints, res.DroppedMeta, res.DroppedRemovals, res.BeforeBytes, res.AfterBytes)
	return res, nil
}

// scanForSlim is pass 1: classify every line by record type without keeping
// its bytes, apply message_remove to the user message it pops, and locate the
// last checkpoint and meta records. Malformed and over-long lines are kept.
func scanForSlim(f *os.File) (lines []slimLine, msgs []slimMsgRef, lastCp int, cpSummary, cpLast string, lastMeta int, prevArchived int, err error) {
	br := bufio.NewReaderSize(f, 1<<20)
	const maxLine = 10 * 1024 * 1024
	lastCp = -1
	lastMeta = -1
	seenIDs := make(map[string]struct{})
	for {
		raw, consumed, rerr := readLineLimitedCounted(br, maxLine)
		if consumed == 0 && rerr != nil {
			break
		}
		ln := slimLine{kind: slimKeep, size: consumed}
		trimmed := bytes.TrimSpace(raw)
		if rerr == errLineTooLong {
			// readLineLimitedCounted already drained through the line's
			// newline, so the scan goes on. Stopping here left everything
			// after the first >10 MB record unclassified while pass 2 reads
			// every line, so a session carrying one could never be slimmed
			// ("file changed under the rewrite").
			ln.typ = "overlong"
		} else if len(trimmed) > 0 {
			ln.typ = quickRecordType(trimmed)
			switch ln.typ {
			case "message":
				var h slimHeader
				if json.Unmarshal(trimmed, &h) == nil && h.Message != nil {
					ref := slimMsgRef{line: len(lines), id: h.Message.ID}
					if _, dup := seenIDs[h.Message.ID]; dup && h.Message.ID != "" {
						ref.dup = true
					} else if h.Message.ID != "" {
						seenIDs[h.Message.ID] = struct{}{}
					}
					switch h.Message.Role {
					case "user":
						ref.role = 'u'
					case "assistant":
						ref.role = 'a'
					default:
						ref.role = 's'
					}
					msgs = append(msgs, ref)
				}
			case "message_remove":
				for i := len(msgs) - 1; i >= 0; i-- {
					if msgs[i].role == 'u' && !msgs[i].removed {
						msgs[i].removed = true
						break
					}
				}
			case "checkpoint":
				var h slimHeader
				if json.Unmarshal(trimmed, &h) == nil {
					lastCp = len(lines)
					cpSummary = h.CheckpointSummaryMsgID
					cpLast = h.CheckpointLastMsgID
				}
			case "meta":
				lastMeta = len(lines)
			case slimRecordType:
				var h slimHeader
				if json.Unmarshal(trimmed, &h) == nil {
					prevArchived = h.ArchivedMessages
				}
			}
		}
		lines = append(lines, ln)
		if rerr != nil && rerr != errLineTooLong {
			break
		}
	}
	return lines, msgs, lastCp, cpSummary, cpLast, lastMeta, prevArchived, nil
}

// contextBoundary returns the first line index whose messages still take part
// in context reconstruction: the line after the last checkpoint record, or -
// without a checkpoint - the start capContextTail would pick for the last
// MaxContextMessages messages (dedup and orphan-tool walk included), so a
// windowed load rebuilds the same context tail from the slimmed file. Only the
// tail window is decoded; dedup against IDs earlier in the file is not
// replicated, so the leading edge can differ by a few messages.
func (s *JSONLStore) contextBoundary(f *os.File, msgs []slimMsgRef, lastCp int) (int, error) {
	if lastCp >= 0 {
		return lastCp + 1, nil
	}
	var surv []slimMsgRef
	for _, m := range msgs {
		if !m.removed && !m.dup {
			surv = append(surv, m)
		}
	}
	if len(surv) <= MaxContextMessages {
		return int(^uint(0) >> 1), nil // nothing is outside the context window
	}
	// Margin for the orphan run capContextTail walks backwards over and for
	// duplicates the loader's dedup removes from the window.
	const margin = 128
	window := len(surv) - MaxContextMessages - margin
	if window < 0 {
		window = 0
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	br := bufio.NewReaderSize(f, 1<<20)
	const maxLine = 10 * 1024 * 1024
	var tail []provider.Message
	var tailLines []int
	lineIdx := 0
	startLine := surv[window].line
	for {
		raw, consumed, rerr := readLineLimitedCounted(br, maxLine)
		if consumed == 0 && rerr != nil {
			break
		}
		if lineIdx >= startLine && rerr != errLineTooLong {
			var rec jsonlRecord
			if json.Unmarshal(bytes.TrimSpace(raw), &rec) == nil && rec.Type == "message" && rec.Message != nil {
				tail = append(tail, *rec.Message)
				tailLines = append(tailLines, lineIdx)
			}
		}
		lineIdx++
		if len(tail) >= MaxContextMessages+margin || (rerr != nil && rerr != errLineTooLong) {
			break
		}
	}
	// The loader's dedup already ran over IDs (scanForSlim marks later
	// occurrences dup); only consecutive identical ID-less messages remain.
	deduped := tail[:0]
	dedupLines := tailLines[:0]
	prevFP := ""
	for i, m := range tail {
		if m.ID == "" {
			fp := messageFingerprint(&tail[i])
			if fp == prevFP {
				continue
			}
			prevFP = fp
		} else {
			prevFP = ""
		}
		deduped = append(deduped, m)
		dedupLines = append(dedupLines, tailLines[i])
	}
	if len(deduped) <= MaxContextMessages {
		return surv[0].line, nil
	}
	start := len(deduped) - MaxContextMessages
	for start > 0 && isOrphanToolMessage(deduped[start]) {
		start--
	}
	if lastUser := lastDialogueIndex(deduped); lastUser >= 0 && start > lastUser {
		tailLen := len(deduped) - lastUser
		back := MaxContextMessages - tailLen
		if back < 0 {
			back = 0
		}
		if cand := lastUser - back; cand > 0 {
			start = cand
		} else {
			start = 0
		}
		for start > 0 && isOrphanToolMessage(deduped[start]) {
			start--
		}
	}
	return dedupLines[start], nil
}

// rewriteSlimmed is pass 2: stream the file once more, copying kept lines to a
// temp file that replaces the session file and moved lines to the history
// file, then append the fresh slim record. Returns the new file size.
func (s *JSONLStore) rewriteSlimmed(f *os.File, path, historyPath string, lines []slimLine, id string, archived int) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(historyPath), 0o700); err != nil { // codeql[go/path-injection] historyPath is HistoryPath(id), validSessionID-guarded
		return 0, fmt.Errorf("creating history dir: %w", err)
	}
	// Moved lines are staged in a temp file and reach the append-only history
	// only once the line count matched. Writing them straight into the history
	// during the loop meant a failed attempt (the file changed under the
	// rewrite) left the moved prefix in the history while the live file kept
	// every record - full loads, search and the report scanner then saw those
	// messages once more per failed attempt.
	tmp, err := os.CreateTemp(filepath.Dir(historyPath), ".slim-history-*") // codeql[go/path-injection] historyPath is HistoryPath(id), validSessionID-guarded
	if err != nil {
		return 0, fmt.Errorf("creating history temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	fail := func(err error) (int64, error) {
		tmp.Close()
		return 0, err
	}

	var main bytes.Buffer
	br := bufio.NewReaderSize(f, 1<<20)
	idx := 0
	for {
		raw, rerr := br.ReadBytes('\n')
		if len(raw) == 0 && rerr != nil {
			break
		}
		kind := slimKeep
		if idx < len(lines) {
			kind = lines[idx].kind
		}
		switch kind {
		case slimKeep:
			main.Write(raw)
			if len(raw) > 0 && raw[len(raw)-1] != '\n' {
				main.WriteByte('\n')
			}
		case slimMove:
			if _, err := tmp.Write(raw); err != nil {
				return fail(fmt.Errorf("writing history temp file: %w", err))
			}
			if len(raw) > 0 && raw[len(raw)-1] != '\n' {
				tmp.Write([]byte{'\n'})
			}
		}
		idx++
		if rerr != nil {
			break
		}
	}
	if idx != len(lines) {
		return fail(fmt.Errorf("slim %s: file changed under the rewrite (%d lines scanned, %d classified)", id, idx, len(lines)))
	}
	if err := tmp.Close(); err != nil {
		return 0, fmt.Errorf("closing history temp file: %w", err)
	}
	// History first, live file second: a crash between the two leaves the moved
	// prefix in both files, so a full load (which prepends the history) shows
	// those records twice - never loses them. A crash mid-append leaves a torn
	// tail in the history; the next append terminates it before writing.
	if err := appendFileTo(historyPath, tmpName); err != nil {
		return 0, err
	}

	rec := jsonlRecord{Type: slimRecordType, SessionID: id, ArchivedMessages: archived, Timestamp: time.Now()}
	if err := json.NewEncoder(&main).Encode(&rec); err != nil {
		return 0, err
	}
	if err := util.AtomicWriteFile(path, main.Bytes(), 0o600); err != nil {
		return 0, fmt.Errorf("rewriting session file: %w", err)
	}
	return int64(main.Len()), nil
}

// appendFileTo appends src to dst (created on demand) and syncs dst. A
// history whose last line lacks its newline (a crash mid-append) is terminated
// first, so the staged records never fuse onto the torn tail. The caller
// removes src.
func appendFileTo(dst, src string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("opening history temp file: %w", err)
	}
	defer in.Close()
	// O_RDWR, not O_WRONLY: terminateTornTail reads the last byte with ReadAt.
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600) // codeql[go/path-injection] dst is the validated history path rewriteSlimmed passed in
	if err != nil {
		return fmt.Errorf("opening history file: %w", err)
	}
	defer out.Close()
	if err := terminateTornTail(out); err != nil {
		return fmt.Errorf("terminating torn history tail: %w", err)
	}
	if _, err := io.Copy(out, in); err != nil {
		return fmt.Errorf("writing history file: %w", err)
	}
	if err := out.Sync(); err != nil {
		return fmt.Errorf("syncing history file: %w", err)
	}
	return nil
}

// historyRecords is what readHistoryRecords returns: the archived message and
// metric records of a session, each in file order.
type historyRecords struct {
	messages []jsonlRecord
	metrics  []jsonlRecord
}

// readHistoryRecords reads history/<id>.jsonl for a full load. A missing file
// is an empty history.
func (s *JSONLStore) readHistoryRecords(id string) (historyRecords, error) {
	var out historyRecords
	f, err := os.Open(s.HistoryPath(id)) // codeql[go/path-injection] HistoryPath validates the id (invalid ids name a fixed placeholder)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return out, err
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 1<<20)
	const maxLine = 10 * 1024 * 1024
	for {
		raw, consumed, rerr := readLineLimitedCounted(br, maxLine)
		if consumed == 0 && rerr != nil {
			break
		}
		if rerr != errLineTooLong {
			var rec jsonlRecord
			if json.Unmarshal(bytes.TrimSpace(raw), &rec) == nil {
				switch {
				case rec.Type == "message" && rec.Message != nil:
					out.messages = append(out.messages, rec)
				case rec.Type == "metric" && rec.MetricEvent != nil:
					out.metrics = append(out.metrics, rec)
				}
			}
		}
		if rerr != nil && rerr != errLineTooLong {
			break
		}
	}
	return out, nil
}

// countArchivedInTruncationNote makes the synthetic "[Note: N earlier messages
// were truncated ...]" head count the messages session slimming moved to the
// history file; the live-file count alone under-reports them.
func countArchivedInTruncationNote(ses *Session) {
	if ses == nil || ses.ArchivedMessages <= 0 || len(ses.ContextMessages) == 0 {
		return
	}
	head := &ses.ContextMessages[0]
	if !isTruncationNoteMessage(head) {
		return
	}
	for i := range head.Content {
		b := &head.Content[i]
		if b.Type != "text" || !strings.HasPrefix(b.Text, truncationNotePrefix) || !strings.HasSuffix(b.Text, truncationNoteSuffix) {
			continue
		}
		n, err := strconv.Atoi(b.Text[len(truncationNotePrefix) : len(b.Text)-len(truncationNoteSuffix)])
		if err != nil {
			return
		}
		b.Text = truncationNoteText(n + ses.ArchivedMessages)
	}
}

// removeHistory deletes the history file of a deleted session.
func (s *JSONLStore) removeHistory(id string) {
	if !validSessionID(id) {
		return
	}
	if err := os.Remove(s.HistoryPath(id)); err != nil && !os.IsNotExist(err) {
		debug.Log("session", "removing history file for %s: %v", id, err)
	}
}
