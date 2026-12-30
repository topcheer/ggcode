package wailskit

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

func TestPersistedRunCountReset(t *testing.T) {
	fset := token.NewFileSet()

	node, err := parser.ParseFile(fset, "chat.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatalf("Failed to parse chat.go: %v", err)
	}

	criticalField := "persistedRunCount"

	funcsWithRunStart := map[string]string{
		"sendMessageData": "visible user-initiated runs",
		"SendContent":     "visible content-sending runs",
		"SendHiddenText":  "hidden agent-initiated runs",
	}

	for funcName, description := range funcsWithRunStart {
		resets := extractFieldResets(t, fset, node, funcName)

		if !resets[criticalField] {
			t.Errorf("%s (%s) run-start section is missing reset for %s (CRITICAL for #1201)", funcName, description, criticalField)
		} else {
			t.Logf("%s (%s) resets %s ✓", funcName, description, criticalField)
		}

		t.Logf("  %s resets: %v", funcName, getResetFieldNames(resets))
	}
}

func extractFieldResets(t *testing.T, fset *token.FileSet, node *ast.File, funcName string) map[string]bool {
	resets := make(map[string]bool)

	var targetFunc *ast.FuncDecl
	for _, decl := range node.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != funcName {
			continue
		}
		targetFunc = fn
		break
	}

	if targetFunc == nil {
		t.Fatalf("Function %s not found", funcName)
	}

	ast.Inspect(targetFunc.Body, func(n ast.Node) bool {

		assign, ok := n.(*ast.AssignStmt)
		if !ok || len(assign.Lhs) != 1 {
			return true
		}

		sel, ok := assign.Lhs[0].(*ast.SelectorExpr)
		if !ok {
			return true
		}

		ident, ok := sel.X.(*ast.Ident)
		if !ok || ident.Name != "b" {
			return true
		}

		fieldName := sel.Sel.Name
		resets[fieldName] = true

		return true
	})

	return resets
}

func getResetFieldNames(resets map[string]bool) []string {
	var names []string
	for name := range resets {
		names = append(names, name)
	}
	return names
}
