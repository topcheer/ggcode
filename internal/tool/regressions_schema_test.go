// schema regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from zz_f5_llm_call_usage_review_test.go ----

type review6300Reply struct {
	resp *provider.ChatResponse
	err  error
}

// review6300Provider answers each Chat with the next scripted reply; past the
// script every call errors (so an unexpected extra Chat fails loudly).
type review6300Provider struct {
	script []review6300Reply
	chats  int
}

func (p *review6300Provider) Name() string { return "review-6300" }

func (p *review6300Provider) ChatStream(context.Context, []provider.Message, []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	return nil, errors.New("review6300Provider: ChatStream is not wired")
}

func (p *review6300Provider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 0, nil
}

func (p *review6300Provider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	i := p.chats
	p.chats++
	if i >= len(p.script) {
		return nil, errors.New("review6300Provider: script exhausted (unexpected extra Chat)")
	}
	return p.script[i].resp, p.script[i].err
}

func review6300Text(text string, u provider.TokenUsage) *provider.ChatResponse {
	return &provider.ChatResponse{
		Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock(text)}},
		Usage:   u,
	}
}

var review6300Schema = json.RawMessage("{\"type\":\"object\",\"required\":[\"title\"]}")

// Three schema-invalid answers -> three provider calls -> three sink entries,
// one per call, in call order (distinct usage per call makes order provable).
func TestReview6300M6_SchemaExhaustionForwardsEachOfThreeAttempts(t *testing.T) {
	u1 := provider.TokenUsage{InputTokens: 10, OutputTokens: 1}
	u2 := provider.TokenUsage{InputTokens: 20, OutputTokens: 2}
	u3 := provider.TokenUsage{InputTokens: 30, OutputTokens: 3}
	p := &review6300Provider{script: []review6300Reply{
		{resp: review6300Text("bad one", u1)},
		{resp: review6300Text("bad two", u2)},
		{resp: review6300Text("bad three", u3)},
	}}
	col := &usageCollector{}
	lt := LLMCallTool{Provider: p, OnUsage: col.cb}
	in := "{\"prompt\":\"extract\",\"schema\":" + string(review6300Schema) + "}"
	res, err := lt.Execute(context.Background(), json.RawMessage(in))
	if err != nil {
		t.Fatalf("system error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected a schema failure result, got: %s", res.Content)
	}
	if p.chats != 3 {
		t.Fatalf("provider Chat calls = %d, want 3", p.chats)
	}
	want := []provider.TokenUsage{u1, u2, u3}
	if !reflect.DeepEqual(col.got, want) {
		t.Fatalf("sink got %d entries %v, want exactly one per call: %v", len(col.got), col.got, want)
	}
	t.Logf("M6 schema exhaustion: chats=%d sink=%v", p.chats, col.got)
}

func review6300PNG(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.Black)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "probe.png")
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func review6300ImageInput(t *testing.T, withSchema bool) string {
	t.Helper()
	imgJSON, _ := json.Marshal([]string{review6300PNG(t)})
	in := "{\"prompt\":\"describe\",\"image_paths\":" + string(imgJSON) + ",\"model\":\"m-a\""
	if withSchema {
		in += ",\"schema\":" + string(review6300Schema)
	}
	return in + "}"
}

// Image-input fallback: candidate 1 rejects (Chat error -> no response, so no
// usage exists to forward), candidate 2 answers -> exactly ONE entry for TWO
// provider calls. An errored call produced no response in this tool's model,
// and the forward sits after the error return.
func TestReview6300M6_ImageFallbackErroredCandidateForwardsNothing(t *testing.T) {
	u2 := provider.TokenUsage{InputTokens: 200, OutputTokens: 2}
	p := &review6300Provider{script: []review6300Reply{
		{err: errors.New("model m-a rejected the image input")},
		{resp: review6300Text("seen", u2)},
	}}
	col := &usageCollector{}
	lt := LLMCallTool{Provider: p, OnUsage: col.cb, AvailableModels: func() []string { return []string{"m-a", "m-b"} }}
	res, err := lt.Execute(context.Background(), json.RawMessage(review6300ImageInput(t, false)))
	if err != nil {
		t.Fatalf("system error: %v", err)
	}
	if res.IsError {
		t.Fatalf("expected fallback success, got: %s", res.Content)
	}
	if p.chats != 2 {
		t.Fatalf("provider Chat calls = %d, want 2 (m-a errored, m-b answered)", p.chats)
	}
	if !reflect.DeepEqual(col.got, []provider.TokenUsage{u2}) {
		t.Fatalf("sink got %v, want exactly [200/2] (one per answered call)", col.got)
	}
	t.Logf("M6 image fallback (errored candidate): chats=%d sink=%v", p.chats, col.got)
}

// Image-input fallback with a schema re-ask on the serving candidate: m-a
// errors, m-b answers invalid then valid -> two answered calls -> TWO entries
// for THREE provider calls.
func TestReview6300M6_ImageFallbackWithReaskForwardsEachAnsweredCall(t *testing.T) {
	ua := provider.TokenUsage{InputTokens: 11, OutputTokens: 1}
	ub := provider.TokenUsage{InputTokens: 22, OutputTokens: 2}
	p := &review6300Provider{script: []review6300Reply{
		{err: errors.New("model m-a rejected the image input")},
		{resp: review6300Text("nope", ua)},
		{resp: review6300Text("{\"title\":\"x\"}", ub)},
	}}
	col := &usageCollector{}
	lt := LLMCallTool{Provider: p, OnUsage: col.cb, AvailableModels: func() []string { return []string{"m-a", "m-b"} }}
	res, err := lt.Execute(context.Background(), json.RawMessage(review6300ImageInput(t, true)))
	if err != nil {
		t.Fatalf("system error: %v", err)
	}
	if res.IsError {
		t.Fatalf("expected fallback success, got: %s", res.Content)
	}
	if p.chats != 3 {
		t.Fatalf("provider Chat calls = %d, want 3", p.chats)
	}
	if !reflect.DeepEqual(col.got, []provider.TokenUsage{ua, ub}) {
		t.Fatalf("sink got %v, want [11/1 22/2] (one per answered call, none for the errored one)", col.got)
	}
	t.Logf("M6 image fallback + re-ask: chats=%d sink=%v", p.chats, col.got)
}

// ---- from zz_issue1677_test.go ----

func TestIssue1677SchemaDocMatchesDefaultFalse(t *testing.T) {

	raw := string((&AskUserTool{}).Parameters())
	s := raw
	if strings.Contains(s, "Defaults to true") {
		t.Fatal("schema still claims allow_freeform defaults to true")
	}
	if !strings.Contains(s, "Defaults to false") {
		t.Fatal("schema must state the real default (false)")
	}
}

func TestIssue1677WithFreeformAliasSetsFlag(t *testing.T) {

	for _, alias := range []string{"single_with_freeform", "multi_with_freeform"} {
		q, err := normalizeAskUserQuestion(0, AskUserQuestion{
			Title:   "t",
			Prompt:  "p",
			Kind:    alias,
			Choices: []AskUserChoice{{Label: "a"}, {Label: "b"}},
		})
		if err != nil {
			t.Fatalf("%s: %v", alias, err)
		}
		if !q.AllowFreeform {
			t.Fatalf("%s alias did not set AllowFreeform", alias)
		}
	}

	q, err := normalizeAskUserQuestion(0, AskUserQuestion{
		Title: "t", Prompt: "p", Kind: "single",
		Choices: []AskUserChoice{{Label: "a"}, {Label: "b"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if q.AllowFreeform {
		t.Fatal("plain single must default AllowFreeform=false (#804)")
	}
}

// ---- from zz_issue2583_test.go ----

func TestIssue2583SchemaDisclosesSetWindowBoundsTargeting(t *testing.T) {
	var schema struct {
		Properties map[string]struct {
			Description string `json:"description"`
		} `json:"properties"`
	}
	raw := (DesktopControlTool{}).Parameters()
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("desktop_control parameters schema is not valid JSON: %v", err)
	}

	textDesc, ok := schema.Properties["text"]
	if !ok {
		t.Fatal("schema is missing the text property")
	}
	if !strings.Contains(textDesc.Description, "set_window_bounds") {
		t.Errorf("text param description must disclose the set_window_bounds title-substring role, got: %q", textDesc.Description)
	}
	if !strings.Contains(textDesc.Description, "title substring") {
		t.Errorf("text param description must say 'title substring' for set_window_bounds, got: %q", textDesc.Description)
	}

	appDesc, ok := schema.Properties["app"]
	if !ok {
		t.Fatal("schema is missing the app property")
	}
	appDescLower := strings.ToLower(appDesc.Description)
	if strings.Contains(appDescLower, "whose window to resize") {
		t.Errorf("app param description still promises window targeting for set_window_bounds, got: %q", appDesc.Description)
	}
	if !strings.Contains(appDescLower, "not yet honored") {
		t.Errorf("app param description must flag set_window_bounds as not yet honored, got: %q", appDesc.Description)
	}

	toolDesc := (DesktopControlTool{}).Description()
	for _, want := range []string{"Target selection", "frontmost", "title substring"} {
		if !strings.Contains(toolDesc, want) {
			t.Errorf("tool description must explain set_window_bounds target selection (missing %q)", want)
		}
	}
}

// ---- from zz_issue3128_test.go ----

func TestIssue3128_SchemaHasNoDescriptionLabel(t *testing.T) {
	tool := CreateSkillTool{}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if err := json.Unmarshal(tool.Parameters(), &schema); err != nil {
		t.Fatalf("schema is not valid JSON: %v", err)
	}
	if _, ok := schema.Properties["description_label"]; ok {
		t.Error("schema still declares description_label property (#3128 V1)")
	}
	for _, r := range schema.Required {
		if r == "description_label" {
			t.Error("schema still lists description_label as required (#3128 V1)")
		}
	}

	for _, want := range []string{"name", "description", "content"} {
		found := false
		for _, r := range schema.Required {
			if r == want {
				found = true
			}
		}
		if !found {
			t.Errorf("required field %q missing from schema", want)
		}
	}
}

func TestIssue3128_SkillWriteAtomicNoTmpResidue(t *testing.T) {
	dir := t.TempDir()
	tool := CreateSkillTool{WorkingDir: dir}
	input := `{"name": "probe3128", "description": "probe skill", "content": "# body\nsome text\n"}`
	res, err := tool.Execute(context.Background(), json.RawMessage(input))
	if err != nil || res.IsError {
		t.Fatalf("create failed: err=%v res=%+v", err, res)
	}
	skillFile := filepath.Join(dir, ".ggcode", "skills", "probe3128", "SKILL.md")
	got, err := os.ReadFile(skillFile)
	if err != nil {
		t.Fatalf("skill file not on disk: %v", err)
	}
	if !strings.Contains(string(got), "some text") {
		t.Errorf("skill body truncated: %q", string(got))
	}

	entries, _ := os.ReadDir(filepath.Dir(skillFile))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temp residue left behind: %s", e.Name())
		}
	}
}

func TestIssue3128_DebugLogExportCountsComplete(t *testing.T) {
	for i := 0; i < 3; i++ {
		debug.Log("probe3128marker", "entry %d", i)
	}

	tool := DebugLogTool{}
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"action": "export", "keyword": "probe3128marker", "lines": 2000}`))
	if err != nil {
		t.Fatalf("export failed: %v", err)
	}
	if res.IsError {
		t.Fatalf("export reported error on the happy path: %s", res.Content)
	}
	if !strings.Contains(res.Content, "Exported 3 log entries") {
		t.Errorf("expected exactly 3 exported entries, got: %s", res.Content)
	}

	pathLine := ""
	for _, line := range strings.Split(res.Content, "\n") {
		if strings.HasPrefix(line, "/") || strings.HasPrefix(line, os.TempDir()) {
			pathLine = strings.TrimSpace(line)
		}
	}
	if pathLine == "" {
		t.Fatalf("no export path in result: %s", res.Content)
	}
	b, err := os.ReadFile(pathLine)
	if err != nil {
		t.Fatalf("exported file unreadable: %v", err)
	}
	if got := strings.Count(string(b), "[probe3128marker]"); got < 3 {
		t.Errorf("exported file has %d probe entries, want >= 3 (ring buffer is process-wide; exact count asserted in the result message)", got)
	}
}

// ---- from zz_issue4054_test.go ----

func TestIssue4054UnknownAlphaKeyName(t *testing.T) {
	names := []string{"backspace", "Delete", "forwardDelete", "whatever"}
	for _, k := range names {
		if !unknownAlphaKeyName(strings.ToLower(k)) {
			t.Errorf("unknownAlphaKeyName(%q) = false, want true (looks like a key name)", k)
		}
	}

	literals := []string{"a", "1", "123", "a1", "f13", "ctrl+3", "§", "", "sp ace", "f-13"}
	for _, k := range literals {
		if unknownAlphaKeyName(k) {
			t.Errorf("unknownAlphaKeyName(%q) = true, want false (eligible for literal typing)", k)
		}
	}
}

func TestIssue4055SchemaDocumentsDeleteSemantics(t *testing.T) {
	var schema struct {
		Properties map[string]struct {
			Description string `json:"description"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(DesktopControlTool{}.Parameters(), &schema); err != nil {
		t.Fatalf("unmarshal desktop_control parameters: %v", err)
	}
	textDesc := schema.Properties["text"].Description
	if textDesc == "" {
		t.Fatal("text param description missing from schema")
	}
	for _, want := range []string{"'delete' is backspace on macOS", "forward-delete"} {
		if !strings.Contains(textDesc, want) {
			t.Errorf("desktop_control text param description must document %q, got: %s", want, textDesc)
		}
	}
}

// ---- from zz_issue4058_test.go ----

func TestIssue4058MaximizeIdempotentOnAllPlatforms(t *testing.T) {
	checks := []struct {
		file  string
		must  []string
		notIn []string
	}{
		{"desktop_control_linux.go",
			[]string{"windowstate", "--add", "--maximized"},
			[]string{"--toggle"}},
		{"desktop_control_darwin.go",
			[]string{"set fullscreen of front window to true"},
			[]string{"to not fullscreen of front window"}},
		{"desktop_control_windows.go",
			[]string{"pShowWindow.Call(uintptr(h), swMaximize)"},
			[]string{"pIsIconic"}},
	}
	for _, c := range checks {
		src, err := os.ReadFile(c.file)
		if err != nil {
			t.Fatalf("read %s: %v", c.file, err)
		}
		s := string(src)
		for _, want := range c.must {
			if !strings.Contains(s, want) {
				t.Errorf("%s must contain %q (idempotent maximize, #4058)", c.file, want)
			}
		}
		for _, banned := range c.notIn {
			if strings.Contains(s, banned) {
				t.Errorf("%s must not contain %q (toggle/un-maximize semantics or dead code, #4058)", c.file, banned)
			}
		}
	}
}

func TestIssue4058SchemaDocumentsIdempotency(t *testing.T) {
	desc := DesktopControlTool{}.Description()
	if !strings.Contains(desc, "maximize_window is idempotent") {
		t.Errorf("description must document maximize_window idempotency, got: %s", desc)
	}
}

// ---- from zz_issue4713_test.go ----

func TestIssue4713_HeadlessInSchema(t *testing.T) {
	schema := string((&MobileDeviceTool{}).Parameters())
	for _, frag := range []string{
		`"headless"`,
		`"type": "boolean"`,
		"skip returning the image data",
	} {
		if !strings.Contains(schema, frag) {
			t.Errorf("mobile_device schema lost required fragment %q (headless must stay declared)", frag)
		}
	}
}

// ---- from zz_issue4992_test.go ----

// #4992: multi_file_read deduped by path alone, silently dropping a second
// same-file window requested in one call. The dedup key is now
// (path, offset, limit): distinct windows survive (second block marked
// "(cont.)"), identical duplicate windows collapse and surface in the
// summary as deduped=N while requested= reflects the original entry count.

func writeIssue4992Fixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "fixture.txt")
	var b strings.Builder
	for i := 1; i <= 30; i++ {
		b.WriteString(uniq4992Line(i))
		b.WriteString("\n")
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	return path
}

func uniq4992Line(i int) string {
	return "L" + string(rune('A'+i-1)) + "X9"
}

func runIssue4992Read(t *testing.T, entries []map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"files": entries})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	res, err := (MultiFileRead{}).Execute(context.Background(), json.RawMessage(raw))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res.IsError {
		t.Fatalf("unexpected tool error: %s", res.Content)
	}
	return res.Content
}

func TestMultiFileReadSameFileDualWindow(t *testing.T) {
	path := writeIssue4992Fixture(t)
	got := runIssue4992Read(t, []map[string]any{
		{"path": path, "offset": 1, "limit": 3},
		{"path": path, "offset": 25, "limit": 3},
	})

	// Both windows must be present - the pre-fix behavior dropped the second.
	for _, want := range []string{uniq4992Line(1), uniq4992Line(25)} {
		if !strings.Contains(got, want) {
			t.Errorf("second-window regression: %q missing from result:\n%s", want, got)
		}
	}
	// The second same-file block is explicitly marked as a continuation.
	if !strings.Contains(got, "(cont.)") {
		t.Errorf("continuation marker missing for second window:\n%s", got)
	}
	// Summary must reflect the original request: 2 entries, none deduped.
	if !strings.Contains(got, "requested=2") || !strings.Contains(got, "deduped=0") {
		t.Errorf("summary must report requested=2 deduped=0:\n%s", got)
	}
}

func TestMultiFileReadIdenticalWindowDedupe(t *testing.T) {
	path := writeIssue4992Fixture(t)
	got := runIssue4992Read(t, []map[string]any{
		{"path": path, "offset": 5, "limit": 4},
		{"path": path, "offset": 5, "limit": 4},
	})

	if !strings.Contains(got, uniq4992Line(5)) {
		t.Errorf("window content missing:\n%s", got)
	}
	if n := strings.Count(got, "=== FILE:"); n != 1 {
		t.Errorf("identical duplicate windows must collapse to one block, got %d blocks:\n%s", n, got)
	}
	if !strings.Contains(got, "requested=2") || !strings.Contains(got, "deduped=1") {
		t.Errorf("summary must report requested=2 deduped=1:\n%s", got)
	}
}

func TestMultiFileReadSchemaDocumentsWindowSemantics(t *testing.T) {
	schema := string((MultiFileRead{}).Parameters())
	for _, want := range []string{"different offset/limit windows", "collapsed"} {
		if !strings.Contains(schema, want) {
			t.Errorf("schema must document same-file window semantics (%q missing): %s", want, schema)
		}
	}
}
