// resolve regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"encoding/json"
	"strings"
	"testing"
)

// ---- from zz_issue2598_test.go ----

func TestIssue2598_FKeysResolveToEscapeSeq(t *testing.T) {
	want := map[string]string{
		"f1": "\x1bOP", "f2": "\x1bOQ", "f3": "\x1bOR", "f4": "\x1bOS",
		"f5": "\x1b[15~", "f6": "\x1b[17~", "f7": "\x1b[18~", "f8": "\x1b[19~",
		"f9": "\x1b[20~", "f10": "\x1b[21~", "f11": "\x1b[23~", "f12": "\x1b[24~",
	}
	for key, seq := range want {
		got, ok := kittyKeyEscapeSeq(key)
		if !ok || got != seq {
			t.Errorf("kittyKeyEscapeSeq(%q) = %q,%v want %q,true", key, got, ok, seq)
		}
	}

	if _, ok := kittyKeyEscapeSeq("zoom"); ok {
		t.Error("unknown key must stay unmapped")
	}
}

func TestIssue2598_SendTextArgsCarrySeparator(t *testing.T) {
	args := kittySendTextArgs(0, "--help")
	want := []string{"send-text", "--", "--help"}
	if strings.Join(args, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("args = %v, want %v", args, want)
	}
	args = kittySendTextArgs(7, "plain text")
	want = []string{"send-text", "--match=id:7", "--", "plain text"}
	if strings.Join(args, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("args with match = %v, want %v", args, want)
	}
}

// ---- from zz_issue4854_test.go ----

func newTestBrowserRefs() *Browser {
	return &Browser{refs: newBrowserRefRegistry()}
}

func TestIssue4854_RefRegistryStoreResolveInvalidate(t *testing.T) {
	b := newTestBrowserRefs()
	key := browserRefKey("default", "default")
	if _, ok := b.refs.resolve(key, "@e1"); ok {
		t.Fatal("empty registry must not resolve refs")
	}
	b.refs.store(key, []browserRefEntry{
		{Ref: "@e1", Role: "link", Name: "Sign in", Selector: "body > a:nth-of-type(1)"},
		{Ref: "@e2", Role: "button", Name: "Submit", Selector: "body > button:nth-of-type(1)"},
	})
	got, ok := b.refs.resolve(key, "@e2")
	if !ok || got.Selector != "body > button:nth-of-type(1)" || got.Role != "button" {
		t.Fatalf("resolve @e2 = %+v ok=%v", got, ok)
	}

	b.refs.store(key, []browserRefEntry{
		{Ref: "@e1", Role: "link", Name: "Sign in", Selector: "body > a:nth-of-type(1)"},
	})
	if _, ok := b.refs.resolve(key, "@e1"); !ok {
		t.Fatal("@e1 must resolve from the latest snapshot")
	}
	if _, ok := b.refs.resolve(key, "@e2"); ok {
		t.Fatal("@e2 belonged to the superseded snapshot - must not resolve")
	}

	b.refs.invalidate(key)
	if b.refs.hasRefs(key) {
		t.Fatal("invalidate must drop the tab snapshot")
	}
}

func TestIssue4854_ResolveSelectorArgCSSPassthroughAndRefResolution(t *testing.T) {
	b := newTestBrowserRefs()

	for _, css := range []string{"button.submit", "#login-form", "a[href*=\"github\"]", ""} {
		got, ok := b.resolveSelectorArg("default", "default", css)
		if !ok || got != css {
			t.Fatalf("CSS passthrough %q -> (%q,%v)", css, got, ok)
		}
	}

	if _, ok := b.resolveSelectorArg("default", "default", "@e3"); ok {
		t.Fatal("ref without snapshot must fail resolution")
	}
	b.refs.store(browserRefKey("default", "default"), []browserRefEntry{
		{Ref: "@e3", Role: "textbox", Name: "Email", Selector: "body > form > input:nth-of-type(2)"},
	})
	got, ok := b.resolveSelectorArg("default", "default", "@e3")
	if !ok || got != "body > form > input:nth-of-type(2)" {
		t.Fatalf("@e3 resolution = (%q,%v)", got, ok)
	}

	if _, ok := b.resolveSelectorArg("default", "other-tab", "@e3"); ok {
		t.Fatal("refs are per-tab; cross-tab resolution must fail")
	}
}

func TestIssue4854_RenderRefTree(t *testing.T) {
	out := renderRefTree([]browserRefEntry{
		{Ref: "@e1", Role: "link", Name: "Docs", Selector: "body > a:nth-of-type(1)"},
		{Ref: "@e2", Role: "button", Name: "Get started", Selector: "body > button"},
	})
	if !strings.Contains(out, "Snapshot: 2 elements (refs valid until navigation)") {
		t.Fatalf("header missing: %q", out)
	}
	if !strings.Contains(out, `@e1 link "Docs"`) || !strings.Contains(out, `@e2 button "Get started"`) {
		t.Fatalf("ref lines malformed:\n%s", out)
	}
}

func TestIssue4854_FormatClickBlockedNamesCoveringElement(t *testing.T) {
	cases := []struct {
		res  browserClickPrecheckResult
		want string
	}{
		{browserClickPrecheckResult{OK: false, Reason: "covered", By: `div#consent.banner "Accept all cookies?"`}, "covered by <div#consent.banner"},
		{browserClickPrecheckResult{OK: false, Reason: "hidden"}, "hidden (display:none"},
		{browserClickPrecheckResult{OK: false, Reason: "disabled"}, "disabled"},
		{browserClickPrecheckResult{OK: false, Reason: "out-of-viewport"}, "could not be scrolled into the viewport"},
		{browserClickPrecheckResult{OK: false, Reason: "not-found"}, "matches no element"},
	}
	for i, c := range cases {
		msg := formatClickBlocked("button.go", &c.res)
		if !strings.Contains(msg, c.want) {
			t.Fatalf("case %d: %q missing %q", i, msg, c.want)
		}
	}
	if formatClickBlocked("x", nil) != "" {
		t.Fatal("nil verdict must format empty (no block on probe error)")
	}
}

func TestIssue4854_PrecheckJSVerdictDecode(t *testing.T) {

	verdict := `{"ok":false,"reason":"covered","by":"div#overlay \"Accept\""}`
	var res browserClickPrecheckResult
	if err := json.Unmarshal([]byte(verdict), &res); err != nil {
		t.Fatal(err)
	}
	if res.OK || res.Reason != "covered" || !strings.Contains(res.By, "div#overlay") {
		t.Fatalf("decode = %+v", res)
	}
	if !strings.Contains(precheckClickJS("button.go"), `"button.go"`) {
		t.Fatal("precheck JS must embed the selector")
	}
	if !strings.Contains(browserSnapshotJS, "nth-of-type") {
		t.Fatal("snapshot JS must build structural CSS paths")
	}
}
