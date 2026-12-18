package webrtc

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/debug"
)

func clearICEEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{envSTUNServer, envTURNServer, "GGCODE_TURN_USERNAME", "GGCODE_TURN_CREDENTIAL"} {
		t.Setenv(k, "")
	}
}

func captureWebrtcLogs(t *testing.T) *[]string {
	t.Helper()
	lines := []string{}
	debug.SetLiveSink(func(category, msg string) {
		lines = append(lines, msg)
	})
	t.Cleanup(func() { debug.SetLiveSink(nil) })
	return &lines
}

func joined(lines *[]string) string { return strings.Join(*lines, "\n") }

func TestDefaultICEServers_DefaultsUnchanged(t *testing.T) {
	clearICEEnv(t)
	servers := DefaultICEServers()
	if len(servers) != 1 {
		t.Fatalf("without TURN credentials expected only the STUN server, got %+v", servers)
	}
	if got := servers[0].URLs; len(got) != 1 || got[0] != defaultSTUNURL {
		t.Fatalf("STUN default changed: %v", got)
	}
}

func TestDefaultICEServers_TURNSSupportedWithoutPlaintextWarning(t *testing.T) {
	clearICEEnv(t)
	t.Setenv("GGCODE_TURN_USERNAME", "u")
	t.Setenv("GGCODE_TURN_CREDENTIAL", "p")
	t.Setenv(envTURNServer, "turns:turn.example.com:5349?transport=tcp, turns:turn2.example.com:443")
	lines := captureWebrtcLogs(t)

	servers := DefaultICEServers()
	if len(servers) != 2 {
		t.Fatalf("expected STUN + TURN servers, got %+v", servers)
	}
	turn := servers[1]
	if len(turn.URLs) != 2 || turn.URLs[0] != "turns:turn.example.com:5349?transport=tcp" || turn.URLs[1] != "turns:turn2.example.com:443" {
		t.Fatalf("turns: URLs not forwarded to ICE config: %v", turn.URLs)
	}
	if turn.Username != "u" || turn.Credential != "p" {
		t.Fatalf("TURN credentials not forwarded: %+v", turn)
	}
	if msg := joined(lines); strings.Contains(msg, "plaintext") {
		t.Fatalf("turns: URL must not trigger the plaintext warning: %q", msg)
	}
	if cfg := PeerConfig(); len(cfg.ICEServers) != 2 {
		t.Fatalf("PeerConfig must carry the configured ICE servers: %+v", cfg.ICEServers)
	}
}

func TestDefaultICEServers_PlaintextTURNWarns(t *testing.T) {
	clearICEEnv(t)
	t.Setenv("GGCODE_TURN_USERNAME", "u")
	t.Setenv("GGCODE_TURN_CREDENTIAL", "p")
	t.Setenv(envTURNServer, "turn:turn.example.com:3478?transport=udp,turns:turn.example.com:5349")
	lines := captureWebrtcLogs(t)

	servers := DefaultICEServers()
	if len(servers) != 2 {
		t.Fatalf("expected STUN + TURN servers, got %+v", servers)
	}
	msg := joined(lines)
	if !strings.Contains(msg, "plaintext") || !strings.Contains(msg, "turn:turn.example.com:3478") || !strings.Contains(msg, envTURNServer) {
		t.Fatalf("expected a plaintext-turn warning naming the URL and %s, got %q", envTURNServer, msg)
	}
	if strings.Contains(msg, "turns:turn.example.com:5349") {
		t.Fatalf("warning must not blame the turns: entry: %q", msg)
	}
}

func TestDefaultICEServers_DefaultTURNIsPlaintextAndWarns(t *testing.T) {
	clearICEEnv(t)
	t.Setenv("GGCODE_TURN_USERNAME", "u")
	t.Setenv("GGCODE_TURN_CREDENTIAL", "p")
	lines := captureWebrtcLogs(t)

	servers := DefaultICEServers()
	if len(servers) != 2 {
		t.Fatalf("expected STUN + TURN servers, got %+v", servers)
	}
	want := strings.Split(defaultTURNURL, ",")
	if len(want) != 2 {
		t.Fatalf("test fixture: defaultTURNURL must list exactly two URLs, got %d", len(want))
	}
	if got := servers[1].URLs; len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("default TURN URLs changed: %v", got)
	}
	if msg := joined(lines); !strings.Contains(msg, "plaintext") {
		t.Fatalf("the legacy default turn: relay must still raise the plaintext warning: %q", msg)
	}
}

func TestDefaultICEServers_STUNOverride(t *testing.T) {
	clearICEEnv(t)
	t.Setenv(envSTUNServer, "stun:stun.l.google.com:19302, stun:stun1.l.google.com:19302,,")
	servers := DefaultICEServers()
	if len(servers) != 1 {
		t.Fatalf("unexpected servers: %+v", servers)
	}
	if got := servers[0].URLs; len(got) != 2 || got[0] != "stun:stun.l.google.com:19302" || got[1] != "stun:stun1.l.google.com:19302" {
		t.Fatalf("GGCODE_STUN_SERVER override not applied: %v", got)
	}
}

func TestDefaultICEServers_BlankOverrideFallsBackToDefault(t *testing.T) {
	clearICEEnv(t)
	t.Setenv(envSTUNServer, " , ")
	servers := DefaultICEServers()
	if got := servers[0].URLs; len(got) != 1 || got[0] != defaultSTUNURL {
		t.Fatalf("blank override must fall back to the default, got %v", got)
	}
}

func TestPlaintextTurnURLs(t *testing.T) {
	urls := []string{"turn:a:1", "TURNS:b:2", "turns:c:3", "stun:d:4", "TURN:e:5"}
	if got := plaintextTurnURLs(urls); strings.Join(got, ",") != "turn:a:1,TURN:e:5" {
		t.Fatalf("plaintextTurnURLs = %v", got)
	}
}
