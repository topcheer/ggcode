package main

import (
	"testing"

	"github.com/topcheer/ggcode/internal/im"
)

// The IM config is global, so a QQ adapter bound in another workspace must
// not be started from this seat just to mint a share link (#6168).
func TestQQBindingOwnedElsewhere(t *testing.T) {
	bindings := []im.ChannelBinding{
		{Platform: im.PlatformQQ, Adapter: "ggid", TargetID: "ggid"},                        // pre-binding, no workspace yet
		{Platform: im.PlatformQQ, Adapter: "ggid01", Workspace: "/Volumes/new/ggai/moneta"}, // owned by another workspace
		{Platform: im.PlatformQQ, Adapter: "mine", Workspace: "/tmp/ws"},                    // ours
		{Platform: im.PlatformTelegram, Adapter: "tg", Workspace: "/elsewhere"},             // another adapter
	}
	cases := []struct {
		name    string
		adapter string
		want    string
		owned   bool
	}{
		{name: "pre-binding without a workspace is not owned", adapter: "ggid", want: "", owned: false},
		{name: "bound in another workspace", adapter: "ggid01", want: "/Volumes/new/ggai/moneta", owned: true},
		{name: "bound here", adapter: "mine", want: "", owned: false},
		{name: "never bound", adapter: "none", want: "", owned: false},
	}
	for _, tc := range cases {
		owner, owned := qqBindingOwnedElsewhere(bindings, tc.adapter, "/tmp/ws/")
		if owned != tc.owned || owner != tc.want {
			t.Fatalf("%s: qqBindingOwnedElsewhere(%q) = %q, %v; want %q, %v", tc.name, tc.adapter, owner, owned, tc.want, tc.owned)
		}
	}
}
