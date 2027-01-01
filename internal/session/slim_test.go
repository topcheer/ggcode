package session

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/metrics"
	"github.com/topcheer/ggcode/internal/provider"
)

// slimSnapshot is what a load must preserve across a slim: the ordered
// message ids of the transcript (Messages) and of the rebuilt context
// (ContextMessages, truncation note excluded because its count is by design
// the number of messages dropped from the live file).
type slimSnapshot struct {
	msgs []string
	ctx  []string
}

func slimTakeSnapshot(t *testing.T, s *JSONLStore, id string, full bool) slimSnapshot {
	t.Helper()
	var ses *Session
	var err error
	if full {
		ses, err = s.LoadWithOptions(id, true)
	} else {
		ses, err = s.Load(id)
	}
	if err != nil {
		t.Fatalf("load %s (full=%v): %v", id, full, err)
	}
	snap := slimSnapshot{}
	for _, m := range ses.Messages {
		snap.msgs = append(snap.msgs, m.ID+"|"+m.Role+"|"+slimText(m))
	}
	for _, m := range ses.ContextMessages {
		if isTruncationNoteMessage(&m) {
			continue
		}
		snap.ctx = append(snap.ctx, m.ID+"|"+m.Role+"|"+slimText(m))
	}
	return snap
}

func slimText(m provider.Message) string {
	var sb strings.Builder
	for _, b := range m.Content {
		if b.Type == "text" {
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

func slimMessage(id, role, text string) provider.Message {
	return provider.Message{ID: id, Role: role, Content: []provider.ContentBlock{{Type: "text", Text: text}}}
}

func slimCompare(t *testing.T, what string, before, after []string) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("%s: got %d entries, want %d (%s)", what, len(after), len(before), slimFirstDiff(before, after))
	}
	for i := range before {
		if before[i] != after[i] {
			t.Fatalf("%s[%d]: got %q, want %q", what, i, after[i], before[i])
		}
	}
}

func slimFirstDiff(a, b []string) string {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return fmt.Sprintf("index %d: %q vs %q", i, a[i], b[i])
		}
	}
	return fmt.Sprintf("lengths %d vs %d", len(a), len(b))
}

func slimCountLines(path string, typ string) int {
	f, err := os.Open(path)
	if err != nil {
		return -1
	}
	defer f.Close()
	n := 0
	br := bufio.NewReader(f)
	for {
		line, err := br.ReadBytes('\n')
		if quickRecordType(bytes.TrimSpace(line)) == typ {
			n++
		}
		if err != nil {
			return n
		}
	}
}

const slimPadding = "0123456789abcdefghijklmnopqrstuvwxyz0123456789abcdefghijklmnopqrstuvwxyz0123456789"

func slimBigText(i int) string {
	// ~4 KB per message so a few hundred messages clear SlimMinFileBytes.
	return fmt.Sprintf("turn %d ", i) + strings.Repeat(slimPadding, 40)
}

func TestSlimSessionWithCheckpointPreservesLoads(t *testing.T) {
	s := sa146TestStore(t)
	ses := &Session{ID: generateID(), CreatedAt: time.Now(), UpdatedAt: time.Now(), Workspace: "/ws", Title: "big session"}
	saveFullForTest(t, s, ses)

	const pre = 600
	const post = 30
	// An old-format checkpoint (full message copies) in the middle of the
	// pre-checkpoint region: superseded, must be dropped.
	for i := 0; i < pre; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		text := slimBigText(i)
		if i == 7 {
			text = "turn 7 needle-in-archived-message " + text
		}
		if err := s.AppendMessageToDisk(ses, slimMessage(fmt.Sprintf("pre-%03d", i), role, text)); err != nil {
			t.Fatal(err)
		}
		if i == 9 {
			if err := s.AppendUserMessageRemovalToDisk(ses); err != nil {
				t.Fatal(err)
			}
		}
		if i == 300 {
			msg := slimMessage("old-cp", "user", "stale copy")
			old := jsonlRecord{Type: "checkpoint", SessionID: ses.ID, CheckpointTokens: 10, CheckpointMessages: []provider.Message{msg}}
			if err := appendRecordLine(s.sessionPath(ses.ID), old); err != nil {
				t.Fatal(err)
			}
		}
	}
	summary := slimMessage("summary-1", "system", "[Previous conversation summary] everything before was about needle-in-archived-message and more")
	if err := s.AppendMessageToDisk(ses, summary); err != nil {
		t.Fatal(err)
	}
	lastBefore := slimMessage("pre-last", "user", "last message before the checkpoint")
	if err := s.AppendMessageToDisk(ses, lastBefore); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendCheckpointToDisk(ses, summary.ID, lastBefore.ID, 12345); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < post; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		if err := s.AppendMessageToDisk(ses, slimMessage(fmt.Sprintf("post-%02d", i), role, fmt.Sprintf("after checkpoint %d", i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AppendUsageEntry(ses, UsageEntry{Timestamp: time.Now(), TurnIndex: 1, Usage: provider.TokenUsage{InputTokens: 10}}); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendMetric(ses, metrics.MetricEvent{Timestamp: time.Now(), TurnIndex: 1, Type: "turn"}); err != nil {
		t.Fatal(err)
	}

	beforeFull := slimTakeSnapshot(t, s, ses.ID, true)
	beforeWin := slimTakeSnapshot(t, s, ses.ID, false)
	if len(beforeWin.ctx) != post+1 {
		t.Fatalf("precondition: windowed context has %d messages, want %d (summary + post-checkpoint)", len(beforeWin.ctx), post+1)
	}
	if !s.NeedsSlim(ses.ID) {
		st, _ := os.Stat(s.sessionPath(ses.ID))
		t.Fatalf("precondition: NeedsSlim false for a %d-byte file", st.Size())
	}

	res, err := s.SlimSession(ses.ID)
	if err != nil {
		t.Fatalf("SlimSession: %v", err)
	}
	if res == nil {
		t.Fatal("SlimSession: nil result for a session with a 600-message dead prefix")
	}
	// pre region: 600 messages, one popped by message_remove; the summary note
	// and the checkpointed last message are protected and the last 16 dialogue
	// messages (which include that last message) stay for the transcript.
	wantMoved := pre - 1 - SlimKeepPreCheckpoint
	if res.MovedMessages != wantMoved {
		t.Fatalf("MovedMessages = %d, want %d", res.MovedMessages, wantMoved)
	}
	if res.DroppedCheckpoints != 1 {
		t.Fatalf("DroppedCheckpoints = %d, want 1 (old-format record)", res.DroppedCheckpoints)
	}
	if res.AfterBytes >= res.BeforeBytes/4 {
		t.Fatalf("file did not shrink enough: %d -> %d bytes", res.BeforeBytes, res.AfterBytes)
	}
	if got := slimCountLines(s.sessionPath(ses.ID), "checkpoint"); got != 1 {
		t.Fatalf("checkpoint records left in live file = %d, want 1", got)
	}
	if got := slimCountLines(s.sessionPath(ses.ID), slimRecordType); got != 1 {
		t.Fatalf("slim records = %d, want 1", got)
	}
	if got := slimCountLines(s.sessionPath(ses.ID), "message_remove"); got != 0 {
		t.Fatalf("message_remove records left = %d, want 0 (materialised)", got)
	}

	afterFull := slimTakeSnapshot(t, s, ses.ID, true)
	slimCompare(t, "full-load transcript", beforeFull.msgs, afterFull.msgs)
	slimCompare(t, "full-load context", beforeFull.ctx, afterFull.ctx)

	afterWin := slimTakeSnapshot(t, s, ses.ID, false)
	slimCompare(t, "windowed context", beforeWin.ctx, afterWin.ctx)
	if len(afterWin.msgs) != len(beforeWin.msgs)-wantMoved {
		t.Fatalf("windowed transcript has %d messages, want %d", len(afterWin.msgs), len(beforeWin.msgs)-wantMoved)
	}
	win, err := s.Load(ses.ID)
	if err != nil {
		t.Fatal(err)
	}
	if win.ArchivedMessages != wantMoved {
		t.Fatalf("windowed ArchivedMessages = %d, want %d", win.ArchivedMessages, wantMoved)
	}
	if len(win.UsageHistory) != 1 || win.UsageHistory[0].Usage.InputTokens != 10 || len(win.Metrics) != 1 || win.CheckpointTokens != 12345 {
		t.Fatalf("non-message records lost: usage=%+v metrics=%d checkpointTokens=%d", win.UsageHistory, len(win.Metrics), win.CheckpointTokens)
	}

	// Second run: nothing left to move, nothing to drop.
	if res2, err := s.SlimSession(ses.ID); err != nil || res2 != nil {
		t.Fatalf("second SlimSession = (%+v, %v), want (nil, nil)", res2, err)
	}

	// Export (full load) still sees the archived turn, and so does search.
	exported, err := s.ExportMarkdown(ses.ID)
	if err != nil || !strings.Contains(exported, "turn 5 ") {
		t.Fatalf("ExportMarkdown misses archived history (err=%v)", err)
	}
	hits, err := s.SearchSessions("needle-in-archived-message", 10)
	if err != nil {
		t.Fatal(err)
	}
	// The summary text mentions the needle too; the archived turn 7 is the one that must appear.
	found := false
	for _, h := range hits {
		if h.SessionID == ses.ID && strings.Contains(h.Snippet, "turn 7") {
			found = true
		}
	}
	if !found {
		t.Fatalf("SearchSessions misses archived history: %+v", hits)
	}

	// Deleting the session removes its history.
	if err := s.Delete(ses.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.HistoryPath(ses.ID)); !os.IsNotExist(err) {
		t.Fatalf("history file still present after Delete (err=%v)", err)
	}
}

// TestSlimSessionContiguousCutKeepsInterleavedNotes locks the prefix-cut
// layout: system notes compaction writes between the checkpointed message and
// the checkpoint record are part of the context (appendPostCheckpointExtras),
// and notes interleaved with the kept lead-in keep their position, so both the
// windowed context and the full transcript come back in the original order.
func TestSlimSessionContiguousCutKeepsInterleavedNotes(t *testing.T) {
	s := sa146TestStore(t)
	ses := &Session{ID: generateID(), CreatedAt: time.Now(), UpdatedAt: time.Now(), Workspace: "/ws"}
	saveFullForTest(t, s, ses)
	const pre = 600
	for i := 0; i < pre; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		if err := s.AppendMessageToDisk(ses, slimMessage(fmt.Sprintf("pre-%03d", i), role, slimBigText(i))); err != nil {
			t.Fatal(err)
		}
		if i == pre-10 {
			if err := s.AppendMessageToDisk(ses, slimMessage("note-exp", "system", "## Relevant Experience\n- something")); err != nil {
				t.Fatal(err)
			}
		}
	}
	summary := slimMessage("summary-1", "system", "[Previous conversation summary] earlier turns")
	if err := s.AppendMessageToDisk(ses, summary); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendMessageToDisk(ses, slimMessage("pre-last", "user", "last message before the checkpoint")); err != nil {
		t.Fatal(err)
	}
	// Written by compaction after the checkpointed message, before the record.
	if err := s.AppendMessageToDisk(ses, slimMessage("note-mem", "system", "## Project Memory\n- stub")); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendCheckpointToDisk(ses, summary.ID, "pre-last", 1); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		if err := s.AppendMessageToDisk(ses, slimMessage(fmt.Sprintf("post-%02d", i), "user", fmt.Sprintf("after checkpoint %d", i))); err != nil {
			t.Fatal(err)
		}
	}

	beforeFull := slimTakeSnapshot(t, s, ses.ID, true)
	beforeWin := slimTakeSnapshot(t, s, ses.ID, false)
	if !strings.Contains(strings.Join(beforeWin.ctx, "\n"), "note-mem") {
		t.Fatalf("precondition: loader context should include the note written before the record: %v", beforeWin.ctx)
	}
	res, err := s.SlimSession(ses.ID)
	if err != nil || res == nil {
		t.Fatalf("SlimSession = (%+v, %v), want a rewrite", res, err)
	}
	if res.MovedMessages != pre-SlimKeepPreCheckpoint {
		t.Fatalf("MovedMessages = %d, want %d (only the dead dialogue prefix moves; notes stay)", res.MovedMessages, pre-SlimKeepPreCheckpoint)
	}
	slimCompare(t, "windowed context", beforeWin.ctx, slimTakeSnapshot(t, s, ses.ID, false).ctx)
	slimCompare(t, "full-load transcript", beforeFull.msgs, slimTakeSnapshot(t, s, ses.ID, true).msgs)
	live := slimReadFile(t, s.sessionPath(ses.ID))
	hist := slimReadFile(t, s.HistoryPath(ses.ID))
	for _, id := range []string{"note-exp", "note-mem"} {
		if !strings.Contains(live, `"id":"`+id+`"`) || strings.Contains(hist, `"id":"`+id+`"`) {
			t.Fatalf("note %s should stay in the live file: live=%v hist=%v", id, strings.Contains(live, id), strings.Contains(hist, id))
		}
	}
	if strings.Contains(hist, "pre-584") || !strings.Contains(live, "pre-584") {
		t.Fatal("lead-in boundary mis-placed: pre-584 is the first kept dialogue message")
	}
	if strings.Contains(live, "pre-583") || !strings.Contains(hist, "pre-583") {
		t.Fatal("pre-583 should have moved to history")
	}
}

func slimReadFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSlimSessionWithoutCheckpointKeepsContextTail(t *testing.T) {
	s := sa146TestStore(t)
	ses := &Session{ID: generateID(), CreatedAt: time.Now(), UpdatedAt: time.Now()}
	saveFullForTest(t, s, ses)
	const total = 700
	for i := 0; i < total; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		if i%7 == 3 {
			// tool traffic inside the tail exercises the orphan walk.
			if err := s.AppendMessageToDisk(ses, provider.Message{ID: fmt.Sprintf("m-%03d-a", i), Role: "assistant", Content: []provider.ContentBlock{{Type: "tool_use", ToolID: fmt.Sprintf("t-%d", i), ToolName: "Read"}}}); err != nil {
				t.Fatal(err)
			}
			if err := s.AppendMessageToDisk(ses, provider.Message{ID: fmt.Sprintf("m-%03d-b", i), Role: "user", Content: []provider.ContentBlock{{Type: "tool_result", ToolID: fmt.Sprintf("t-%d", i), Text: slimBigText(i)}}}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := s.AppendMessageToDisk(ses, slimMessage(fmt.Sprintf("m-%03d", i), role, slimBigText(i))); err != nil {
			t.Fatal(err)
		}
	}
	beforeFull := slimTakeSnapshot(t, s, ses.ID, true)
	beforeWin := slimTakeSnapshot(t, s, ses.ID, false)

	res, err := s.SlimSession(ses.ID)
	if err != nil {
		t.Fatalf("SlimSession: %v", err)
	}
	if res == nil {
		t.Fatal("SlimSession: nil result")
	}
	afterFull := slimTakeSnapshot(t, s, ses.ID, true)
	afterWin := slimTakeSnapshot(t, s, ses.ID, false)
	slimCompare(t, "full-load transcript", beforeFull.msgs, afterFull.msgs)
	slimCompare(t, "windowed context", beforeWin.ctx, afterWin.ctx)
	if len(afterWin.msgs)+res.MovedMessages != len(beforeWin.msgs) {
		t.Fatalf("windowed transcript %d + moved %d != %d", len(afterWin.msgs), res.MovedMessages, len(beforeWin.msgs))
	}
}

func TestSlimSessionSmallFileIsNoOp(t *testing.T) {
	s := sa146TestStore(t)
	ses := &Session{ID: generateID(), CreatedAt: time.Now(), UpdatedAt: time.Now()}
	saveFullForTest(t, s, ses)
	for i := 0; i < 5; i++ {
		if err := s.AppendMessageToDisk(ses, slimMessage(fmt.Sprintf("s-%d", i), "user", "small")); err != nil {
			t.Fatal(err)
		}
	}
	if s.NeedsSlim(ses.ID) {
		t.Fatal("NeedsSlim true for a tiny file")
	}
	res, err := s.SlimSession(ses.ID)
	if err != nil || res != nil {
		t.Fatalf("SlimSession on tiny file = (%+v, %v), want (nil, nil)", res, err)
	}
	if _, err := os.Stat(s.HistoryPath(ses.ID)); !os.IsNotExist(err) {
		t.Fatalf("history file created for a no-op (err=%v)", err)
	}
}

func TestSlimSessionKeepsMalformedLinesAndRepairsTornTail(t *testing.T) {
	s := sa146TestStore(t)
	ses := &Session{ID: generateID(), CreatedAt: time.Now(), UpdatedAt: time.Now()}
	saveFullForTest(t, s, ses)
	path := s.sessionPath(ses.ID)
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "{\"type\":\"meta\",\"session_id\":%q,\"title\":\"torn\"}\n", ses.ID)
	buf.WriteString("{this is not json\n")
	summary := slimMessage("sum", "system", "[Previous conversation summary] s")
	for i := 0; i < 800; i++ {
		msg := slimMessage(fmt.Sprintf("k-%03d", i), "user", slimBigText(i))
		rec := jsonlRecord{Type: "message", SessionID: ses.ID, Message: &msg, Timestamp: time.Now()}
		if err := json.NewEncoder(&buf).Encode(&rec); err != nil {
			t.Fatal(err)
		}
	}
	enc, err := json.Marshal(summary)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(&buf, "%s\n%s\n{\"type\":\"checkpoint\",\"session_id\":%q,\"checkpoint_summary_msg_id\":\"sum\",\"checkpoint_last_msg_id\":\"k-799\"}\n", enc, enc, ses.ID)
	buf.WriteString("{\"type\":\"message\",\"session_id\":\"" + ses.ID + "\",\"message\":{\"id\":\"torn") // no newline: crash residue
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := s.SlimSession(ses.ID)
	if err != nil {
		t.Fatalf("SlimSession: %v", err)
	}
	if res == nil {
		t.Fatal("SlimSession: nil result")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte("{this is not json\n")) {
		t.Fatal("malformed line dropped from the live file")
	}
	if !bytes.Contains(raw, []byte("{\"id\":\"torn\n")) {
		t.Fatal("torn tail bytes not preserved (newline-terminated)")
	}
	if raw[len(raw)-1] != '\n' {
		t.Fatal("live file does not end with a newline")
	}
	if _, err := s.Load(ses.ID); err != nil {
		t.Fatalf("Load after slim: %v", err)
	}
}

func TestSlimSessionSkipsTeammateJournalsAndInvalidIDs(t *testing.T) {
	s := sa146TestStore(t)
	if res, err := s.SlimSession("team-1-tm-2"); err != nil || res != nil {
		t.Fatalf("teammate journal slim = (%+v, %v), want (nil, nil)", res, err)
	}
	if _, err := s.SlimSession("../escape"); err == nil {
		t.Fatal("invalid id accepted")
	}
	if s.NeedsSlim("team-1-tm-2") {
		t.Fatal("NeedsSlim true for a teammate journal")
	}
	if got := s.HistoryPath("abc"); filepath.Base(got) != "abc.jsonl" || filepath.Base(filepath.Dir(got)) != historyDirName {
		t.Fatalf("HistoryPath = %q", got)
	}
}

func TestSlimSessionArchivesOldMetricsAndMeta(t *testing.T) {
	s := sa146TestStore(t)
	ses := &Session{ID: generateID(), CreatedAt: time.Now(), UpdatedAt: time.Now(), Title: "metrics"}
	saveFullForTest(t, s, ses)
	summary := slimMessage("m-sum", "system", "[Previous conversation summary] s")
	if err := s.AppendMessageToDisk(ses, summary); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendCheckpointToDisk(ses, summary.ID, summary.ID, 1); err != nil {
		t.Fatal(err)
	}
	// Push the file over SlimMinFileBytes with pre-checkpoint bulk. Metrics
	// only persist once the session has user interaction (persistEligible),
	// so they follow the messages.
	for i := 0; i < 700; i++ {
		if err := s.AppendMessageToDisk(ses, slimMessage(fmt.Sprintf("p-%03d", i), "user", slimBigText(i))); err != nil {
			t.Fatal(err)
		}
	}
	const metricCount = SlimKeepMetrics + 7
	for i := 0; i < metricCount; i++ {
		if err := s.AppendMetric(ses, metrics.MetricEvent{Timestamp: time.Now(), TurnIndex: i, Type: "tool", ToolName: "Read"}); err != nil {
			t.Fatal(err)
		}
		// meta is rewritten on every title/usage update: only the last matters.
		ses.Title = fmt.Sprintf("t%d", i)
		if err := s.AppendMetaToDisk(ses); err != nil {
			t.Fatal(err)
		}
	}
	// Another checkpoint so the bulk above becomes pre-checkpoint.
	if err := s.AppendCheckpointToDisk(ses, summary.ID, summary.ID, 2); err != nil {
		t.Fatal(err)
	}
	before, err := s.Load(ses.ID)
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.SlimSession(ses.ID)
	if err != nil || res == nil {
		t.Fatalf("SlimSession = (%+v, %v)", res, err)
	}
	if res.MovedMetrics != 7 {
		t.Fatalf("MovedMetrics = %d, want 7", res.MovedMetrics)
	}
	if res.DroppedMeta < metricCount-1 {
		t.Fatalf("DroppedMeta = %d, want >= %d", res.DroppedMeta, metricCount-1)
	}
	after, err := s.Load(ses.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Metrics) != SlimKeepMetrics {
		t.Fatalf("windowed metrics after slim = %d, want %d", len(after.Metrics), SlimKeepMetrics)
	}
	if before.Metrics[len(before.Metrics)-1].TurnIndex != after.Metrics[len(after.Metrics)-1].TurnIndex {
		t.Fatal("latest metric lost")
	}
	if after.Title != fmt.Sprintf("t%d", metricCount-1) {
		t.Fatalf("title = %q, want the last meta record's title", after.Title)
	}
	full, err := s.LoadWithOptions(ses.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(full.Metrics) != metricCount {
		t.Fatalf("full-load metrics = %d, want %d (archived metrics read back)", len(full.Metrics), metricCount)
	}
}

func TestSlimMaybeSlimGrowthGateAndInflightLoop(t *testing.T) {
	s := sa146TestStore(t)
	// Phase 1 keeps the ticker quiet (hour-long interval) so the gate is
	// exercised deterministically; phase 2 swaps in a fast ticker.
	s.slimInterval, s.slimIdle = time.Hour, 30*time.Millisecond
	ses := &Session{ID: generateID(), CreatedAt: time.Now(), UpdatedAt: time.Now()}
	saveFullForTest(t, s, ses)
	summary := slimMessage("g-sum-1", "system", "[Previous conversation summary] one")
	for i := 0; i < 700; i++ {
		if err := s.AppendMessageToDisk(ses, slimMessage(fmt.Sprintf("g-%03d", i), "user", slimBigText(i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AppendMessageToDisk(ses, summary); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendCheckpointToDisk(ses, summary.ID, summary.ID, 1); err != nil {
		t.Fatal(err)
	}

	// First background attempt slims; an immediate second one is gated.
	res, err := s.maybeSlim(ses.ID)
	if err != nil || res == nil {
		t.Fatalf("first maybeSlim = (%+v, %v), want a rewrite", res, err)
	}
	s.mu.Lock()
	first := s.slimAttempts[ses.ID]
	s.mu.Unlock()
	if res2, err := s.maybeSlim(ses.ID); err != nil || res2 != nil {
		t.Fatalf("second maybeSlim = (%+v, %v), want gated no-op", res2, err)
	}
	s.mu.Lock()
	second := s.slimAttempts[ses.ID]
	s.mu.Unlock()
	if !second.at.Equal(first.at) {
		t.Fatal("gated attempt re-recorded (the gate did not skip the scan)")
	}

	// Phase 2: a session that keeps growing while online is slimmed by the
	// ticker without any resume. Grow past the re-attempt gate (8 MiB) with a
	// fresh checkpoint whose summary sits next to it, like real compaction.
	s.mu.Lock()
	s.slimInterval = 5 * time.Millisecond
	// The loop parks itself once writes stop for slimIdle; a late tick on a
	// loaded machine (30 ms idle) parked it before the slim ran. One second
	// keeps the park observable below while leaving the tick ample slack.
	s.slimIdle = time.Second
	s.slimTickerRunning = false // the hour-long loop stays parked; the next append arms a fast one
	s.mu.Unlock()
	summary2 := slimMessage("g-sum-2", "system", "[Previous conversation summary] two")
	for i := 0; i < 4200; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		if err := s.AppendMessageToDisk(ses, slimMessage(fmt.Sprintf("h-%04d", i), role, slimBigText(i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AppendMessageToDisk(ses, summary2); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendCheckpointToDisk(ses, summary2.ID, "h-4199", 2); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	sizeBefore := int64(0)
	if st, err := os.Stat(s.sessionPath(ses.ID)); err == nil {
		sizeBefore = st.Size()
	}
	running0 := s.slimTickerRunning
	s.mu.Unlock()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := os.Stat(s.sessionPath(ses.ID)); err == nil && st.Size() < sizeBefore/2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st, err := os.Stat(s.sessionPath(ses.ID)); err != nil || st.Size() >= sizeBefore/2 {
		t.Fatalf("in-flight slim did not shrink the live file: %d -> %v (err=%v)", sizeBefore, st, err)
	}
	_ = running0
	st, err := os.Stat(s.sessionPath(ses.ID))
	if err != nil || st.Size() >= sizeBefore/2 {
		t.Fatalf("in-flight slim did not shrink the live file: %d -> %v (err=%v)", sizeBefore, st, err)
	}
	// The ticker parks itself once writes stop (slimInflightIdle); the next
	// append re-arms it, which the phase above relied on.
	waitForCondition(t, 5*time.Second, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return !s.slimTickerRunning
	})
}

// The first build with slimming on a machine trims the backlog once: every
// file over the gate is slimmed, small files and team journals are left
// alone, and the marker makes a second pass a no-op.
func TestSlimMigrationTrimsBacklogOnce(t *testing.T) {
	s := sa146TestStore(t)
	writeBig := func(id string) {
		t.Helper()
		ses := &Session{ID: id, CreatedAt: time.Now(), UpdatedAt: time.Now()}
		saveFullForTest(t, s, ses)
		summary := slimMessage(id+"-sum", "system", "[Previous conversation summary] one")
		for i := 0; i < 700; i++ {
			if err := s.AppendMessageToDisk(ses, slimMessage(fmt.Sprintf("%s-%03d", id, i), "user", slimBigText(i))); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.AppendMessageToDisk(ses, summary); err != nil {
			t.Fatal(err)
		}
		if err := s.AppendCheckpointToDisk(ses, summary.ID, summary.ID, 1); err != nil {
			t.Fatal(err)
		}
	}
	writeBig("migrate-big")
	writeBig("team-tm-journal")
	small := &Session{ID: "migrate-small", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	saveFullForTest(t, s, small)
	if err := s.AppendMessageToDisk(small, slimMessage("small-1", "user", "hi")); err != nil {
		t.Fatal(err)
	}
	if !s.NeedsSlim("migrate-big") {
		t.Fatal("precondition: the big file qualifies")
	}
	journalBefore, err := os.Stat(s.sessionPath("team-tm-journal"))
	if err != nil || journalBefore.Size() < SlimMinFileBytes {
		t.Fatalf("precondition: team journal over the gate: %v", err)
	}

	s.runSlimMigration()

	if s.NeedsSlim("migrate-big") {
		t.Fatal("big session still over the gate after the migration")
	}
	if _, err := os.Stat(s.HistoryPath("migrate-big")); err != nil {
		t.Fatalf("history not written: %v", err)
	}
	journalAfter, err := os.Stat(s.sessionPath("team-tm-journal"))
	if err != nil || journalAfter.Size() != journalBefore.Size() {
		t.Fatalf("team journal must not be slimmed by the migration: %v", err)
	}
	if _, err := os.Stat(s.HistoryPath("migrate-small")); !os.IsNotExist(err) {
		t.Fatalf("small session got a history file: %v", err)
	}
	marker := filepath.Join(s.dir, slimMigrationFile)
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("marker not written: %v", err)
	}
	before, err := os.Stat(s.sessionPath("migrate-big"))
	if err != nil {
		t.Fatal(err)
	}
	s.runSlimMigration()
	after, err := os.Stat(s.sessionPath("migrate-big"))
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("second pass rewrote an already slimmed file")
	}

	// The armed path (what NewDefaultStore starts) is the same pass off the
	// goroutine: with the marker gone it runs again and re-marks the directory.
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	s.armSlimMigration()
	waitForCondition(t, 5*time.Second, func() bool {
		_, err := os.Stat(marker)
		return err == nil
	})
	if s.NeedsSlim("migrate-big") {
		t.Fatal("armed pass left a qualifying session behind")
	}
}

// NewDefaultStore arms the migration unless the caller opts out.
func TestNewDefaultStoreSlimMigrationOption(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store, err := NewDefaultStore(NoSlimMigration)
	if err != nil {
		t.Fatal(err)
	}
	if !store.noSlimMigration {
		t.Fatal("NoSlimMigration not applied")
	}
	plain, err := NewDefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	if plain.noSlimMigration {
		t.Fatal("plain NewDefaultStore must keep the migration armed")
	}
	// Let the armed pass finish before t.TempDir goes away (it writes the
	// marker and the index maintenance List scheduled).
	marker := filepath.Join(plain.dir, slimMigrationFile)
	waitForCondition(t, 5*time.Second, func() bool {
		_, err := os.Stat(marker)
		return err == nil
	})
	plain.WaitMaintenance(5 * time.Second)
}

// With many instances running, a session one of them owns is not slimmed by
// the migration: its lock is held, the pass stays unmarked, and the next
// start that finds it free slims it.
func TestSlimMigrationLeavesLockedSessionsForNextStart(t *testing.T) {
	s := sa146TestStore(t)
	writeBig := func(id string) {
		t.Helper()
		ses := &Session{ID: id, CreatedAt: time.Now(), UpdatedAt: time.Now()}
		saveFullForTest(t, s, ses)
		summary := slimMessage(id+"-sum", "system", "[Previous conversation summary] one")
		for i := 0; i < 700; i++ {
			if err := s.AppendMessageToDisk(ses, slimMessage(fmt.Sprintf("%s-%03d", id, i), "user", slimBigText(i))); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.AppendMessageToDisk(ses, summary); err != nil {
			t.Fatal(err)
		}
		if err := s.AppendCheckpointToDisk(ses, summary.ID, summary.ID, 1); err != nil {
			t.Fatal(err)
		}
	}
	writeBig("lock-free")
	writeBig("lock-held")
	lock, err := TryAcquireSessionLock(s.dir, "lock-held")
	if err != nil || lock == nil || !lock.Acquired() {
		t.Fatalf("precondition: hold the session lock: %v", err)
	}
	marker := filepath.Join(s.dir, slimMigrationFile)

	s.runSlimMigration()

	if s.NeedsSlim("lock-free") {
		t.Fatal("the unowned session must be slimmed")
	}
	if !s.NeedsSlim("lock-held") {
		t.Fatal("a session owned by a live instance must not be slimmed")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the pass must stay unmarked while a session was in use")
	}
	if _, err := os.Stat(s.HistoryPath("lock-held")); !os.IsNotExist(err) {
		t.Fatalf("locked session got a history file: %v", err)
	}

	// The next start finds it free.
	lock.Release()
	s.runSlimMigration()
	if s.NeedsSlim("lock-held") {
		t.Fatal("the freed session must be slimmed on the next pass")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("marker not written once nothing is in use: %v", err)
	}
}

// A record over the loader's 10 MB line cap (a huge tool result) used to end
// pass 1 while pass 2 kept counting, so the rewrite always failed with "file
// changed under the rewrite" and the session never slimmed. The record is kept
// verbatim, everything after it is classified, and a full load sees the same
// transcript before and after (the archived copy of the over-long record is
// read past, not stopped at).
func TestSlimSessionScansPastOverlongLine(t *testing.T) {
	s := sa146TestStore(t)
	ses := &Session{ID: generateID(), CreatedAt: time.Now(), UpdatedAt: time.Now()}
	saveFullForTest(t, s, ses)
	path := s.sessionPath(ses.ID)
	var buf bytes.Buffer
	write := func(id, role, text string) int {
		msg := slimMessage(id, role, text)
		rec := jsonlRecord{Type: "message", SessionID: ses.ID, Message: &msg, Timestamp: time.Now()}
		start := buf.Len()
		if err := json.NewEncoder(&buf).Encode(&rec); err != nil {
			t.Fatal(err)
		}
		return buf.Len() - start
	}
	for i := 0; i < 300; i++ {
		write(fmt.Sprintf("p-%03d", i), "user", slimBigText(i))
	}
	hugeLen := write("huge", "user", "H"+strings.Repeat("x", 10*1024*1024))
	for i := 0; i < 300; i++ {
		write(fmt.Sprintf("q-%03d", i), "assistant", slimBigText(i))
	}
	summary := slimMessage("sum", "system", "[Previous conversation summary] s")
	enc, err := json.Marshal(summary)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(&buf, "%s\n%s\n{\"type\":\"checkpoint\",\"session_id\":%q,\"checkpoint_summary_msg_id\":\"sum\",\"checkpoint_last_msg_id\":\"q-299\"}\n", enc, enc, ses.ID)
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	before := slimTakeSnapshot(t, s, ses.ID, true)
	res, err := s.SlimSession(ses.ID)
	if err != nil {
		t.Fatalf("SlimSession: %v", err)
	}
	if res == nil || res.MovedMessages == 0 {
		t.Fatalf("SlimSession: nothing moved: %+v", res)
	}
	if !strings.Contains(res.HistoryPath, "history") {
		t.Fatalf("history path: %q", res.HistoryPath)
	}
	// The over-long record stays in the live file byte for byte (unreadable
	// lines are kept, never moved), and the records on both sides of it moved
	// exactly once: the scan no longer stops at it.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte("\"id\":\"huge\"")) {
		t.Fatal("over-long record dropped from the live file")
	}
	// slimLineByID reports the line without its newline; hugeLen has it.
	if line := slimLineByID(t, path, "huge") + 1; line != hugeLen {
		t.Fatalf("over-long record changed length in the live file: %d, want %d", line, hugeLen)
	}
	hist, err := os.ReadFile(s.HistoryPath(ses.ID))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(hist, []byte("\"id\":\"huge\"")) {
		t.Fatal("over-long record moved to the history")
	}
	// The lead-in is the 16 dialogue messages before the checkpointed one:
	// q-284..q-299 stay, so q-282 is the last record that moved.
	for _, id := range []string{"p-000", "p-299", "q-000", "q-282"} {
		if n := bytes.Count(hist, []byte("\"id\":\""+id+"\"")); n != 1 {
			t.Fatalf("history holds %d copies of %s, want 1", n, id)
		}
	}
	for _, id := range []string{"q-283", "q-299"} {
		if bytes.Contains(hist, []byte("\"id\":\""+id+"\"")) {
			t.Fatalf("transcript lead-in message %s moved to the history", id)
		}
	}
	after := slimTakeSnapshot(t, s, ses.ID, true)
	slimCompare(t, "full transcript", before.msgs, after.msgs)
	// A second pass finds nothing to move and leaves the history alone.
	res2, err := s.SlimSession(ses.ID)
	if err != nil || res2 != nil {
		t.Fatalf("second SlimSession: res=%v err=%v", res2, err)
	}
	if got := slimFileBytes(t, s.HistoryPath(ses.ID)); got != int64(len(hist)) {
		t.Fatalf("history grew on a no-op pass: %d -> %d", len(hist), got)
	}
}

// A rewrite that sees the file change under it must leave the history file
// exactly as it was: the moved lines used to be appended during the streaming
// loop, so every failed attempt left a duplicate prefix behind.
func TestSlimRewriteMismatchLeavesHistoryUntouched(t *testing.T) {
	s := sa146TestStore(t)
	ses := &Session{ID: generateID(), CreatedAt: time.Now(), UpdatedAt: time.Now()}
	saveFullForTest(t, s, ses)
	path := s.sessionPath(ses.ID)
	var buf bytes.Buffer
	for _, id := range []string{"a", "b", "c"} {
		msg := slimMessage(id, "user", "text "+id)
		rec := jsonlRecord{Type: "message", SessionID: ses.ID, Message: &msg, Timestamp: time.Now()}
		if err := json.NewEncoder(&buf).Encode(&rec); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	hist := s.HistoryPath(ses.ID)
	if err := os.MkdirAll(filepath.Dir(hist), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hist, []byte("existing history\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// Pass 1 saw two lines, pass 2 reads three: the shape of a concurrent append.
	lines := []slimLine{{kind: slimKeep}, {kind: slimMove}}
	if _, err := s.rewriteSlimmed(f, path, hist, lines, ses.ID, 0); err == nil || !strings.Contains(err.Error(), "file changed") {
		t.Fatalf("rewriteSlimmed with a line mismatch: err = %v, want file changed", err)
	}
	got, err := os.ReadFile(hist)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "existing history\n" {
		t.Fatalf("history changed under a failed rewrite: %q", got)
	}
	entries, err := os.ReadDir(filepath.Dir(hist))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".slim-history-") {
			t.Fatalf("history temp file left behind: %s", e.Name())
		}
	}
}

// A history left with a torn tail (crash mid-append) must not fuse the next
// staged record onto its last line: the append terminates the tail first.
func TestAppendFileToTerminatesTornTail(t *testing.T) {
	cases := []struct {
		name, existing, want string
	}{
		{name: "torn tail", existing: "{\"type\":\"message\"}\n{\"type\":\"met", want: "{\"type\":\"message\"}\n{\"type\":\"met\n{\"type\":\"metric\"}\n"},
		{name: "proper tail", existing: "{\"type\":\"message\"}\n", want: "{\"type\":\"message\"}\n{\"type\":\"metric\"}\n"},
		{name: "no history yet", existing: "", want: "{\"type\":\"metric\"}\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			hist := filepath.Join(dir, "history.jsonl")
			if tc.existing != "" {
				if err := os.WriteFile(hist, []byte(tc.existing), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			src := filepath.Join(dir, "staged")
			if err := os.WriteFile(src, []byte("{\"type\":\"metric\"}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := appendFileTo(hist, src); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(hist)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("history after append = %q, want %q", got, tc.want)
			}
		})
	}
}

func slimLineByID(t *testing.T, path, id string) int {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 1<<20)
	for {
		line, err := br.ReadBytes('\n')
		if bytes.Contains(line, []byte("\"id\":\""+id+"\"")) {
			n := len(line)
			if n > 0 && line[n-1] == '\n' {
				n--
			}
			return n
		}
		if err != nil {
			break
		}
	}
	t.Fatalf("record %s not found in %s", id, path)
	return 0
}

func slimFileBytes(t *testing.T, path string) int64 {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}
