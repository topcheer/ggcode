package a2a

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
	mdnslib "github.com/topcheer/mdns"
)

const (
	mDNSServiceType = "_ggcode._tcp"
	mDNSDomain      = "local" // no trailing dot: lib appends "." itself; "local." yielded "_ggcode._tcp.local.." and zero dns-sd hits (#5605 B)

	// How long one endpoint probe is believed. A reachable endpoint is
	// re-probed after a few seconds; an unreachable one is left alone for
	// about a registry tick, so a dead instance sitting in the browser cache
	// costs the probe timeout once per tick instead of once per lookup.
	endpointAliveTTL = 3 * time.Second
	endpointDeadTTL  = 15 * time.Second
)

type mdnsService struct {
	mu      sync.Mutex
	server  *mdnslib.Server
	browser *mdnslib.Browser
	info    *InstanceInfo
	// serviceType is what this service advertises and browses. It is
	// mDNSServiceType; tests point it at a type no running instance browses.
	serviceType string
	// reach holds the last endpoint probe per instance endpoint.
	reach map[string]endpointReach

	// startMu serializes start and stop: the registry's background retry and a
	// network-change re-announce would otherwise interleave and each retire the
	// other's freshly built server.
	startMu sync.Mutex
	// retryInfo/retryIfaces remember a failed start so the registry's
	// background tick can retry it: start retires the previous server before
	// building the new one (#5629), so a transient failure would otherwise
	// leave this process with no mDNS advertisement and no browser for good.
	retryInfo   *InstanceInfo
	retryIfaces []string
}

type endpointReach struct {
	alive   bool
	checked time.Time
}

func newMDNSService() *mdnsService {
	return &mdnsService{serviceType: mDNSServiceType}
}

func (m *mdnsService) start(info InstanceInfo, interfaces []string) error {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	err := m.startLocked(info, interfaces)
	m.mu.Lock()
	m.retryInfo = nil
	m.retryIfaces = nil
	if err != nil {
		retry := info
		m.retryInfo = &retry
		m.retryIfaces = append([]string(nil), interfaces...)
	}
	m.mu.Unlock()
	return err
}

// retryStart re-attempts the last failed start, if any. Called from the
// registry's background tick so a start that failed during a network switch
// (adapter vanished mid-bind, port 5353 briefly taken) recovers without a
// process restart.
func (m *mdnsService) retryStart() {
	m.mu.Lock()
	info := m.retryInfo
	ifaces := m.retryIfaces
	m.mu.Unlock()
	if info == nil {
		return
	}
	if err := m.start(*info, ifaces); err != nil {
		debug.Log("a2a.mdns", "mDNS start retry failed: %v", err)
	}
}

func (m *mdnsService) startLocked(info InstanceInfo, interfaces []string) error {
	// #5629: re-registration (restart/session-resume re-Register path) must
	// retire the previous server first - a leaked old server kept announcing
	// the stale endpoint forever while the roster moved to the new port,
	// tearing endpoint-keyed roster/mdns identity merges apart (fleet-
	// verified: same-pid double roster entries, nick lookups no-match).
	m.stopLocked()
	m.mu.Lock()
	m.info = &info
	m.mu.Unlock()

	effectiveIfaces := ResolveInterfaces(interfaces)
	if len(effectiveIfaces) == 0 && len(interfaces) > 0 {
		// Explicit a2a.interfaces with every listed adapter down/unaddressed:
		// stay silent rather than advertise an adapter (VPN, bridge) the
		// operator excluded. The network watcher re-announces when one is back.
		return fmt.Errorf("mDNS: none of the configured interfaces %v is up with a usable IPv4 address", interfaces)
	}

	advertiseIPs := IPsForInterfaces(effectiveIfaces)
	if len(advertiseIPs) == 0 && len(interfaces) == 0 {
		debug.Log("a2a.mdns", "no IPs from interfaces %v, falling back to all", effectiveIfaces)
		advertiseIPs = allNonLoopbackIPv4s()
	}

	endpoint := info.Endpoint
	endpoint = strings.TrimPrefix(endpoint, "http://")
	endpoint = strings.TrimPrefix(endpoint, "https://")
	_, portStr, err := net.SplitHostPort(endpoint)
	if err != nil {
		return fmt.Errorf("mDNS: parse endpoint %q: %w", info.Endpoint, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return fmt.Errorf("mDNS: parse port %q: %w", portStr, err)
	}

	name := sanitizeMDNSName(info.DisplayName())

	txt := instanceTXT(info)

	srv, err := mdnslib.NewServer(mdnslib.Config{
		Domain:     mDNSDomain,
		Interfaces: effectiveIfaces,
	})
	if err != nil {
		return fmt.Errorf("mDNS server create: %w", err)
	}

	if err := srv.Start(); err != nil {
		srv.Close()
		return fmt.Errorf("mDNS server start: %w", err)
	}

	svc := &mdnslib.ServiceInstance{
		Type: m.serviceType,
		Name: name,
		Port: uint16(port),
		Text: txt,
		IPs:  advertiseIPs,
	}

	if err := srv.RegisterService(svc); err != nil {
		srv.Close()
		return fmt.Errorf("mDNS register: %w", err)
	}

	browser, err := srv.Browse(m.serviceType)
	if err != nil {
		srv.Close()
		return fmt.Errorf("mDNS browse: %w", err)
	}
	events, err := browser.Start()
	if err != nil {
		srv.Close()
		return fmt.Errorf("mDNS browser start: %w", err)
	}

	safego.Go("a2a.mdns.browserDrain", func() {
		for ev := range events {
			if ev.Instance != nil {
				switch ev.Action {
				case mdnslib.EventAdd:
					debug.Log("a2a.mdns", "discovered: %s (%s)", ev.Instance.Name, ev.Instance.Host)
				case mdnslib.EventRemove:
					debug.Log("a2a.mdns", "lost: %s", ev.Instance.Name)
				}
			}
		}
	})

	m.mu.Lock()
	m.server = srv
	m.browser = browser
	m.mu.Unlock()

	debug.Log("a2a.mdns", "registered as %s port=%d ifaces=%v ips=%v, browser started",
		name, port, effectiveIfaces, advertiseIPs)
	return nil
}

func (m *mdnsService) stop() {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	m.stopLocked()
}

func (m *mdnsService) stopLocked() {
	m.mu.Lock()
	defer m.mu.Unlock()
	// An explicit stop (unregister) cancels any pending retry.
	m.retryInfo = nil
	m.retryIfaces = nil
	if m.browser != nil {
		m.browser.Stop()
		m.browser = nil
	}
	if m.server != nil {
		m.server.Close()
		m.server = nil
	}
}

func (m *mdnsService) lookup() []InstanceInfo {
	m.mu.Lock()
	browser := m.browser
	selfID := ""
	if m.info != nil {
		selfID = m.info.ID
	}
	m.mu.Unlock()
	if browser == nil {
		return nil
	}

	instances := browser.Instances()
	var candidates []InstanceInfo
	for _, inst := range instances {
		info := serviceInfoToInstance(inst)
		if info == nil || info.ID == selfID {
			continue
		}
		candidates = append(candidates, *info)
	}

	// An instance is discovered only while its endpoint accepts connections.
	// A crashed or killed advertiser sends no goodbye packet, so the records
	// that announce it outlive it. mdns v1.4.0 lets them expire (at most two
	// minutes, then the browser drops the instance), but ggcode instances on
	// an older build still answer queries from their record cache at the
	// original TTL, which keeps those records alive for as long as they run
	// (measured before the fix: SRV remaining TTL jumping from 24s back to
	// 118s 100 seconds after the advertiser was killed). An instance can also
	// be announced while its port is closed (starting up, wedged, asleep).
	// So the endpoint is probed rather than the records trusted.
	alive := make([]bool, len(candidates))
	var wg sync.WaitGroup
	for i := range candidates {
		wg.Add(1)
		safego.Go("a2a.mdns.endpointAlive", func() {
			defer wg.Done()
			alive[i] = m.endpointAlive(candidates[i].Endpoint)
		})
	}
	wg.Wait()

	var result []InstanceInfo
	for i, candidate := range candidates {
		if alive[i] {
			result = append(result, candidate)
		}
	}

	if debug.IsVerbose("a2a.mdns") {
		debug.Log("a2a.mdns", "lookup: browser has %d instances (%d not self, %d with a live endpoint)",
			len(instances), len(candidates), len(result))
	}
	return result
}

// endpointAlive reports whether the instance's A2A endpoint accepts TCP
// connections, taken from the last probe while that is still fresh.
func (m *mdnsService) endpointAlive(endpoint string) bool {
	m.mu.Lock()
	if st, ok := m.reach[endpoint]; ok && time.Since(st.checked) < endpointTTL(st.alive) {
		m.mu.Unlock()
		return st.alive
	}
	m.mu.Unlock()

	alive := probeAlive(endpoint)

	m.mu.Lock()
	if m.reach == nil {
		m.reach = make(map[string]endpointReach)
	}
	// Endpoints of instances that are long gone never come back: drop
	// their entries so the map stays the size of the live fleet.
	for ep, st := range m.reach {
		if time.Since(st.checked) >= endpointDeadTTL {
			delete(m.reach, ep)
		}
	}
	m.reach[endpoint] = endpointReach{alive: alive, checked: time.Now()}
	m.mu.Unlock()
	return alive
}

func endpointTTL(alive bool) time.Duration {
	if alive {
		return endpointAliveTTL
	}
	return endpointDeadTTL
}

func serviceInfoToInstance(inst *mdnslib.ServiceInstanceInfo) *InstanceInfo {
	if inst == nil || len(inst.IPs) == 0 {
		return nil
	}

	ip := pickBestIP(inst.IPs)

	endpoint := "http://" + net.JoinHostPort(ip, strconv.Itoa(int(inst.Port)))

	txt := parseTXTFields(inst.Text)

	id := txt["id"]
	if id == "" {
		id = fmt.Sprintf("mdns-%s-%d", inst.Name, inst.Port)
	}

	workspace := txt["workspace"]
	if workspace == "" {
		workspace = inst.Name
	}

	pid := 0
	if p := txt["pid"]; p != "" {
		pid, _ = strconv.Atoi(p)
	}

	return &InstanceInfo{
		ID:           id,
		PID:          pid,
		Workspace:    workspace,
		StartedAt:    txt["started"],
		Endpoint:     endpoint,
		AgentCardURL: endpoint + "/.well-known/agent.json",
		Status:       txt["status"],
		Nick:         txt["nick"],
		Role:         txt["role"],
		Team:         txt["team"],
		// #5667: workspace domain key advertisement.
		DomainKeyID: txt["wkid"],
		DomainKey:   txt["wkkey"],
	}
}

// instanceTXT builds the mDNS TXT payload for an instance (#5667:
// extracted from start so the advertisement round-trips under test).
func instanceTXT(info InstanceInfo) []string {
	txt := []string{
		"id=" + info.ID,
		"workspace=" + info.Workspace,
		"status=" + info.Status,
		"pid=" + strconv.Itoa(info.PID),
		"started=" + info.StartedAt,
	}
	// #5616: seat identity fields when known - lets same-workspace fleets
	// address seats by nick without a lanchat round-trip.
	if info.Nick != "" {
		txt = append(txt, "nick="+info.Nick)
	}
	if info.Role != "" {
		txt = append(txt, "role="+info.Role)
	}
	if info.Team != "" {
		txt = append(txt, "team="+info.Team)
	}
	// #5667: domain key advertisement - same-workspace peers resolve the
	// declared-workspace credential from the discovery channel.
	if info.DomainKeyID != "" {
		txt = append(txt, "wkid="+info.DomainKeyID)
	}
	if info.DomainKey != "" {
		txt = append(txt, "wkkey="+info.DomainKey)
	}
	return txt
}

func parseTXTFields(fields []string) map[string]string {
	m := make(map[string]string, len(fields))
	for _, f := range fields {
		if idx := strings.IndexByte(f, '='); idx >= 0 {
			m[f[:idx]] = f[idx+1:]
		}
	}
	return m
}

func sanitizeMDNSName(name string) string {
	name = strings.ReplaceAll(name, ":", "-")
	name = strings.ReplaceAll(name, " ", "-")
	name = strings.ReplaceAll(name, "_", "-")
	name = strings.ReplaceAll(name, "/", "-")
	name = strings.ReplaceAll(name, "\\", "-")
	if len(name) > 63 {
		var b strings.Builder
		for _, r := range name {
			if b.Len()+utf8.RuneLen(r) > 63 {
				break
			}
			b.WriteRune(r)
		}
		name = b.String()
	}
	return name
}

func pickBestIP(ips []net.IP) string {
	localSubnets := localSubnetList()

	for _, addr := range ips {
		if ip4 := addr.To4(); ip4 != nil {
			for _, subnet := range localSubnets {
				if subnet.Contains(ip4) {
					return ip4.String()
				}
			}
		}
	}

	for _, addr := range ips {
		if ip4 := addr.To4(); ip4 != nil {
			return ip4.String()
		}
	}

	if len(ips) > 0 {
		return ips[0].String()
	}
	return ""
}

func localSubnetList() []*net.IPNet {
	var subnets []*net.IPNet
	ifaces, err := net.Interfaces()
	if err != nil {
		return subnets
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			if ipNet, ok := addr.(*net.IPNet); ok {
				if ipNet.IP.To4() != nil {
					subnets = append(subnets, ipNet)
				}
			}
		}
	}
	return subnets
}
