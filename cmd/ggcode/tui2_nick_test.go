package main

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/lanchat"
)

func TestOpenTUILanChatNick(t *testing.T) {
	store := lanchat.NewStore(t.TempDir())
	hub := lanchat.NewHub("node-a", "tui", "http://127.0.0.1:1", "", store,
		lanchat.WorkspaceMeta{Workspace: "/tmp/demo"})
	defer hub.Close()

	got, err := openTUILanChatNick(hub, "")
	if err != nil {
		t.Fatalf("current identity: %v", err)
	}
	if !strings.Contains(got, "Current:") {
		t.Fatalf("current identity = %q, want Current: prefix", got)
	}

	got, err = openTUILanChatNick(hub, "alice@dev@team")
	if err != nil {
		t.Fatalf("set identity: %v", err)
	}
	for _, want := range []string{"Set: alice_dev", "role: dev", "team: team"} {
		if !strings.Contains(got, want) {
			t.Fatalf("set identity = %q, want %q", got, want)
		}
	}

	got, err = openTUILanChatNick(hub, "bob@qa")
	if err != nil {
		t.Fatalf("set identity without team: %v", err)
	}
	if want := "team: " + hub.WorkspaceDefaultTeam(); !strings.Contains(got, want) {
		t.Fatalf("default team identity = %q, want %q", got, want)
	}

	got, err = openTUILanChatNick(hub, "")
	if err != nil {
		t.Fatalf("current identity after set: %v", err)
	}
	if !strings.Contains(got, "bob_qa") {
		t.Fatalf("current identity after set = %q, want bob_qa", got)
	}

	if _, err := openTUILanChatNick(hub, "@dev"); err == nil {
		t.Fatal("expected empty nickname to fail")
	}
}
