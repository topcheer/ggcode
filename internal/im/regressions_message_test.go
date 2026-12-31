// message regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package im

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- from zz_issue3326_test.go ----

// TestIssue3326_RecordByMessage covers RecordPassiveReplyByMessage both on the
// happy path and under the #3326 race: the QQ echo record runs while the
// binding watcher deletes and re-installs the same binding. The race detector
// is the primary assertion of that row; every send must still succeed and the
// counter must stay within the rounds fired.
func TestIssue3326_RecordByMessage(t *testing.T) {
	t.Run("MatchesBinding", func(t *testing.T) {
		m := NewManager()
		m.currentBindings["a"] = &ChannelBinding{
			Workspace: "ws1", Adapter: "qq", ChannelID: "c1",
			LastInboundMessageID: "msg-7", PassiveReplyCount: 4,
		}
		if err := m.RecordPassiveReplyByMessage("msg-7", time.Now()); err != nil {
			t.Fatalf("record failed: %v", err)
		}
		if got := m.currentBindings["a"].PassiveReplyCount; got != 5 {
			t.Fatalf("count=%d, want 5", got)
		}
		if err := m.RecordPassiveReplyByMessage("no-such-msg", time.Now()); err != ErrNoChannelBound {
			t.Fatalf("missing message must return ErrNoChannelBound, got %v", err)
		}
	})

	t.Run("EchoRecordRacesWatcherDelete", func(t *testing.T) {
		m := NewManager()
		m.currentBindings["a"] = &ChannelBinding{
			Workspace: "ws1", Adapter: "qq", ChannelID: "c1",
			LastInboundMessageID: "msg-7", PassiveReplyCount: 0,
		}
		adapter, _ := newQQSendTestAdapter(t)
		adapter.manager = m

		var wg sync.WaitGroup
		const rounds = 50
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				if err := adapter.sendReplyText(context.Background(), "group-1", "msg-7", "echo"); err != nil {
					t.Errorf("round %d: sendReplyText: %v", i, err)
					return
				}
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				m.mu.Lock()
				delete(m.currentBindings, "a")
				m.currentBindings["a"] = &ChannelBinding{
					Workspace: "ws1", Adapter: "qq", ChannelID: "c1",
					LastInboundMessageID: "msg-7",
				}
				m.mu.Unlock()
			}
		}()
		wg.Wait()

		m.mu.Lock()
		got := m.currentBindings["a"].PassiveReplyCount
		m.mu.Unlock()
		if got < 0 || got > rounds {
			t.Fatalf("PassiveReplyCount=%d after %d rounds, want a value in [0,%d]", got, rounds, rounds)
		}
	})
}

// ---- from zz_issue757_feishu_split_test.go ----

func TestSplitFeishuMessage_CJKChunksAreByteBounded(t *testing.T) {

	text := strings.Repeat("汉", 30000)
	chunks := splitFeishuMessage(text, 28000)
	if len(chunks) < 3 {
		t.Fatalf("90000-byte CJK text must split into >=3 chunks under a 28000-byte cap, got %d", len(chunks))
	}
	for i, c := range chunks {
		if n := len(c); n > 28000 {
			t.Fatalf("chunk %d is %d bytes, exceeds 28000-byte card cap", i, n)
		}
	}
}

func TestSplitFeishuMessage_ASCIIUnchanged(t *testing.T) {
	text := strings.Repeat("a", 28000)
	chunks := splitFeishuMessage(text, 28000)
	if len(chunks) != 1 {
		t.Fatalf("28000-byte ASCII must stay one chunk, got %d", len(chunks))
	}
}

func TestByteLimitPlatforms_FeishuRegistered(t *testing.T) {
	if !ByteLimitPlatforms[PlatformFeishu] {
		t.Fatal("PlatformFeishu must be in ByteLimitPlatforms (#757)")
	}

	text := strings.Repeat("字", 20000)
	chunks := SplitMessageForPlatform(text, PlatformFeishu)
	if len(chunks) < 2 {
		t.Fatalf("generic path must also byte-split Feishu CJK, got %d chunks", len(chunks))
	}
	for i, c := range chunks {
		if n := len(c); n > 28000 {
			t.Fatalf("chunk %d is %d bytes, exceeds cap", i, n)
		}
	}
}
