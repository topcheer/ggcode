package peers

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

func TestRingTrimsAndPagesByCursor(t *testing.T) {
	r := NewRing(3)
	for i := 0; i < 5; i++ {
		r.Add(provider.StreamEvent{Type: provider.StreamEventText, Text: string(rune('a' + i))})
	}
	if got := r.Len(); got != 3 {
		t.Fatalf("Len = %d, want 3", got)
	}
	all, next := r.Since(0)
	if len(all) != 3 || all[0].Ev.Text != "c" || all[2].Ev.Text != "e" {
		t.Fatalf("Since(0) = %+v, want c,d,e", all)
	}
	if next != 5 {
		t.Fatalf("next cursor = %d, want 5", next)
	}
	tail, _ := r.Since(4)
	if len(tail) != 1 || tail[0].Ev.Text != "e" {
		t.Fatalf("Since(4) = %+v, want e", tail)
	}
}

func TestRingDefaultSizeAndConcurrentAdds(t *testing.T) {
	r := NewRing(0)
	if r.max != DefaultRingSize {
		t.Fatalf("max = %d, want %d", r.max, DefaultRingSize)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				r.Add(provider.StreamEvent{Type: provider.StreamEventText})
			}
		}(i)
	}
	wg.Wait()
	if got := r.Len(); got != DefaultRingSize {
		t.Fatalf("Len = %d, want %d", got, DefaultRingSize)
	}
	entries, _ := r.Since(0)
	for i := 1; i < len(entries); i++ {
		if entries[i].Seq <= entries[i-1].Seq {
			t.Fatalf("seq not increasing at %d: %d <= %d", i, entries[i].Seq, entries[i-1].Seq)
		}
	}
}

func TestParseMentions(t *testing.T) {
	got := ParseMentions("@reviewer 帮我看 @dev_1 的 @reviewer 和 @all，还有 mail@example.com")
	want := []string{"reviewer", "dev_1", "all"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("ParseMentions = %v, want %v", got, want)
	}
}

func TestRoomPostPersistAndReplay(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "room.jsonl")
	r, err := OpenRoomAt(path)
	if err != nil {
		t.Fatal(err)
	}
	m1, _ := r.Post("dev", "@reviewer 帮我看锁顺序", KindPost)
	m2, _ := r.Post(Human, "裸消息", KindPost)
	if m1.ID != 1 || m2.ID != 2 {
		t.Fatalf("ids = %d,%d, want 1,2", m1.ID, m2.ID)
	}
	if len(m1.Mentions) != 1 || m1.Mentions[0] != "reviewer" {
		t.Fatalf("mentions = %v", m1.Mentions)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	// A corrupt line must not stop the replay.
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	f.WriteString("{not json\n")
	f.Close()

	r2, err := OpenRoomAt(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close()
	msgs := r2.Messages()
	if len(msgs) != 2 || msgs[1].Text != "裸消息" {
		t.Fatalf("replayed = %+v", msgs)
	}
	m3, _ := r2.Post("reviewer", "收到", KindPost)
	if m3.ID != 3 {
		t.Fatalf("next id after replay = %d, want 3", m3.ID)
	}
	if r2.Last() != 3 {
		t.Fatalf("Last = %d, want 3", r2.Last())
	}
}

func TestRoomUnreadCapsMentionsFirst(t *testing.T) {
	r, _ := OpenRoomAt("")
	for i := 0; i < 10; i++ {
		r.Post("dev", "filler", KindPost)
	}
	r.Post("dev", "@reviewer important", KindPost)
	r.Post("dev", "tail", KindPost)
	r.MarkRead("reviewer")
	for i := 0; i < 10; i++ {
		r.Post("dev", "later", KindPost)
	}
	r.Post("dev", "@reviewer late mention", KindPost)
	r.Post("dev", "after", KindPost)
	msgs, cursor := r.Unread("reviewer", 3, 10000)
	if len(msgs) != 3 {
		t.Fatalf("unread len = %d, want 3 (2 mentions + newest): %+v", len(msgs), msgs)
	}
	if msgs[0].Text != "@reviewer late mention" || msgs[2].Text != "after" {
		t.Fatalf("unread = %+v, want mention first, newest kept", msgs)
	}
	if cursor != r.Last() {
		t.Fatalf("cursor = %d, want %d", cursor, r.Last())
	}
	// Byte cap drops the non-mentioned tail but keeps the mentions.
	msgs, _ = r.Unread("reviewer", 3, 5)
	if len(msgs) != 1 || msgs[0].Text != "@reviewer late mention" {
		t.Fatalf("byte-capped unread = %+v, want only the mention", msgs)
	}
}

func TestRoomAddressingAndSubscriptions(t *testing.T) {
	m := Message{Text: "@all standup"}
	if !Addressed(m, "reviewer") {
		t.Fatal("@all should address everyone")
	}
	m = Message{Text: "@reviewer look"}
	if !Addressed(m, "reviewer") || Addressed(m, "dev") {
		t.Fatalf("Addressed = wrong for %v", m.Mentions)
	}
	r, _ := OpenRoomAt("")
	if r.Subscription("dev") != SubMentions {
		t.Fatal("default subscription must be mentions")
	}
	r.SetSubscription("dev", SubAll)
	if r.Subscription("dev") != SubAll {
		t.Fatal("SetSubscription had no effect")
	}
}

func TestFormatDigestPutsAddressedFirst(t *testing.T) {
	msgs := []Message{
		{From: "dev", Text: "filler"},
		{From: Human, Text: "@reviewer please check"},
		{From: "dev", Kind: KindJoin, Text: "dev joined"},
	}
	got := FormatDigest("reviewer", msgs)
	if !strings.HasPrefix(got, "> human: @reviewer please check\n") {
		t.Fatalf("digest should start with the addressed message: %q", got)
	}
	if !strings.Contains(got, "[room] dev joined") {
		t.Fatalf("digest should render join rows: %q", got)
	}
}

func TestRoomDirIsStablePerWorkspace(t *testing.T) {
	home := t.TempDir()
	ws := filepath.Join(t.TempDir(), "ws")
	dir, err := RoomDirIn(home, ws)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := RoomDirIn(home, ws+string(os.PathSeparator))
	if dir != again {
		t.Fatalf("RoomDir not stable: %s vs %s", dir, again)
	}
	other, _ := RoomDirIn(home, filepath.Join(t.TempDir(), "other"))
	if other == dir {
		t.Fatal("two workspaces must map to two rooms")
	}
	if !strings.Contains(dir, filepath.Join(home, ".ggcode", "rooms")) {
		t.Fatalf("RoomDir outside <home>/.ggcode/rooms: %s", dir)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("RoomDir not created: %v", err)
	}
}

func TestGuardOnlyTripsOnIdlePingPong(t *testing.T) {
	g := NewGuard(3)
	for i := 0; i < 3; i++ {
		if !g.AgentPost() {
			t.Fatalf("post %d refused too early", i)
		}
	}
	if !g.Tripped() {
		t.Fatal("idle ping-pong must trip the guard at the limit")
	}
	if g.AgentPost() {
		t.Fatal("posts must be refused while tripped")
	}
	g.Activity("edit_file") // late activity never un-trips
	if !g.Tripped() {
		t.Fatal("activity must not un-trip a tripped guard")
	}
	g.HumanPost()
	if g.Tripped() || g.Streak() != 0 {
		t.Fatal("human post must reset the guard")
	}
	// Productive conversations never trip.
	for i := 0; i < 10; i++ {
		if !g.AgentPost() {
			t.Fatalf("productive post %d refused", i)
		}
		g.Activity("edit_file")
	}
	if g.Tripped() {
		t.Fatal("working conversations must not trip the guard")
	}
	// Disabled guard never trips.
	off := NewGuard(0)
	for i := 0; i < 50; i++ {
		if !off.AgentPost() {
			t.Fatal("disabled guard refused a post")
		}
	}
}
