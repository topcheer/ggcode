package agent

import (
	"go/ast"
)

type exportedFuncInfo struct {
	DisplayName string
	IsMethod    bool
}

func receiverTypeName(expr ast.Expr) string {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	if ident, ok := expr.(*ast.Ident); ok {
		return ident.Name
	}
	return ""
}

type funcCoverageGap struct {
	File  string
	Funcs []string
}
