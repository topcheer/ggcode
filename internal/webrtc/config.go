package webrtc

import (
	"os"
	"strings"

	"github.com/pion/webrtc/v4"

	"github.com/topcheer/ggcode/internal/debug"
)

// Defaults are unchanged so existing users who only set
// GGCODE_TURN_USERNAME/GGCODE_TURN_CREDENTIAL keep reaching the same relay.
// Both lists can be overridden through the environment:
//
//	GGCODE_STUN_SERVER=stun:stun.l.google.com:19302,stun:stun1.l.google.com:19302
//	GGCODE_TURN_SERVER=turns:turn.example.com:5349?transport=tcp   (turn: or turns:, comma-separated)
const (
	envSTUNServer  = "GGCODE_STUN_SERVER"
	envTURNServer  = "GGCODE_TURN_SERVER"
	defaultSTUNURL = "stun:turn.allpayone.net:8443"
	defaultTURNURL = "turn:turn.allpayone.net:8443?transport=udp,turn:turn.allpayone.net:8443?transport=tcp"
)

// iceServerURLsFromEnv reads a comma-separated server list from the environment
// variable key, falling back to def when it is unset or has no usable entries.
func iceServerURLsFromEnv(key, def string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		raw = def
	}
	var urls []string
	for _, u := range strings.Split(raw, ",") {
		if u = strings.TrimSpace(u); u != "" {
			urls = append(urls, u)
		}
	}
	if len(urls) == 0 {
		urls = []string{def}
	}
	return urls
}

// plaintextTurnURLs returns the entries that use the unencrypted turn: scheme;
// turns: (TURN over TLS) entries are fine.
func plaintextTurnURLs(urls []string) []string {
	var out []string
	for _, u := range urls {
		if strings.HasPrefix(strings.ToLower(u), "turn:") {
			out = append(out, u)
		}
	}
	return out
}

func DefaultICEServers() []webrtc.ICEServer {
	turnUser := strings.TrimSpace(os.Getenv("GGCODE_TURN_USERNAME"))
	turnPass := strings.TrimSpace(os.Getenv("GGCODE_TURN_CREDENTIAL"))
	servers := []webrtc.ICEServer{
		{
			URLs: iceServerURLsFromEnv(envSTUNServer, defaultSTUNURL),
		},
	}
	if turnUser != "" && turnPass != "" {
		turnURLs := iceServerURLsFromEnv(envTURNServer, defaultTURNURL)
		if plaintext := plaintextTurnURLs(turnURLs); len(plaintext) > 0 {
			debug.Log("webrtc", "WARNING: TURN relay %s uses plaintext turn: - the TURN credential is sent unencrypted; set %s to a turns: URL", strings.Join(plaintext, ","), envTURNServer)
		}
		servers = append(servers, webrtc.ICEServer{
			URLs:       turnURLs,
			Username:   turnUser,
			Credential: turnPass,
		})
	}
	return servers
}

func PeerConfig() webrtc.Configuration {
	return webrtc.Configuration{
		ICEServers: DefaultICEServers(),
	}
}

func DataChannelConfig() *webrtc.DataChannelInit {
	return &webrtc.DataChannelInit{
		Ordered:    boolPtr(true),
		Negotiated: nil,
	}
}

func boolPtr(b bool) *bool {
	return &b
}
