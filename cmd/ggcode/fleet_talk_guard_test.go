package main

import "testing"

// The conversation guard is off unless the human asks for it (owner decision
// 2027-01-01: it stopped cooperating agents after six posts).
func TestTalkGuardLimitOffByDefault(t *testing.T) {
	t.Setenv("GGCODE_TALK_GUARD", "")
	if got := talkGuardLimit(); got != 0 {
		t.Fatalf("unset: %d, want 0 (off)", got)
	}
	t.Setenv("GGCODE_TALK_GUARD", " 6 ")
	if got := talkGuardLimit(); got != 6 {
		t.Fatalf("6: %d", got)
	}
	t.Setenv("GGCODE_TALK_GUARD", "-3")
	if got := talkGuardLimit(); got != 0 {
		t.Fatalf("-3: %d, want 0 (off)", got)
	}
	t.Setenv("GGCODE_TALK_GUARD", "soon")
	if got := talkGuardLimit(); got != 0 {
		t.Fatalf("non-number: %d, want 0 (off)", got)
	}
}
