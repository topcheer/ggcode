// failure regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"testing"

	"github.com/topcheer/ggcode/internal/daemon"
)

// ---- from zz_issue2633_test.go ----

func TestIssue2633DetachForkFailureStaysForeground(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	workingDir := t.TempDir()
	pidPath, err := daemon.PIDFilePath(workingDir)
	if err != nil {
		t.Fatalf("PIDFilePath: %v", err)
	}

	if err := os.MkdirAll(pidPath, 0o755); err != nil {
		t.Fatalf("mkdir pid path: %v", err)
	}

	got := detachToBackground(daemon.LangEn, "", workingDir, "sess-2633", nil)
	if got != false {
		t.Fatalf("detachToBackground returned %v on slot-check failure; want false (stay foreground)", got)
	}

	if _, err := os.Stat(filepath.Join(filepath.Dir(pidPath))); err != nil {
		t.Fatalf("daemon dir vanished: %v", err)
	}
}

// ---- from zz_issue2817_test.go ----

func TestIssue2817ExecRestartFailureReturnsError(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "daemon.go", nil, 0)
	if err != nil {
		t.Fatalf("parse daemon.go: %v", err)
	}

	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		ifStmt, ok := n.(*ast.IfStmt)
		if !ok {
			return true
		}

		hasExecRestart := false
		if init, ok := ifStmt.Init.(*ast.AssignStmt); ok {
			for _, rhs := range init.Rhs {
				if call, ok := rhs.(*ast.CallExpr); ok {
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "ExecRestart" {
						hasExecRestart = true
					}
				}
			}
		}
		if !hasExecRestart {
			return true
		}
		found = true

		for _, stmt := range ifStmt.Body.List {
			ret, ok := stmt.(*ast.ReturnStmt)
			if !ok || len(ret.Results) == 0 {
				continue
			}
			if id, ok := ret.Results[0].(*ast.Ident); ok && id.Name == "nil" {
				continue
			}
			return false
		}
		t.Errorf("ExecRestart failure branch at %s must return an error (non-nil) so the daemon exits non-zero", fset.Position(ifStmt.Pos()))
		return false
	})
	if !found {
		t.Fatal("ExecRestart failure branch not found in daemon.go - probe is stale")
	}
}
