package a2a

import (
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	mdnslib "github.com/topcheer/mdns"
)

// ghostTestServiceType is browsed by these tests only. The browsers of
// running ggcode instances ignore it, so a test advertisement never becomes
// a peer of a real seat.
const ghostTestServiceType = "_ggcodetest._tcp"

// announceInstance multicasts the announcement of a fake instance, with the
// production TTLs: what an advertiser leaves behind in every browser on the
// LAN when it goes away without a goodbye (crash, SIGKILL, sleep, a lost
// goodbye packet).
func announceInstance(t *testing.T, id string, port int) {
	t.Helper()
	instance := id + "." + ghostTestServiceType + ".local."
	srv := &mdnslib.ResourceRecord{
		Name: instance, Type: mdnslib.TypeSRV, Class: mdnslib.ClassIN, TTL: 120, CacheFlush: true,
		Port: uint16(port), Target: "ggcode-ghost-test.local.",
	}
	txt := &mdnslib.ResourceRecord{
		Name: instance, Type: mdnslib.TypeTXT, Class: mdnslib.ClassIN, TTL: 75, CacheFlush: true,
		Text: []string{"id=" + id, "pid=" + strconv.Itoa(os.Getpid()), "workspace=/tmp/ghost-ws", "status=ready"},
	}
	addr := &mdnslib.ResourceRecord{
		Name: "ggcode-ghost-test.local.", Type: mdnslib.TypeA, Class: mdnslib.ClassIN, TTL: 120, CacheFlush: true, IP: net.IPv4(127, 0, 0, 1),
	}
	msg := &mdnslib.Message{
		// response | authoritative; ID stays 0 as mDNS requires.
		Header: mdnslib.Header{Flags: 0x8400, ANCount: 4},
		Answers: []*mdnslib.ResourceRecord{
			{Name: ghostTestServiceType + ".local.", Type: mdnslib.TypePTR, Class: mdnslib.ClassIN, TTL: 450, Target: instance},
			srv, txt, addr,
		},
	}
	data, err := msg.Pack()
	if err != nil {
		t.Fatalf("pack announcement: %v", err)
	}
	conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: mdnslib.DefaultPort})
	if err != nil {
		t.Fatalf("open multicast socket: %v", err)
	}
	defer conn.Close()
	for i := 0; i < 3; i++ {
		// Repeated like a real announcement: one multicast packet may be lost.
		if _, err := conn.Write(data); err != nil {
			t.Fatalf("send announcement: %v", err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func lookupHas(instances []InstanceInfo, id string) bool {
	for _, inst := range instances {
		if inst.ID == id {
			return true
		}
	}
	return false
}

// resolvedInstances counts how many of the named instances the browser has
// an address and a port for.
func resolvedInstances(m *mdnsService, ids ...string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, inst := range m.browser.Instances() {
		if inst.Port == 0 || len(inst.IPs) == 0 {
			continue
		}
		for _, id := range ids {
			if inst.Name == id {
				n++
			}
		}
	}
	return n
}

// closedPort reserves a loopback port and releases it: nothing listens there.
func closedPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve a port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatalf("release the port: %v", err)
	}
	return port
}

func acceptAndClose(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		_ = conn.Close()
	}
}

// discoveryTestListener opens a listener a registered test instance can be
// reached on. Discovery returns an instance only while its endpoint accepts
// connections, and the advertised address is a LAN address, so it listens on
// every interface like a real instance does.
func discoveryTestListener(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go acceptAndClose(ln)
	return ln
}

// The browser keeps listing an instance until a goodbye packet arrives, so a
// long-lived process keeps discovering instance ids nothing listens on any
// more. Discovery returns an instance only while its endpoint is reachable.
func TestMDNSLookupDropsInstanceWhoseEndpointIsDead(t *testing.T) {
	live, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer live.Close()
	go acceptAndClose(live)

	const (
		ghost = "ggcode-ghost-dead-1"
		seat  = "ggcode-ghost-alive-1"
	)
	m := newMDNSService()
	m.serviceType = ghostTestServiceType
	err = m.start(InstanceInfo{
		ID: "self-ghost-looker", PID: os.Getpid(), Workspace: "/tmp/ghost-looker",
		Endpoint: "127.0.0.1:59997", Status: "ready",
	}, nil)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer m.stop()

	// Announced once the browser listens: nothing re-announces them.
	announceInstance(t, ghost, closedPort(t))
	announceInstance(t, seat, live.Addr().(*net.TCPAddr).Port)

	// Both have to be fully discovered: the filter under test starts from a
	// browser entry with an address and a port.
	deadline := time.Now().Add(5 * time.Second)
	for resolvedInstances(m, ghost, seat) < 2 {
		if time.Now().After(deadline) {
			t.Skipf("multicast loopback delivered %d of 2 announcements to this test's mDNS socket", resolvedInstances(m, ghost, seat))
		}
		time.Sleep(50 * time.Millisecond)
	}

	if lookupHas(m.lookup(), ghost) {
		t.Fatalf("lookup returns %s: nothing listens on its endpoint", ghost)
	}
	if !lookupHas(m.lookup(), seat) {
		t.Fatalf("lookup does not return %s although its endpoint accepts connections", seat)
	}
}

// A probe is believed while it is fresh: reachable for a few seconds,
// unreachable for about a registry tick.
func TestEndpointAliveBelievesAFreshProbe(t *testing.T) {
	live, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer live.Close()
	go acceptAndClose(live)
	aliveEndpoint := "http://" + live.Addr().String()
	deadEndpoint := "http://127.0.0.1:" + strconv.Itoa(closedPort(t))

	m := newMDNSService()
	m.reach = map[string]endpointReach{
		aliveEndpoint: {alive: false, checked: time.Now()},
		deadEndpoint:  {alive: true, checked: time.Now()},
	}
	if m.endpointAlive(aliveEndpoint) {
		t.Fatal("a fresh unreachable verdict must be believed without a new probe")
	}
	if !m.endpointAlive(deadEndpoint) {
		t.Fatal("a fresh reachable verdict must be believed without a new probe")
	}

	// Past its window the verdict is replaced by a new probe.
	m.reach[aliveEndpoint] = endpointReach{alive: false, checked: time.Now().Add(-endpointDeadTTL - time.Second)}
	m.reach[deadEndpoint] = endpointReach{alive: true, checked: time.Now().Add(-endpointAliveTTL - time.Second)}
	if !m.endpointAlive(aliveEndpoint) {
		t.Fatal("an endpoint that accepts connections is alive once the stale verdict expired")
	}
	if m.endpointAlive(deadEndpoint) {
		t.Fatal("an endpoint nothing listens on is dead once the stale verdict expired")
	}
}

// Entries of endpoints that never come back do not accumulate.
func TestEndpointAliveForgetsEndpointsPastTheirWindow(t *testing.T) {
	live, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer live.Close()
	go acceptAndClose(live)

	m := newMDNSService()
	m.reach = map[string]endpointReach{
		"http://127.0.0.1:1": {alive: false, checked: time.Now().Add(-endpointDeadTTL - time.Second)},
	}
	if !m.endpointAlive("http://" + live.Addr().String()) {
		t.Fatal("the endpoint accepts connections")
	}
	if _, kept := m.reach["http://127.0.0.1:1"]; kept {
		t.Fatal("an endpoint not probed for a full window must be dropped")
	}
}
