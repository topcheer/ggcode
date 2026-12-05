package agent

import (
	"go/parser"
	"go/token"
	"testing"
)

func Test1536BodyScanStaysDeleted(t *testing.T) {
	src := `package p
type Cache struct{ mu syncMutexAlias }
type syncMutexAlias = fakeMutex
type fakeMutex struct{ x int }

func f(caches []*Cache) {
	for _, Cache := range caches {
		_ = Cache
	}
	snapshot := *caches[0]
	_ = snapshot
}
`
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "t.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}

	for _, iss := range findCopylockIssues(fset, file) {
		if iss.funcName == "" {
			t.Fatalf("signature-path issues must carry funcName (#213); got %+v", iss)
		}
	}
}
