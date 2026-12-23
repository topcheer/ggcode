package tui2

import (
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

func TestIMPanelHintMatchesEnterBinding(t *testing.T) {
	if got := imPanelActionForKey("enter"); got != "mute" {
		t.Fatalf("Enter is bound to %q, want mute", got)
	}
	sh := &Shell{}
	hint := sh.imPanelHintText(2, 3)
	if !strings.Contains(hint, "enter mute/unmute") {
		t.Fatalf("hint %q does not advertise the Enter mute/unmute binding", hint)
	}
	if strings.Contains(hint, "enter edit") {
		t.Fatalf("hint %q advertises edit for Enter, but Enter mutes", hint)
	}
	for _, kb := range imPanelKeybinds {
		if kb.action == "" || kb.hint == "" {
			t.Fatalf("keybind %+v is incomplete", kb)
		}
		if got := imPanelActionForKey(kb.key); got != kb.action {
			t.Fatalf("key %q dispatched %q, want %q", kb.key, got, kb.action)
		}
		if !strings.Contains(hint, kb.hint) {
			t.Fatalf("hint %q missing binding %q", hint, kb.hint)
		}
	}
}

func TestIMMuteToastTextUsesResultingState(t *testing.T) {
	cases := []struct {
		muted bool
		want  string
	}{
		{muted: true, want: "Muted slack-main"},
		{muted: false, want: "Unmuted slack-main"},
	}
	for _, tc := range cases {
		if got := imMuteToastText("slack-main", tc.muted); got != tc.want {
			t.Fatalf("imMuteToastText(muted=%t) = %q, want %q", tc.muted, got, tc.want)
		}
	}
}

func TestIMToggleToastTextUsesResultingState(t *testing.T) {
	cases := []struct {
		enabled bool
		want    string
	}{
		{enabled: true, want: "Enabled slack-main"},
		{enabled: false, want: "Disabled slack-main"},
	}
	for _, tc := range cases {
		if got := imToggleToastText("slack-main", tc.enabled); got != tc.want {
			t.Fatalf("imToggleToastText(enabled=%t) = %q, want %q", tc.enabled, got, tc.want)
		}
	}
}

// TestIMPanelActionToastsResultingState reproduces the inverted toast: the
// panel used to inspect the adapter state captured before the toggle, so
// unmuting a muted adapter announced "Muted" (and vice versa).
func TestIMPanelActionToastsResultingState(t *testing.T) {
	sim := newSim(t, 90, 24)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	muted := true
	enabled := true
	sh := New(Options{
		App: app, SessionName: "im-toast", Backend: &fakeBackend{info: SessionInfo{WorkingDir: "/ws"}},
		IMProvider: func() []IMAdapterInfo {
			mu.Lock()
			defer mu.Unlock()
			return []IMAdapterInfo{{Name: "slack-main", Platform: "slack", Enabled: enabled, Muted: muted, Status: "ok"}}
		},
		OnIMAction: func(action, name string) (int, error) {
			mu.Lock()
			defer mu.Unlock()
			switch action {
			case "mute":
				muted = !muted
			case "toggle":
				enabled = !enabled
			}
			return 1, nil
		},
	})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	lastToast := func() string {
		records := sh.toastHistorySnapshot()
		if len(records) == 0 {
			return ""
		}
		return records[0].Message
	}

	// Muted adapter + mute action => unmuted, must not announce "Muted".
	uiEval(t, app, func() bool { sh.imPanelAction("mute", "slack-main"); return true })
	if got := lastToast(); got != "Unmuted slack-main" {
		t.Fatalf("toast after unmuting = %q, want %q", got, "Unmuted slack-main")
	}
	uiEval(t, app, func() bool { sh.imPanelAction("mute", "slack-main"); return true })
	if got := lastToast(); got != "Muted slack-main" {
		t.Fatalf("toast after muting = %q, want %q", got, "Muted slack-main")
	}

	// Enabled adapter + toggle => disabled, must not announce "Enabled".
	uiEval(t, app, func() bool { sh.imPanelAction("toggle", "slack-main"); return true })
	if got := lastToast(); got != "Disabled slack-main" {
		t.Fatalf("toast after disabling = %q, want %q", got, "Disabled slack-main")
	}
	uiEval(t, app, func() bool { sh.imPanelAction("toggle", "slack-main"); return true })
	if got := lastToast(); got != "Enabled slack-main" {
		t.Fatalf("toast after enabling = %q, want %q", got, "Enabled slack-main")
	}
}
