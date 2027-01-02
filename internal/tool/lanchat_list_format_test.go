package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/lanchat"
)

var rosterSeenRe = regexp.MustCompile(`seen=\S+ ago`)

// normalizeRosterAges replaces the live "seen=<age>" values so a golden
// comparison does not depend on the clock.
func normalizeRosterAges(s string) string {
	return rosterSeenRe.ReplaceAllString(s, "seen=<age>")
}

// seedRosterPeers builds the roster the format tests pin: self on team
// platform, an idle peer carrying every optional field, a busy peer whose
// human nick is not derivable from its agent nick and that carries a
// degraded status plus a project name differing from its workspace basename,
// a bare peer with a human nick only, and an offline peer.
func seedRosterPeers(t *testing.T, hub *lanchat.Hub) {
	t.Helper()
	hub.SetNickRoleTeam("alice", "frontend", "platform")
	hub.HandlePresence(lanchat.Participant{
		NodeID: "node-bob", HumanNick: "bob_backend", AgentNick: "bob_backend_agent",
		Endpoint: "http://localhost:2", Role: "backend", Team: "platform", Mode: "cli",
		Workspace: "/tmp/bob-ws", ProjectName: "bob-ws", Languages: []string{"go", "proto"},
		Model: "glm-5.4",
	})
	hub.HandlePresence(lanchat.Participant{
		NodeID: "node-dave", HumanNick: "dave", AgentNick: "dave_qa_agent",
		Role: "qa", Team: "quality", Mode: "ide",
		Workspace: "/tmp/dave-ws/nested", ProjectName: "remote-name",
		AgentBusy: true, AgentStatus: "waiting on approval", Model: "glm-5.3",
	})
	hub.HandlePresence(lanchat.Participant{
		NodeID: "node-carol", HumanNick: "carol_ops", AgentNick: "carol_ops_agent", Team: "platform",
	})
	hub.SetPeerOfflineForTest("node-carol", time.Now().Add(-3*time.Hour))
	hub.HandlePresence(lanchat.Participant{NodeID: "node-eve", HumanNick: "eve"})
}

func TestLanChatListRosterFormat(t *testing.T) {
	tool, hub := newTestLanChatTool(t)
	seedRosterPeers(t, hub)

	// Go through Execute: the real entry point the agent calls.
	result, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"list","description":"who is online"}`))
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if result.IsError {
		t.Fatalf("list returned error: %s", result.Content)
	}

	self := hub.Participants()[0]
	selfName := self.AgentNick
	if selfName == "" {
		selfName = self.HumanNick
	}
	want := strings.Join([]string{
		"Participants (5): 4 online, 1 offline. Prefer agent_nick for DMs; a node_id is invalid after that peer restarts.",
		"  " + selfName + " (you)  team=platform  role=frontend  mode=tui  online  seen=<age>  agent=idle",
		"      node=node-self  ep=http://localhost:1",
		"  bob_backend_agent  team=platform  role=backend  mode=cli  online  seen=<age>  agent=idle  model=glm-5.4",
		"      node=node-bob  ws=/tmp/bob-ws  langs=go,proto  ep=http://localhost:2",
		"  dave_qa_agent  human=dave  team=quality  role=qa  mode=ide  online  seen=<age>  agent=busy (waiting on approval)  model=glm-5.3",
		"      node=node-dave  ws=/tmp/dave-ws/nested  project=remote-name",
		"  eve  online  seen=<age>  agent=idle",
		"      node=node-eve",
		"  carol_ops_agent  team=platform  offline  seen=<age>",
		"      node=node-carol",
		"",
	}, "\n")
	if got := normalizeRosterAges(result.Content); got != want {
		t.Fatalf("roster format drifted\n--- got ---\n%s--- want ---\n%s", got, want)
	}
}

func TestLanChatListCarriesNoRawJSON(t *testing.T) {
	tool, hub := newTestLanChatTool(t)
	seedRosterPeers(t, hub)

	out := tool.doList("").Content
	for _, marker := range []string{`"node_id"`, `"self"`, "{", "}", "\n["} {
		if strings.Contains(out, marker) {
			t.Fatalf("roster still carries the raw JSON marker %q:\n%s", marker, out)
		}
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 1+2*5 {
		t.Fatalf("expected a header plus two lines per participant (%d lines), got %d:\n%s", 1+2*5, len(lines), out)
	}
	for i, l := range lines[1:] {
		indent := "  "
		if i%2 == 1 {
			indent = "      "
		}
		if !strings.HasPrefix(l, indent) || strings.HasPrefix(l, indent+" ") {
			t.Fatalf("line %d is not a roster line with indent %q: %q", i+2, indent, l)
		}
	}
}

func TestLanChatListTeamFilter(t *testing.T) {
	tool, hub := newTestLanChatTool(t)
	seedRosterPeers(t, hub)

	out := tool.doList("platform").Content
	header, _, _ := strings.Cut(out, "\n")
	const wantHeader = `Participants in team "platform" (3): 2 online, 1 offline. Prefer agent_nick for DMs; a node_id is invalid after that peer restarts.`
	if header != wantHeader {
		t.Fatalf("team-filtered header:\n got: %s\nwant: %s", header, wantHeader)
	}
	if !strings.Contains(out, "node=node-bob") || !strings.Contains(out, "node=node-carol") || !strings.Contains(out, "(you)") {
		t.Fatalf("platform members missing from the filtered roster:\n%s", out)
	}
	for _, foreign := range []string{"node-dave", "node-eve"} {
		if strings.Contains(out, foreign) {
			t.Fatalf("non-platform peer %s leaked into the filtered roster:\n%s", foreign, out)
		}
	}
	if got := tool.doList("nope").Content; got != "No participants in team 'nope'.\n" {
		t.Fatalf("unknown team: %q", got)
	}
}

// Hub.Participants returns the peers in map order, so an unsorted roster read
// differently on every call and re-entered the prompt as "changed".
func TestLanChatListOrderIsStable(t *testing.T) {
	tool, hub := newTestLanChatTool(t)
	seedRosterPeers(t, hub)

	first := normalizeRosterAges(tool.doList("").Content)
	for i := 0; i < 25; i++ {
		if got := normalizeRosterAges(tool.doList("").Content); got != first {
			t.Fatalf("roster order changed between calls\n--- first ---\n%s--- got ---\n%s", first, got)
		}
	}
}

func TestLanChatListWellBelowLegacyJSON(t *testing.T) {
	// A roster shaped like the LAN that motivated the change: 23 peers with
	// real-length node ids, endpoints, workspaces and languages. The endpoints
	// are fixture strings only - nothing here is dialed.
	peers := make([]lanchat.Participant, 0, 23)
	for i := 0; i < 23; i++ {
		peers = append(peers, lanchat.Participant{
			NodeID:      fmt.Sprintf("ggcode-Mac-Studio-33367.local-%d-1796835789250659%03d", 10000+i, i),
			HumanNick:   fmt.Sprintf("human%d_dev", i),
			AgentNick:   fmt.Sprintf("human%d_dev_agent", i),
			Mode:        "cli",
			Role:        "dev",
			Team:        "ggid",
			Online:      true,
			LastSeen:    time.Now().Unix(),
			Endpoint:    fmt.Sprintf("http://192.168.31.105:%d", 52000+i),
			Workspace:   "/Volumes/new/ggai/ggcode",
			ProjectName: "ggcode",
			Languages:   []string{"python", "dart", "c", "cpp"},
			AgentBusy:   true,
			Model:       "glm-5.4",
		})
	}

	var text bytes.Buffer
	for _, p := range peers {
		text.WriteString(formatRosterLine(p, "none"))
		text.WriteByte('\n')
		text.WriteString(formatRosterDetail(p))
		text.WriteByte('\n')
	}

	// The peerInfo shape doList marshalled before v1.3.305.
	type legacyPeer struct {
		NodeID      string   `json:"node_id"`
		HumanNick   string   `json:"human_nick"`
		AgentNick   string   `json:"agent_nick"`
		Role        string   `json:"role"`
		Team        string   `json:"team"`
		Mode        string   `json:"mode"`
		Online      bool     `json:"online"`
		LastSeen    string   `json:"last_seen"`
		Endpoint    string   `json:"endpoint,omitempty"`
		Workspace   string   `json:"workspace,omitempty"`
		ProjectName string   `json:"project_name,omitempty"`
		Languages   []string `json:"languages,omitempty"`
		AgentBusy   bool     `json:"agent_busy"`
		AgentStatus string   `json:"agent_status,omitempty"`
		Model       string   `json:"model,omitempty"`
		Self        bool     `json:"self"`
	}
	legacy := make([]legacyPeer, 0, len(peers))
	for _, p := range peers {
		legacy = append(legacy, legacyPeer{
			NodeID: p.NodeID, HumanNick: p.HumanNick, AgentNick: p.AgentNick, Role: p.Role,
			Team: p.Team, Mode: p.Mode, Online: p.Online, LastSeen: "14s ago", Endpoint: p.Endpoint,
			Workspace: p.Workspace, ProjectName: p.ProjectName, Languages: p.Languages,
			AgentBusy: p.AgentBusy, Model: p.Model,
		})
	}
	raw, err := json.MarshalIndent(legacy, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("roster of 23: compact text %d bytes, legacy JSON %d bytes", text.Len(), len(raw))
	if text.Len()*10 > len(raw)*6 {
		t.Fatalf("compact roster must stay well below the legacy JSON (at most 60%%): %d bytes vs %d bytes", text.Len(), len(raw))
	}
}

func TestDescribeLanchatListPassesCompactRosterThrough(t *testing.T) {
	tool, hub := newTestLanChatTool(t)
	seedRosterPeers(t, hub)

	out := tool.doList("").Content
	pres, ok := DescribeToolResult("lanchat", `{"action":"list"}`, out, false)
	if !ok {
		t.Fatal("compact roster must be presented")
	}
	header, rest, _ := strings.Cut(out, "\n")
	if pres.Summary != header {
		t.Fatalf("summary must be the roster header\n got: %s\nwant: %s", pres.Summary, header)
	}
	if pres.Payload != strings.TrimSpace(rest) {
		t.Fatalf("payload must be the participant lines verbatim\n got: %s\nwant: %s", pres.Payload, rest)
	}
	if pres.PayloadMode != "text" {
		t.Fatalf("payload mode: %q", pres.PayloadMode)
	}
}

// A peer on an older binary still answers with the JSON roster (relayed
// through the tunnel / desktop stream), so that shape keeps its rendering.
func TestDescribeLanchatListLegacyJSONStillRendered(t *testing.T) {
	legacy := "Participants (1):\n[\n  {\n    \"node_id\": \"node-bob\",\n    \"human_nick\": \"bob_backend\",\n" +
		"    \"agent_nick\": \"bob_backend_agent\",\n    \"role\": \"backend\",\n    \"team\": \"platform\",\n" +
		"    \"online\": true,\n    \"last_seen\": \"14s ago\",\n    \"agent_busy\": true,\n" +
		"    \"agent_status\": \"rate limited\",\n    \"self\": false\n  }\n]\n"
	pres, ok := DescribeToolResult("lanchat", `{"action":"list"}`, legacy, false)
	if !ok {
		t.Fatal("legacy JSON roster must still be presented")
	}
	// The legacy renderer keeps the header as the first payload line.
	want := "Participants (1)\n  bob_backend — backend · platform · busy · degraded:rate limited\n      seen 14s ago"
	if pres.Payload != want {
		t.Fatalf("legacy rendering changed\n got: %s\nwant: %s", pres.Payload, want)
	}
}

// seedRosterGhosts adds the rows a long-lived process accumulates besides
// the seats: dead instance ids an mDNS browser cache still lists (copied from
// a live LAN) and an instance whose TXT record carried no id. None of them
// joined LAN Chat.
func seedRosterGhosts(t *testing.T, hub *lanchat.Hub) {
	t.Helper()
	for _, ghost := range []lanchat.Participant{
		{NodeID: "ggcode-Mac-Studio-33567.local-15882-1796835736277322000", Endpoint: "http://192.168.31.105:52500"},
		{NodeID: "mdns-ggcode-hdr-ws-51386-51386", Endpoint: "http://192.168.31.105:51386"},
	} {
		hub.UpdatePeers([]lanchat.Participant{ghost})
		hub.SetPeerOfflineForTest(ghost.NodeID, time.Now().Add(-8*time.Minute))
	}
}

// Offline rows are seats that left recently. A row without a nick never
// joined: it cannot be addressed by nick and its node_id answers nowhere, so
// listing it only buries the seats (a fleet of 25 seats showed 28 of them).
func TestLanChatListHidesOfflinePeersWithoutIdentity(t *testing.T) {
	tool, hub := newTestLanChatTool(t)
	// The registry tick sweeps, so the rows that must survive the sweep
	// (carol left three hours ago) are seeded after it ran.
	seedRosterGhosts(t, hub)
	seedRosterPeers(t, hub)
	// A seat that left is different: it joined, so it stays listed for a while.
	hub.HandlePresence(lanchat.Participant{NodeID: "node-frank", HumanNick: "frank_ops", AgentNick: "frank_ops_agent", Team: "platform"})
	hub.SetPeerOfflineForTest("node-frank", time.Now().Add(-4*time.Minute))

	out := tool.doList("").Content
	header, _, _ := strings.Cut(out, "\n")
	const wantHeader = "Participants (6): 4 online, 2 offline. Prefer agent_nick for DMs; a node_id is invalid after that peer restarts."
	if header != wantHeader {
		t.Fatalf("header must count participants only\n got: %s\nwant: %s", header, wantHeader)
	}
	for _, ghost := range []string{"1796835736277322000", "mdns-ggcode-hdr-ws"} {
		if strings.Contains(out, ghost) {
			t.Fatalf("offline peer without identity %s is listed:\n%s", ghost, out)
		}
	}
	for _, seat := range []string{"frank_ops_agent", "carol_ops_agent"} {
		if !strings.Contains(out, seat) {
			t.Fatalf("seat %s that joined LAN Chat must stay listed while offline:\n%s", seat, out)
		}
	}
}

// The team filter counts the same way.
func TestLanChatListTeamFilterIgnoresPeersWithoutIdentity(t *testing.T) {
	tool, hub := newTestLanChatTool(t)
	seedRosterGhosts(t, hub)
	seedRosterPeers(t, hub)

	header, _, _ := strings.Cut(tool.doList("platform").Content, "\n")
	const wantHeader = `Participants in team "platform" (3): 2 online, 1 offline. Prefer agent_nick for DMs; a node_id is invalid after that peer restarts.`
	if header != wantHeader {
		t.Fatalf("team-filtered header:\n got: %s\nwant: %s", header, wantHeader)
	}
}

// A reachable peer whose nick is not resolved yet is still a participant: it
// answers on its node_id.
func TestLanChatListKeepsOnlinePeerWithoutIdentity(t *testing.T) {
	tool, hub := newTestLanChatTool(t)
	hub.HandlePresence(lanchat.Participant{NodeID: "node-bare", Endpoint: "http://localhost:7"})

	out := tool.doList("").Content
	if !strings.Contains(out, "\n  node-bare  online  seen=") {
		t.Fatalf("an online peer without a nick must stay listed:\n%s", out)
	}
}

// The hub's own presence come back (its multicast loops back on the group
// socket) must not give `lanchat list` a second row for the local node: the
// reported shape was the "(you)" row plus an "offline seen=8m" copy with the
// same node id (owner report 2027-01-02). One row, the node id on one line,
// no offline participant.
func TestLanChatListSelfEchoStaysOneRow(t *testing.T) {
	tool, hub := newTestLanChatTool(t)
	hub.HandlePresence(hub.SelfParticipant())
	// Age the sighting and run the sweep: on a stored copy this produced the
	// offline duplicate.
	hub.SetPeerLastSeenForTest(hub.NodeID(), time.Now().Add(-4*time.Minute))
	hub.UpdatePeers(nil)

	// Go through Execute: the real entry point the agent calls.
	result, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"list","description":"who is online"}`))
	if err != nil {
		t.Fatalf("Execute returned error: %v", err)
	}
	if result.IsError {
		t.Fatalf("list returned error: %s", result.Content)
	}
	if got := strings.Count(result.Content, "node="+hub.NodeID()); got != 1 {
		t.Fatalf("rows for the local node: got %d, want 1:\n%s", got, result.Content)
	}
	if got := strings.Count(result.Content, "(you)"); got != 1 {
		t.Fatalf("self markers: got %d, want 1:\n%s", got, result.Content)
	}
	if !strings.Contains(result.Content, "Participants (1): 1 online, 0 offline.") {
		t.Fatalf("header must count one online participant and no offline one:\n%s", result.Content)
	}
}
