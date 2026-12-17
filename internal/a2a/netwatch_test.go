package a2a

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// The watcher is the trigger for the whole network-change recovery: if it fires
// on the startup fingerprint it re-announces for nothing, and if it misses a
// change the seat keeps advertising the dead address.
func TestNetworkWatcherFiresOnlyOnLayoutChange(t *testing.T) {
	var mu sync.Mutex
	seq := []string{
		"en0=192.168.1.50/24;src=192.168.1.50", // startup layout
		"en0=192.168.1.50/24;src=192.168.1.50", // unchanged: no event
		"en0=192.168.1.50/24;src=192.168.1.50", // unchanged: no event
		"en5=10.0.0.7/24;src=10.0.0.7",         // adapter switch
		"en5=10.0.0.7/24;src=10.0.0.7",         // unchanged again
	}
	changes := make(chan [2]string, 8)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w := &NetworkWatcher{
		Interval: 10 * time.Millisecond,
		Fingerprint: func() string {
			mu.Lock()
			defer mu.Unlock()
			v := seq[0]
			if len(seq) > 1 {
				seq = seq[1:]
			}
			return v
		},
		OnChange: func(prev, cur string) { changes <- [2]string{prev, cur} },
	}
	go w.Run(ctx)

	select {
	case ev := <-changes:
		if !strings.Contains(ev[0], "192.168.1.50") || !strings.Contains(ev[1], "10.0.0.7") {
			t.Fatalf("change reported with wrong endpoints: %q -> %q", ev[0], ev[1])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watcher did not report the layout change")
	}

	// Ticks after the change returned to a stable layout must stay silent.
	select {
	case ev := <-changes:
		t.Fatalf("unexpected extra change event: %q -> %q", ev[0], ev[1])
	case <-time.After(80 * time.Millisecond):
	}
}

// Polling must be quiet when nothing moves, and the fingerprint must actually
// describe the machine (non-empty on any host with a LAN address).
func TestNetworkFingerprintStableAcrossImmediatePolls(t *testing.T) {
	first := NetworkFingerprint()
	second := NetworkFingerprint()
	if first != second {
		t.Fatalf("fingerprint flapped between two immediate polls:\n  %q\n  %q", first, second)
	}
	if first == "" {
		t.Log("host reports no non-loopback IPv4 interface; fingerprint is empty by design")
	}
	if !strings.Contains(first, "src=") && first != "" {
		t.Fatalf("fingerprint is missing the routed source address: %q", first)
	}
}

// RefreshEndpoint must move the agent card URL to the current primary IPv4
// when the listener was bound to the wildcard address, and leave a pinned bind
// alone.
func TestRefreshEndpointMovesWildcardCardHost(t *testing.T) {
	want := PreferredIP()
	if ip := net.ParseIP(want); ip == nil || ip.IsLoopback() {
		t.Skipf("host has no non-loopback IPv4 (PreferredIP=%q); refusing to advertise loopback is the documented behaviour", want)
	}

	srv := &Server{wildcardHost: true}
	srv.card.URL = "http://192.0.2.123:7811" // TEST-NET-1: never this machine
	ep, changed := srv.RefreshEndpoint()
	if !changed {
		t.Fatal("RefreshEndpoint did not report the change")
	}
	if ep != "http://"+want+":7811" {
		t.Fatalf("endpoint = %q, want http://%s:7811", ep, want)
	}
	if srv.Endpoint() != ep {
		t.Fatalf("Endpoint() = %q after refresh, want %q", srv.Endpoint(), ep)
	}
	// A second call is a no-op.
	if _, again := srv.RefreshEndpoint(); again {
		t.Fatal("RefreshEndpoint reported a change although the host already matched")
	}

	pinned := &Server{wildcardHost: false}
	pinned.card.URL = "http://192.0.2.123:7811"
	if got, ch := pinned.RefreshEndpoint(); ch || got != "http://192.0.2.123:7811" {
		t.Fatalf("pinned server endpoint was rewritten: %q (changed=%v)", got, ch)
	}
}

// UpdateSelfEndpoint must move the registered self, the derived agent-card URL
// and the on-disk roster entry - one-shot CLI resolvers read the roster file,
// so a stale entry there keeps handing out the dead endpoint.
func TestUpdateSelfEndpointRepublishesRoster(t *testing.T) {
	reg, err := NewRegistry()
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	reg.mdnsSvc = nil // no LAN advertisement in this unit test

	ws := t.TempDir()
	oldEP := "http://192.168.1.50:7811"
	info := InstanceInfo{
		ID:           "self-nc-1",
		PID:          4242,
		Workspace:    ws,
		Endpoint:     oldEP,
		AgentCardURL: oldEP + "/.well-known/agent.json",
		Status:       "ready",
	}
	if err := reg.Register(info); err != nil {
		t.Fatalf("Register: %v", err)
	}

	newEP := "http://10.0.0.7:7811"
	if !reg.UpdateSelfEndpoint(newEP) {
		t.Fatal("UpdateSelfEndpoint reported no change for a different endpoint")
	}
	self := reg.SelfInfo()
	if self == nil || self.Endpoint != newEP {
		t.Fatalf("SelfInfo endpoint = %+v, want %s", self, newEP)
	}
	if self.AgentCardURL != newEP+"/.well-known/agent.json" {
		t.Fatalf("SelfInfo agent card URL = %q, want %q", self.AgentCardURL, newEP+"/.well-known/agent.json")
	}

	var rosterEntry *InstanceInfo
	for _, ro := range ReadRoster(ws, "") {
		if ro.ID == info.ID {
			cp := ro
			rosterEntry = &cp
		}
	}
	if rosterEntry == nil {
		t.Fatal("roster entry missing after UpdateSelfEndpoint")
	}
	if rosterEntry.Endpoint != newEP {
		t.Fatalf("roster endpoint = %q, want %q", rosterEntry.Endpoint, newEP)
	}

	if reg.UpdateSelfEndpoint(newEP) {
		t.Fatal("UpdateSelfEndpoint reported a change for an identical endpoint")
	}
	if reg.UpdateSelfEndpoint("") {
		t.Fatal("UpdateSelfEndpoint accepted an empty endpoint")
	}
}

// RenewAfterNetworkChange must drive both halves: the server card and the
// registry self/roster.
func TestRenewAfterNetworkChangeUpdatesServerAndRegistry(t *testing.T) {
	if ip := net.ParseIP(PreferredIP()); ip == nil || ip.IsLoopback() {
		t.Skip("host has no non-loopback IPv4 to advertise")
	}
	reg, err := NewRegistry()
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	reg.mdnsSvc = nil

	ws := t.TempDir()
	stale := "http://192.0.2.123:7811"
	if err := reg.Register(InstanceInfo{
		ID:           "self-nc-2",
		PID:          4243,
		Workspace:    ws,
		Endpoint:     stale,
		AgentCardURL: stale + "/.well-known/agent.json",
		Status:       "ready",
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}

	srv := &Server{wildcardHost: true}
	srv.card.URL = stale

	ep, changed := RenewAfterNetworkChange(srv, reg)
	if !changed {
		t.Fatal("RenewAfterNetworkChange reported no change")
	}
	want := "http://" + PreferredIP() + ":7811"
	if ep != want {
		t.Fatalf("renewed endpoint = %q, want %q", ep, want)
	}
	if got := srv.Endpoint(); got != want {
		t.Fatalf("server endpoint = %q, want %q", got, want)
	}
	if self := reg.SelfInfo(); self == nil || self.Endpoint != want {
		t.Fatalf("registry self endpoint = %+v, want %s", self, want)
	}
}

// Endpoint listeners exist so clients built from the startup endpoint (the MCP
// bridge that talks to our own server) follow a network change instead of
// calling the retired address.
func TestRefreshEndpointNotifiesListenersAndClientFollows(t *testing.T) {
	if ip := net.ParseIP(PreferredIP()); ip == nil || ip.IsLoopback() {
		t.Skip("host has no non-loopback IPv4 to advertise")
	}
	srv := &Server{wildcardHost: true}
	srv.card.URL = "http://192.0.2.123:7811"
	var notified []string
	srv.OnEndpointChange(func(ep string) { notified = append(notified, ep) })

	ep, changed := srv.RefreshEndpoint()
	if !changed {
		t.Fatal("RefreshEndpoint reported no change")
	}
	if len(notified) != 1 || notified[0] != ep {
		t.Fatalf("listeners notified %v, want [%s]", notified, ep)
	}

	// A changed card does not notify again, so a listener never sees a repeat.
	if _, again := srv.RefreshEndpoint(); again {
		t.Fatal("second RefreshEndpoint reported a change")
	}
	if len(notified) != 1 {
		t.Fatalf("listeners notified %d times after a no-op refresh, want 1", len(notified))
	}

	// The bridge client must actually request the new address after SetBaseURL.
	srvHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/agent-card.json" || r.URL.Path == "/.well-known/agent.json" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"ggcode","url":"` + r.Host + `","version":"1.0.0","capabilities":{}}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srvHTTP.Close()

	c := NewClient("http://192.0.2.123:1", "")
	if c.base() != "http://192.0.2.123:1" {
		t.Fatalf("client base = %q, want the startup endpoint", c.base())
	}
	c.SetBaseURL(srvHTTP.URL)
	if c.base() != srvHTTP.URL {
		t.Fatalf("client base = %q after SetBaseURL, want %q", c.base(), srvHTTP.URL)
	}
	card, err := c.Discover(context.Background())
	if err != nil {
		t.Fatalf("Discover after SetBaseURL: %v", err)
	}
	if card.Name != "ggcode" {
		t.Fatalf("card name = %q, want ggcode", card.Name)
	}
}
