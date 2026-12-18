package tool

import (
	"context"
	"net"
	"testing"
)

// TestSSRFBlocksCGNATAndReservedRanges pins the non-public ranges the private
// table must cover beyond RFC1918 and link-local: the CGNAT block that hosts
// cloud metadata services (Alibaba 100.100.100.200), IETF protocol assignments,
// benchmarking, documentation, the reserved / broadcast tail and the IPv6
// specials. Both guards must refuse them (literal host and DNS answer); public
// addresses outside those blocks stay allowed.
func TestSSRFBlocksCGNATAndReservedRanges(t *testing.T) {
	blocked := []string{
		"100.100.100.200", // Alibaba Cloud metadata
		"100.64.0.1", "100.127.255.254",
		"192.0.0.8",
		"192.0.2.1", "198.51.100.1", "203.0.113.1",
		"198.18.0.1", "198.19.255.254",
		"240.0.0.1", "255.255.255.255",
		"::ffff:100.100.100.200", // IPv4-mapped CGNAT
		"::", "100::1", "2001:db8::1", "2002:6464:64c8::1",
	}
	for _, ip := range blocked {
		if !isPrivateIP(net.ParseIP(ip)) {
			t.Errorf("non-public IP %s not blocked", ip)
		}
		if !isPrivateHost(ip) {
			t.Errorf("non-public host %s not blocked", ip)
		}
	}
	allowed := []string{
		"8.8.8.8", "1.1.1.1",
		"100.63.255.255", "100.128.0.1", // neighbours of the CGNAT block
		"198.20.0.1", "239.255.255.255",
		"2606:4700::1111",
	}
	for _, ip := range allowed {
		if isPrivateIP(net.ParseIP(ip)) {
			t.Errorf("public IP %s wrongly blocked", ip)
		}
	}

	// A hostname whose record sits in the CGNAT block is refused before the
	// dialer runs, so the metadata service is not reachable by name either.
	lookup := func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("100.100.100.200")}}, nil
	}
	if _, err := resolvePublicDialAddress(context.Background(), "metadata.example", "80", lookup); err == nil {
		t.Error("resolvePublicDialAddress allowed a CGNAT answer (Alibaba metadata reachable)")
	}
	if err := rejectIfHostResolvesPrivate(context.Background(), "metadata.example", lookup); err == nil {
		t.Error("rejectIfHostResolvesPrivate allowed a CGNAT answer")
	}
}
