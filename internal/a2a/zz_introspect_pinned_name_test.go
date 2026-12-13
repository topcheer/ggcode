package a2a

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// `list` prints every seat as "name:port" (burrow:61400). That name has to
// work as a target: it used to be read as the HOST "burrow" and die on a DNS
// lookup, although the roster knew exactly which instance it named.
func TestIntrospectToolPinnedNameResolvesThroughRoster(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"schema":"v3","taken_at":"t","depth":"brief","status":{"mode":"idle"}}}`)
	}))
	defer ts.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(ts.URL, "http://"))
	roster := []InstanceInfo{{
		ID: "b-1", Workspace: filepath.Join(t.TempDir(), "burrow"), Endpoint: ts.URL, Status: "ready", LastSeen: time.Now().Unix(),
	}}

	for _, target := range []string{"burrow:" + port, "Burrow:" + port, "http://burrow:" + port} {
		out, err := crossWorkspaceTool(t, "/lan/self", roster).Execute(context.Background(), mustJSON(t, map[string]any{
			"target": target, "depth": "brief",
		}))
		if err != nil {
			t.Fatalf("target %q: %v", target, err)
		}
		if out.IsError {
			t.Fatalf("target %q should resolve through the roster: %s", target, out.Content)
		}
		if !strings.HasPrefix(out.Content, "Peer context: "+target+" (") || !strings.Contains(out.Content, "/burrow)") {
			t.Fatalf("target %q: snapshot should carry the pinned name and the peer's workspace, got: %.160s", target, out.Content)
		}
	}
}

func TestFindPinnedInstance(t *testing.T) {
	now := time.Now().Unix()
	live := InstanceInfo{ID: "b-live", Workspace: "/lan/burrow", Endpoint: "http://10.0.0.2:61400", LastSeen: now}
	stale := InstanceInfo{ID: "b-stale", Workspace: "/lan/burrow", Endpoint: "http://10.0.0.9:61400", LastSeen: now - 300}
	mirror := InstanceInfo{ID: "b-mirror", Workspace: "/lan/burrow", Endpoint: "http://10.0.0.2:61400", LastSeen: now - 60}
	roster := []InstanceInfo{stale, mirror, live}

	cases := []struct {
		target string
		want   string // instance ID, "" for none
	}{
		{"burrow:61400", "b-live"},
		{"BURROW:61400", "b-live"},
		{"http://burrow:61400", "b-live"},
		{"10.0.0.2:61400", "b-live"},
		{"http://10.0.0.2:61400", "b-live"},
		{"b-stale", "b-stale"},
		{"burrow:9999", ""},
		{"nosuch:61400", ""},
		{"burrow", ""},
		{"", ""},
	}
	for _, tc := range cases {
		got := FindPinnedInstance(roster, tc.target)
		if tc.want == "" {
			if got != nil {
				t.Errorf("FindPinnedInstance(%q) = %s, want nil", tc.target, got.ID)
			}
			continue
		}
		if got == nil || got.ID != tc.want {
			t.Errorf("FindPinnedInstance(%q) = %+v, want %s", tc.target, got, tc.want)
		}
	}
	if FindPinnedInstance(nil, "burrow:61400") != nil {
		t.Error("an empty roster must resolve nothing")
	}
}
