package agent

import (
	"strings"
	"testing"
)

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
