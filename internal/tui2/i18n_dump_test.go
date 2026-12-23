package tui2

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// TestDumpI18nKeys exports the zh catalog (the reference key set) as JSON for
// the catalog generator: [{"key": ..., "zh": ...}] in i18n_zh.go source order
// so the generated catalogs diff side by side with the zh file. It runs only
// with GGCODE_I18N_DUMP=<path> set (the file to write; a directory gets
// i18n-keys.json inside it) and is skipped otherwise, so production never
// reads its own source.
func TestDumpI18nKeys(t *testing.T) {
	out := os.Getenv("GGCODE_I18N_DUMP")
	if out == "" {
		t.Skip("set GGCODE_I18N_DUMP=<path> to export the zh catalog as JSON")
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "i18n_zh.go", nil, 0)
	if err != nil {
		t.Fatalf("parse i18n_zh.go: %v", err)
	}
	var lit *ast.CompositeLit
	ast.Inspect(file, func(n ast.Node) bool {
		if vs, ok := n.(*ast.ValueSpec); ok && len(vs.Names) == 1 && vs.Names[0].Name == "zhUIStrings" && len(vs.Values) == 1 {
			lit, _ = vs.Values[0].(*ast.CompositeLit)
			return false
		}
		return true
	})
	if lit == nil {
		t.Fatal("zhUIStrings literal not found in i18n_zh.go")
	}
	type row struct {
		Key string `json:"key"`
		ZH  string `json:"zh"`
	}
	rows := make([]row, 0, len(lit.Elts))
	seen := make(map[string]bool, len(lit.Elts))
	for _, e := range lit.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			t.Fatalf("non key/value element %v", e)
		}
		keyLit, ok := kv.Key.(*ast.BasicLit)
		if !ok {
			t.Fatalf("non-literal key %v", kv.Key)
		}
		k, err := strconv.Unquote(keyLit.Value)
		if err != nil {
			t.Fatalf("unquote key: %v", err)
		}
		valLit, ok := kv.Value.(*ast.BasicLit)
		if !ok {
			t.Fatalf("non-literal value for %q: %v", k, kv.Value)
		}
		v, err := strconv.Unquote(valLit.Value)
		if err != nil {
			t.Fatalf("unquote value for %q: %v", k, err)
		}
		if seen[k] {
			t.Fatalf("duplicate key %q in source order", k)
		}
		seen[k] = true
		if zhUIStrings[k] != v {
			t.Fatalf("source value for %q differs from the compiled map", k)
		}
		rows = append(rows, row{Key: k, ZH: v})
	}
	if len(rows) != len(zhUIStrings) {
		t.Fatalf("source has %d entries, compiled map has %d", len(rows), len(zhUIStrings))
	}
	b, err := json.MarshalIndent(rows, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	path := out
	if st, err := os.Stat(out); err == nil && st.IsDir() {
		path = filepath.Join(out, "i18n-keys.json")
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %d keys to %s", len(rows), path)
}
