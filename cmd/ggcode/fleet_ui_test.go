package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tui2"
)

func newTestFleet(t *testing.T, hostWs string) *peers.Fleet {
	t.Helper()
	f, err := peers.NewFleet(peers.FleetConfig{HostWorkspace: hostWs, RoomDir: filepath.Join(hostWs, "room"), TalkGuard: 6})
	if err != nil {
		t.Fatalf("NewFleet: %v", err)
	}
	return f
}

func TestRoomRowOfCarriesTheCard(t *testing.T) {
	card := &peers.RoomCard{Kind: peers.CardQuestion, Title: "Which branch?",
		Asks: []peers.CardAsk{{Q: "Branch?", Options: []string{"main", "dev"}, Default: "main"}}}
	// A seat's card post through the fleet (room_say's path) lands in the
	// Room log with its card, and the row the host hands the Room view
	// carries everything the inbox needs: the row id (the reply target), the
	// card and the @human highlight.
	f := newTestFleet(t, t.TempDir())
	m, err := f.SayCard("alpha", "@human which branch?", card, 0)
	if err != nil {
		t.Fatal(err)
	}
	row := roomRowOf(m)
	if row.ID == 0 || row.ID != m.ID || row.From != "alpha" || row.Text != m.Text || row.InReplyTo != 0 || !row.Mentioned || row.Kind != peers.KindPost {
		t.Fatalf("row = %+v, want the message's id / sender / text / highlight", row)
	}
	if row.Card == nil || !row.Card.Equal(card) {
		t.Fatalf("row.Card = %+v, want the card", row.Card)
	}
	// The human's threaded answer keeps its target and carries no card; a
	// plain message maps to a row without one.
	ans, err := f.Room().PostReply(peers.Human, "@alpha main", m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r := roomRowOf(ans); r.InReplyTo != m.ID || r.Card != nil || r.Mentioned {
		t.Fatalf("answer row = %+v", r)
	}
	if plain := roomRowOf(peers.Message{ID: 9, From: "beta", Kind: peers.KindPost, Text: "fyi"}); plain.Card != nil || plain.ID != 9 || plain.Mentioned {
		t.Fatalf("plain row = %+v", plain)
	}
	// The author closes the card (room_say with close_card): nothing is posted,
	// the host hears the change, and the row of the same message carries the
	// flag the Room view's inbox drops the card on. Another agent is refused.
	changes := 0
	f.OnChange = func() { changes++ }
	if err := f.ResolveCard("beta", m.ID); err == nil {
		t.Fatal("only the card's author may close it")
	}
	before := len(f.Room().Messages())
	if err := f.ResolveCard("alpha", m.ID); err != nil {
		t.Fatal(err)
	}
	msgs := f.Room().Messages()
	if len(msgs) != before || changes != 1 {
		t.Fatalf("closing a card posts nothing and changes once: %d messages (want %d), %d changes", len(msgs), before, changes)
	}
	var closed *tui2.RoomRow
	for i, msg := range msgs {
		if msg.ID == m.ID {
			row := roomRowOf(msgs[i])
			closed = &row
		}
	}
	if closed == nil || closed.Card == nil || !closed.CardResolved {
		t.Fatalf("the closed card's row must carry the flag: %+v", closed)
	}
}

func TestSplitArgsHonoursQuotes(t *testing.T) {
	got := splitArgs(`reviewer --charter "review PRs and tests" --model glm-5.3`)
	want := []string{"reviewer", "--charter", "review PRs and tests", "--model", "glm-5.3"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("splitArgs = %v, want %v", got, want)
	}
}

func TestMentionsHuman(t *testing.T) {
	if !mentionsHuman("@human 请看一下") || !mentionsHuman("done. @you: check") {
		t.Fatal("human mentions must be detected")
	}
	if mentionsHuman("@reviewer please review") || mentionsHuman("plain text") {
		t.Fatal("agent mentions are not human mentions")
	}
	if got := peers.ParseMentions("@reviewer, @room: hi"); len(got) != 2 || got[0] != "reviewer" || got[1] != "room" {
		t.Fatalf("mentions = %v", got)
	}
	if mentionsHuman("@Human look") != true {
		t.Fatal("human mention detection is case-insensitive")
	}
}

func TestRoomToolAllowlist(t *testing.T) {
	for _, ok := range []string{"room_say", "room_history", "room_subscribe", "session_search", "fleet_summary", "agent_spawn", "agent_close", "peer_ask", "peer_context", "plan_create", "task_assign", "lanchat"} {
		if !roomToolAllowed(ok) {
			t.Errorf("%s must be allowed for the room agent", ok)
		}
	}
	for _, no := range []string{"edit_file", "run_command", "bash", "write_file", "read_file", "team_create", "send_message", "spawn_agent", "room", "task"} {
		if roomToolAllowed(no) {
			t.Errorf("%s must NOT be allowed for the room agent", no)
		}
	}
}

func TestCreatePeerWorktree(t *testing.T) {
	host := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", host}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "-q")
	run("config", "user.email", "t@t")
	run("config", "user.name", "t")
	if err := os.WriteFile(filepath.Join(host, "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "a.txt")
	run("commit", "-q", "-m", "init")
	dir, err := createPeerWorktree(host, "reviewer")
	if err != nil {
		t.Fatalf("createPeerWorktree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "a.txt")); err != nil {
		t.Fatalf("worktree must carry the repository: %v", err)
	}
	if filepath.Base(dir) != "reviewer" || !strings.Contains(dir, ".ggcode/worktrees") {
		t.Fatalf("unexpected worktree path %s", dir)
	}
	// Second call reuses the worktree.
	again, err := createPeerWorktree(host, "reviewer")
	if err != nil || again != dir {
		t.Fatalf("second call: %v %s", err, again)
	}
	if _, err := createPeerWorktree(host, "../evil"); err == nil {
		t.Fatal("an invalid name must be refused")
	}
	// Not a git repository.
	if _, err := createPeerWorktree(t.TempDir(), "x"); err == nil {
		t.Fatal("a non-git host must fail so the caller can share the workspace")
	}
}

func TestResolveSpecSessionDecidesWorkspace(t *testing.T) {
	host := t.TempDir()
	fleet := newTestFleet(t, host)
	store, err := session.NewJSONLStore(filepath.Join(t.TempDir(), "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	ses := &session.Session{ID: "ses-1", Title: "old work", Workspace: other,
		Messages: []provider.Message{{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("earlier work")}}}}
	if err := store.Save(ses); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendMessageToDisk(ses, ses.Messages[0]); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendMetaToDisk(ses); err != nil {
		t.Fatal(err)
	}
	h := &peerHost{fleet: fleet, store: store}

	// Unknown session: refused with the hint.
	if _, err := h.resolveSpec(peers.AgentSpec{Name: "a", SessionID: "nope"}); err == nil || !strings.Contains(err.Error(), "session_search") {
		t.Fatalf("unknown session must fail with the session_search hint, got %v", err)
	}
	// Session without workspace: the session's workspace is adopted.
	got, err := h.resolveSpec(peers.AgentSpec{Name: "a", SessionID: "ses-1"})
	if err != nil || got.Workspace != other {
		t.Fatalf("adopt session workspace: %v %q", err, got.Workspace)
	}
	// Explicit mismatching workspace: refused.
	if _, err := h.resolveSpec(peers.AgentSpec{Name: "a", SessionID: "ses-1", Workspace: host}); err == nil {
		t.Fatal("a session of another workspace must be refused")
	}
	// Relative workspace resolves against the host.
	got, err = h.resolveSpec(peers.AgentSpec{Name: "a", Workspace: "../peer-ws"})
	if err != nil || got.Workspace != filepath.Clean(filepath.Join(host, "../peer-ws")) {
		t.Fatalf("relative workspace: %v %q", err, got.Workspace)
	}
	// The Room agent always lives in the host workspace.
	got, err = h.resolveSpec(peers.AgentSpec{Name: peers.NameRoom, Role: peers.RoleRoom, Workspace: other})
	if err != nil || got.Workspace != host {
		t.Fatalf("room agent workspace: %v %q", err, got.Workspace)
	}
	// No workspace and no session on a non-git host: shares the host workspace and says so.
	got, err = h.resolveSpec(peers.AgentSpec{Name: "b"})
	if err != nil || got.Workspace != host || !strings.Contains(got.Charter, "shares the host workspace") {
		t.Fatalf("non-git default: %v %+v", err, got)
	}
}
