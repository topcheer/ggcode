// resolves regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
)

// ---- from zz_issue2165_test.go ----

func TestRejectIfHostResolvesPrivate(t *testing.T) {

	err := rejectIfHostResolvesPrivate(context.Background(), "x.corp.example.com",
		func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("10.1.2.3")}}, nil
		})
	if err == nil {
		t.Fatal("private A record must be rejected on the proxy path")
	}

	err = rejectIfHostResolvesPrivate(context.Background(), "mixed.example.com",
		func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}, {IP: net.ParseIP("192.168.0.1")}}, nil
		})
	if err == nil {
		t.Fatal("any private IP in the record set must reject")
	}

	err = rejectIfHostResolvesPrivate(context.Background(), "ok.example.com",
		func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		})
	if err != nil {
		t.Fatalf("public A record must pass: %v", err)
	}

	err = rejectIfHostResolvesPrivate(context.Background(), "unresolvable.example.com",
		func(context.Context, string) ([]net.IPAddr, error) {
			return nil, &net.DNSError{Err: "no such host"}
		})
	if err != nil {
		t.Fatalf("lookup failure must not reject: %v", err)
	}

	err = rejectIfHostResolvesPrivate(context.Background(), "10.0.0.1", nil)
	if err != nil {
		t.Fatalf("literal IP must be deferred to isPrivateHost: %v", err)
	}
}

// ---- from zz_issue2793_test.go ----

const issue2793Source = "skill_portable.go"

func issue2793ReadSource(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(issue2793Source)
	if err != nil {
		t.Skipf("source layout changed, cannot read %s: %v", issue2793Source, err)
	}
	return string(b)
}

func TestIssue2793_DialContextGuardPinned(t *testing.T) {
	src := issue2793ReadSource(t)
	if !strings.Contains(src, "resolvePublicDialAddress(dialCtx, host, port, net.DefaultResolver.LookupIPAddr)") {
		t.Fatal("#2793: openSkillSource no longer routes dials through resolvePublicDialAddress - the rebinding TOCTOU and redirect-dial gap would reopen")
	}
	if !strings.Contains(src, "base.DialContext = func(") {
		t.Fatal("#2793: the custom DialContext install is gone")
	}
}

func TestIssue2793_PrecheckFailsClosed(t *testing.T) {
	src := issue2793ReadSource(t)
	if strings.Contains(src, "lerr == nil") {
		t.Fatal("#2793: fail-open pre-check pattern (`lerr == nil` guard) is back - SERVFAIL would bypass the guard")
	}
	if !strings.Contains(src, "cannot resolve skill import host") {
		t.Fatal("#2793: the fail-closed lookup-error rejection branch is missing")
	}
}

func TestIssue2793_RedirectGuardResolvesDNS(t *testing.T) {
	src := issue2793ReadSource(t)
	if !strings.Contains(src, "rejectIfHostResolvesPrivate(req.Context(), req.URL.Hostname(), net.DefaultResolver.LookupIPAddr)") {
		t.Fatal("#2793: CheckRedirect no longer re-resolves redirect targets - a domain pointing at private IP space would pass the literal check")
	}
}
