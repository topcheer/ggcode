package tool

import (
	"strings"
	"testing"
	"time"
)

func TestDesktopObserveHeaderNoChangeHint(t *testing.T) {
	click := desktopParams{Action: "click", X: 412, Y: 88}
	hdr := desktopObserveHeader(click, settleOutcome{Waited: 380 * time.Millisecond, Tracked: true, Changed: false})
	if !strings.Contains(hdr, "Observed 380ms after click") {
		t.Errorf("header lacks the observed line: %q", hdr)
	}
	if !strings.Contains(hdr, "no visible screen change - verify the target position") {
		t.Errorf("header lacks the no-change hint: %q", hdr)
	}

	// A detected reaction carries no hint.
	hdr = desktopObserveHeader(click, settleOutcome{Waited: 120 * time.Millisecond, Tracked: true, Changed: true})
	if strings.Contains(hdr, "no visible screen change") {
		t.Errorf("changed settle still shows the hint: %q", hdr)
	}

	// Without change tracking (legacy fixed wait / non-native platform) there
	// is no evidence of a miss, so no hint either.
	hdr = desktopObserveHeader(click, settleOutcome{Waited: 400 * time.Millisecond})
	if strings.Contains(hdr, "no visible screen change") {
		t.Errorf("untracked settle shows the hint: %q", hdr)
	}

	// Actions where a silent no-op is normal (scroll, move, type) get no hint.
	for _, action := range []string{"scroll", "move", "type", "scroll"} {
		p := desktopParams{Action: action}
		hdr = desktopObserveHeader(p, settleOutcome{Tracked: true, Changed: false})
		if strings.Contains(hdr, "no visible screen change") {
			t.Errorf("%s with no change shows the hint: %q", action, hdr)
		}
	}
}

func TestDesktopSuspiciousNoChange(t *testing.T) {
	cases := []struct {
		name string
		p    desktopParams
		want bool
	}{
		{"click", desktopParams{Action: "click"}, true},
		{"double_click", desktopParams{Action: "double_click"}, true},
		{"right_click", desktopParams{Action: "right_click"}, true},
		{"key_press return", desktopParams{Action: "key_press", Text: "return"}, true},
		{"key_combo cmd+enter", desktopParams{Action: "key_combo", Text: "cmd+enter"}, true},
		{"key_combo cmd+c", desktopParams{Action: "key_combo", Text: "cmd+c"}, false},
		{"scroll", desktopParams{Action: "scroll"}, false},
		{"type", desktopParams{Action: "type", Text: "hello"}, false},
		{"move", desktopParams{Action: "move"}, false},
	}
	for _, c := range cases {
		if got := desktopSuspiciousNoChange(c.p); got != c.want {
			t.Errorf("%s: desktopSuspiciousNoChange = %v, want %v", c.name, got, c.want)
		}
	}
}
