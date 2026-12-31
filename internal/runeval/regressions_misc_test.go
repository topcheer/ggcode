// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package runeval

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from zz_issue2608_interaction_test.go ----

func TestSteeringCountsMidRunUserTextNotToolResults(t *testing.T) {
	msgs := []provider.Message{
		msg("user", provider.ContentBlock{Type: "text", Text: "initial task"}),
		msg("assistant", toolUse("t1", "git_status", `{}`)),
		msg("user", toolResult("t1", "clean", false)),
		msg("user", provider.ContentBlock{Type: "text", Text: "actually also run the tests"}),
		msg("assistant", toolUse("t2", "read_file", `{"path":"a.go"}`)),
		msg("user", toolResult("t2", "ok", false)),
		msg("user", provider.ContentBlock{Type: "text", Text: "  "}),
		msg("user", provider.ContentBlock{Type: "text", Text: "focus on package b"}),
	}
	r := Evaluate(msgs, nil)
	if r.SteeringEvents != 2 {
		t.Fatalf("SteeringEvents=%d, want 2 (initial prompt, tool results, and whitespace-only excluded)", r.SteeringEvents)
	}
	if r.CorrectionSignals != 0 {
		t.Fatalf("CorrectionSignals=%d, want 0", r.CorrectionSignals)
	}
	if r.AskUserCalls != 0 {
		t.Fatalf("AskUserCalls=%d, want 0", r.AskUserCalls)
	}
}

func TestAskUserDeferralsCounted(t *testing.T) {
	msgs := []provider.Message{
		msg("user", provider.ContentBlock{Type: "text", Text: "do the thing"}),
		msg("assistant", toolUse("q1", "ask_user", `{"title":"which db"}`)),
		msg("user", toolResult("q1", "postgres", false)),
		msg("assistant", toolUse("q2", "ask_user", `{"title":"confirm"}`)),
		msg("user", toolResult("q2", "yes", false)),
		msg("assistant", provider.ContentBlock{Type: "text", Text: "done"}),
	}
	r := Evaluate(msgs, nil)
	if r.AskUserCalls != 2 {
		t.Fatalf("AskUserCalls=%d, want 2", r.AskUserCalls)
	}

	if r.SteeringEvents != 0 {
		t.Fatalf("SteeringEvents=%d, want 0", r.SteeringEvents)
	}
}

func TestCorrectionSignalsBilingualLexicon(t *testing.T) {
	msgs := []provider.Message{
		msg("user", provider.ContentBlock{Type: "text", Text: "refactor the parser"}),
		msg("assistant", provider.ContentBlock{Type: "text", Text: "refactored"}),
		msg("user", provider.ContentBlock{Type: "text", Text: "不对，保留公开 API"}),
		msg("assistant", provider.ContentBlock{Type: "text", Text: "adjusted"}),
		msg("user", provider.ContentBlock{Type: "text", Text: "that is Wrong, revert that"}),
		msg("user", provider.ContentBlock{Type: "text", Text: "neutral follow-up"}),
	}
	r := Evaluate(msgs, nil)
	if r.CorrectionSignals != 2 {
		t.Fatalf("CorrectionSignals=%d, want 2", r.CorrectionSignals)
	}
	if r.SteeringEvents != 3 {
		t.Fatalf("SteeringEvents=%d, want 3", r.SteeringEvents)
	}

	found := false
	for _, f := range r.Findings {
		if strings.Contains(f, "steer") || strings.Contains(f, "takeover") || strings.Contains(f, "correction") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected an interaction-quality finding, got %v", r.Findings)
	}

	if out := Render(r); !strings.Contains(out, "Interaction:") {
		t.Fatalf("Render missing interaction line:\n%s", out)
	}
}

// ---- from zz_issue4341_test.go ----

func TestIssue4341LargeIntegersStayDistinct(t *testing.T) {
	a := canonicalJSON(json.RawMessage(`{"id":9007199254740992}`))
	b := canonicalJSON(json.RawMessage(`{"id":9007199254740993}`))
	if a == b {
		t.Fatalf("distinct >2^53 integers must not canonicalize equal: %q == %q", a, b)
	}

	c := canonicalJSON(json.RawMessage(`{"items":[{"ts":9007199254740995}]}`))
	d := canonicalJSON(json.RawMessage(`{"items":[{"ts":9007199254740996}]}`))
	if c == d {
		t.Fatalf("nested distinct >2^53 integers must not canonicalize equal: %q == %q", c, d)
	}
}

func TestIssue4341CanonicalizationStillWorks(t *testing.T) {
	a := canonicalJSON(json.RawMessage(`{"b":2,"a":1}`))
	b := canonicalJSON(json.RawMessage(`{ "a" : 1 , "b" : 2 }`))
	if a != b {
		t.Fatalf("key-order/whitespace variants must canonicalize equal: %q != %q", a, b)
	}

	c := canonicalJSON(json.RawMessage(`{"n":42}`))
	d := canonicalJSON(json.RawMessage(`{"n":42}`))
	if c != d || c != `{"n":42}` {
		t.Fatalf("in-range integer canonical form broken: %q / %q", c, d)
	}
}

func TestIssue4341DegenerateInputs(t *testing.T) {
	if got := canonicalJSON(nil); got != "{}" {
		t.Fatalf("empty input must yield {}, got %q", got)
	}
	if got := canonicalJSON(json.RawMessage(`not-json`)); got != "not-json" {
		t.Fatalf("non-JSON input must degrade to raw string, got %q", got)
	}
}
