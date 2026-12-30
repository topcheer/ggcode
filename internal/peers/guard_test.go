package peers

import "testing"

// TestGuardHostPostsNeverCount: the Room host is the relay; its hand-offs
// and presentations must not spend the conversation budget (owner report
// 2026-12-30: one human message, two round trips, then "/continue").
func TestGuardHostPostsNeverCount(t *testing.T) {
	f, _, _ := newTestFleet(t, 3)
	if _, err := f.Spawn(AgentSpec{Name: "dev", Role: "developer", Workspace: "/host/ws", Home: true}, &fakeRunner{}, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.Add(&Agent{Name: "alice", Role: "developer", Workspace: "/host/ws", Status: StatusIdle, Ring: NewRing(10)}, &fakeRunner{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.EnsureHost(); err != nil {
		t.Fatal(err)
	}
	// A delegation round trip as the host runs it - relay, alice's reply,
	// the presentation - twice. Only alice's two posts count.
	for i := 0; i < 2; i++ {
		if _, err := f.Say(NameRoom, "@alice do the tests; continue when done"); err != nil {
			t.Fatalf("host relay %d refused: %v", i, err)
		}
		if _, err := f.Say("alice", "@room done"); err != nil {
			t.Fatalf("alice's reply %d refused: %v", i, err)
		}
		if _, err := f.Say(NameRoom, "[Presentation] alice posted: done"); err != nil {
			t.Fatalf("host presentation %d refused: %v", i, err)
		}
	}
	if n := f.Guard().Streak(); n != 2 || f.Guard().Tripped() {
		t.Fatalf("streak = %d (tripped %v), want 2 for alice's posts only", n, f.Guard().Tripped())
	}
	if _, err := f.Say("alice", "@room and again"); err != nil {
		t.Fatalf("the third worker post at the limit is allowed: %v", err)
	}
	if !f.Guard().Tripped() {
		t.Fatal("the third worker post reaches the limit")
	}
	// While tripped the host's post is refused as well: nothing may wake anyone.
	if _, err := f.Say(NameRoom, "@alice go on"); err == nil {
		t.Fatal("a tripped guard refuses the host's post too")
	}
}

// TestGuardWorkRestartsTheStreak: a real tool call restarts the streak (a
// loop that works once and then talks forever is still stopped); the talk
// tools are not work (a loop of room_say posts must still trip); nothing but
// the human un-trips a tripped guard.
func TestGuardWorkRestartsTheStreak(t *testing.T) {
	g := NewGuard(3)
	for i := 0; i < 2; i++ {
		if !g.AgentPost() {
			t.Fatal("post refused before the limit")
		}
	}
	g.Activity("room_say")
	if n := g.Streak(); n != 2 {
		t.Fatalf("room_say is talk, not work: streak = %d, want 2", n)
	}
	g.Activity("edit_file")
	if n := g.Streak(); n != 0 {
		t.Fatalf("a real tool call restarts the streak: %d", n)
	}
	// Work once, then chatter: the guard still trips on the chatter.
	for i := 0; i < 3; i++ {
		if !g.AgentPost() {
			t.Fatalf("post %d refused after work", i)
		}
	}
	if !g.Tripped() || g.AgentPost() {
		t.Fatal("a run of posts with no work in between must trip the guard")
	}
	g.Activity("edit_file")
	if !g.Tripped() || g.AgentPost() {
		t.Fatal("work must not un-trip the guard - only the human does")
	}
	g.HumanPost()
	if g.Tripped() || g.Streak() != 0 || !g.AgentPost() {
		t.Fatal("a human post lifts the guard")
	}
}
