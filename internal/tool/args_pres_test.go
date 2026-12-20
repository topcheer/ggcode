package tool

import (
	"strings"
	"testing"
)

func argFieldLines(fields []ArgField) []string {
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		out = append(out, f.Line())
	}
	return out
}

func TestDescribeToolArgs(t *testing.T) {
	cases := []struct {
		name      string
		tool      string
		args      string
		wantLines []string
		wantBody  string
	}{
		{
			name:      "key order is preserved",
			tool:      "mcp__srv__t",
			args:      `{"zeta":"1","alpha":"2","mid":true}`,
			wantLines: []string{"Zeta  1", "Alpha  2", "Mid"},
		},
		{
			name:      "empty values and false flags are dropped",
			tool:      "mcp__srv__t",
			args:      `{"a":"","b":null,"c":false,"d":[],"e":{},"g":"x"}`,
			wantLines: []string{"G  x"},
		},
		{
			name:      "long text becomes a summary plus body",
			tool:      "write_file",
			args:      `{"file_path":"/tmp/a.txt","content":"l1\nl2\nl3"}`,
			wantLines: []string{"File  /tmp/a.txt", "Content  \u00b7  8 B \u00b7 3 lines"},
			wantBody:  "l1\nl2\nl3",
		},
		{
			name:      "short string lists stay inline",
			tool:      "mcp__srv__t",
			args:      `{"labels":["bug","tui"],"files":["a.go","b.go","c.go"]}`,
			wantLines: []string{"Labels  bug, tui", "Files  a.go, b.go, c.go"},
		},
		{
			name:      "description forming the header is not repeated",
			tool:      "my_plugin_tool",
			args:      `{"description":"Do the thing","x":1}`,
			wantLines: []string{"X  1"},
		},
		{
			name:      "audit metadata is hidden",
			tool:      "mcp__srv__t",
			args:      `{"arg_rationale":"because I said so","x":1}`,
			wantLines: []string{"X  1"},
		},
		{
			name:      "nested values render as pretty JSON",
			tool:      "mcp__srv__t",
			args:      `{"filter":{"a":1,"b":[true,null]},"items":[{"k":"v"}]}`,
			wantLines: []string{"Filter  \u00b7  object \u00b7 2 key(s)", "Items  \u00b7  1 items"},
			wantBody:  "{\n  \"a\": 1,\n  \"b\": [\n    true,\n    null\n  ]\n}",
		},
		{
			name:      "numbers keep their textual form",
			tool:      "mcp__srv__t",
			args:      `{"timeout":30,"ratio":1.50,"big":12345678901234567890}`,
			wantLines: []string{"Timeout  30", "Ratio  1.50", "Big  12345678901234567890"},
		},
		{
			name:      "non-JSON input becomes a single Input field",
			tool:      "x",
			args:      "plain text input",
			wantLines: []string{"Input  plain text input"},
		},
		{
			name:      "empty object yields nothing",
			tool:      "x",
			args:      `{}`,
			wantLines: nil,
		},
	}
	for _, tc := range cases {
		fields := DescribeToolArgs(tc.tool, tc.args)
		if got := argFieldLines(fields); strings.Join(got, "\n") != strings.Join(tc.wantLines, "\n") {
			t.Fatalf("%s: lines = %q, want %q", tc.name, got, tc.wantLines)
		}
		if tc.wantBody != "" {
			found := false
			for _, f := range fields {
				if f.Body == tc.wantBody {
					found = true
				}
			}
			if !found {
				t.Fatalf("%s: no field carries body %q in %+v", tc.name, tc.wantBody, fields)
			}
		}
	}
}

func TestDescribeToolArgsLongListBecomesBullets(t *testing.T) {
	items := make([]string, 0, 30)
	for i := 0; i < 30; i++ {
		items = append(items, "internal/tui2/file_with_a_long_name_"+string(rune('a'+i))+".go")
	}
	raw := `{"files":["` + strings.Join(items, `","`) + `"]}`
	fields := DescribeToolArgs("multi_file_read", raw)
	if len(fields) != 1 || fields[0].Kind != ArgFieldLong {
		t.Fatalf("long list field = %+v, want Long", fields)
	}
	if fields[0].Value != "30 items" || !strings.HasPrefix(fields[0].Body, "- internal/tui2/") {
		t.Fatalf("long list field = %+v", fields[0])
	}
}

func TestArgLabelHumanizesUnknownKeys(t *testing.T) {
	cases := map[string]string{
		"file_path":  "File",
		"user_id":    "User ID",
		"maxCount":   "Max Count",
		"api_url":    "API URL",
		"wait_for_x": "Wait For X",
		"HTTPStatus": "HTTP Status",
		"ids":        "IDs",
	}
	for key, want := range cases {
		if got := ArgLabel(key); got != want {
			t.Fatalf("ArgLabel(%q) = %q, want %q", key, got, want)
		}
	}
}

func TestSplitMCPToolName(t *testing.T) {
	cases := []struct {
		name   string
		in     string
		server string
		tool   string
		ok     bool
	}{
		{"mcp name", "mcp__github__create_issue", "github", "create_issue", true},
		{"padded", "  mcp__a__b ", "a", "b", true},
		{"tool keeps double underscores", "mcp__srv__do__thing", "srv", "do__thing", true},
		{"builtin", "read_file", "", "", false},
		{"prefix only", "mcp__", "", "", false},
		{"missing tool", "mcp__srv__", "", "", false},
		{"missing server", "mcp____tool", "", "", false},
	}
	for _, tc := range cases {
		server, toolName, ok := SplitMCPToolName(tc.in)
		if ok != tc.ok || server != tc.server || toolName != tc.tool {
			t.Fatalf("%s: SplitMCPToolName(%q) = %q,%q,%v; want %q,%q,%v", tc.name, tc.in, server, toolName, ok, tc.server, tc.tool, tc.ok)
		}
	}
}

func TestDescribeToolMCPHeaderShowsToolAndServer(t *testing.T) {
	pres := DescribeTool("mcp__github__create_issue", `{"owner":"topcheer","repo":"ggcode"}`)
	if pres.DisplayName != "Create Issue" || pres.Detail != "\u00b7 github" {
		t.Fatalf("mcp presentation = %+v, want Create Issue / \u00b7 github", pres)
	}
	if got := FormatToolInline(pres.DisplayName, pres.Detail); got != "Create Issue \u00b7 github" {
		t.Fatalf("inline mcp label = %q", got)
	}
	// A description argument still wins, like for every other tool.
	pres = DescribeTool("mcp__github__create_issue", `{"description":"Ship the fix"}`)
	if pres.DisplayName != "Ship the fix" {
		t.Fatalf("mcp presentation with description = %+v", pres)
	}
}

func TestPrettyJSONText(t *testing.T) {
	pretty, ok := PrettyJSONText(`{"items":[1,2],"ok":true}`)
	if !ok {
		t.Fatal("object document not recognized")
	}
	want := "{\n  \"items\": [\n    1,\n    2\n  ],\n  \"ok\": true\n}"
	if pretty != want {
		t.Fatalf("pretty = %q, want %q", pretty, want)
	}
	if pretty, ok := PrettyJSONText("  [1, 2]\n"); !ok || pretty != "[\n  1,\n  2\n]" {
		t.Fatalf("array document = %q %v", pretty, ok)
	}
	// Numbers keep their textual form and HTML is not escaped.
	if pretty, ok := PrettyJSONText(`{"n":12345678901234567890,"html":"<b>&"}`); !ok || !strings.Contains(pretty, "12345678901234567890") || !strings.Contains(pretty, "\"<b>&\"") {
		t.Fatalf("number/html handling = %q %v", pretty, ok)
	}
	for _, plain := range []string{"hello\nworld", `"quoted"`, `{"a":1} trailing`, "", "42"} {
		if _, ok := PrettyJSONText(plain); ok {
			t.Fatalf("PrettyJSONText(%q) accepted a non-document", plain)
		}
	}
}
