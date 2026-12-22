package agent

// Fix-pin for PR #6195 (cross-seat NO-GO). The decoder-level alias rewrite
// (tool.NormalizeEditKeyAliases at the top of the edit tools' decoders) never
// ran for a single-file edit_file in the live runtime: ValidateRequiredParams
// runs before any Execute and rejected {"oldText","newText"} with "missing
// required parameters: old_text, new_text"; behind it preflightRequiredCheck
// and computeFileChange decode old_text only as well. The agent now applies
// the called tool's opt-in tool.ArgumentNormalizer ONCE at the top of
// executeToolWithPermissionGate - the entry runToolBatch drives every tool
// call through - so the permission policy, the approval handler (the approval
// dialog's diff preview), the audit and every validator ahead of Execute see
// canonical keys. Every test here goes through that gate, not Execute.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

const pr6195Fixture = "alpha\nbeta\ngamma\n"

// newEditAliasGateAgent returns an agent with the edit tools registered
// against a temp tree, built the way the production loop builds one.
func newEditAliasGateAgent(t *testing.T) (*Agent, string) {
	t.Helper()
	dir := t.TempDir()
	reg := tool.NewRegistry()
	reg.Register(tool.EditFile{WorkingDir: dir})
	reg.Register(tool.MultiEditFile{WorkingDir: dir})
	reg.Register(tool.MultiFileEdit{WorkingDir: dir})
	a := NewAgent(&mockProvider{}, reg, "", 1)
	a.SetWorkingDir(dir)
	return a, dir
}

func writePR6195Fixture(t *testing.T, dir string) string {
	t.Helper()
	fp := filepath.Join(dir, "fixture.txt")
	if err := os.WriteFile(fp, []byte(pr6195Fixture), 0o644); err != nil {
		t.Fatal(err)
	}
	return fp
}

func noopEvents6195(provider.StreamEvent) {}

func runGate6195(t *testing.T, a *Agent, name, args string) tool.Result {
	t.Helper()
	tc := provider.ToolCallDelta{ID: "call-6195", Name: name, Arguments: json.RawMessage(args)}
	return a.executeToolWithPermissionGate(context.Background(), tc, noopEvents6195)
}

func resetPR6195Fixture(t *testing.T, fp string) {
	t.Helper()
	if err := os.WriteFile(fp, []byte(pr6195Fixture), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPR6195_EditFileTopLevelAliasesThroughTheGate(t *testing.T) {
	a, dir := newEditAliasGateAgent(t)
	fp := writePR6195Fixture(t, dir)

	cases := []struct {
		name string
		args string
		want string
	}{
		{name: "camelCase top level", args: `{"file_path":` + jsonString(fp) + `,"oldText":"alpha","newText":"ALPHA"}`,
			want: "ALPHA\nbeta\ngamma\n"},
		{name: "anthropic names top level", args: `{"file_path":` + jsonString(fp) + `,"old_string":"beta","new_string":"BETA"}`,
			want: "alpha\nBETA\ngamma\n"},
		{name: "mixed aliases top level", args: `{"file_path":` + jsonString(fp) + `,"oldText":"gamma","new_string":"GAMMA"}`,
			want: "alpha\nbeta\nGAMMA\n"},
	}
	for _, tc := range cases {
		resetPR6195Fixture(t, fp)
		res := runGate6195(t, a, "edit_file", tc.args)
		if res.IsError {
			t.Errorf("%s: gate rejected aliased edit_file payload: %s", tc.name, res.Content)
			continue
		}
		if strings.Contains(res.Content, "missing required parameters") {
			t.Errorf("%s: payload still hit the required-param rejection: %s", tc.name, res.Content)
		}
		got, _ := os.ReadFile(fp)
		if string(got) != tc.want {
			t.Errorf("%s: edit_file through the gate wrote %q, want %q", tc.name, got, tc.want)
		}
	}
}

// jsonString quotes s as a JSON string literal.
func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// The admission step is what closes the gap the reviewer probed: the raw
// camelCase payload still fails ValidateRequiredParams (the function is
// unchanged and schema-driven), the admitted bytes pass it.
func TestPR6195_AdmissionMakesRequiredParamsPass(t *testing.T) {
	a, dir := newEditAliasGateAgent(t)
	fp := writePR6195Fixture(t, dir)
	camel := json.RawMessage(`{"file_path":` + jsonString(fp) + `,"oldText":"alpha","newText":"ALPHA"}`)
	schema := tool.EditFile{}.Parameters()

	if msg := tool.ValidateRequiredParams(schema, camel, "edit_file"); !strings.Contains(msg, "old_text") {
		t.Fatalf("pre-admission probe changed; the raw camelCase payload is expected to be rejected, got %q", msg)
	}
	admitted := a.normalizeToolArguments("edit_file", camel)
	if msg := tool.ValidateRequiredParams(schema, admitted, "edit_file"); msg != "" {
		t.Fatalf("admitted camelCase payload still fails ValidateRequiredParams: %q (%s)", msg, admitted)
	}

	// computeFileChange (executeFileTool's simulation) decodes the admitted bytes too.
	tc := provider.ToolCallDelta{Name: "edit_file", Arguments: admitted}
	_, oldContent, newContent, existed, err := a.computeFileChange(tc)
	if err != nil || !existed {
		t.Fatalf("computeFileChange on admitted payload: err=%v existed=%v", err, existed)
	}
	if oldContent != pr6195Fixture || newContent != "ALPHA\nbeta\ngamma\n" {
		t.Fatalf("computeFileChange = %q -> %q", oldContent, newContent)
	}
}

// The approval handler is handed the admitted bytes: the approval dialog's
// diff preview (tui2 approvalPreview) reads old_text / new_text, so with the
// raw camelCase payload the user approved blind.
func TestPR6195_ApprovalHandlerSeesCanonicalKeys(t *testing.T) {
	a, dir := newEditAliasGateAgent(t)
	fp := writePR6195Fixture(t, dir)
	a.policy = &stubAskPolicy{mode: permission.AutoMode}
	a.askThrottle = permission.NewAskThrottle()
	a.approvalMemory = permission.NewApprovalMemory()
	var seenName, seenInput string
	a.onApproval = func(_ context.Context, name, input string) permission.Decision {
		seenName, seenInput = name, input
		return permission.Allow
	}

	args := `{"file_path":` + jsonString(fp) + `,"oldText":"alpha","newText":"ALPHA"}`
	res := runGate6195(t, a, "edit_file", args)
	if res.IsError {
		t.Fatalf("approved aliased edit_file failed: %s", res.Content)
	}
	if seenName != "edit_file" {
		t.Fatalf("approval handler was not asked for edit_file (name %q)", seenName)
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(seenInput), &m); err != nil {
		t.Fatalf("approval input is not JSON: %v (%s)", err, seenInput)
	}
	if m["old_text"] != "alpha" || m["new_text"] != "ALPHA" {
		t.Fatalf("approval handler did not see canonical keys: %s", seenInput)
	}
	if m["oldText"] != "alpha" {
		t.Fatalf("admission must keep the alias keys in place: %s", seenInput)
	}
	got, _ := os.ReadFile(fp)
	if string(got) != "ALPHA\nbeta\ngamma\n" {
		t.Fatalf("edit not applied after approval: %q", got)
	}
}

func TestPR6195_MultiFileEditNestedAliasesThroughTheGate(t *testing.T) {
	a, dir := newEditAliasGateAgent(t)
	fp := writePR6195Fixture(t, dir)
	args := `{"files":[{"path":` + jsonString(fp) + `,"edits":[{"oldText":"alpha","newText":"ALPHA"},{"new_string":"GAMMA","old_string":"gamma"}]}]}`
	res := runGate6195(t, a, "multi_file_edit", args)
	if res.IsError {
		t.Fatalf("gate rejected aliased multi_file_edit payload: %s", res.Content)
	}
	got, _ := os.ReadFile(fp)
	if string(got) != "ALPHA\nbeta\nGAMMA\n" {
		t.Fatalf("multi_file_edit through the gate wrote %q", got)
	}
}

// An aliased key with an EMPTY value is admitted (old_text: "") and then
// stopped by the required-param validation - one step before the decoder's
// key-listing hint, with the schema's own description of the parameter. The
// alias for new_text is understood, so only old_text is reported.
func TestPR6195_EmptyAliasedOldTextReportedByRequiredParams(t *testing.T) {
	a, dir := newEditAliasGateAgent(t)
	fp := writePR6195Fixture(t, dir)
	res := runGate6195(t, a, "edit_file", `{"file_path":`+jsonString(fp)+`,"oldText":"","newText":"x"}`)
	if !res.IsError {
		t.Fatalf("an empty old_text must be rejected, got %q", res.Content)
	}
	if !strings.Contains(res.Content, "missing required parameter: old_text") || strings.Contains(res.Content, "new_text,") || strings.Contains(res.Content, ", new_text") {
		t.Fatalf("empty aliased old_text must be reported as the only missing parameter: %q", res.Content)
	}
	got, _ := os.ReadFile(fp)
	if string(got) != pr6195Fixture {
		t.Fatalf("a rejected edit changed the file: %q", got)
	}
}

// aliasProbe6195 is a tool whose REAL parameters are the camelCase names and
// that does not opt in: admission must leave its bytes alone (an MCP server's
// tool named this way must not gain an old_text key it never asked for).
type aliasProbe6195 struct {
	got json.RawMessage
}

func (p *aliasProbe6195) Name() string        { return "alias_probe_6195" }
func (p *aliasProbe6195) Description() string { return "records its arguments" }
func (p *aliasProbe6195) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"oldText":{"type":"string"},"newText":{"type":"string"},"old_string":{"type":"string"}}}`)
}
func (p *aliasProbe6195) Execute(_ context.Context, input json.RawMessage) (tool.Result, error) {
	p.got = append(p.got, input...)
	return tool.Result{Content: "ok"}, nil
}

func TestPR6195_NonOptInToolArgumentsUntouched(t *testing.T) {
	a, _ := newEditAliasGateAgent(t)
	probe := &aliasProbe6195{}
	a.ToolRegistry().Register(probe)

	const args = `{"newText":"y","oldText":"x","old_string":"z"}`
	res := runGate6195(t, a, probe.Name(), args)
	if res.IsError {
		t.Fatalf("probe failed: %s", res.Content)
	}
	var m map[string]string
	if err := json.Unmarshal(probe.got, &m); err != nil {
		t.Fatalf("probe input not JSON: %v (%s)", err, probe.got)
	}
	if _, has := m["old_text"]; has {
		t.Fatalf("non-opt-in tool gained a canonical key: %s", probe.got)
	}
	if _, has := m["new_text"]; has {
		t.Fatalf("non-opt-in tool gained a canonical key: %s", probe.got)
	}
	if m["oldText"] != "x" || m["newText"] != "y" || m["old_string"] != "z" {
		t.Fatalf("non-opt-in tool lost its own parameters: %s", probe.got)
	}
	// The probe's view alone cannot prove the gate leaves the arguments alone:
	// StripUnknownParams removes injected keys before Execute, so a
	// normalizeToolArguments that rewrites EVERY tool would still pass the
	// assertions above. The rewrite must be byte-identical for this tool.
	if got := a.normalizeToolArguments(probe.Name(), json.RawMessage(args)); string(got) != args {
		t.Fatalf("non-opt-in tool arguments rewritten:\n got %s\nwant %s", got, args)
	}
}

func TestPR6195_NormalizeToolArgumentsEdges(t *testing.T) {
	a, _ := newEditAliasGateAgent(t)
	unknown := json.RawMessage(`{"oldText":"a"}`)
	if got := a.normalizeToolArguments("not_registered_6195", unknown); string(got) != string(unknown) {
		t.Fatalf("unregistered name rewritten: %s", got)
	}
	if got := a.normalizeToolArguments("edit_file", nil); len(got) != 0 {
		t.Fatalf("empty payload rewritten: %s", got)
	}
	canonical := json.RawMessage("{\n  \"old_text\": \"a\",\n  \"new_text\": \"b\"\n}")
	if got := a.normalizeToolArguments("edit_file", canonical); string(got) != string(canonical) {
		t.Fatalf("canonical-only payload rewritten:\n got %s\nwant %s", got, canonical)
	}
	malformed := json.RawMessage(`{"oldText":`)
	if got := a.normalizeToolArguments("edit_file", malformed); string(got) != string(malformed) {
		t.Fatalf("malformed payload rewritten: %s", got)
	}
}
