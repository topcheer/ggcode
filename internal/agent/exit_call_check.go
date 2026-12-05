package agent

import (
	"go/ast"
	"path/filepath"
	"strings"
)

var prematureExitFuncs = map[string]bool{
	"os.Exit":     true,
	"log.Fatal":   true,
	"log.Fatalf":  true,
	"log.Fatalln": true,
	"log.Panic":   true,
	"log.Panicf":  true,
	"log.Panicln": true,
}

type exitCallInfo struct {
	funcName string
	line     int
}

func qualifiedCallName(call *ast.CallExpr) string {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok {
		return ""
	}
	return pkg.Name + "." + sel.Sel.Name
}

func isCmdPackage(filePath string) bool {

	parts := strings.Split(filepath.ToSlash(filePath), "/")
	for _, p := range parts {
		if p == "cmd" {
			return true
		}
	}
	return false
}
