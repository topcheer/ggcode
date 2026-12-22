package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeEditKeyAliases(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "camelCase copied, alias kept", in: `{"oldText":"a","newText":"b"}`,
			want: `{"newText":"b","new_text":"b","oldText":"a","old_text":"a"}`},
		{name: "anthropic snake names copied", in: `{"old_string":"a","new_string":"b"}`,
			want: `{"new_string":"b","new_text":"b","old_string":"a","old_text":"a"}`},
		{name: "mixed aliases in one object", in: `{"old_string":"a","newText":"b"}`,
			want: `{"newText":"b","new_text":"b","old_string":"a","old_text":"a"}`},
		{name: "canonical wins over every alias", in: `{"old_text":"canon","oldText":"alias","old_string":"x","new_text":"c","newText":"d","new_string":"y"}`,
			want: `{"old_text":"canon","oldText":"alias","old_string":"x","new_text":"c","newText":"d","new_string":"y"}`},
		{name: "alias copied only for the missing canonical key", in: `{"oldText":"a","new_text":"c","new_string":"y"}`,
			want: `{"new_string":"y","new_text":"c","oldText":"a","old_text":"a"}`},
		{name: "nested files[].edits[]", in: `{"files":[{"path":"/x","edits":[{"oldText":"a","newText":"b"},{"old_string":"c","new_string":"d"}]}]}`,
			want: `{"files":[{"edits":[{"newText":"b","new_text":"b","oldText":"a","old_text":"a"},{"new_string":"d","new_text":"d","old_string":"c","old_text":"c"}],"path":"/x"}]}`},
		{name: "array root", in: `[{"oldText":"a"}]`,
			want: `[{"oldText":"a","old_text":"a"}]`},
		{name: "malformed JSON passed through", in: `{"oldText":`,
			want: `{"oldText":`},
		{name: "trailing garbage passed through", in: `{"oldText":"a"} oops`,
			want: `{"oldText":"a"} oops`},
		{name: "empty input passed through", in: ``,
			want: ``},
		{name: "numbers and bools untouched", in: `{"replace_all":true,"count":3,"oldText":"x"}`,
			want: `{"count":3,"oldText":"x","old_text":"x","replace_all":true}`},
		{name: "big integers stay exact", in: `{"n":12345678901234567890,"oldText":"x"}`,
			want: `{"n":12345678901234567890,"oldText":"x","old_text":"x"}`},
		{name: "non-string alias value copied verbatim (the decode reports the type)", in: `{"newText":{"a":1}}`,
			want: `{"newText":{"a":1},"new_text":{"a":1}}`},
		{name: "unknown camelCase keys are not aliases", in: `{"oldStr":"a","newStr":"b","foo":1}`,
			want: `{"oldStr":"a","newStr":"b","foo":1}`},
	}
	for _, tc := range cases {
		got := string(NormalizeEditKeyAliases(json.RawMessage(tc.in)))
		if got != tc.want {
			t.Errorf("%s: NormalizeEditKeyAliases(%s)\n got %s\nwant %s", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestNormalizeEditKeyAliases_CanonicalOnlyIsByteIdentical(t *testing.T) {
	in := json.RawMessage("{\n  \"old_text\" : \"a\",\n  \"new_text\": \"b\"\n}")
	got := NormalizeEditKeyAliases(in)
	if string(got) != string(in) {
		t.Fatalf("canonical-only payload was rewritten:\n got %s\nwant %s", got, in)
	}
	if &got[0] != &in[0] {
		t.Errorf("canonical-only payload should be returned as-is, not re-marshalled")
	}
}

func TestEditKeysHint(t *testing.T) {
	cases := []struct {
		name string
		keys []string
		want string
	}{
		{name: "unknown keys add nothing", keys: nil, want: ""},
		{name: "empty object", keys: []string{}, want: " (got keys: none; expected old_text/new_text)"},
		{name: "lists keys", keys: []string{"newText", "oldText"}, want: " (got keys: newText, oldText; expected old_text/new_text)"},
	}
	for _, tc := range cases {
		if got := editKeysHint(tc.keys); got != tc.want {
			t.Errorf("%s: editKeysHint(%v) = %q, want %q", tc.name, tc.keys, got, tc.want)
		}
	}
}

func TestEditKeys_ReadOriginalPayload(t *testing.T) {
	// The hint must list the keys as the model sent them, never the canonical
	// keys the normalizer adds afterwards.
	nested, _ := json.Marshal(map[string]any{
		"edits": []map[string]any{{"oldText": "", "newText": "x"}, {}, nil},
	})
	got := editsKeys(nested)
	want := [][]string{{"newText", "oldText"}, {}, nil}
	if len(got) != len(want) {
		t.Fatalf("editsKeys returned %d entries, want %d", len(got), len(want))
	}
	for i := range want {
		if len(got[i]) != len(want[i]) {
			t.Fatalf("editsKeys[%d] = %v, want %v", i, got[i], want[i])
		}
		for j := range want[i] {
			if got[i][j] != want[i][j] {
				t.Errorf("editsKeys[%d][%d] = %q, want %q", i, j, got[i][j], want[i][j])
			}
		}
	}

	files, _ := json.Marshal(map[string]any{
		"files": []map[string]any{
			{"edits": []map[string]any{{"foo": "bar"}}},
			{"edits": []map[string]any{{"oldText": "a", "oldText2": "b"}}},
		},
	})
	fkeys := filesEditsKeys(files)
	if len(fkeys) != 2 || len(fkeys[0]) != 1 || len(fkeys[1]) != 1 {
		t.Fatalf("filesEditsKeys shape = %v", fkeys)
	}
	if got := nth(nth(fkeys, 0), 0); len(got) != 1 || got[0] != "foo" {
		t.Errorf("files[0].edits[0] keys = %v, want [foo]", got)
	}
	if got := nth(nth(fkeys, 1), 0); len(got) != 2 || got[0] != "oldText" || got[1] != "oldText2" {
		t.Errorf("files[1].edits[0] keys = %v, want [oldText oldText2]", got)
	}
	if nth(nth(fkeys, 9), 0) != nil || nth(nth(fkeys, 0), 9) != nil {
		t.Errorf("out-of-range key lookups must yield nil, not panic")
	}
	if objectKeys(json.RawMessage(`{"b":1,"a":2}`))[0] != "a" || objectKeys(json.RawMessage(`null`)) != nil ||
		objectKeys(json.RawMessage(`[1]`)) != nil || objectKeys(json.RawMessage(`{`)) != nil {
		t.Errorf("objectKeys must sort object keys and return nil for non-objects")
	}
}

func writeAliasFixture(t *testing.T) string {
	t.Helper()
	fp := filepath.Join(t.TempDir(), "alias_sample.txt")
	if err := os.WriteFile(fp, []byte("alpha\nbeta\ngamma\n"), 0644); err != nil {
		t.Fatal(err)
	}
	return fp
}

// Decoder-level rewrite (defense in depth): Execute is called directly, the
// way code_execution's sandbox reaches a tool. The live runtime path - where
// ValidateRequiredParams runs BEFORE Execute and used to reject this payload -
// is pinned in internal/agent (TestPR6195_EditFileTopLevelAliasesThroughTheGate).
func TestEditFile_CamelCaseTopLevelAliases(t *testing.T) {
	fp := writeAliasFixture(t)
	input, _ := json.Marshal(map[string]any{"file_path": fp, "oldText": "alpha", "newText": "ALPHA"})
	res, err := EditFile{}.Execute(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("camelCase edit_file payload rejected: %s", res.Content)
	}
	got, _ := os.ReadFile(fp)
	if string(got) != "ALPHA\nbeta\ngamma\n" {
		t.Errorf("edit_file did not apply camelCase payload: %q", got)
	}

	// Anthropic-style names on the top level too.
	input, _ = json.Marshal(map[string]any{"file_path": fp, "old_string": "beta", "new_string": "BETA"})
	res, err = EditFile{}.Execute(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("old_string/new_string edit_file payload rejected: %s", res.Content)
	}
	got, _ = os.ReadFile(fp)
	if string(got) != "ALPHA\nBETA\ngamma\n" {
		t.Errorf("edit_file did not apply old_string/new_string payload: %q", got)
	}
}

func TestMultiEditFile_CamelCaseAliasesApplied(t *testing.T) {
	fp := writeAliasFixture(t)
	input, _ := json.Marshal(map[string]any{
		"file_path": fp,
		"edits": []map[string]string{
			{"oldText": "alpha", "newText": "ALPHA"},
			{"old_string": "gamma", "new_string": "GAMMA"},
		},
	})
	res, err := MultiEditFile{}.Execute(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("multi_edit_file rejected aliased edits: %s", res.Content)
	}
	got, _ := os.ReadFile(fp)
	if string(got) != "ALPHA\nbeta\nGAMMA\n" {
		t.Errorf("multi_edit_file did not apply both aliased edits: %q", got)
	}
}

func TestMultiEditFile_PreviewAcceptsCamelCaseAliases(t *testing.T) {
	fp := writeAliasFixture(t)
	input, _ := json.Marshal(map[string]any{
		"file_path": fp,
		"edits":     []map[string]string{{"oldText": "alpha", "newText": "ALPHA"}, {"newText": "GAMMA", "oldText": "gamma"}},
	})
	plans, err := MultiEditFile{}.PreviewChanges(input)
	if err != nil {
		t.Fatalf("PreviewChanges rejected camelCase edits: %v", err)
	}
	if len(plans) != 1 || plans[0].NewContent != "ALPHA\nbeta\nGAMMA\n" {
		t.Fatalf("PreviewChanges plan = %+v", plans)
	}
}

func TestMultiFileEdit_CamelCaseAliasesApplied(t *testing.T) {
	fp := writeAliasFixture(t)
	input, _ := json.Marshal(map[string]any{
		"files": []map[string]any{
			{"path": fp, "edits": []map[string]string{
				{"oldText": "alpha", "newText": "ALPHA"},
				{"newText": "GAMMA", "oldText": "gamma"},
			}},
		},
	})
	res, err := MultiFileEdit{}.Execute(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("multi_file_edit rejected camelCase edits: %s", res.Content)
	}
	got, _ := os.ReadFile(fp)
	if string(got) != "ALPHA\nbeta\nGAMMA\n" {
		t.Errorf("multi_file_edit did not apply both camelCase edits: %q", got)
	}
}

func TestMultiFileEdit_EmptyOldTextListsKeys(t *testing.T) {
	fp := writeAliasFixture(t)
	cases := []struct {
		name string
		edit string
		want string
	}{
		{name: "genuinely empty object", edit: `{}`,
			want: "files[0].edits[0]: old_text must not be empty (got keys: none; expected old_text/new_text)"},
		{name: "only unknown keys", edit: `{"foo":"bar"}`,
			want: "files[0].edits[0]: old_text must not be empty (got keys: foo; expected old_text/new_text)"},
		{name: "recognized alias with an empty value", edit: `{"oldText":"","newText":"x"}`,
			want: "files[0].edits[0]: old_text must not be empty (got keys: newText, oldText; expected old_text/new_text)"},
	}
	for _, tc := range cases {
		input := json.RawMessage(`{"files":[{"path":"` + filepath.ToSlash(fp) + `","edits":[` + tc.edit + `]}]}`)
		res, err := MultiFileEdit{}.Execute(context.Background(), input)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !res.IsError {
			t.Fatalf("%s: expected an error result, got %s", tc.name, res.Content)
		}
		if res.Content != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, res.Content, tc.want)
		}
	}
}

func TestMultiEditFile_EmptyOldTextListsKeys(t *testing.T) {
	fp := writeAliasFixture(t)
	cases := []struct {
		name string
		edit string
		want string
	}{
		{name: "genuinely empty object", edit: `{}`,
			want: "edits[0]: old_text must not be empty (got keys: none; expected old_text/new_text)"},
		{name: "only unknown keys", edit: `{"foo":"bar"}`,
			want: "edits[0]: old_text must not be empty (got keys: foo; expected old_text/new_text)"},
	}
	for _, tc := range cases {
		input := json.RawMessage(`{"file_path":"` + filepath.ToSlash(fp) + `","edits":[` + tc.edit + `]}`)
		res, err := MultiEditFile{}.Execute(context.Background(), input)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !res.IsError || res.Content != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, res.Content, tc.want)
		}
	}
}

// Decoder-level hint (Execute called directly - code_execution's path). In
// the live runtime an empty old_text is stopped earlier, by the agent's
// ValidateRequiredParams, with its own "missing required parameter" message.
func TestEditFile_EmptyOldTextListsKeys(t *testing.T) {
	fp := writeAliasFixture(t)
	input, _ := json.Marshal(map[string]any{"file_path": fp, "oldText": "", "newText": "x"})
	res, err := EditFile{}.Execute(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	want := "Error: missing required parameter: old_text (got keys: file_path, newText, oldText; expected old_text/new_text)"
	if !res.IsError || res.Content != want {
		t.Errorf("edit_file empty old_text:\n got %s\nwant %s", res.Content, want)
	}

	// A missing file_path is reported on its own, without the key list.
	input, _ = json.Marshal(map[string]any{"oldText": "", "newText": "x"})
	res, err = EditFile{}.Execute(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if want := "Error: missing required parameters: file_path, old_text"; !res.IsError || res.Content != want {
		t.Errorf("edit_file missing file_path:\n got %s\nwant %s", res.Content, want)
	}
}

func TestPlanTextEdits_EmptyOldTextWithoutKeysKeepsMessage(t *testing.T) {
	_, _, msg := planTextEdits("x\n", []textEdit{{NewText: "y"}})
	if msg != "edits[0]: old_text must not be empty" {
		t.Errorf("planTextEdits without key info changed its message: %q", msg)
	}
	_, _, msg = planTextEdits("x\n", []textEdit{{NewText: "y", Keys: []string{"foo"}}})
	if msg != "edits[0]: old_text must not be empty (got keys: foo; expected old_text/new_text)" {
		t.Errorf("planTextEdits with keys: %q", msg)
	}
}

// The edit tools opt into the agent's admission-time rewrite (#6195); the
// other file tools do not - opt-in keeps a tool whose real parameter is, say,
// old_string from gaining an old_text key it never asked for.
func TestArgumentNormalizer_EditToolsOptIn(t *testing.T) {
	raw := json.RawMessage(`{"file_path":"/x","oldText":"a","newText":"b"}`)
	want := string(NormalizeEditKeyAliases(raw))
	for _, tc := range []struct {
		name string
		t    Tool
	}{
		{"edit_file", EditFile{}},
		{"multi_edit_file", MultiEditFile{}},
		{"multi_file_edit", MultiFileEdit{}},
	} {
		n, ok := tc.t.(ArgumentNormalizer)
		if !ok {
			t.Errorf("%s does not implement ArgumentNormalizer", tc.name)
			continue
		}
		if got := string(n.NormalizeArguments(raw)); got != want {
			t.Errorf("%s NormalizeArguments = %s, want %s", tc.name, got, want)
		}
		// Idempotent: a second pass over admitted bytes changes nothing.
		if again := string(n.NormalizeArguments(json.RawMessage(want))); again != want {
			t.Errorf("%s NormalizeArguments is not idempotent: %s", tc.name, again)
		}
	}
	for _, tc := range []struct {
		name string
		t    Tool
	}{
		{"write_file", WriteFile{}},
		{"multi_file_write", MultiFileWrite{}},
	} {
		if _, ok := tc.t.(ArgumentNormalizer); ok {
			t.Errorf("%s must not opt in: its parameters have no aliases", tc.name)
		}
	}
}

// An aliased edit_file reads as Edit, not Create: the label checks old_text,
// which the alias hid (DescribeTool feeds the TUI rows, webui, desktop and ACP titles).
func TestDescribeTool_EditFileAliasesLabelAsEdit(t *testing.T) {
	canonical := DescribeTool("edit_file", `{"file_path":"demo.go","old_text":"old\n","new_text":"new\n"}`)
	for _, args := range []string{
		`{"file_path":"demo.go","oldText":"old\n","newText":"new\n"}`,
		`{"file_path":"demo.go","old_string":"old\n","new_string":"new\n"}`,
	} {
		got := DescribeTool("edit_file", args)
		if got != canonical {
			t.Errorf("DescribeTool(%s) = %+v, want the canonical presentation %+v", args, got, canonical)
		}
		if strings.Contains(got.DisplayName, "Create") {
			t.Errorf("DescribeTool(%s) labelled the edit as a create: %+v", args, got)
		}
	}
	// An edit without any old text is still a create.
	if got := DescribeTool("edit_file", `{"file_path":"demo.go","new_text":"x"}`); !strings.Contains(got.DisplayName, "Create") {
		t.Errorf("edit_file without old_text must still label as Create, got %+v", got)
	}
}
