package a2a

import (
	"context"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
)

// NetworkFingerprint summarises the local IPv4 network layout: every interface
// that is up and carries an IPv4 address, with those addresses, plus the source
// address the kernel would pick for an outbound route.
//
// Everything the LAN layers advertise is derived from this layout: the mDNS
// server's sockets and A records, the A2A agent-card URL, the lanchat seat
// endpoint, the frozen roster entry, the multicast group membership. All of
// them were computed once at startup, so a DHCP renewal, a Wi-Fi -> Ethernet
// switch or a new adapter left the process announcing an address it no longer
// owns. Polling this string is the cheap (syscall-only, no external command)
// way to notice that those derivations have to be rebuilt.
func NetworkFingerprint() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	type entry struct {
		name  string
		addrs []string
	}
	var entries []entry
	for _, iface := range ifaces {
		if iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagUp == 0 {
			continue
		}
		as, err := iface.Addrs()
		if err != nil {
			continue
		}
		var addrs []string
		for _, a := range as {
			ip, _, err := net.ParseCIDR(a.String())
			if err != nil || ip.To4() == nil || ip.IsLoopback() {
				continue
			}
			addrs = append(addrs, a.String())
		}
		// An up interface with no IPv4 address is not a LAN path yet (Wi-Fi
		// still associating, adapter without DHCP): it changes nothing we
		// advertise, so leaving it out keeps the fingerprint stable across the
		// link-up/dhcp-lease handshake.
		if len(addrs) == 0 {
			continue
		}
		sort.Strings(addrs)
		entries = append(entries, entry{name: iface.Name, addrs: addrs})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].name < entries[j].name })

	var b strings.Builder
	for _, e := range entries {
		b.WriteString(e.name)
		b.WriteByte('=')
		b.WriteString(strings.Join(e.addrs, ","))
		b.WriteByte(';')
	}
	// Two adapters can both be up while the default route flips between them
	// (Wi-Fi to Ethernet): the interface set is unchanged but the address we
	// should advertise is not. The routed source address catches that.
	b.WriteString("src=")
	b.WriteString(routedIPv4())
	return b.String()
}

// routedIPv4 returns the local IPv4 address the kernel would use as the source
// for an outbound route. A UDP dial performs the route lookup without sending
// a packet, and failing (no default route - an isolated LAN) is normal: the
// caller falls back to the interface scan elsewhere. Unlike PreferredIP this
// never logs, so it is safe to call from a polling loop.
func routedIPv4() string {
	conn, err := net.Dial("udp4", "8.8.8.8:53")
	if err != nil {
		return ""
	}
	defer conn.Close()
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || addr.IP == nil || addr.IP.IsLoopback() {
		return ""
	}
	if ip4 := addr.IP.To4(); ip4 != nil {
		return ip4.String()
	}
	return ""
}

// NetworkWatcher polls NetworkFingerprint and reports layout changes. It is a
// struct (not a free function) so the fingerprint source and the reaction are
// injectable: the change has to be testable without touching the machine's
// real interfaces.
type NetworkWatcher struct {
	// Interval between polls. Default 5s.
	Interval time.Duration
	// Fingerprint returns the current layout summary. Default NetworkFingerprint.
	Fingerprint func() string
	// OnChange is called with the previous and current fingerprint whenever the
	// layout differs from the last poll. It is called from the watcher
	// goroutine: it must not block for long.
	OnChange func(prev, cur string)
}

// Run polls until ctx is cancelled. It never fires OnChange for the initial
// fingerprint (the state the process was started in is what all the startup
// derivations are already built from) and never fires twice for the same
// layout.
func (w *NetworkWatcher) Run(ctx context.Context) {
	interval := w.Interval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	fingerprint := w.Fingerprint
	if fingerprint == nil {
		fingerprint = NetworkFingerprint
	}
	last := fingerprint()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cur := fingerprint()
			if cur == last {
				continue
			}
			prev := last
			last = cur
			debug.Log("a2a.netwatch", "network layout changed: %q -> %q", prev, cur)
			if w.OnChange != nil {
				// A panicking reaction must not kill the watcher: safego logs the
				// panic and the next tick still runs, instead of silently losing
				// network-change recovery for the rest of the process lifetime.
				func() {
					defer safego.Recover("a2a.netwatch.OnChange")
					w.OnChange(prev, cur)
				}()
			}
		}
	}
}

// Start runs the watcher in the background until ctx is cancelled or the
// returned stop function is called. The stop function cancels the context and
// waits for the watcher goroutine (including an in-flight OnChange) to return,
// so a caller tearing down the servers and reactions it points at can call it
// first instead of racing with a tick.
func (w *NetworkWatcher) Start(ctx context.Context) (stop func()) {
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	safego.Go("a2a.netwatch", func() {
		defer close(done)
		w.Run(runCtx)
	})
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
}

// RenewAfterNetworkChange refreshes the two a2a halves that carry our address:
// the server's advertised endpoint (agent-card URL) and the registry's self
// instance, roster entry and mDNS advertisement. It returns the endpoint after
// the refresh and whether it changed.
func RenewAfterNetworkChange(srv *Server, reg *Registry) (string, bool) {
	var ep string
	var changed bool
	if srv != nil {
		ep, changed = srv.RefreshEndpoint()
		if changed && reg != nil {
			reg.UpdateSelfEndpoint(ep)
		}
	}
	if reg != nil {
		reg.Reannounce()
	}
	return ep, changed
}
