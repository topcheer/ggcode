package context

import (
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

// The drift counters are the always-on signal (the heavy JSONL sink stays gated
// behind ~/.ggcode/prefixdrifting). They must move on real head mutations and
// must NOT move on a byte-identical rewrite, otherwise the metric is noise.
func TestPrefixDriftCountersTrackHeadMutations(t *testing.T) {
	ResetPrefixDriftForTest()
	re0, in0, ba0 := PrefixDriftCounters()

	m := NewManager(128000)
	// Bare head: system-role Add onto an empty list.
	m.Add(provider.Message{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "HEAD-A"}}})

	// Byte-identical rewrite: no prefix change, must not be counted.
	m.UpdateFirstSystemMessage(provider.Message{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "HEAD-A"}}})
	if re, _, _ := PrefixDriftCounters(); re != re0 {
		t.Fatalf("byte-identical rewrite counted as drift: %d -> %d", re0, re)
	}

	// Real rewrite.
	m.UpdateFirstSystemMessage(provider.Message{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "HEAD-B"}}})

	re, in, ba := PrefixDriftCounters()
	if re != re0+1 {
		t.Fatalf("head rewrites = %d, want %d", re, re0+1)
	}
	if ba != ba0+1 {
		t.Fatalf("bare inserts = %d, want %d", ba, ba0+1)
	}
	if in != in0 {
		t.Fatalf("head inserts = %d, want unchanged %d", in, in0)
	}
}
