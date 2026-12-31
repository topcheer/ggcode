// skips regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/restart"
)

// ---- from zz_d4_errcode_test.go ----

// #5209 D4: structured errcode prefixes for browser + desktop_control
// (narrow starting point per verdict ④). Acceptance: every category has a
// pin (prefix present + semantic routing correct), annotation is idempotent
// (browserActionFailure output keeps exactly one code), and non-error
// results - including D1-D3 degradation paths - pass through untouched.

func TestAnnotateErrcodeCategoryRouting(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    browserErrCode
	}{
		{"not-found", `no element matches selector ".x"`, browserErrElementNotFound},
		{"not-found-desktop", `No UI element found matching "Login"`, browserErrElementNotFound},
		{"not-visible", "click blocked: \".x\" is hidden (display:none...)", browserErrElementNotVisible},
		{"not-visible-covered", "click blocked: the click point on \".x\" is covered by <div#banner>", browserErrElementNotVisible},
		{"not-visible-hijack", "focus hijacked between focus and typing; active element is <input#q>", browserErrElementNotVisible},
		{"ambiguous", `selector ".x" matches 3 elements with no unique visible one (top candidates: ...)`, browserErrAmbiguous},
		{"ambiguous-d1", `type: unique visible match for ".x" is document-order match #2`, browserErrAmbiguous},
		{"timeout", "wait timed out after 10s: context deadline exceeded", browserErrTimeout},
		{"timeout-d2", "[timeout: budget exhausted] some iframes were skipped", browserErrTimeout},
		{"invalid-arg", `unknown action: snapshot2`, browserErrInvalidArg},
		{"invalid-arg-desktop", `unknown button "top" (left, right, middle)`, browserErrInvalidArg},
		{"chrome-unavailable", "chrome executable not found", browserErrChromeUnavailable},
		{"nav-refused", "connection refused", browserErrNavRefused},
		{"unknown-fallback", "some novel failure mode", browserErrUnknown},
	}
	for _, tc := range cases {
		r := annotateErrcode(Result{IsError: true, Content: tc.content})
		if !strings.HasPrefix(r.Content, "[error_code="+string(tc.want)+"]") {
			t.Errorf("%s: prefix = %.40s..., want [error_code=%s]", tc.name, r.Content, tc.want)
		}
		if !strings.Contains(r.Content, tc.content) {
			t.Errorf("%s: original message body not preserved", tc.name)
		}
	}
}

func TestAnnotateErrcodeIdempotent(t *testing.T) {
	// browserActionFailure output already carries a code: exactly one
	// prefix must remain, message body byte-identical.
	already := "click failed [error_code=TIMEOUT]: context deadline exceeded\noperation timed out - raise wait_timeout or verify the page finished loading"
	out := annotateErrcode(Result{IsError: true, Content: already})
	if out.Content != already {
		t.Errorf("idempotency broken:\nin:  %s\nout: %s", already, out.Content)
	}
	if strings.Count(out.Content, "[error_code=") != 1 {
		t.Errorf("expected exactly one code marker, got %d", strings.Count(out.Content, "[error_code="))
	}
}

// Degradation chains must not regress: D1-D3 probe-transport failures
// degrade to legacy SUCCESS paths - those are non-error Results and must
// pass through verbatim (no prefix, no hint).
func TestAnnotateErrcodeSkipsNonErrors(t *testing.T) {
	ok := Result{Content: "Clicked: .btn\nCurrent URL: https://example.com"}
	got := annotateErrcode(ok)
	if got.IsError != ok.IsError || got.Content != ok.Content {
		t.Errorf("non-error result mutated: %+v", got)
	}
	if strings.Contains(got.Content, "[error_code=") {
		t.Error("non-error result must not carry an errcode prefix")
	}
}

func TestAnnotateErrcodeAppendsHint(t *testing.T) {
	r := annotateErrcode(Result{IsError: true, Content: `selector ".a" matches 2 elements with no unique visible one`})
	if !strings.Contains(r.Content, "@eN") {
		t.Errorf("AMBIGUOUS hint missing @eN guidance:\n%s", r.Content)
	}
}

// ---- from zz_issue5753_test.go ----

// zz_issue5753_test.go pins the arm-time half of the restart handshake: the
// OK receipt must stamp the durable arm record (target identity + sha) and
// say in-band that the outcome is verified post-restart, not by this receipt.

type issue5753Requester struct {
	called    bool
	execPath  string
	debugMode bool
}

func (f *issue5753Requester) RequestRestart(reason string, debugMode bool) {
	f.called = true
	f.debugMode = debugMode
}

func (f *issue5753Requester) ExecTargetPath() string     { return f.execPath }
func (f *issue5753Requester) ExecTargetRevision() string { return "" }

func TestIssue5753ArmStampsDurableRecord(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GGCODE_RESTART_ARM_DIR", dir)
	target := filepath.Join(t.TempDir(), "ggcode-new")
	if err := os.WriteFile(target, []byte("staged new binary for #5753"), 0o755); err != nil {
		t.Fatal(err)
	}

	req := &issue5753Requester{execPath: target}
	rt := &RestartTool{Requester: req}
	res, err := rt.Execute(context.Background(), json.RawMessage(`{"reason":"binary updated to 145acc13c7c6"}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("unexpected error result: %s", res.Content)
	}
	if !req.called {
		t.Error("RequestRestart was not called")
	}

	// The receipt must be honest about intent-vs-outcome (#5753 ask).
	if !strings.Contains(res.Content, "Outcome handshake (#5753)") {
		t.Errorf("receipt must describe the outcome handshake: %s", res.Content)
	}
	if !strings.Contains(res.Content, "ARMED-BUT-NOT-EXECUTED") {
		t.Errorf("receipt must name the failure alarm it will raise: %s", res.Content)
	}
	if !strings.Contains(res.Content, "This OK certifies the ARMING") {
		t.Errorf("receipt must not certify the exec outcome itself: %s", res.Content)
	}

	// The durable record must carry the target's content identity.
	rec, ok := restart.LoadArmRecord()
	if !ok {
		t.Fatal("arm record was not written at arm time")
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if rec.SHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("record sha = %s, want sha256 of target bytes", rec.SHA256)
	}
	if rec.TargetPath != target || rec.Reason != "binary updated to 145acc13c7c6" {
		t.Errorf("record target/reason mismatch: %+v", rec)
	}
}

func TestIssue5753ArmWithoutExecTargetSkipsRecord(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GGCODE_RESTART_ARM_DIR", dir)

	rt := &RestartTool{Requester: &issue5753Requester{}}
	res, err := rt.Execute(context.Background(), json.RawMessage(`{"reason":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("unexpected error result: %s", res.Content)
	}
	if strings.Contains(res.Content, "Outcome handshake (#5753)") {
		t.Errorf("no exec target: handshake note must be absent: %s", res.Content)
	}
	if _, ok := restart.LoadArmRecord(); ok {
		t.Error("no exec target: no arm record must be written")
	}
}
