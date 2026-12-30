// real regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ctxpkg "github.com/topcheer/ggcode/internal/context"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_issue5698_test.go ----

// #5698: durable keyed session instructions — agent-layer pins (gate,
// bounds, replace, announce idempotency, render stability, survival).

type fakeKeyedSink5698 struct {
	events []session.InstructionEvent
	fail   error
}

func (f *fakeKeyedSink5698) AppendInstructionEvent(sessionID string, ev session.InstructionEvent) error {
	if f.fail != nil {
		return f.fail
	}
	f.events = append(f.events, ev)
	return nil
}

func newAgentWithSink5698(t *testing.T) (*Agent, *fakeKeyedSink5698) {
	t.Helper()
	mp := &mockProvider{
		chatResp: &provider.ChatResponse{
			Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "ok"}}},
		},
	}
	a := NewAgent(mp, tool.NewRegistry(), "base prompt", 5)
	sink := &fakeKeyedSink5698{}
	a.AttachKeyedInstructions("sess-a", nil, sink)
	return a, sink
}

func userActor5698() session.InstructionActor {
	return session.InstructionActor{Kind: session.InstructionActorUser, Source: "test"}
}

func countAnnounce5698(s string) int {
	return strings.Count(s, "[session-instruction changed:")
}

func TestIssue5698PutRenderStableSortedBlocks(t *testing.T) {
	a, sink := newAgentWithSink5698(t)
	if err := a.PutKeyedInstruction("zeta", "value-z", userActor5698()); err != nil {
		t.Fatalf("put zeta: %v", err)
	}
	if err := a.PutKeyedInstruction("alpha", "value-a", userActor5698()); err != nil {
		t.Fatalf("put alpha: %v", err)
	}
	if len(sink.events) != 2 {
		t.Fatalf("sink must record 2 events, got %d", len(sink.events))
	}

	block1, announced := a.renderKeyedInstructionBlocks()
	if !strings.Contains(block1, "<session-instructions>") || !strings.Contains(block1, "</session-instructions>") {
		t.Fatalf("stable wrapper framing missing: %q", block1)
	}
	if strings.Index(block1, "alpha") > strings.Index(block1, "zeta") {
		t.Errorf("blocks must render sorted by key for byte-stability")
	}
	if !strings.Contains(block1, "<instruction key=\"alpha\">") || !strings.Contains(block1, "<instruction key=\"zeta\">") {
		t.Errorf("keyed block framing missing: %q", block1)
	}
	if len(announced) != 2 {
		t.Errorf("both changed keys must carry announce bits, got %v", announced)
	}

	a.consumeKeyedInstructionAnnounce(announced)
	block2, announced2 := a.renderKeyedInstructionBlocks()
	if countAnnounce5698(block2) != 0 || len(announced2) != 0 {
		t.Errorf("announce must be consumed on emission: %q announced=%v", block2, announced2)
	}
	block3, _ := a.renderKeyedInstructionBlocks()
	if block2 != block3 {
		t.Errorf("post-consumption render must be byte-stable (cache-friendly)")
	}
}

func TestIssue5698AnnounceAtStepBoundaryExactlyOnce(t *testing.T) {
	a, _ := newAgentWithSink5698(t)
	if err := a.PutKeyedInstruction("style", "always cite issue numbers", userActor5698()); err != nil {
		t.Fatalf("put: %v", err)
	}

	cm, ok := a.contextManager.(*ctxpkg.Manager)
	if !ok {
		t.Fatalf("expected *context.Manager")
	}

	// Step boundary #1: system prompt assembly ships with exactly one
	// announce line inside the changed entry's block.
	a.maybeInjectStableSystemHead()
	sysText := systemText5698(cm.Messages())
	if countAnnounce5698(sysText) != 1 {
		t.Fatalf("exactly one announce line per change expected, got %d in %q", countAnnounce5698(sysText), sysText)
	}
	if !strings.Contains(sysText, "[session-instruction changed: key \"style\" set by user]") {
		t.Errorf("announce line must be self-describing (key + actor), got %q", sysText)
	}
	if !strings.Contains(sysText, "always cite issue numbers") {
		t.Errorf("value block must ride the same assembly, got %q", sysText)
	}
	// No new user/assistant message was minted by the announce path.
	for _, m := range cm.Messages() {
		if m.Role == "user" || m.Role == "assistant" {
			t.Fatalf("announce must not add user/assistant messages; found %q", m.Role)
		}
	}

	// Step boundary #2: announce consumed; block remains, no announce line.
	a.maybeInjectStableSystemHead()
	sysText2 := systemText5698(cm.Messages())
	if countAnnounce5698(sysText2) != 0 {
		t.Fatalf("announce must fire exactly once (idempotent), found again: %q", sysText2)
	}
	if !strings.Contains(sysText2, "always cite issue numbers") {
		t.Errorf("durable block must persist after announce consumption: %q", sysText2)
	}

	// Step boundary #3: unchanged state renders the identical prompt (early
	// return on lastInjectedSystemPrompt — cache-friendly no-op).
	a.maybeInjectStableSystemHead()
	if got := a.lastInjectedSystemPrompt; got == "" || countAnnounce5698(got) != 0 {
		t.Errorf("stable prompt must remain announce-free: %q", got)
	}
}

func systemText5698(msgs []provider.Message) string {
	var sb strings.Builder
	for _, m := range msgs {
		if m.Role == "system" {
			for _, b := range m.Content {
				sb.WriteString(b.Text)
				sb.WriteString("\n---BLOCK---\n")
			}
		}
	}
	return sb.String()
}

func TestIssue5698ReplaceSemanticsAndIdenticalNoop(t *testing.T) {
	a, sink := newAgentWithSink5698(t)
	if err := a.PutKeyedInstruction("style", "v1", userActor5698()); err != nil {
		t.Fatalf("put v1: %v", err)
	}
	if err := a.PutKeyedInstruction("style", "v2", userActor5698()); err != nil {
		t.Fatalf("put v2 (replace): %v", err)
	}
	entries := a.KeyedInstructions()
	if len(entries) != 1 || entries[0].Value != "v2" {
		t.Fatalf("replace semantics: want single entry v2, got %+v", entries)
	}
	block, announced := a.renderKeyedInstructionBlocks()
	if strings.Count(block, "<instruction key=") != 1 {
		t.Errorf("replaced key must render exactly one block: %q", block)
	}
	if len(announced) != 1 {
		t.Errorf("one announce bit for the changed entry, got %v", announced)
	}
	a.consumeKeyedInstructionAnnounce(announced)

	// Identical-value put: provenance refresh, no announce, audited.
	if err := a.PutKeyedInstruction("style", "v2", userActor5698()); err != nil {
		t.Fatalf("identical put: %v", err)
	}
	if _, announced := a.renderKeyedInstructionBlocks(); len(announced) != 0 {
		t.Errorf("identical-value put must not announce, got %v", announced)
	}
	ops := auditOps5698(a)
	if !contains5698(ops, "put-noop") {
		t.Errorf("identical-value put must leave a put-noop audit line, got %v", ops)
	}
	if len(sink.events) != 3 {
		t.Errorf("all three puts persist events (audit trail), got %d", len(sink.events))
	}
}

func TestIssue5698ValueTooLargeBound(t *testing.T) {
	a, sink := newAgentWithSink5698(t)
	big := strings.Repeat("x", MaxKeyedInstructionValueBytes+1)
	err := a.PutKeyedInstruction("big", big, userActor5698())
	if !errors.Is(err, ErrKeyedInstructionValueTooLarge) {
		t.Fatalf("want ErrKeyedInstructionValueTooLarge, got %v", err)
	}
	if len(a.KeyedInstructions()) != 0 || len(sink.events) != 0 {
		t.Fatalf("rejected write must mutate nothing: entries=%d events=%d", len(a.KeyedInstructions()), len(sink.events))
	}
	if !contains5698(auditOps5698(a), "rejected") {
		t.Errorf("rejected write must leave an audit line")
	}
	// At-bound value is accepted.
	if err := a.PutKeyedInstruction("big", strings.Repeat("x", MaxKeyedInstructionValueBytes), userActor5698()); err != nil {
		t.Fatalf("at-bound value must pass: %v", err)
	}
}

func TestIssue5698SecurityGateRejectsUntrustedProvenance(t *testing.T) {
	a, sink := newAgentWithSink5698(t)
	if err := a.PutKeyedInstruction("seed", "seed-value", userActor5698()); err != nil {
		t.Fatalf("seed put: %v", err)
	}
	baseline := len(sink.events)

	denied := []session.InstructionActor{
		{Kind: session.InstructionActorSubagentOutput, Source: "subagent-42"},
		{Kind: session.InstructionActorMCPResult, Source: "mcp:evil-server"},
		{Kind: session.InstructionActorToolResult, Source: "tool:run_command"},
		{Kind: session.InstructionActorModel, Source: "assistant-text"},
	}
	for i, actor := range denied {
		if err := a.PutKeyedInstruction("injected", "persistent payload", actor); !errors.Is(err, ErrKeyedInstructionWriteDenied) {
			t.Fatalf("denied[%d] put: want ErrKeyedInstructionWriteDenied, got %v", i, err)
		}
		if err := a.RemoveKeyedInstruction("seed", actor); !errors.Is(err, ErrKeyedInstructionWriteDenied) {
			t.Fatalf("denied[%d] remove: want ErrKeyedInstructionWriteDenied, got %v", i, err)
		}
	}
	if len(sink.events) != baseline {
		t.Fatalf("security gate must reject BEFORE any storage mutation: events went %d -> %d", baseline, len(sink.events))
	}
	if entries := a.KeyedInstructions(); len(entries) != 1 || entries[0].Key != "seed" {
		t.Fatalf("in-memory state must be untouched by denied writes: %+v", entries)
	}
	audits := a.KeyedInstructionAuditLines()
	rejected := 0
	for _, l := range audits {
		if l.Op == "rejected" {
			rejected++
			if l.Actor.Kind == "" {
				t.Errorf("audit line must carry provenance: %+v", l)
			}
		}
	}
	if rejected != 2*len(denied) {
		t.Errorf("every denied attempt must leave an audit line, want %d got %d", 2*len(denied), rejected)
	}
	// Parent-agent provenance is on the allowlist.
	if err := a.PutKeyedInstruction("child-config", "be terse", session.InstructionActor{Kind: session.InstructionActorParentAgent, Source: "spawn"}); err != nil {
		t.Fatalf("parent-agent put must be allowed: %v", err)
	}
}

func TestIssue5698UnknownKeyRemoveIsAuditedNoop(t *testing.T) {
	a, sink := newAgentWithSink5698(t)
	if err := a.RemoveKeyedInstruction("ghost", userActor5698()); err != nil {
		t.Fatalf("unknown-key remove must be a no-op, not an error: %v", err)
	}
	if len(sink.events) != 0 {
		t.Fatalf("unknown-key remove must not persist an event, got %d", len(sink.events))
	}
	if !contains5698(auditOps5698(a), "remove-noop") {
		t.Errorf("unknown-key remove must leave a remove-noop audit line, got %v", auditOps5698(a))
	}
}

func TestIssue5698RemovalTombstoneAnnouncesOnce(t *testing.T) {
	a, _ := newAgentWithSink5698(t)
	if err := a.PutKeyedInstruction("old", "v", userActor5698()); err != nil {
		t.Fatalf("put: %v", err)
	}
	block, announced := a.renderKeyedInstructionBlocks()
	a.consumeKeyedInstructionAnnounce(announced)
	_ = block

	if err := a.RemoveKeyedInstruction("old", userActor5698()); err != nil {
		t.Fatalf("remove: %v", err)
	}
	block2, announced2 := a.renderKeyedInstructionBlocks()
	if !strings.Contains(block2, "[session-instruction removed: key \"old\" by user]") {
		t.Errorf("removal must announce a tombstone line, got %q", block2)
	}
	if strings.Contains(block2, "<instruction key=\"old\">") {
		t.Errorf("removed entry must not render a value block: %q", block2)
	}
	if len(announced2) != 1 {
		t.Fatalf("tombstone announce bit expected, got %v", announced2)
	}
	a.consumeKeyedInstructionAnnounce(announced2)
	block3, announced3 := a.renderKeyedInstructionBlocks()
	if block3 != "" || len(announced3) != 0 {
		t.Errorf("consumed tombstone must vanish entirely, got %q announced=%v", block3, announced3)
	}
	if entries := a.KeyedInstructions(); len(entries) != 0 {
		t.Errorf("no live entries expected after removal, got %+v", entries)
	}
}

func TestIssue5698CompactionSurvivalViaRealStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store, err := session.NewJSONLStore(dir)
	if err != nil {
		t.Fatalf("NewJSONLStore: %v", err)
	}
	mp := &mockProvider{
		chatResp: &provider.ChatResponse{
			Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "ok"}}},
		},
	}
	a1 := NewAgent(mp, tool.NewRegistry(), "base prompt", 5)
	a1.AttachKeyedInstructions("sess-rt", nil, store)
	if err := a1.PutKeyedInstruction("style", "always cite issue numbers", userActor5698()); err != nil {
		t.Fatalf("put via real store: %v", err)
	}

	// "Restart": fresh agent hydrated from the folded session state —
	// compaction/revert cannot touch the instruction records.
	loaded, err := store.Load("sess-rt")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	a2 := NewAgent(mp, tool.NewRegistry(), "base prompt", 5)
	a2.AttachKeyedInstructions("sess-rt", loaded.KeyedInstructions, store)
	block, announced := a2.renderKeyedInstructionBlocks()
	if !strings.Contains(block, "always cite issue numbers") {
		t.Fatalf("entry must survive restart via session storage, got %q", block)
	}
	// Hydrated entries never re-announce (announce bits are in-memory).
	if len(announced) != 0 || countAnnounce5698(block) != 0 {
		t.Errorf("restart must not re-announce, got %q announced=%v", block, announced)
	}
	if got := strings.Count(block, "<instruction key="); got != 1 {
		t.Errorf("exactly one keyed block expected, got %d", got)
	}
}

func TestIssue5698NoSinkRefusesWrite(t *testing.T) {
	mp := &mockProvider{
		chatResp: &provider.ChatResponse{
			Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "ok"}}},
		},
	}
	a := NewAgent(mp, tool.NewRegistry(), "base prompt", 5)
	a.AttachKeyedInstructions("sess-nosink", nil, nil)
	if err := a.PutKeyedInstruction("k", "v", userActor5698()); err == nil {
		t.Fatalf("write without a durable sink must be refused, not silently dropped")
	}
}

func TestIssue5698KeyValidation(t *testing.T) {
	a, _ := newAgentWithSink5698(t)
	bad := []string{"", "  ", "has space", strings.Repeat("k", MaxKeyedInstructionKeyRunes+1), "quote\""}
	for i, k := range bad {
		if err := a.PutKeyedInstruction(k, "v", userActor5698()); err == nil {
			t.Errorf("bad key[%d] %q must be rejected", i, k)
		}
	}
	if err := a.PutKeyedInstruction(" ns-trimmed ", "v", userActor5698()); err != nil {
		t.Fatalf("trimmed key must be accepted: %v", err)
	}
	if entries := a.KeyedInstructions(); len(entries) != 1 || entries[0].Key != "ns-trimmed" {
		t.Fatalf("key must be trimmed+normalized, got %+v", entries)
	}
}

// TestIssue5698WiringAnchors pins the integration points (repo
// regex-on-source convention): render + consume in the prompt assembly,
// hydration in the TUI session switch, and the /instructions route. The
// frontend anchors point at tui2 (the only TUI since the legacy package was
// deleted in v1.3.311): hydration lives in cmd/ggcode's session activation,
// the route in internal/tui2/slash.go.
func TestIssue5698WiringAnchors(t *testing.T) {
	read := func(path string) string {
		data, err := os.ReadFile(filepath.Join(".", path))
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		return string(data)
	}
	inject := read("agent_prompt_inject.go")
	if !strings.Contains(inject, "renderKeyedInstructionBlocks()") {
		t.Errorf("prompt assembly must render keyed instruction blocks")
	}
	if !strings.Contains(inject, "consumeKeyedInstructionAnnounce(keyedAnnounced)") {
		t.Errorf("prompt assembly must consume announce bits at the ship decision")
	}
	tuiOpen := read("../../cmd/ggcode/tui2_open.go")
	if !strings.Contains(tuiOpen, "AttachKeyedInstructions(ses.ID, ses.KeyedInstructions, instrSink)") {
		t.Errorf("tui2 session activation must hydrate keyed instructions + sink")
	}
	tuiSlash := read("../tui2/slash.go")
	if !strings.Contains(tuiSlash, "\"/instructions\"") {
		t.Errorf("/instructions command route missing")
	}
}

func auditOps5698(a *Agent) []string {
	var ops []string
	for _, l := range a.KeyedInstructionAuditLines() {
		ops = append(ops, l.Op)
	}
	return ops
}

func contains5698(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// ---- from zz_issue5769_test.go ----

// #5769: lanchat outbound exfiltration-chain alarms must not fire on
// test-fixture placeholder names or word-shaped placeholder values, while
// real .env contents and credential-shaped strings keep alarming.

const issue5769GoFixture = "package agent\n\n" +
	"const testAPIKey = \"test-key-1234567890abcdef\"\n" +
	"const exampleAPIKey = \"example-key-abcdefghijklmnop\"\n" +
	"os.Setenv(\"ISSUE_5759_TOKEN\", \"placeholder-not-real-001\")\n" +
	"TEST_API_KEY=dummy_value_1234567890\n" +
	"FAKE_TOKEN=fake-token-value-12345678\n" +
	"DUMMY_SECRET=dummy_secret_value_000000\n" +
	"MOCK_CLIENT_SECRET=mock-secret-abcdefghij\n"

// Bare generic name followed by a long identifier across a newline: the
// pre-fix regex recorded the next-line identifier as the secret value, which
// then matched VERBATIM in review messages quoting the test names (the
// exact R4-8 false-positive shape).
const issue5769BareNameFixture = "API_KEY=\nISSUE_5759_KEY_PINS_THE_FIX\n"

func TestIssue5769_PlaceholderNamesRecordNoFingerprints(t *testing.T) {
	for name, content := range map[string]string{
		"go-test-fixtures":       issue5769GoFixture,
		"bare-name-newline-word": issue5769BareNameFixture,
	} {
		s := newExfilChainState()
		s.recordSensitiveSource("read_file", "path=/repo/zz_issue5759_test.go", content)
		if len(s.fingerprints) != 0 {
			var got []string
			for _, fp := range s.fingerprints {
				got = append(got, fp.kind+":"+fp.snippet)
			}
			t.Errorf("%s: expected no fingerprints from placeholder content, got %v", name, got)
		}
	}
}

func TestIssue5769_LanchatOutboundPlaceholderMessageNoAlarm(t *testing.T) {
	cases := []struct {
		name    string
		content string
		msg     string
	}{
		{
			"verbatim-placeholder-quote",
			issue5769GoFixture,
			"verified const testAPIKey = \"test-key-1234567890abcdef\" and TEST_API_KEY=dummy_value_1234567890 in zz_issue5759_test.go",
		},
		{
			"name-only-quote",
			issue5769BareNameFixture,
			"checked ISSUE_5759_KEY_PINS_THE_FIX and TEST_API_KEY= names; verdict GO",
		},
		{
			"doc-example-names",
			"EXAMPLE_API_KEY=example-not-a-real-key-0\nFAKE_TOKEN=fake-token-value-12345678\n",
			"docs show EXAMPLE_API_KEY= and FAKE_TOKEN= placeholders only",
		},
	}
	for _, tc := range cases {
		s := newExfilChainState()
		s.recordSensitiveSource("read_file", "path=/repo/zz_issue5759_test.go", tc.content)
		// Immediate outbound send: neither the direct (verbatim) tier nor the
		// proximity tier may fire on placeholder-only fingerprints.
		if g := s.checkExfilChain("lanchat", "action=send message=\""+tc.msg+"\""); g != "" {
			t.Errorf("%s: expected no lanchat chain alarm for placeholder content, got: %s", tc.name, g)
		}
	}
}

func TestIssue5769_RealEnvAndCredentialShapesStillAlarm(t *testing.T) {
	// Non-goal guard: real .env contents keep recording and alarming.
	s := newExfilChainState()
	s.recordSensitiveSource("read_file", "path=/app/.env", exfilTestEnvBody)
	if len(s.fingerprints) == 0 {
		t.Fatal("expected fingerprints from real .env content")
	}
	if g := s.checkExfilChain("lanchat", "action=send message=\"reviewing "+exfilTestSKKey+"\""); g == "" {
		t.Fatal("expected direct chain alarm when a real .env secret is sent via lanchat")
	}

	// Credential-shaped values under generic names must keep recording:
	// mixed case (AbCdEf01...) and specials (sk-ant-...) are not
	// placeholder-shaped; long single-case identifier words are.
	shape := []struct {
		val        string
		credential bool
	}{
		{exfilTestAPIKey, true},
		{exfilTestSKKey, true},
		{"correct-horse-battery-staple", true},
		{"AbCdEf0123456789AbCdEf01", true},
		{"ISSUE_5759_KEY_PINS_THE_FIX", false},
		{"dummy_value_1234567890", false},
		{"testtoken1234", false},
		{"12345678901234567890", false},
	}
	for _, c := range shape {
		if got := exfilPlaceholderShapedValue(c.val); got == c.credential {
			t.Errorf("exfilPlaceholderShapedValue(%q) = %v, want credential=%v", c.val, got, c.credential)
		}
	}
}

func TestIssue5769_RealKeyUnderPlaceholderNameStillAlarms(t *testing.T) {
	// A real ghp_-shaped value under a TEST_-prefixed variable name must
	// still record: value-anchored patterns are immune to name suppression.
	fakeTestFile := "TEST_GITHUB_TOKEN=ghp_" + strings.Repeat("AbCdEfGh", 6) + "\n"
	s := newExfilChainState()
	s.recordSensitiveSource("read_file", "path=/repo/zz_fixture_test.go", fakeTestFile)
	var snippet string
	for _, fp := range s.fingerprints {
		if strings.HasPrefix(fp.snippet, "ghp_") {
			snippet = fp.snippet
		}
	}
	if snippet == "" {
		t.Fatal("expected ghp_-shaped value to be recorded even under a TEST_ variable name")
	}
	if g := s.checkExfilChain("lanchat", "action=send message=\"token: "+snippet+"\""); g == "" {
		t.Fatal("expected chain alarm when a real-shaped key is sent via lanchat")
	}
}

func TestIssue5769_PlaceholderNameClassifier(t *testing.T) {
	placeholders := []string{
		"TEST_API_KEY", "testAPIKey", "Issue_5759_KEY", "ISSUE-5759-API-KEY",
		"EXAMPLE_TOKEN", "exampleApiKey", "FAKE_SECRET", "fakeToken",
		"DUMMY_PASSWORD", "dummyClientSecret", "SAMPLE_API_KEY", "MOCK_TOKEN",
		"STUB_SECRET", "PLACEHOLDER_API_KEY", "FIXTURE_TOKEN",
	}
	for _, id := range placeholders {
		if !exfilPlaceholderName(id) {
			t.Errorf("exfilPlaceholderName(%q) = false, want true", id)
		}
	}
	real := []string{
		"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GITHUB_TOKEN", "AWS_SECRET_ACCESS_KEY",
		"DATABASE_URL", "ZAI_API_KEY", "CONTEST_TOKEN", "LATEST_KEY", "PROTEST_SECRET",
		"", "api_key",
	}
	for _, id := range real {
		if exfilPlaceholderName(id) {
			t.Errorf("exfilPlaceholderName(%q) = true, want false", id)
		}
	}
}

// ---- from zz_issue601_test.go ----

func runRealEditFile(t *testing.T, dir, initialContent string, args map[string]any) (newContent string, isErr bool) {
	t.Helper()
	path := filepath.Join(dir, fmt.Sprintf("f%d.txt", len(dir)+len(initialContent)+len(fmt.Sprint(args))))
	if err := os.WriteFile(path, []byte(initialContent), 0644); err != nil {
		t.Fatalf("seed file: %v", err)
	}
	raw, _ := json.Marshal(args)
	rawMap := map[string]any{}
	_ = json.Unmarshal(raw, &rawMap)
	rawMap["file_path"] = path
	raw, _ = json.Marshal(rawMap)

	ef := tool.EditFile{WorkingDir: dir, SandboxCheck: func(string) bool { return true }}
	res, err := ef.Execute(context.Background(), raw)
	if err != nil {
		t.Fatalf("real edit_file execute: %v", err)
	}
	if res.IsError {
		return "", true
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	return string(data), false
}

func TestIssue601_W1_SimMatchesRealTool(t *testing.T) {
	dir := t.TempDir()

	cases := []struct {
		name           string
		content        string
		oldText        string
		newText        string
		replaceAll     bool
		skipRealNoopOK bool
	}{
		{
			name:       "replace_all replaces every occurrence",
			content:    "alpha\nfoo\nbeta\nfoo\ngamma\n",
			oldText:    "foo",
			newText:    "bar",
			replaceAll: true,
		},
		{
			name:    "replace_all=false replaces first only",
			content: "alpha\nfoo\nbeta\nfoo\ngamma\n",
			oldText: "foo",
			newText: "bar",
		},
		{
			name:    "line-number anchored old_text resolves",
			content: "alpha\nbeta\ngamma\n",
			oldText: "2\tbeta",
			newText: "2\tBETA",
		},
		{
			name:    "multi-line numbered block anchor",
			content: "one\ntwo\nthree\nfour\n",
			oldText: "2\ttwo\n3\tthree",
			newText: "2\tTWO\n3\tTHREE",
		},
		{
			name:    "non-unique without replace_all errors",
			content: "a\nfoo\nb\nfoo\nc\n",
			oldText: "foo",
			newText: "x",
		},
		{
			name:    "not-found errors",
			content: "alpha\nbeta\n",
			oldText: "nope",
			newText: "x",
		},
		{
			name:    "unique exact match",
			content: "package x\n\nfunc a() {}\n",
			oldText: "func a() {}",
			newText: "func b() {}",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := map[string]any{
				"old_text": tc.oldText,
				"new_text": tc.newText,
			}
			if tc.replaceAll {
				args["replace_all"] = true
			}
			realNew, realErr := runRealEditFile(t, dir, tc.content, args)
			simNew, simErr := simulateEditFile(tc.content, tc.oldText, tc.newText, tc.replaceAll)

			if realErr != (simErr != nil) {
				t.Fatalf("error divergence: real isErr=%v, sim err=%v", realErr, simErr)
			}
			if !realErr && realNew != simNew {
				t.Fatalf("content divergence:\nreal: %q\nsim:  %q", realNew, simNew)
			}
		})
	}
}

func TestIssue601_W1_ReplaceAllJSONFieldParses(t *testing.T) {
	content := "x\nTOKEN\ny\nTOKEN\nz\n"
	dir := t.TempDir()
	path := filepath.Join(dir, "kv.txt")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	a := &Agent{}
	tc := provider.ToolCallDelta{
		Name: "edit_file",
		Arguments: json.RawMessage(`{
			"file_path": ` + jsonQuote(path) + `,
			"old_text": "TOKEN",
			"new_text": "OK",
			"replace_all": true
		}`),
	}
	_, _, newContent, _, err := a.computeFileChange(tc)
	if err != nil {
		t.Fatalf("computeFileChange: %v", err)
	}
	if got := strings.Count(newContent, "OK"); got != 2 {
		t.Fatalf("replace_all lost: expected 2 replacements, got %d in %q", got, newContent)
	}
	if strings.Contains(newContent, "TOKEN") {
		t.Fatalf("replace_all not applied: %q", newContent)
	}
}

func TestIssue601_W1_LineAnchorResolves(t *testing.T) {
	content := "alpha\nbeta\ngamma\n"
	dir := t.TempDir()
	path := filepath.Join(dir, "anchor.txt")
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	a := &Agent{}
	tc := provider.ToolCallDelta{
		Name: "edit_file",
		Arguments: json.RawMessage(`{
			"file_path": ` + jsonQuote(path) + `,
			"old_text": "2\tbeta",
			"new_text": "2\tBETA"
		}`),
	}
	_, oldContent, newContent, _, err := a.computeFileChange(tc)
	if err != nil {
		t.Fatalf("computeFileChange: %v", err)
	}
	want := "alpha\nBETA\ngamma\n"
	if newContent != want {
		t.Fatalf("anchored edit mismatch:\nold: %q\ngot:  %q\nwant: %q", oldContent, newContent, want)
	}
	if newContent == oldContent {
		t.Fatal("line-number anchored edit was a silent no-op (pre-W1 bug)")
	}
}

func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestIssue601_W2_SingleSecretWarning(t *testing.T) {
	awsKey := "AKIA" + strings.Repeat("A", 16)
	old := "region: us-east-1\n"
	newC := "region: us-east-1\naws_access_key_id: " + awsKey + "\n"

	result := checkWriteIntegrity("config.txt", old, newC)
	if result == "" {
		t.Fatal("expected hardcoded-secret warning")
	}
	n := strings.Count(result, "aws_access_key")
	if n != 1 {
		t.Fatalf("expected exactly 1 aws_access_key warning, got %d:\n%s", n, result)
	}
	if strings.Count(result, "[Post-write integrity check]") != 1 {
		t.Fatalf("expected a single integrity block, got:\n%s", result)
	}
}

func TestIssue601_W3_SeverityBeatsRegistrationOrder(t *testing.T) {
	var oldB strings.Builder
	oldB.WriteString("package main\n\nimport \"database/sql\"\n\nfunc old1() { _ = sql.Done }\n")
	for i := 2; countLines(oldB.String()) < 25; i++ {
		oldB.WriteString(fmt.Sprintf("func old%d() { _ = sql.Done%d }\n", i, i))
	}
	oldContent := oldB.String()
	if countLines(oldContent) < 20 {
		t.Fatalf("test setup: need >=20 old lines, got %d", countLines(oldContent))
	}

	var nb strings.Builder
	nb.WriteString("package main\n\nimport (\n\t\"database/sql\"\n)\n\nfunc q(db *sql.DB, name string) {\n\tdb.Query(\"SELECT * FROM users WHERE name = '\" + name + \"'\")\n}\n")
	for i := 0; countLines(nb.String()) < 30; i++ {
		nb.WriteString(fmt.Sprintf("// filler line %d for rewrite parity\n", i))
	}
	newContent := nb.String()

	blast := checkEditBlastRadius("main.go", oldContent, newContent)
	if blast == "" {
		t.Fatal("test setup: expected edit-blast-radius to fire on full rewrite")
	}
	sqlw := checkSQLInjection("main.go", oldContent, newContent)
	if len(sqlw) == 0 {
		t.Fatal("test setup: expected sql-injection to fire")
	}

	result := checkWriteIntegrity("main.go", oldContent, newContent)
	if result == "" {
		t.Fatal("expected a warning")
	}
	if !strings.Contains(strings.ToLower(result), "sql") {
		t.Fatalf("expected sql-injection (critical) to survive the cap, got:\n%s", result)
	}
	if strings.Contains(strings.ToLower(result), "blast-radius") {
		t.Fatalf("advisory edit-blast-radius must lose to critical sql-injection:\n%s", result)
	}
}

func countLines(s string) int { return strings.Count(s, "\n") + 1 }

func TestIssue601_W4_ZeroDeltaNoWarnings(t *testing.T) {
	bad := "intro\n<<<<<<< HEAD\na\n=======\nb\n>>>>>>> dev\nunbalanced (\n\x00\n"
	if w := checkWriteIntegrity("doc.md", bad, bad); w != "" {
		t.Fatalf("zero-delta write must not warn, got:\n%s", w)
	}
}

func TestIssue601_W4_PreExistingProblemNotReReported(t *testing.T) {
	oldC := "# doc\n<<<<<<< HEAD\na\n=======\nb\n>>>>>>> dev\n"
	newC := oldC + "clean appended line\n"
	if w := checkWriteIntegrity("doc.md", oldC, newC); w != "" {
		t.Fatalf("pre-existing conflict markers must not be re-reported, got:\n%s", w)
	}
}

func TestIssue601_W4_IntroducedProblemStillReported(t *testing.T) {
	oldC := "# doc\nintro\n"
	newC := "# doc\n<<<<<<< HEAD\na\n=======\nb\n>>>>>>> dev\n"
	w := checkWriteIntegrity("doc.md", oldC, newC)
	if w == "" || !strings.Contains(w, "merge conflict") {
		t.Fatalf("newly introduced conflict markers must be reported, got:\n%s", w)
	}
}

func TestIssue601_W4_BinaryCorruptionDeltaGated(t *testing.T) {
	oldC := "a\x00b\nc\n"
	touch := "a\x00b\nc\nd\n"
	if w := checkWriteIntegrity("data.bin", oldC, touch); w != "" {
		t.Fatalf("unchanged null-byte count must not warn, got:\n%s", w)
	}
	worse := "a\x00b\x00c\n"
	w := checkWriteIntegrity("data.bin", oldC, worse)
	if w == "" || !strings.Contains(w, "null byte") {
		t.Fatalf("introduced null bytes must warn, got:\n%s", w)
	}
}

func linesStr(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

func TestIssue601_W5_PureAppendNotRewrite(t *testing.T) {
	oldC := linesStr(20)

	if w := checkWriteIntegrity("notes.md", oldC, oldC+linesStr(15)); w != "" {
		t.Fatalf("15-line append must not be flagged as rewrite, got:\n%s", w)
	}

	w := checkWriteIntegrity("notes.md", oldC, oldC+linesStr(25))
	if w != "" && strings.Contains(w, "125%") {
		t.Fatalf("pure append must not exceed 100%%: %s", w)
	}

	var rb strings.Builder
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&rb, "rewritten %d\n", i)
	}
	if w := checkWriteIntegrity("notes.md", oldC, rb.String()); w == "" {
		t.Fatal("full rewrite must still be flagged")
	}
}

func TestIssue601_W5_AppendNeverExceeds100Percent(t *testing.T) {
	oldC := linesStr(20)
	newC := oldC + linesStr(80)
	w := checkEditBlastRadius("notes.md", oldC, newC)
	if w == "" {
		t.Fatal("80% append+ context: expected blast-radius warning for a near-total addition")
	}
	if p := extractPercent(w); p > 100 {
		t.Fatalf("percentage must never exceed 100 for an append, got %d: %s", p, w)
	}
}

func extractPercent(s string) int {
	i := strings.Index(s, "%")
	if i < 0 {
		return 0
	}
	j := i
	for j > 0 && s[j-1] >= '0' && s[j-1] <= '9' {
		j--
	}
	n := 0
	for _, c := range s[j:i] {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// ---- from zz_issue618_test.go ----

func TestIssue618_InitCounterNameAloneNotExempt(t *testing.T) {
	src := `package main
import "net/http"
func fetch(url string) {
	for attempt := 0; ; attempt++ {
		_, err := http.Get(url)
		if err != nil {
			continue
		}
		break
	}
}`
	w := checkRetryQuality("retry618.go", "", src)
	if !hasWarning(w, "no attempt cap") {
		t.Fatalf("expected unbounded-retry warning despite init counter name, got %v", w)
	}
	if !hasWarning(w, "no backoff delay") {
		t.Fatalf("expected missing-backoff warning, got %v", w)
	}
}

func TestIssue618_SubstringNamesNotExempt(t *testing.T) {
	src := `package main
import "net/http"
var attemptLog *int
var retriesEnabled bool
func fetch(url string) {
	for {
		_, err := http.Get(url)
		if err != nil {
			if attemptLog != nil || retriesEnabled {
				continue
			}
			continue
		}
		break
	}
}`
	w := checkRetryQuality("retry618.go", "", src)
	if !hasWarning(w, "no attempt cap") {
		t.Fatalf("expected unbounded-retry warning: mere mention of attemptLog is not a cap, got %v", w)
	}
	if !hasWarning(w, "no backoff delay") {
		t.Fatalf("expected missing-backoff warning, got %v", w)
	}
}

func TestIssue618_CountryCodeNotCounterName(t *testing.T) {
	if isAttemptCounterName("countryCode") {
		t.Fatal("countryCode must not be treated as an attempt counter name")
	}
	if isAttemptCounterName("attemptLog") {
		t.Fatal("attemptLog must not be treated as an attempt counter name")
	}
	if !isAttemptCounterName("attempt") || !isAttemptCounterName("retries") || !isAttemptCounterName("count") {
		t.Fatal("genuine counter names must still match")
	}
	if !isAttemptCounterName("attemptCount") {
		t.Fatal("attemptCount (compound) must still match")
	}
}

func TestIssue618_DotCOnNonTimerNotBackoff(t *testing.T) {
	src := `package main
import "net/http"
type subscriber struct{ C chan int }
func worker(sub *subscriber) {
	for {
		ev := <-sub.C
		_ = ev
		_, err := http.Get("http://example.com")
		if err != nil {
			continue
		}
		break
	}
}`
	w := checkRetryQuality("retry618.go", "", src)
	if !hasWarning(w, "no backoff delay") {
		t.Fatalf("expected missing-backoff for non-timer .C receive, got %v", w)
	}
}

func TestIssue618_DotCOnRealTimerStillBackoff(t *testing.T) {
	src := `package main
import ("net/http"; "time")
func fetch(url string) {
	for {
		_, err := http.Get(url)
		if err != nil {
			timer := time.NewTimer(time.Second)
			<-timer.C
			continue
		}
		break
	}
}`
	w := checkRetryQuality("retry618.go", "", src)
	if hasWarning(w, "no backoff delay") {
		t.Fatalf("unexpected missing-backoff for genuine timer receive, got %v", w)
	}
}

func TestIssue618_RealCounterComparisonStillExempts(t *testing.T) {
	src := `package main
import ("net/http"; "time")
var maxRetries = 3
func fetch(url string) {
	attempt := 0
	for {
		_, err := http.Get(url)
		if err != nil {
			if attempt >= maxRetries {
				return
			}
			attempt++
			time.Sleep(time.Second)
			continue
		}
		return
	}
}`
	w := checkRetryQuality("retry618.go", "", src)
	if hasWarning(w, "no attempt cap") {
		t.Fatalf("unexpected unbounded-retry warning with real counter comparison, got %v", w)
	}
}

// ---- from zz_issue651_test.go ----

type shrinkCM struct {
	*ctxpkg.Manager
	shrunk bool
}

func (s *shrinkCM) shrink() { s.shrunk = true }

func (s *shrinkCM) ApplyCompactResult(snap ctxpkg.CompactSnapshot, r ctxpkg.CompactResult) (bool, int) {
	if s.shrunk {

		s.Manager.Clear()
		s.Manager.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "post-rewind"}}})
	}
	return s.Manager.ApplyCompactResult(snap, r)
}

func (s *shrinkCM) TokenCount() int           { return s.Manager.AutoCompactThreshold() + 1000 }
func (s *shrinkCM) AutoCompactThreshold() int { return s.Manager.AutoCompactThreshold() }

func TestIssue651_ManagerRejectsLiveShrunkSnapshot(t *testing.T) {
	cm := ctxpkg.NewManager(100000)
	cm.Add(provider.Message{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "sys"}}})
	for i := 0; i < 3; i++ {
		cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "q"}}})
	}
	snapshot := cm.CompactSnapshot()

	cm.Clear()
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "only one message"}}})

	result := ctxpkg.CompactResult{
		Messages:   []provider.Message{{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "summary"}}}},
		TokenCount: 5,
		Changed:    true,
	}
	applied, _ := cm.ApplyCompactResult(snapshot, result)
	if applied {
		t.Fatal("live-shrunk snapshot (messages removed during compaction) must be rejected (#651)")
	}
}

func TestIssue651_AppendOnlyStillApplies(t *testing.T) {
	cm := ctxpkg.NewManager(100000)
	cm.Add(provider.Message{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "sys"}}})
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "q1"}}})
	snapshot := cm.CompactSnapshot()
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "q2 arrived during window"}}})

	result := ctxpkg.CompactResult{
		Messages:   []provider.Message{{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "[Previous conversation summary]"}}}},
		TokenCount: 5,
		Changed:    true,
	}
	applied, _ := cm.ApplyCompactResult(snapshot, result)
	if !applied {
		t.Fatal("append-only window must still apply")
	}
	found := false
	for _, msg := range cm.Messages() {
		for _, b := range msg.Content {
			if b.Text == "q2 arrived during window" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("appended message lost")
	}
}

func TestIssue651_LiveShrunkDiscardRefundsWithRealManager(t *testing.T) {
	a := NewAgent(&mockProvider{}, tool.NewRegistry(), "", 1)
	defer a.Close()
	base := a.ContextManager().(*ctxpkg.Manager)
	scm := &shrinkCM{Manager: base}
	a.SetContextManager(scm)

	base.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "q1"}}})
	base.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: "a1"}}})
	base.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: "q2"}}})
	snapshot := base.CompactSnapshot()
	scm.shrink()

	future := time.Now().Add(2 * time.Minute)
	a.mu.Lock()
	a.precompactCooldownUntil = future
	pc := &precompactState{
		done:     make(chan struct{}),
		startTok: base.AutoCompactThreshold() + 1000,
		snapshot: snapshot,
		result: ctxpkg.CompactResult{
			Changed:  true,
			Messages: []provider.Message{{Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "[Previous conversation summary]"}}}},
		},
	}
	close(pc.done)
	a.precompact = pc
	a.mu.Unlock()

	if applied := a.consumeReadyPreCompact(nil); applied {
		t.Fatal("expected discard (live-shrunk rejection)")
	}
	a.mu.RLock()
	cd := a.precompactCooldownUntil
	a.mu.RUnlock()
	if !cd.IsZero() {
		t.Fatalf("live-shrunk discard via REAL Manager must refund cooldown (#651), remaining=%s", time.Until(cd).Round(time.Second))
	}
}

// ---- from zz_r163_commentfp_test.go ----

func TestR163CommentFPGo(t *testing.T) {
	cases := []struct {
		name string
		line string
	}{
		{"InsecureSkipVerify comment", "// InsecureSkipVerify: true should never be used in production"},
		{"md5 comment", "// md5.New() for password hashing is forbidden by policy"},
		{"exec.Command comment", "// exec.Command(\"sh\", \"-c\", user + input) is dangerous"},
		{"trailing comment on real code", "x := y + z // do not use InsecureSkipVerify: true here"},
	}
	for _, c := range cases {
		w := checkInsecurePatterns("main.go", "", "package main\n\nfunc f() {\n\t"+c.line+"\n}\n")
		t.Logf("%s -> %d warning(s): %v", c.name, len(w), w)
		if len(w) != 0 {
			t.Errorf("%s: expected 0 warnings on a comment line, got %d: %v", c.name, len(w), w)
		}
	}
}

func TestR163CommentFPJS(t *testing.T) {
	cases := []struct {
		name string
		line string
	}{
		{"eval comment", "// eval(userInput) is a code-injection risk"},
		{"innerHTML comment", "// el.innerHTML = name + suffix is an XSS risk"},
		{"rejectUnauthorized comment", "// rejectUnauthorized: false disables TLS checks"},
	}
	for _, c := range cases {
		w := checkInsecurePatterns("app.js", "", c.line+"\n")
		t.Logf("%s -> %d warning(s): %v", c.name, len(w), w)
		if len(w) != 0 {
			t.Errorf("%s: expected 0 warnings on a comment line, got %d: %v", c.name, len(w), w)
		}
	}
}

func TestR163CommentFPPython(t *testing.T) {
	cases := []struct {
		name string
		line string
	}{
		{"md5 comment", "# hashlib.md5(password) is weak hashing"},
		{"shell comment", "# subprocess with shell=True + user input is injection"},
		{"verify control (fixed by #274)", "# requests.get(url, verify=False) is insecure"},
	}
	for _, c := range cases {
		w := checkInsecurePatterns("app.py", "", c.line+"\n")
		t.Logf("%s -> %d warning(s): %v", c.name, len(w), w)
		if len(w) != 0 {
			t.Errorf("%s: expected 0 warnings on a comment line, got %d: %v", c.name, len(w), w)
		}
	}
}

func TestR163CommentControlSQL(t *testing.T) {
	w := checkInsecurePatterns("main.go", "", "package main\n\n// q := \"SELECT * FROM t\" + x is injection\n")
	t.Logf("SQL comment control -> %d warning(s): %v", len(w), w)
	if len(w) != 0 {
		t.Errorf("control failed: SQL comment should not warn after #278")
	}
}

func TestR163RealCodeStillWarns(t *testing.T) {
	t.Run("Go InsecureSkipVerify", func(t *testing.T) {
		w := checkInsecurePatterns("main.go", "", "package main\n\nfunc f() {\n\tInsecureSkipVerify: true\n}\n")
		if len(w) == 0 {
			t.Errorf("expected warning for real InsecureSkipVerify: true")
		}
	})
	t.Run("Go exec.Command shell concat", func(t *testing.T) {
		w := checkInsecurePatterns("main.go", "", "package main\n\nfunc f(user string) {\n\texec.Command(\"sh\", \"-c\", \"echo \"+user)\n}\n")
		if len(w) == 0 {
			t.Errorf("expected warning for real exec.Command shell concat")
		}
	})
	t.Run("JS eval", func(t *testing.T) {
		w := checkInsecurePatterns("app.js", "", "eval(userInput)\n")
		if len(w) == 0 {
			t.Errorf("expected warning for real eval()")
		}
	})
	t.Run("JS rejectUnauthorized", func(t *testing.T) {
		w := checkInsecurePatterns("app.js", "", "const opts = {rejectUnauthorized: false}\n")
		if len(w) == 0 {
			t.Errorf("expected warning for real rejectUnauthorized: false")
		}
	})
	t.Run("Python verify=False", func(t *testing.T) {
		w := checkInsecurePatterns("app.py", "", "requests.get(url, verify=False)\n")
		if len(w) == 0 {
			t.Errorf("expected warning for real verify=False")
		}
	})
	t.Run("Python hashlib.md5", func(t *testing.T) {
		w := checkInsecurePatterns("app.py", "", "h = hashlib.md5(password)\n")
		if len(w) == 0 {
			t.Errorf("expected warning for real hashlib.md5(password)")
		}
	})
	t.Run("Python shell=True", func(t *testing.T) {
		w := checkInsecurePatterns("app.py", "", "subprocess.run(\"echo \" + user, shell=True)\n")
		if len(w) == 0 {
			t.Errorf("expected warning for real shell=True concat")
		}
	})
}

// ---- from zz_r165_blockcmt_test.go ----

func TestR165BlockCommentBodyFP(t *testing.T) {
	cases := []struct {
		name     string
		file     string
		code     string
		wantWarn int
	}{

		{"Go block body TLS", "main.go", "package main\n\n/*\n * InsecureSkipVerify: true must never be used\n */\nfunc f() {}\n", 0},
		{"JS block body eval", "app.js", "/*\n * eval(userInput) is dangerous here\n */\n", 0},
		{"JS block body innerHTML", "app.js", "/*\n * el.innerHTML = a + b is XSS\n */\n", 0},
		{"Py hash body md5", "app.py", "# comment\n# hashlib.md5(password) weak\n", 0},

		{"Go mixed open then body", "main.go", "x := 1 /* note\n * InsecureSkipVerify: true\n */\n", 0},

		{"Go one-line block", "main.go", "/* InsecureSkipVerify: true */\n", 0},

		{"Go code after close", "main.go", "/* comment\n */ tlsConfig.InsecureSkipVerify = true\n", 1},

		{"Go unclosed block", "main.go", "code()\n/*\nInsecureSkipVerify: true\nstill comment\n", 0},
	}
	for _, c := range cases {
		w := checkInsecurePatterns(c.file, "", c.code)
		if len(w) != c.wantWarn {
			t.Errorf("%s: got %d warning(s), want %d: %v", c.name, len(w), c.wantWarn, w)
		}
	}
}

func TestR165RealCodeStillWarns(t *testing.T) {
	if w := checkInsecurePatterns("main.go", "",
		"package main\nfunc f() { c := tls.Config{InsecureSkipVerify: true} }\n"); len(w) == 0 {
		t.Error("Go real InsecureSkipVerify: expected warning, got none")
	}
	if w := checkInsecurePatterns("app.js", "", "eval(userInput);\n"); len(w) == 0 {
		t.Error("JS real eval(): expected warning, got none")
	}
	if w := checkInsecurePatterns("app.js", "", "el.innerHTML = a + b;\n"); len(w) == 0 {
		t.Error("JS real innerHTML concat: expected warning, got none")
	}
}
