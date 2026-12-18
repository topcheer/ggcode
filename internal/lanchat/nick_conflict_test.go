package lanchat

import "testing"

func newNickConflictTestHub(t *testing.T, nodeID string) *Hub {
	t.Helper()
	return NewHub(nodeID, "tui", "", "", NewStore(t.TempDir()), WorkspaceMeta{})
}

func TestResolveNickConflictDoesNotCompoundSuffix(t *testing.T) {
	tests := []struct {
		name  string
		nick  string
		taken map[string]bool
		want  string
	}{
		{
			name:  "base is free",
			nick:  "MagicDrake_developer",
			taken: map[string]bool{"MagicDrake_developer": true},
			want:  "MagicDrake_developer2",
		},
		{
			name:  "continue after existing suffix",
			nick:  "MagicDrake_developer2",
			taken: map[string]bool{"MagicDrake_developer": true, "MagicDrake_developer2": true},
			want:  "MagicDrake_developer3",
		},
		{
			name:  "do not grow another digit",
			nick:  "MagicDrake_developer22",
			taken: map[string]bool{"MagicDrake_developer": true, "MagicDrake_developer2": true, "MagicDrake_developer22": true},
			want:  "MagicDrake_developer23",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ResolveNickConflict(tt.nick, tt.taken); got != tt.want {
				t.Fatalf("ResolveNickConflict(%q) = %q, want %q", tt.nick, got, tt.want)
			}
		})
	}
}

func TestNickConflictTieBreakStopsRenameStorm(t *testing.T) {
	a := newNickConflictTestHub(t, "node-a")
	b := newNickConflictTestHub(t, "node-b")
	c := newNickConflictTestHub(t, "node-c")

	for _, h := range []*Hub{a, b, c} {
		if err := h.SetNickRoleTeam("MagicDrake", "developer", "dev-team"); err != nil {
			t.Fatalf("SetNickRoleTeam: %v", err)
		}
	}

	// Every seat discovers every other seat. Only the smallest NodeID keeps
	// the requested nick; the others take the next free suffix once.
	for round := 0; round < 5; round++ {
		a.HandlePresence(b.SelfParticipant())
		a.HandlePresence(c.SelfParticipant())
		b.HandlePresence(a.SelfParticipant())
		b.HandlePresence(c.SelfParticipant())
		c.HandlePresence(a.SelfParticipant())
		c.HandlePresence(b.SelfParticipant())
		a.resolveNickConflict()
		b.resolveNickConflict()
		c.resolveNickConflict()
	}

	want := map[*Hub]string{
		a: "MagicDrake_developer",
		b: "MagicDrake_developer2",
		c: "MagicDrake_developer3",
	}
	for h, wantNick := range want {
		if got := h.HumanNick(); got != wantNick {
			t.Fatalf("node %s nick = %q, want %q", h.NodeID(), got, wantNick)
		}
	}
}
