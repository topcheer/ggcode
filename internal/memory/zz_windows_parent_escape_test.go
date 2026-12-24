package memory

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"testing"
)

// TestIsOutsideWorkingDir_ParentEscapeUsesOSSeparator pins that the hint's
// path guard classifies parent escapes as outside on every OS. filepath.Rel
// joins ".." elements with filepath.Separator, so on Windows it returns
// `..\escape.md`; a "../" prefix test let every such path through as inside
// (only a bare ".." was caught). Every path here is built with the OS
// separator, so the table runs red on Windows with the old predicate and
// green everywhere with the separator-aware one.
func TestIsOutsideWorkingDir_ParentEscapeUsesOSSeparator(t *testing.T) {
	// Synthetic wd: the function only touches the filesystem when
	// workingDir is empty.
	wd := filepath.Join(string(filepath.Separator), "repo")
	sep := string(filepath.Separator)

	cases := []struct {
		name    string
		path    string
		outside bool
	}{
		{"parent escape", filepath.Join(wd, "..", "escape.md"), true},
		{"two-level parent escape", filepath.Join(wd, "..", "..", "x.md"), true},
		{"bare parent", filepath.Join(wd, ".."), true},
		{"shared-prefix sibling", wd + "-sibling" + sep + "x.md", true},
		{"working dir itself", wd, false},
		{"nested file", filepath.Join(wd, "a", "b.md"), false},
		{"dotdot basename", filepath.Join(wd, "..foo.md"), false},
		{"dotdot directory", filepath.Join(wd, "..weird", "note.md"), false},
	}
	if runtime.GOOS == "windows" {
		// Other-volume path: filepath.Rel errors -> outside (fail-closed).
		cases = append(cases, struct {
			name    string
			path    string
			outside bool
		}{"other volume", `Z:\x.md`, true})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isOutsideWorkingDir(tc.path, wd); got != tc.outside {
				t.Fatalf("isOutsideWorkingDir(%q, %q) = %v, want %v", tc.path, wd, got, tc.outside)
			}
		})
	}
}

// TestEscapesViaDotDot_BothSeparators is the macOS/Linux-runnable signal for
// the predicate: it goes red on every OS when someone reverts to the "../"
// literal or drops the bare ".." arm.
func TestEscapesViaDotDot_BothSeparators(t *testing.T) {
	cases := []struct {
		rel  string
		sep  byte
		want bool
	}{
		{"..", '\\', true},
		{`..\x`, '\\', true},
		{`..\..\x`, '\\', true},
		{"..foo", '\\', false},
		{`..weird\x`, '\\', false},
		{".", '\\', false},
		{"a/b", '\\', false},
		{"..", '/', true},
		{"../x", '/', true},
		{"..foo", '/', false},
		{`..\x`, '/', false},
	}
	for _, tc := range cases {
		if got := escapesViaDotDot(tc.rel, tc.sep); got != tc.want {
			t.Errorf("escapesViaDotDot(%q, %q) = %v, want %v", tc.rel, tc.sep, got, tc.want)
		}
	}
}

// TestIsOutsideWorkingDir_CallsEscapesViaDotDot is a source pin: the guard
// must delegate the parent-escape check to escapesViaDotDot. Replacing the
// call with the old "../"-only inline predicate survives the table above on
// unix (both separators are "/" there) and only shows on Windows, so the
// delegation itself is pinned here.
func TestIsOutsideWorkingDir_CallsEscapesViaDotDot(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "project.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var guard *ast.FuncDecl
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == "isOutsideWorkingDir" {
			guard = fd
		}
	}
	if guard == nil {
		t.Fatal("isOutsideWorkingDir not found in project.go")
	}
	calls := 0
	ast.Inspect(guard.Body, func(n ast.Node) bool {
		if ce, ok := n.(*ast.CallExpr); ok {
			if id, ok := ce.Fun.(*ast.Ident); ok && id.Name == "escapesViaDotDot" {
				calls++
			}
		}
		return true
	})
	if calls == 0 {
		t.Fatal("isOutsideWorkingDir must call escapesViaDotDot (the separator-aware parent-escape predicate)")
	}
}
