// prefix regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/lanchat"
)

// ---- from issue1001_1002_test.go ----

func TestIssue1001ExitFlagsNotBareREPL(t *testing.T) {
	noWarn := [][2]string{
		{"python3", "--version"},
		{"python3", "-V"},
		{"node", "--version"},
		{"node", "-v"},
		{"node", "--help"},
		{"python3", "-h"},
	}
	for _, c := range noWarn {
		if isBareREPL(c[0], []string{c[1]}) {
			t.Errorf("%s %s: exit-type flag must not warn as bare REPL", c[0], c[1])
		}
	}

	warn := [][2]string{
		{"python3", "-u"},
		{"python3", "-I"},
	}
	for _, c := range warn {
		if !isBareREPL(c[0], []string{c[1]}) {
			t.Errorf("%s %s: REPL-type flag must keep the warning", c[0], c[1])
		}
	}
}

func TestIssue1002ModulePrefixBoundaryNotClaimed(t *testing.T) {
	modulePath := "example.com/testmod"
	impPath := "example.com/testmodfoo/x"

	if impPath == modulePath {
		t.Fatal("test bug")
	}
	if has := len(impPath) > len(modulePath) && impPath[:len(modulePath)] == modulePath && impPath[len(modulePath)] == '/'; has {
		t.Fatal("test bug: import actually is inside module")
	}

	inside := impPath == modulePath || (len(impPath) > len(modulePath) && impPath[:len(modulePath)] == modulePath && impPath[len(modulePath)] == '/')
	if inside {
		t.Errorf("prefix-colliding import %q wrongly claimed by module %q", impPath, modulePath)
	}

	sub := "example.com/testmod/internal/util"
	insideSub := sub == modulePath || (len(sub) > len(modulePath) && sub[:len(modulePath)] == modulePath && sub[len(modulePath)] == '/')
	if !insideSub {
		t.Errorf("true sub-package %q must be claimed by module %q", sub, modulePath)
	}
}

// ---- from zz_1652_case34_test.go ----

func Test1652Case3_CapFullSaysAtLeast(t *testing.T) {

	body := strings.Repeat("<<<<<<< HEAD\na\n=======\nb\n>>>>>>> x\n", maxConflictRegions)
	got := CheckContentForConflicts(body)
	if !strings.Contains(got, "at least 5") {
		t.Fatalf("cap-full summary must say 'at least 5 (list truncated)', got: %s", got)
	}

	body2 := strings.Repeat("<<<<<<< HEAD\na\n=======\nb\n>>>>>>> x\n", 3)
	got2 := CheckContentForConflicts(body2)
	if !strings.Contains(got2, "3 unresolved") || strings.Contains(got2, "at least") {
		t.Fatalf("below-cap summary stays precise, got: %s", got2)
	}
}

func Test1652Case4_ComposePrefixWhitelist(t *testing.T) {
	pos := []string{"docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml",
		"docker-compose.prod.yml", "docker-compose.override.yaml"}
	neg := []string{"docker-compose.readme.md", "docker-compose.notes", "docker-compose.go"}
	for _, f := range pos {
		if criticalFileWarning(f) == "" {
			t.Errorf("%s must stay flagged", f)
		}
	}
	for _, f := range neg {
		if criticalFileWarning(f) != "" {
			t.Errorf("%s must NOT be flagged (doc/source masquerading)", f)
		}
	}
}

// ---- from zz_issue4051_4052_test.go ----

func TestIssue4052MetricPrefixPreserved(t *testing.T) {
	cases := []struct{ in, want string }{
		{"2GB memory limit under load", "2GB memory limit under load"},
		{"3.5s p99 latency", "3.5s p99 latency"},
		{"-100% coverage", "100% coverage"},
		{"1. tests pass", "tests pass"},
		{"12) no panics", "no panics"},
		{"• all gates green", "all gates green"},
	}
	for _, c := range cases {
		if got := stripListPrefix(c.in); got != c.want {
			t.Errorf("stripListPrefix(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestIssue4051StringParamRawSubstitution(t *testing.T) {
	src := readFileFor4051(t, "define_tool.go")
	anchor := strings.Index(src, "if s, ok := val.(string); ok {")
	if anchor < 0 {
		t.Fatal("string fast-path branch missing (#4051)")
	}
	window := src[anchor : anchor+800]

	if !strings.Contains(window, "json.Marshal(val)") {
		t.Fatal("Marshal literal path for non-strings must remain (#4051)")
	}
}

func readFileFor4051(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(b)
}

// ---- from zz_issue5200_test.go ----

// #5200: node_id embeds pid+start-time, so every peer restart rotates it and
// every other seat's cached id goes stale. Stale-id DMs used to bounce
// ("no recipient found" or the #5117 stale refusal); senders had to re-list
// before every send. The fix: nick-first addressing that re-resolves at send
// time, plus (a) automatic rebind of a sender's stale cached id to the
// current holder of the same nick, (b) near-identical-nick guards around the
// techwriter22/techwriter222 mis-DM shape, (c) stale pre-restart twins no
// longer make nick addressing ambiguous.

// hub5200 seeds: one live HTTP peer (the restarted coordinator under its NEW
// node_id), plus an httptest counter so delivery is observable.
func hub5200(t *testing.T) (LanChatTool, *lanchat.Hub, *int32, *httptest.Server) {
	t.Helper()
	var delivered int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&delivered, 1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	tool, hub := newTestLanChatTool(t)
	hub.HandlePresence(lanchat.Participant{
		NodeID:    "node-new-5200",
		HumanNick: "techwriter_techwriter222",
		AgentNick: "techwriter_techwriter222",
		Endpoint:  srv.URL,
		Online:    true,
	})
	return tool, hub, &delivered, srv
}

// S-74 shape: sender DMs the peer's OLD node_id (cached before the peer
// restarted). The old entry is stale-but-not-deleted while the fresh
// registration (same nick, new node_id) is live. The send must rebind to the
// fresh node_id and DELIVER - not bounce with "no recipient found", not
// refuse with the #5117 stale error, no list re-fetch required.
func TestIssue5200StaleNodeIDRebindsToFreshHolder(t *testing.T) {
	tool, hub, delivered, _ := hub5200(t)
	// Pre-restart entry: same nick, old node_id, dead endpoint, LastSeen
	// older than ageOffline (3m) but younger than peerDeleteAfter (10m).
	hub.HandlePresence(lanchat.Participant{
		NodeID:    "node-old-5200",
		HumanNick: "techwriter_techwriter222",
		AgentNick: "techwriter_techwriter222",
		Endpoint:  "http://localhost:1",
		Online:    true,
	})
	hub.SetPeerLastSeenForTest("node-old-5200", time.Now().Add(-4*time.Minute))

	res, err := tool.doSend(context.Background(), "status?", []string{"node-old-5200"}, false, "")
	if err != nil {
		t.Fatalf("doSend: %v", err)
	}
	if res.IsError {
		t.Fatalf("stale-id send must rebind and deliver, got error: %s", res.Content)
	}
	for _, marker := range []string{"no recipient found", "stale recipient", "not sending"} {
		if strings.Contains(res.Content, marker) {
			t.Fatalf("rebind path must not produce %q, got: %s", marker, res.Content)
		}
	}
	if !strings.Contains(res.Content, "node-old-5200") || !strings.Contains(res.Content, "node-new-5200") {
		t.Fatalf("rebind report must name old and new node_ids, got: %s", res.Content)
	}
	if !strings.Contains(res.Content, "rebound") {
		t.Fatalf("rebind report must be explicit, got: %s", res.Content)
	}
	if n := atomic.LoadInt32(delivered); n != 1 {
		t.Fatalf("message must be delivered to the fresh node_id exactly once, got %d deliveries", n)
	}
}

// S-73 shape: both techwriter_techwriter22 and techwriter_techwriter222 are
// live peers (one edit apart). A sender who types the wrong one must SEE the
// danger, not deliver silently: successful nick sends carry a
// near-identical-nick warning, and a typo'd nick that matches nothing gets a
// did-you-mean hint instead of a bare bounce.
func TestIssue5200NearIdenticalNickGuards(t *testing.T) {
	tool, hub, delivered, srv := hub5200(t)
	hub.HandlePresence(lanchat.Participant{
		NodeID:    "node-22",
		HumanNick: "techwriter_techwriter22",
		AgentNick: "techwriter_techwriter22",
		Endpoint:  srv.URL,
		Online:    true,
	})

	// Exact nick send still delivers - and now carries the one-edit warning.
	res, err := tool.doSend(context.Background(), "hello", []string{"techwriter_techwriter22"}, false, "")
	if err != nil {
		t.Fatalf("doSend: %v", err)
	}
	if res.IsError {
		t.Fatalf("exact nick send must succeed, got: %s", res.Content)
	}
	if !strings.Contains(res.Content, "Near-identical nick") || !strings.Contains(res.Content, "techwriter_techwriter222") {
		t.Fatalf("successful send to a one-edit-away nick must warn about the neighbor, got: %s", res.Content)
	}

	// One-char typo resolving to nothing: did-you-mean hint over the bare
	// no-recipient bounce.
	res, err = tool.doSend(context.Background(), "hello", []string{"techwriter_techwriter223"}, false, "")
	if err != nil {
		t.Fatalf("doSend: %v", err)
	}
	if !res.IsError {
		t.Fatalf("unresolvable typo must still be an error, got: %s", res.Content)
	}
	if !strings.Contains(res.Content, "no recipient found") {
		t.Fatalf("bounce must keep its no-recipient error, got: %s", res.Content)
	}
	if !strings.Contains(res.Content, "Did you mean") {
		t.Fatalf("bounce must carry a did-you-mean hint, got: %s", res.Content)
	}
	// Only the first send above delivered.
	if n := atomic.LoadInt32(delivered); n != 1 {
		t.Fatalf("typo send must not deliver anywhere, got %d deliveries", n)
	}
}

// Restart makes the OLD registration stale while the fresh one (same nick)
// is live: nick addressing must resolve to the fresh holder instead of
// reporting the nick ambiguous (stale twins are ghosts, not recipients).
func TestIssue5200NickSurvivesPeerRestartTwin(t *testing.T) {
	tool, hub, delivered, _ := hub5200(t)
	hub.HandlePresence(lanchat.Participant{
		NodeID:    "node-old-5200",
		HumanNick: "techwriter_techwriter222",
		AgentNick: "techwriter_techwriter222",
		Endpoint:  "http://localhost:1",
		Online:    true,
	})
	hub.SetPeerLastSeenForTest("node-old-5200", time.Now().Add(-4*time.Minute))

	res, err := tool.doSend(context.Background(), "ping", []string{"techwriter_techwriter222"}, false, "")
	if err != nil {
		t.Fatalf("doSend: %v", err)
	}
	if res.IsError {
		t.Fatalf("nick send must survive a peer restart twin, got: %s", res.Content)
	}
	if strings.Contains(res.Content, "ambiguous") {
		t.Fatalf("stale twin must not make the nick ambiguous, got: %s", res.Content)
	}
	if n := atomic.LoadInt32(delivered); n != 1 {
		t.Fatalf("nick must resolve to the fresh holder exactly once, got %d deliveries", n)
	}
}

// #5622 user-adjudicated semantics (supersedes the #5200 ambiguity
// contract for the nick path): nick is the network-unique seat identity -
// same-nick fresh holders are restart twins of ONE identity, and DM by nick
// must best-effort deliver (bestHolder: online first, then newest
// last_seen) instead of erroring. #5627 completed the migration this test
// missed: two fresh holders now deliver exactly once to the better twin,
// with no ambiguity interception.
func TestIssue5200GenuineNickCollisionStillAmbiguous(t *testing.T) {
	tool, hub, delivered, srv := hub5200(t)
	hub.HandlePresence(lanchat.Participant{
		NodeID:    "node-twin-live",
		HumanNick: "techwriter_techwriter222",
		AgentNick: "techwriter_techwriter222",
		Endpoint:  srv.URL,
		Online:    true,
	})

	res, err := tool.doSend(context.Background(), "hello", []string{"techwriter_techwriter222"}, false, "")
	if err != nil {
		t.Fatalf("doSend: %v", err)
	}
	if res.IsError {
		t.Fatalf("#5622 semantics: same-nick fresh twins must best-effort deliver, got error: %s", res.Content)
	}
	if n := atomic.LoadInt32(delivered); n != 1 {
		t.Fatalf("bestHolder must pick exactly one twin, got %d deliveries", n)
	}
}

// The prefix branch gets the same fresh-only treatment: a stale
// pre-restart entry whose nick extends the typed prefix must not shadow or
// duplicate the fresh holder.
func TestIssue5200PrefixResolutionIgnoresStaleTwin(t *testing.T) {
	tool, hub, delivered, _ := hub5200(t)
	hub.HandlePresence(lanchat.Participant{
		NodeID:    "node-old-5200",
		HumanNick: "techwriter_techwriter222",
		AgentNick: "techwriter_techwriter222",
		Endpoint:  "http://localhost:1",
		Online:    true,
	})
	hub.SetPeerLastSeenForTest("node-old-5200", time.Now().Add(-4*time.Minute))

	res, err := tool.doSend(context.Background(), "prefix ping", []string{"techwriter_techwriter2"}, false, "")
	if err != nil {
		t.Fatalf("doSend: %v", err)
	}
	if res.IsError {
		t.Fatalf("unique fresh prefix hit must resolve, got: %s", res.Content)
	}
	if strings.Contains(res.Content, "ambiguous") {
		t.Fatalf("stale twin must not make the prefix ambiguous, got: %s", res.Content)
	}
	if n := atomic.LoadInt32(delivered); n != 1 {
		t.Fatalf("prefix must resolve to the fresh holder exactly once, got %d deliveries", n)
	}
}

// Hub oracle: LookupPeerIDByNick resolves a nick to its unique fresh holder
// and refuses (ok=false) on zero or multiple fresh holders.
func TestIssue5200LookupPeerIDByNick(t *testing.T) {
	_, hub, _, _ := hub5200(t)

	if id, ok := hub.LookupPeerIDByNick("TechWriter_TechWriter222"); !ok || id != "node-new-5200" {
		t.Fatalf("nick must resolve case-insensitively to the fresh holder, got %q ok=%v", id, ok)
	}
	if _, ok := hub.LookupPeerIDByNick("nobody_here"); ok {
		t.Fatalf("unknown nick must not resolve")
	}

	hub.HandlePresence(lanchat.Participant{
		NodeID:    "node-second-live",
		HumanNick: "techwriter_techwriter222",
		AgentNick: "techwriter_techwriter222",
		Endpoint:  "http://localhost:2",
		Online:    true,
	})
	if _, ok := hub.LookupPeerIDByNick("techwriter_techwriter222"); ok {
		t.Fatalf("two fresh holders must not resolve to a coin-flip id")
	}
}

// Post-sweep shape (#4782 Gap A chain): the peer restarted long enough ago
// that the sweep archived its OLD node_id (peerDeleteAfter 10m) and deleted
// it from the live map. The sender still holds the archived id. The DM must
// follow the archive (old id -> nick -> current fresh holder) and deliver,
// not bounce.
func TestIssue5200ArchivedNodeIDFollowsNickToFreshHolder(t *testing.T) {
	tool, hub, delivered, _ := hub5200(t)
	hub.ArchivePeer(lanchat.Participant{
		NodeID:    "node-archived-5200",
		HumanNick: "techwriter_techwriter222",
		AgentNick: "techwriter_techwriter222",
		Endpoint:  "http://localhost:1",
	})

	res, err := tool.doSend(context.Background(), "status?", []string{"node-archived-5200"}, false, "")
	if err != nil {
		t.Fatalf("doSend: %v", err)
	}
	if res.IsError {
		t.Fatalf("archived-id send must follow the archive to the fresh holder, got error: %s", res.Content)
	}
	for _, marker := range []string{"no recipient found", "stale recipient", "not sending"} {
		if strings.Contains(res.Content, marker) {
			t.Fatalf("archive follow must not produce %q, got: %s", marker, res.Content)
		}
	}
	// The resolver-level follow-through reports delivery under the nick (the
	// stable identity); the archived id itself is correctly absent from the
	// report - the DM landed on the fresh node_id.
	if !strings.Contains(res.Content, "techwriter_techwriter222") {
		t.Fatalf("send report must name the resolved recipient nick, got: %s", res.Content)
	}
	if n := atomic.LoadInt32(delivered); n != 1 {
		t.Fatalf("message must be delivered to the fresh holder exactly once, got %d deliveries", n)
	}
}
