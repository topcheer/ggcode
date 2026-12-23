package context

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/util"
)

// ctxStats records one JSONL line per completed agent turn:
// the stable-prefix fingerprint plus the provider-reported cache usage.
// It is the prompt-cache analogue of the memstats sampler (#5812).
type ctxStatsRecord struct {
	TS         string `json:"ts"`
	HeadSHA256 string `json:"head_sha256"`
	HeadBytes  int    `json:"head_bytes"`
	// MergedHeadSHA256 hashes what the PROVIDER sees: every system message's
	// text, folded in order, which is how provider.MergeSystemMessages builds
	// messages[0]. HeadSHA256 alone is blind to system messages added
	// mid-conversation (the #5993 defect kept head_sha256 perfectly stable
	// while the cache hit rate sat at 17%).
	MergedHeadSHA256 string `json:"merged_head_sha256"`
	// SystemMsgCount is the number of system-role messages in the list. The
	// invariant is exactly 1; anything more gets hoisted into the head.
	SystemMsgCount int `json:"system_msgs"`
	// PayloadSHA256 / PayloadBytes fingerprint the ENTIRE message list as the
	// provider will receive it: system turns folded to the front, then the rest
	// in order.
	PayloadSHA256 string `json:"payload_sha256"`
	PayloadBytes  int    `json:"payload_bytes"`
	// PrefixPreserved answers the only question that matters for cache hits: is
	// the previous call's payload still a byte-prefix of this one? Pure appends
	// keep it true; any insert / rewrite / reorder mid-history drops it to false.
	// false + low hit = our mutation (find it). true + low hit = the provider
	// evicted a cache entry for bytes we did not touch.
	PrefixPreserved bool    `json:"prefix_preserved"`
	NonTailMutSeq   int64   `json:"non_tail_mut_seq"`
	InputTokens     int     `json:"input_tokens"`
	CacheRead       int     `json:"cache_read_tokens"`
	CacheWrite      int     `json:"cache_write_tokens"`
	HitRatio        float64 `json:"hit_ratio"`
	DriftEvent      bool    `json:"drift_event"`
	DriftReason     string  `json:"drift_reason,omitempty"`
}

type ctxStatsSampler struct {
	mu       sync.Mutex
	path     string
	lastHead string
	// lastPayload / lastPayloadLen remember the previous record's whole-payload
	// fingerprint and size, so the next record can ask "are those bytes still my
	// prefix?" - the append-only invariant, measured directly.
	lastPayload    string
	lastPayloadLen int
	// pending holds usage numbers reported by the provider between turns;
	// RecordTurn flushes one line combining them with the head snapshot.
	pendingRead  int
	pendingWrite int
	pendingInput int
	// lastSysCount remembers how many system-role messages the previous record
	// saw. Two are legitimate and stable (base prompt + root project memory,
	// both written at startup); a COUNT INCREASE means a new system message
	// appeared mid-session, which moves the merged head.
	lastSysCount int
	enabled      bool
}

func newCtxStatsSampler() *ctxStatsSampler {
	s := &ctxStatsSampler{enabled: true}
	home := util.HomeDir()
	if home == "" {
		s.enabled = false
		return s
	}
	marker := filepath.Join(home, ".ggcode", "ctx-sample")
	if _, err := os.Stat(marker); err != nil {
		// Marker-gated like memstats: opt-in sampling keeps default I/O at zero.
		s.enabled = false
		return s
	}
	s.path = filepath.Join(home, ".ggcode", fmt.Sprintf("ctxstats-%d.jsonl", os.Getpid()))
	return s
}

// RecordProviderUsage buffers the provider-reported cache usage for the
// turn currently in flight. Called by the conversation loop right after a
// model response arrives (resp.Usage).
func (m *Manager) RecordProviderUsage(cacheRead, cacheWrite, inputTokens int) {
	m.ctxStats.mu.Lock()
	defer m.ctxStats.mu.Unlock()
	if !m.ctxStats.enabled {
		return
	}
	m.ctxStats.pendingRead += cacheRead
	m.ctxStats.pendingWrite += cacheWrite
	m.ctxStats.pendingInput += inputTokens
}

// RecordTurn flushes one ctxstats line: head fingerprint + buffered usage
// + drift classification against the previous line.
func (m *Manager) RecordTurn(reason string) {
	m.ctxStats.mu.Lock()
	enabled := m.ctxStats.enabled
	path := m.ctxStats.path
	lastHead := m.ctxStats.lastHead
	lastSysCount := m.ctxStats.lastSysCount
	lastPayload := m.ctxStats.lastPayload
	lastPayloadLen := m.ctxStats.lastPayloadLen
	r, w, in := m.ctxStats.pendingRead, m.ctxStats.pendingWrite, m.ctxStats.pendingInput
	m.ctxStats.pendingRead, m.ctxStats.pendingWrite, m.ctxStats.pendingInput = 0, 0, 0
	m.ctxStats.mu.Unlock()
	if !enabled {
		return
	}

	m.mu.Lock()
	headText := ""
	mergedText := ""
	sysCount := 0
	for _, msg := range m.messages {
		if msg.Role != "system" {
			continue
		}
		sysCount++
		t := systemMessageText(msg)
		if headText == "" {
			headText = t
		}
		if mergedText != "" {
			mergedText += "\n"
		}
		mergedText += t
	}
	seq := m.nonTailMutSeq
	payload := m.canonicalPayloadLocked()
	m.mu.Unlock()

	sum := sha256.Sum256([]byte(headText))
	headSHA := hex.EncodeToString(sum[:8])
	// #5993: the provider never sees messages[0] as-is - it sees
	// provider.MergeSystemMessages(messages)[0], every system turn folded in
	// order. Hashing only the first one made this sampler blind to a system
	// message appended mid-conversation, which is precisely the defect that
	// held a session at 17% cache hit with a perfectly stable head_sha256.
	mergedSum := sha256.Sum256([]byte(mergedText))
	mergedSHA := hex.EncodeToString(mergedSum[:8])

	payloadSum := sha256.Sum256(payload)
	payloadSHA := hex.EncodeToString(payloadSum[:8])
	// Is the previous payload still a prefix of this one? Appends keep it true;
	// a mid-history mutation drops it. Comparing a hash of exactly the first
	// lastPayloadLen bytes against the previous record's whole-payload hash is
	// the cheapest exact test - no need to keep the old bytes around.
	prefixPreserved := false
	if lastPayloadLen <= 0 {
		prefixPreserved = true // nothing to preserve yet
	} else if len(payload) >= lastPayloadLen {
		prevPrefix := sha256.Sum256(payload[:lastPayloadLen])
		prefixPreserved = hex.EncodeToString(prevPrefix[:8]) == lastPayload
	}

	rec := ctxStatsRecord{
		TS:               time.Now().UTC().Format(time.RFC3339),
		HeadSHA256:       headSHA,
		HeadBytes:        len(headText),
		MergedHeadSHA256: mergedSHA,
		SystemMsgCount:   sysCount,
		PayloadSHA256:    payloadSHA,
		PayloadBytes:     len(payload),
		PrefixPreserved:  prefixPreserved,
		NonTailMutSeq:    seq,
		InputTokens:      in,
		CacheRead:        r,
		CacheWrite:       w,
		DriftReason:      reason,
	}
	if r+w > 0 {
		rec.HitRatio = float64(r) / float64(r+w)
	}
	if lastHead != "" && mergedSHA != lastHead {
		rec.DriftEvent = true
		if reason == "" {
			rec.DriftReason = "unknown"
		}
	}
	// A system message that appeared mid-session is itself a drift signal. A
	// stable count is not: the base prompt plus root project memory is a
	// legitimate 2, both written once at startup.
	if lastSysCount > 0 && sysCount > lastSysCount {
		rec.DriftEvent = true
		// Specific beats generic: the merged-head branch above already called
		// this "unknown", but we know exactly what moved.
		if rec.DriftReason == "" || rec.DriftReason == "unknown" {
			rec.DriftReason = "extra-system-message"
		}
	}
	if !prefixPreserved && lastPayloadLen > 0 {
		rec.DriftEvent = true
		// Only claim the label when the head is innocent: a head rewrite already
		// has a cause of its own, and "prefix-broken" is for the harder case
		// where nothing visible moved yet the bytes did.
		if mergedSHA == lastHead && (rec.DriftReason == "" || rec.DriftReason == "unknown") {
			rec.DriftReason = "prefix-broken"
		}
	}
	m.ctxStats.mu.Lock()
	m.ctxStats.lastHead = mergedSHA
	m.ctxStats.lastSysCount = sysCount
	m.ctxStats.lastPayload = payloadSHA
	m.ctxStats.lastPayloadLen = len(payload)
	m.ctxStats.mu.Unlock()

	if rec.DriftEvent && rec.DriftReason == "unknown" {
		debug.Log("ctxstats", "WARN: unexplained prefix drift (head=%s merged=%s bytes=%d seq=%d hit_ratio=%.2f)", headSHA, mergedSHA, rec.HeadBytes, seq, rec.HitRatio)
	}
	if !prefixPreserved && lastPayloadLen > 0 {
		debug.Log("ctxstats", "WARN: prefix broken - previous %d payload bytes are no longer a prefix of the current %d (hit_ratio=%.2f seq=%d)", lastPayloadLen, len(payload), rec.HitRatio, seq)
	}
	if lastSysCount > 0 && sysCount > lastSysCount {
		debug.Log("ctxstats", "WARN: system message count grew %d -> %d - MergeSystemMessages folds new system turns into messages[0] and invalidates the prefix cache", lastSysCount, sysCount)
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(line, '\n'))
}

// canonicalPayloadLocked materializes the message list the way the provider
// will receive it: system turns folded to the front (provider.MergeSystemMessages),
// then everything else in order. Only the fields that end up in the prompt are
// included, so pure bookkeeping changes do not masquerade as a rewrite.
//
// Caller must hold m.mu. The buffer is per-call and unreferenced afterwards.
func (m *Manager) canonicalPayloadLocked() []byte {
	var sb strings.Builder
	sep := byte(0)
	writeField := func(parts ...string) {
		for _, p := range parts {
			sb.WriteString(p)
			sb.WriteByte(sep)
		}
	}

	// The head is what the provider sees as messages[0]: every system turn's
	// non-empty text block, in order.
	for _, msg := range m.messages {
		if msg.Role != "system" {
			continue
		}
		for _, b := range msg.Content {
			if b.Type != "text" || strings.TrimSpace(b.Text) == "" {
				continue
			}
			writeField(b.Text)
		}
	}
	for _, msg := range m.messages {
		if msg.Role == "system" {
			continue
		}
		writeField(msg.Role)
		for _, b := range msg.Content {
			writeField(b.Type, b.Text, b.Output, b.ToolID, b.ToolName)
		}
	}
	return []byte(sb.String())
}
