package a2a

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/lanchat"
)

// TestNetwatchLiveIPChange is a manual probe, NOT a CI test: it needs the
// machine's IPv4 to actually change while it runs. On a Linux box:
//
//	GGCODE_NETWATCH_LIVE=1 GGCODE_NETWATCH_LIVE_SECS=45 \
//	  go test -tags goolm -count=1 -run TestNetwatchLiveIPChange -v ./internal/a2a/
//
// and, in another shell, move the address out from under it, e.g.
//
//	ip addr add 192.168.64.99/24 dev enp0s1
//	nohup sh -c 'sleep 1; ip addr del 192.168.64.6/24 dev enp0s1' >/dev/null 2>&1 &
//
// It logs the advertised endpoint, the agent-card URL served over HTTP, the
// lanchat seat endpoint pushed to a peer, and what an independent browsing
// registry discovers - before and after the layout change.
func TestNetwatchLiveIPChange(t *testing.T) {
	if os.Getenv("GGCODE_NETWATCH_LIVE") == "" {
		t.Skip("manual probe: set GGCODE_NETWATCH_LIVE=1 and change the machine's IP while it runs")
	}
	secs := 45
	if v := os.Getenv("GGCODE_NETWATCH_LIVE_SECS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			secs = n
		}
	}

	handler := NewTaskHandler(t.TempDir(), nil, nil)
	srv := NewServer(ServerConfig{Host: "0.0.0.0", Port: 0, APIKey: "live-key"}, handler)
	if err := srv.Start(); err != nil {
		t.Fatalf("server start: %v", err)
	}
	defer srv.Stop()

	reg, err := NewRegistry()
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	ws := t.TempDir()
	ep := srv.Endpoint()
	if err := reg.Register(InstanceInfo{
		ID:           "live-self",
		PID:          os.Getpid(),
		Workspace:    ws,
		Endpoint:     ep,
		AgentCardURL: ep + "/.well-known/agent.json",
		Status:       "ready",
	}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	defer reg.Unregister()

	hubStore := lanchat.NewStore(t.TempDir())
	hub := lanchat.NewHub("live-self", "tui", ep, "live-key", hubStore, lanchat.WorkspaceMeta{})
	defer hub.Close()

	var peerMu sync.Mutex
	var peerSeen []string
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var p lanchat.Participant
		_ = json.NewDecoder(r.Body).Decode(&p)
		peerMu.Lock()
		peerSeen = append(peerSeen, p.Endpoint)
		peerMu.Unlock()
		_ = json.NewEncoder(w).Encode(lanchat.Participant{NodeID: "live-peer", HumanNick: "peer"})
	}))
	defer peer.Close()
	hub.UpdatePeers([]lanchat.Participant{{NodeID: "live-peer", Endpoint: peer.URL}})
	time.Sleep(500 * time.Millisecond)

	// An independent registry plays the peer that has to find us on the new
	// network: Discover() only returns instances whose endpoint accepts TCP.
	// It registers its own advertisement first - a registry only browses once
	// its mDNS server/browser have been started by Register.
	peerReg, err := NewRegistry()
	if err != nil {
		t.Fatalf("peer registry: %v", err)
	}
	if err := peerReg.Register(InstanceInfo{
		ID:        "live-peer-reg",
		PID:       os.Getpid(),
		Workspace: t.TempDir(),
		Endpoint:  peer.URL,
		Status:    "ready",
	}); err != nil {
		t.Fatalf("peer Register: %v", err)
	}
	defer peerReg.Unregister()

	t.Logf("LIVE start fp=%s endpoint=%s card=%s", NetworkFingerprint(), ep, liveCardURL(t, srv))
	{
		// Baseline: a browsing peer should already find us before any change.
		found := ""
		deadline := time.Now().Add(12 * time.Second)
		for time.Now().Before(deadline) && found == "" {
			instances, _ := peerReg.Discover()
			for _, inst := range instances {
				if inst.ID == "live-self" {
					found = inst.Endpoint
				}
			}
			if found == "" {
				time.Sleep(500 * time.Millisecond)
			}
		}
		t.Logf("LIVE peer-discovery-start=%q", found)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(secs)*time.Second)
	defer cancel()

	changes := 0
	w := &NetworkWatcher{Interval: time.Second, OnChange: func(prev, cur string) {
		changes++
		T0 := time.Now()
		newEP, changed := RenewAfterNetworkChange(srv, reg)
		hub.SetEndpoint(newEP)
		hub.RefreshNetwork()
		t.Logf("LIVE change#%d changed=%v endpoint=%s self=%s hub=%s card=%s fp=%s",
			changes, changed, newEP, reg.SelfInfo().Endpoint, hub.SelfParticipant().Endpoint,
			liveCardURL(t, srv), cur)

		// The peer must now be able to discover us at the new address.
		found := ""
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			instances, _ := peerReg.Discover()
			for _, inst := range instances {
				if inst.ID == "live-self" {
					found = inst.Endpoint
				}
			}
			if found != "" {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		peerMu.Lock()
		seen := append([]string(nil), peerSeen...)
		peerMu.Unlock()
		t.Logf("LIVE peer-discovery=%q after=%s peer-presence-endpoints=%s", found, time.Since(T0).Round(time.Millisecond), strings.Join(seen, ","))
	}}
	w.Run(ctx)

	peerMu.Lock()
	seen := append([]string(nil), peerSeen...)
	peerMu.Unlock()
	t.Logf("LIVE done changes=%d endpoint=%s self=%s hub=%s card=%s peer-presence-endpoints=%s",
		changes, srv.Endpoint(), reg.SelfInfo().Endpoint, hub.SelfParticipant().Endpoint, liveCardURL(t, srv), strings.Join(seen, ","))
}

func liveCardURL(t *testing.T, srv *Server) string {
	t.Helper()
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/.well-known/agent.json", srv.Port()))
	if err != nil {
		return "ERR " + err.Error()
	}
	defer resp.Body.Close()
	var card struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&card); err != nil {
		return "ERR " + err.Error()
	}
	return card.URL
}
