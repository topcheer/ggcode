package a2a

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"
)

// An explicit a2a.interfaces list is authoritative: when none of the listed
// adapters is usable the resolver must return an empty non-nil slice (mDNS
// stays silent) instead of widening to the default-route adapter, which can be
// a VPN or bridge the operator excluded.
func TestResolveInterfacesNeverWidensExplicitList(t *testing.T) {
	got := ResolveInterfaces([]string{"ggcode-no-such-iface0"})
	if got == nil {
		t.Fatal("explicit list fell back to the auto path (nil advertises every IP)")
	}
	if len(got) != 0 {
		t.Fatalf("explicit list with only unknown names returned %v, want empty", got)
	}
}

func TestIsUsableIPv4FiltersUnadvertisableAddresses(t *testing.T) {
	cases := []struct {
		ip   string
		want bool
	}{
		{"192.168.1.20", true},
		{"10.0.0.7", true},
		{"169.254.13.7", false}, // APIPA after a failed DHCP lease
		{"127.0.0.1", false},
		{"0.0.0.0", false},
		{"224.0.0.251", false},
		{"fe80::1", false},
		{"::1", false},
		{"not-an-ip", false},
	}
	for _, c := range cases {
		if got := isUsableIPv4(net.ParseIP(c.ip)); got != c.want {
			t.Fatalf("isUsableIPv4(%s) = %v, want %v", c.ip, got, c.want)
		}
	}
}

// A configured interface list with no usable adapter must leave mDNS silent
// instead of advertising a different adapter; the failed start is remembered so
// the registry tick can retry it.
func TestMDNSExplicitUnusableInterfacesStaySilent(t *testing.T) {
	svc := &mdnsService{serviceType: mDNSServiceType, reach: map[string]endpointReach{}}
	err := svc.start(InstanceInfo{ID: "self-silent", Endpoint: "http://192.0.2.123:7811"}, []string{"ggcode-no-such-iface0"})
	if err == nil {
		t.Fatal("start succeeded with no usable configured interface")
	}
	svc.mu.Lock()
	server, browser, retry := svc.server, svc.browser, svc.retryInfo
	svc.mu.Unlock()
	if server != nil || browser != nil {
		t.Fatal("mDNS advertised although every configured interface is unusable")
	}
	if retry == nil {
		t.Fatal("failed start was not recorded for retry")
	}
	// stop must clear the retry state so an unregistered service never
	// resurrects on the next background tick.
	svc.stop()
	svc.mu.Lock()
	cleared := svc.retryInfo == nil
	svc.mu.Unlock()
	if !cleared {
		t.Fatal("stop left the failed-start retry state behind")
	}
}

// Start's stop function cancels and waits for the watcher goroutine, and a
// panicking reaction must not kill the watcher loop.
func TestNetworkWatcherStartStopsAndSurvivesPanic(t *testing.T) {
	var mu sync.Mutex
	seq := []string{"a", "b", "c", "d"}
	seen := make(chan string, 4)
	w := &NetworkWatcher{
		Interval: 5 * time.Millisecond,
		Fingerprint: func() string {
			mu.Lock()
			defer mu.Unlock()
			v := seq[0]
			if len(seq) > 1 {
				seq = seq[1:]
			}
			return v
		},
		OnChange: func(prev, cur string) {
			seen <- cur
			if cur == "b" {
				panic("reaction panicked")
			}
		},
	}
	stop := w.Start(context.Background())
	var got []string
	deadline := time.After(3 * time.Second)
	for len(got) < 3 {
		select {
		case v := <-seen:
			got = append(got, v)
		case <-deadline:
			t.Fatalf("watcher stopped after %v (a panic in OnChange must not kill the loop)", got)
		}
	}
	stop()
	select {
	case v := <-seen:
		t.Fatalf("OnChange %q ran after stop returned", v)
	case <-time.After(30 * time.Millisecond):
	}
}
