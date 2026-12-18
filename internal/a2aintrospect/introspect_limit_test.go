package a2aintrospect

import (
	"math"
	"strconv"
	"testing"

	"github.com/topcheer/ggcode/internal/a2a"
)

// A snapshot request comes off the wire: limit_conversation=MaxInt used to
// overflow start+limit inside ConversationFromTurns and panic the handler
// with a negative slice bound.
func TestConversationFromTurnsLimitOverflowClamped(t *testing.T) {
	all := make([]a2a.RuntimeConversationTurn, MaxSnapshotLimit+500)
	for i := range all {
		all[i] = a2a.RuntimeConversationTurn{Role: "user", Text: strconv.Itoa(i)}
	}
	page := ConversationFromTurns(all)

	turns, next, trunc := page("", math.MaxInt)
	if len(turns) != MaxSnapshotLimit || !trunc || next != strconv.Itoa(MaxSnapshotLimit) {
		t.Fatalf("MaxInt limit: n=%d trunc=%v next=%q, want %d turns and a next cursor", len(turns), trunc, next, MaxSnapshotLimit)
	}
	turns, next, trunc = page(next, math.MaxInt)
	if len(turns) != 500 || trunc || next != "" {
		t.Fatalf("second page: n=%d trunc=%v next=%q, want the 500-turn tail", len(turns), trunc, next)
	}

	// Fewer turns than the cap: MaxInt still returns everything, no panic.
	short := ConversationFromTurns(all[:7])
	if turns, _, trunc := short("", math.MaxInt); len(turns) != 7 || trunc {
		t.Fatalf("short list: n=%d trunc=%v, want all 7", len(turns), trunc)
	}
	// Non-positive limit is a default page, not an empty page with a next
	// cursor (which would never advance) or a negative bound (panic).
	if turns, next, _ := short("", 0); len(turns) != 7 || next != "" {
		t.Fatalf("zero limit: n=%d next=%q", len(turns), next)
	}
	if turns, next, _ := short("", -5); len(turns) != 7 || next != "" {
		t.Fatalf("negative limit: n=%d next=%q", len(turns), next)
	}
}

func TestConversationFromTurnsCursorBounds(t *testing.T) {
	all := make([]a2a.RuntimeConversationTurn, 10)
	page := ConversationFromTurns(all)

	for _, cursor := range []string{"11", strconv.Itoa(math.MaxInt), "-1", "abc", "1.5", "99999999999999999999"} {
		turns, next, trunc := page(cursor, 3)
		if len(turns) != 0 || next != "" || trunc {
			t.Errorf("cursor %q outside [0,len]: n=%d next=%q trunc=%v, want an empty untruncated page", cursor, len(turns), next, trunc)
		}
	}
	// cursor == len is the end of the list: valid, nothing after it.
	if turns, next, trunc := page("10", 3); len(turns) != 0 || next != "" || trunc {
		t.Fatalf("cursor at end: n=%d next=%q trunc=%v", len(turns), next, trunc)
	}
	if turns, _, _ := page("8", 3); len(turns) != 2 {
		t.Fatalf("cursor 8 of 10: n=%d, want 2", len(turns))
	}
}

// The wire-level limit must be clamped before it reaches any Conversation /
// Activity implementation, not only the slice adapter.
func TestRuntimeSnapshotClampsCallerLimits(t *testing.T) {
	var convLimit, actLimit int
	src := &Sources{
		Conversation: func(cursor string, limit int) ([]a2a.RuntimeConversationTurn, string, bool) {
			convLimit = limit
			return nil, "", false
		},
		Activity: func(cursor string, limit int) ([]a2a.RuntimeActivityEvent, []a2a.RuntimeFileTouch, string, bool) {
			actLimit = limit
			return nil, nil, "", false
		},
	}
	if _, err := src.RuntimeSnapshotV3(a2a.SnapshotRequest{Depth: a2a.DepthFull, LimitConv: math.MaxInt, LimitAct: math.MaxInt}); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if convLimit != MaxSnapshotLimit || actLimit != MaxSnapshotLimit {
		t.Fatalf("limits passed through as conv=%d act=%d, want both clamped to %d", convLimit, actLimit, MaxSnapshotLimit)
	}
	convLimit, actLimit = 0, 0
	if _, err := src.RuntimeSnapshotV3(a2a.SnapshotRequest{Depth: a2a.DepthFull, LimitConv: -1, LimitAct: -1}); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if convLimit != 20 || actLimit != 50 {
		t.Fatalf("negative limits became conv=%d act=%d, want the 20/50 defaults", convLimit, actLimit)
	}
}
