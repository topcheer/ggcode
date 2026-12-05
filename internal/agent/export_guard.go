package agent

import (
	"fmt"
	"go/ast"
	"strings"
)

type exportGuardState struct {
	checked map[string]bool
}

func newExportGuardState() *exportGuardState {
	return &exportGuardState{
		checked: make(map[string]bool),
	}
}

func (s *exportGuardState) reset() {
	s.checked = make(map[string]bool)
}

type exportSymbol struct {
	Name      string
	Kind      string
	Signature string
}

type breakingChange struct {
	Symbol string
	Kind   string
	Detail string
}

func normalizeFuncSignature(ft *ast.FuncType) string {

	typeParams := ""
	if ft.TypeParams != nil && len(ft.TypeParams.List) > 0 {
		typeParams = normalizeFieldList(ft.TypeParams)
	}

	params := normalizeFieldList(ft.Params)
	results := ""
	if ft.Results != nil {
		results = normalizeFieldList(ft.Results)
	}
	return fmt.Sprintf("<%s>(%s)(%s)", typeParams, params, results)
}

func normalizeFieldList(fl *ast.FieldList) string {
	if fl == nil {
		return ""
	}
	var parts []string
	for _, field := range fl.List {
		typeStr := exprString(field.Type)
		n := len(field.Names)
		if n == 0 {

			parts = append(parts, typeStr)
		} else {
			for range field.Names {
				parts = append(parts, typeStr)
			}
		}
	}
	return strings.Join(parts, ",")
}

func exprString(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.StarExpr:
		return "*" + exprString(e.X)
	case *ast.SelectorExpr:
		return exprString(e.X) + "." + e.Sel.Name
	case *ast.ArrayType:
		if e.Len == nil {

			return "[]" + exprString(e.Elt)
		}

		return "[" + exprString(e.Len) + "]" + exprString(e.Elt)
	case *ast.MapType:
		return "map[" + exprString(e.Key) + "]" + exprString(e.Value)
	case *ast.ChanType:

		prefix := "chan "
		if e.Dir == ast.SEND {
			prefix = "chan<- "
		} else if e.Dir == ast.RECV {
			prefix = "<-chan "
		}
		return prefix + exprString(e.Value)
	case *ast.FuncType:
		return "func" + normalizeFuncSignature(e)
	case *ast.InterfaceType:
		return "interface{}"
	case *ast.StructType:
		return "struct{}"
	case *ast.Ellipsis:
		return "..." + exprString(e.Elt)
	case *ast.BasicLit:

		return e.Value
	default:
		return "expr"
	}
}
