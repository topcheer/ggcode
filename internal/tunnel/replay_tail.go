package tunnel

import (
	"encoding/json"
	"math"
	"unicode/utf8"

	"github.com/topcheer/ggcode/internal/debug"
)

// Join replay bounds. A client that joins a room whose relay buffer is empty
// used to receive the whole canonical projection - every tool output since
// the share started - over a phone link. The join now replays the newest
// events within these bounds (D4, S4#43). Live events and trusted reconnects
// are untouched; override per broker with SetJoinReplayBounds.
const (
	DefaultJoinReplayMaxEvents = 200
	DefaultJoinReplayMaxBytes  = 256 * 1024
)

// replayToolTextMaxRunes bounds the tool_call args / detail and the
// tool_result summary kept in a join replay; result bodies are dropped.
const replayToolTextMaxRunes = 200

// SetJoinReplayBounds sets the bounds a client receives when it joins an
// empty relay room (see replayTail). Non-positive values restore the
// defaults. Safe to call at any time.
func (b *Broker) SetJoinReplayBounds(maxEvents, maxBytes int) {
	b.snapshotMu.Lock()
	b.joinReplayMaxEvents = maxEvents
	b.joinReplayMaxBytes = maxBytes
	b.snapshotMu.Unlock()
}

func (b *Broker) joinReplayBounds() (maxEvents, maxBytes int) {
	b.snapshotMu.RLock()
	maxEvents, maxBytes = b.joinReplayMaxEvents, b.joinReplayMaxBytes
	b.snapshotMu.RUnlock()
	if maxEvents <= 0 {
		maxEvents = DefaultJoinReplayMaxEvents
	}
	if maxBytes <= 0 {
		maxBytes = DefaultJoinReplayMaxBytes
	}
	return maxEvents, maxBytes
}

// boundJoinReplay applies the broker's join bounds to the suffix a client
// join is about to replay.
func (b *Broker) boundJoinReplay(events []GatewayMessage) []GatewayMessage {
	maxEvents, maxBytes := b.joinReplayBounds()
	tail := replayTail(events, maxEvents, maxBytes)
	if len(tail) != len(events) {
		debug.Log("tunnel", "broker: join replay bounded to %d of %d events (max %d events / %d bytes)", len(tail), len(events), maxEvents, maxBytes)
	}
	return tail
}

// replayTail keeps the newest maxEvents of events whose marshalled size sums
// to at most maxBytes, in their original order, with tool blobs stripped
// (stripReplayBlob). The newest event is always kept even when it alone
// exceeds maxBytes; a non-positive bound disables that dimension. events are
// never mutated: the replay provider's slice and the events it hands out are
// the projection-hash inputs and stay as they are.
func replayTail(events []GatewayMessage, maxEvents, maxBytes int) []GatewayMessage {
	n := len(events)
	if n == 0 {
		return nil
	}
	if maxEvents <= 0 || maxEvents > n {
		maxEvents = n
	}
	if maxBytes <= 0 {
		maxBytes = math.MaxInt
	}
	kept := make([]GatewayMessage, 0, maxEvents)
	total := 0
	for i := n - 1; i >= 0 && len(kept) < maxEvents; i-- {
		msg := stripReplayBlob(events[i])
		size := gatewayMessageSize(msg)
		if len(kept) > 0 && total+size > maxBytes {
			break
		}
		kept = append(kept, msg)
		total += size
		if size > maxBytes {
			// The newest event alone exceeds the budget: deliver just it
			// rather than an empty join.
			break
		}
	}
	out := make([]GatewayMessage, len(kept))
	for i, msg := range kept {
		out[len(kept)-1-i] = msg
	}
	return out
}

// stripReplayBlob returns a copy of msg without its tool payload: tool result
// bodies (result / payload / payload_mode) are dropped while tool_id,
// tool_name, is_error and the short summary stay so the client can still
// close its tool card; tool call args and detail are truncated to
// replayToolTextMaxRunes. Every other event comes back unchanged.
func stripReplayBlob(msg GatewayMessage) GatewayMessage {
	switch msg.Type {
	case EventToolCall, EventSubagentToolCall:
		return withReplayData(msg, func(fields map[string]json.RawMessage) {
			truncateRawField(fields, "args", replayToolTextMaxRunes)
			truncateRawField(fields, "detail", replayToolTextMaxRunes)
		})
	case EventToolResult, EventSubagentToolResult:
		return withReplayData(msg, func(fields map[string]json.RawMessage) {
			delete(fields, "result")
			delete(fields, "payload")
			delete(fields, "payload_mode")
			truncateRawField(fields, "summary", replayToolTextMaxRunes)
		})
	}
	return msg
}

// withReplayData decodes msg.Data as a JSON object, lets edit rewrite it and
// returns msg with the re-encoded data. A message whose data is not a JSON
// object, or that cannot be re-encoded, is returned unchanged.
func withReplayData(msg GatewayMessage, edit func(map[string]json.RawMessage)) GatewayMessage {
	fields := map[string]json.RawMessage{}
	if len(msg.Data) == 0 || json.Unmarshal(msg.Data, &fields) != nil {
		return msg
	}
	edit(fields)
	data, err := json.Marshal(fields)
	if err != nil {
		return msg
	}
	msg.Data = data
	return msg
}

// truncateRawField cuts the string field key to max runes (appending an
// ellipsis) when it is longer. Non-string and absent fields are left alone.
func truncateRawField(fields map[string]json.RawMessage, key string, max int) {
	raw, ok := fields[key]
	if !ok {
		return
	}
	var text string
	if json.Unmarshal(raw, &text) != nil || utf8.RuneCountInString(text) <= max {
		return
	}
	quoted, err := json.Marshal(string([]rune(text)[:max]) + "...")
	if err != nil {
		return
	}
	fields[key] = quoted
}

// gatewayMessageSize is the wire size of msg as the sender marshals it.
func gatewayMessageSize(msg GatewayMessage) int {
	data, err := json.Marshal(msg)
	if err != nil {
		return len(msg.SessionID) + len(msg.EventID) + len(msg.StreamID) + len(msg.MessageID) + len(msg.Type) + len(msg.Data)
	}
	return len(data)
}
