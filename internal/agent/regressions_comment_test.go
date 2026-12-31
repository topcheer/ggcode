// comment regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"strings"
	"testing"
)

// ---- from zz_issue3618_test.go ----

func TestIssue3618_RuleNameAfterDisableStillFlags(t *testing.T) {
	real := []string{
		"/* eslint-disable semi */\n",
		"// eslint-disable quotes\n",
		"/* eslint-disable semi, quotes */\n",
		"a.js",
	}
	real = real[:3]
	for _, added := range real {
		if w := checkSuppressionDirectives("a.js", "", added); len(w) == 0 {
			t.Fatalf("real scoped disable skipped as prose: %q", added)
		}
	}
}

func TestIssue3618_CommentStartProseStillSkipped(t *testing.T) {

	prose := []string{
		"<!-- eslint-disable is banned here -->\n",
		"/* eslint-disable in this repo is forbidden */\n",
	}
	for _, added := range prose {
		if w := checkSuppressionDirectives("a.html", "", added); len(w) != 0 {
			t.Fatalf("comment-start prose flagged: %q -> %v", added, w)
		}
	}

	for _, added := range []string{
		"/* do not use eslint-disable in this repo */\n",
		"<!-- we avoid eslint-disable here -->\n",
	} {
		if w := checkSuppressionDirectives("a.js", "", added); len(w) != 0 {
			t.Fatalf("word-before prose flagged: %q -> %v", added, w)
		}
	}
}

func TestIssue3618_UnitDisambiguator(t *testing.T) {

	if proseContinuation("semi", true) || proseContinuation("quotes", true) {
		t.Fatal("bare rule identifier treated as prose at comment-start")
	}

	if !proseContinuation("is banned here", true) || !proseContinuation("in this repo", true) {
		t.Fatal("function-word continuation not treated as prose")
	}

	if !proseContinuation("sparingly", false) || !proseContinuation("is banned", false) {
		t.Fatal("word-before prose continuation misjudged")
	}

	if proseContinuation("no-foo", false) || proseContinuation("no-console, no-alert", false) {
		t.Fatal("punctuated rule list treated as prose")
	}
}

// ---- from zz_issue526_527_test.go ----

func TestCheckDeprecatedAPI_CommentMentionDoesNotSwallowNewCall(t *testing.T) {
	old := `package main

import "strings"

// TODO: remove strings.Title usage from this file.
func normalize(s string) string { return s }
`
	newContent := `package main

import "strings"

// TODO: remove strings.Title usage from this file.
func normalize(s string) string { return strings.Title(s) }
`
	got := checkDeprecatedAPI("main.go", old, newContent)
	if !strings.Contains(got, "strings.Title") {
		t.Errorf("#527 Bug A: new strings.Title call swallowed by old comment mention; got: %q", got)
	}
}

func TestCheckDeprecatedAPI_MultisetDeltaCountsOccurrences(t *testing.T) {
	old := `package main

import "strings"

func a() { _ = strings.Title("x") }
func b() {}
`
	newContent := `package main

import "strings"

func a() { _ = strings.Title("x") }
func b() { _ = strings.Title("y") }
`
	got := checkDeprecatedAPI("main.go", old, newContent)
	if !strings.Contains(got, "strings.Title") {
		t.Errorf("second strings.Title occurrence must warn, got: %q", got)
	}
}

func TestCheckDeprecatedAPI_ImportAliasMatched(t *testing.T) {
	old := "package main\n\nfunc f() {}\n"
	newContent := `package main

import t "strings"

func f() { _ = t.Title("x") }
`
	got := checkDeprecatedAPI("main.go", old, newContent)
	if !strings.Contains(got, "strings.Title") {
		t.Errorf("#527 Bug B: aliased t.Title call not matched to canonical strings.Title rule; got: %q", got)
	}
}

func TestCheckDeprecatedAPI_AliasNoFalsePositiveOnUnrelatedPkg(t *testing.T) {
	old := "package main\n\nfunc f() {}\n"
	newContent := `package main

import t "strconv"

func f() { _ = t.Title("x") }
`
	got := checkDeprecatedAPI("main.go", old, newContent)
	if strings.Contains(got, "deprecated") {
		t.Errorf("strconv.Title (undefined but non-deprecated pkg) must not warn, got: %q", got)
	}
}

func TestConfigSyntaxCheck_BinaryPlistSkipped(t *testing.T) {
	content := "bplist00\x00\x00\x00\x08\x00\x00\x00\x00\x00\x00\x01\x01\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x09"
	if got := configSyntaxCheck("com.example.app.plist", content); got != "" {
		t.Errorf("binary plist must be skipped, got warning: %q", got)
	}
}

func TestConfigSyntaxCheck_XMLPlistStillValidated(t *testing.T) {
	broken := "<?xml version=\"1.0\"?><plist version=\"1.0\"><dict><key>a</key"
	if got := configSyntaxCheck("com.example.app.plist", broken); got == "" {
		t.Error("truncated XML plist must still warn")
	}
	valid := "<?xml version=\"1.0\"?><plist version=\"1.0\"><dict><key>a</key><string>b</string></dict></plist>"
	if got := configSyntaxCheck("com.example.app.plist", valid); got != "" {
		t.Errorf("valid XML plist must not warn, got: %q", got)
	}
}

// ---- from zz_issue575_test.go ----

func TestIssue575_ConfigSyntaxRegistered(t *testing.T) {
	registerAllChecks()
	found := false
	for _, check := range allChecks {
		if check.Name == "config-syntax" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("config-syntax check not registered in allChecks")
	}
}

func TestIssue575_UnclosedBlockComment(t *testing.T) {
	tests := []struct {
		name    string
		content string
		wantErr bool
	}{
		{
			name:    "valid JSONC with closed block comment",
			content: `{ "x": 1 /* comment */, "y": 2 }`,
			wantErr: false,
		},
		{
			name:    "unclosed block comment at end",
			content: `{ /* unclosed\n"x": 1 }`,
			wantErr: true,
		},
		{
			name:    "unclosed block comment in middle",
			content: `{ "x": 1, /* unclosed "y": 2, "z": 3 }`,
			wantErr: true,
		},
		{
			name:    "valid line comment",
			content: `{ "x": 1, // line comment\n"y": 2 }`,
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stripped, err := stripJSONComments(tt.content)
			if tt.wantErr && err == nil {
				t.Errorf("stripJSONComments() expected error, got nil")
			}
			if !tt.wantErr && err != nil {
				t.Errorf("stripJSONComments() unexpected error: %v", err)
			}
			if !tt.wantErr && stripped == "" {
				t.Errorf("stripJSONComments() returned empty string for valid input")
			}
		})
	}
}

func TestIssue575_YAML_DuplicateKeys(t *testing.T) {
	tests := []struct {
		name    string
		content string
		wantDup bool
	}{
		{
			name: "valid YAML",
			content: `name: test
value: 123`,
			wantDup: false,
		},
		{
			name: "duplicate keys at root level",
			content: `name: test
name: duplicate`,
			wantDup: true,
		},
		{
			name: "duplicate keys in nested mapping",
			content: `config:
  key: value1
  key: value2`,
			wantDup: true,
		},
		{
			name: "unique keys in nested mappings",
			content: `config:
  key1: value1
  key2: value2`,
			wantDup: false,
		},
		{
			name: "duplicate keys across different sections",
			content: `section1:
  key: value1
section2:
  key: value2`,
			wantDup: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			warning := validateYAML("test.yaml", tt.content)
			hasDup := warning != "" && len(warning) > 0
			if tt.wantDup && !hasDup {
				t.Errorf("validateYAML() expected duplicate key warning, got none")
			}
			if !tt.wantDup && hasDup {
				t.Errorf("validateYAML() unexpected warning: %s", warning)
			}
		})
	}
}

// ---- from zz_r166_placeholdertest_test.go ----

func TestR166PlaceholderCommentFP(t *testing.T) {
	cases := []struct {
		name string
		file string
		code string
	}{
		{"Py comment mentions raise", "app.py", "# for unsupported ops we raise NotImplementedError here\nvalue = 1\n"},
		{"Py docstring documents raise", "app.py", "def f():\n    \"\"\"Will raise NotImplementedError if unsupported.\"\"\"\n    return 1\n"},
		{"Go comment mentions panic", "main.go", "package main\n\n// legacy path used to panic(\"not implemented\") before v2\nfunc f() {}\n"},
		{"Control: real placeholder py", "app.py", "def f(x):\n    raise NotImplementedError\n"},
	}
	for _, c := range cases {
		w := checkPlaceholderCode(c.file, "", c.code)
		if c.name == "Control: real placeholder py" {
			if len(w) != 1 {
				t.Errorf("%s: expected exactly 1 warning, got %d: %v", c.name, len(w), w)
			}
			continue
		}
		if len(w) != 0 {
			t.Errorf("%s (issue #730 FP): expected 0 warnings, got %d: %v", c.name, len(w), w)
		}
	}
}
