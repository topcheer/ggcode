package agent

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

func vrmParseExpr(t *testing.T, src string) ast.Expr {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", "package p\nvar _ = "+src, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Decls {
		if gd, ok := d.(*ast.GenDecl); ok && gd.Specs != nil {
			if vs, ok := gd.Specs[0].(*ast.ValueSpec); ok && vs.Values != nil {
				return vs.Values[0]
			}
		}
	}
	t.Fatal("no expr parsed")
	return nil
}

func TestIssue3799_NestedSelectorExempt(t *testing.T) {

	if got := vrmExtractRecvField(vrmParseExpr(t, "c.state.ready"), "c"); got != "" {
		t.Fatalf("nested selector chain must be exempt, got %q", got)
	}

	if got := vrmExtractRecvField(vrmParseExpr(t, "c.top"), "c"); got != "top" {
		t.Fatalf("direct selector must still extract 'top', got %q", got)
	}
}
