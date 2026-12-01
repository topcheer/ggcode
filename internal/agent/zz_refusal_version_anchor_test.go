package agent

import (
	"strings"
	"testing"
)

// 2026-12-01 regression (ggops Windows store-submission): a cron prompt that
// recorded the decision "do not delete v1.3.299's submission" was mined for
// refusals. The excerpt got cut at the first dot ("do not delete v1.3") and
// the anchor regex took a single dot segment ("v1.3"), so the persisted
// refusal matched the dispatch command for v1.3.300 and blocked it.
func TestRefusalLedger_DottedVersionExcerptAndAnchorAreWhole(t *testing.T) {
	text := "do not delete v1.3.299's submission. Then dispatch store-submission for 1.3.300"
	excerpts := extractRefusals(text)
	if len(excerpts) != 1 {
		t.Fatalf("expected 1 excerpt, got %d: %q", len(excerpts), excerpts)
	}
	if got, want := excerpts[0], "do not delete v1.3.299's submission"; got != want {
		t.Fatalf("excerpt must keep the dotted token and stop at the sentence end:\n got %q\nwant %q", got, want)
	}
	targets := refusalTargets(excerpts[0])
	joined := strings.Join(targets, " ")
	if !strings.Contains(joined, "v1.3.299") {
		t.Fatalf("anchor must be the whole version token, got %q", joined)
	}
	for _, tg := range targets {
		if tg == "v1.3" {
			t.Fatalf("a single dot segment must not become an anchor, got %q", joined)
		}
	}
}

func TestRefusalLedger_VersionRefusalDoesNotBlockNeighbouringVersion(t *testing.T) {
	l := newRefusalLedger(t.TempDir())
	l.record("do not delete v1.3.299's submission", "nl", refusalKindDirect)

	dispatch := `{"command":"gh workflow run store-submission.yml --repo topcheer/ggcode --ref main -f version=1.3.300.0 -f release_notes=\"See https://github.com/topcheer/ggcode/releases/tag/v1.3.300\""}`
	if msg := l.checkBlocked("run_command", dispatch); msg != "" {
		t.Fatalf("dispatch for v1.3.300 must not be blocked by a v1.3.299 refusal, got: %s", msg)
	}

	// the refusal still protects its own object
	if msg := l.checkBlocked("run_command", `{"command":"git tag -d v1.3.299"}`); msg == "" {
		t.Fatal("deleting v1.3.299 must still be blocked")
	}
}

func TestRefusalLedger_DotInsideFilenameKeptWhole(t *testing.T) {
	excerpts := extractRefusals("never edit release.lock. Use config instead")
	if len(excerpts) != 1 || excerpts[0] != "never edit release.lock" {
		t.Fatalf("excerpt must end at the sentence dot and keep the extension, got %q", excerpts)
	}
	if got := strings.Join(refusalTargets(excerpts[0]), " "); !strings.Contains(got, "release.lock") {
		t.Fatalf("release.lock must be an anchor, got %q", got)
	}
}

// Multi-dot tokens are one anchor too (a.b.c), not "a.b" + stray segments.
func TestRefusalLedger_MultiDotTokenIsOneAnchor(t *testing.T) {
	got := refusalTargets("don't touch build.output.dir anymore")
	joined := strings.Join(got, " ")
	if !strings.Contains(joined, "build.output.dir") {
		t.Fatalf("expected build.output.dir as a single anchor, got %q", joined)
	}
}

// The inhibit flag (set by every non-keyboard entry point: lanchat, IM,
// webchat, tunnel and - since 2026-12-01 - cron) must suppress BOTH the
// recording of new refusals and the release of existing ones for that turn.
func TestRefusalLedger_InhibitSkipsRecordAndRelease(t *testing.T) {
	l := newRefusalLedger(t.TempDir())
	l.record("don't touch internal/auth/core.go", "nl", refusalKindDirect)
	a := &Agent{refusalLedger: l}

	a.InhibitNextRefusalLedgerWrite()
	if !a.consumeRemoteRefusalInhibit() {
		t.Fatal("inhibit flag must be consumed exactly once")
	}
	if a.consumeRemoteRefusalInhibit() {
		t.Fatal("inhibit flag must not leak into the next turn")
	}
	// entry still present: nothing recorded, nothing released
	if l.checkBlocked("edit_file", `{"file_path":"internal/auth/core.go"}`) == "" {
		t.Fatal("existing refusal must survive an inhibited turn")
	}
}
