package agentruntime

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"strings"
	"testing"
)

// TestReleaseForRebuildWaitsForSessionIndexStartBeforeStop pins the
// session-index hand-off structurally. The -race it fixes is timing dependent
// (a core released before the sessionidxStart goroutine reached its
// WaitGroup Add-s), so the behavioural proof is the -race gate on
// TestWithoutSessionIndexHostTurnsTheElectionOff /
// TestReleaseForRebuildStopsCoreServicesAndKeepsLSP; this pin keeps the
// shape from regressing quietly:
//
//   - ReleaseForRebuild waits on c.sessionIndexStarted (through
//     waitForSessionIndexStart, bounded - see TestWaitForSessionIndexStartIsBounded)
//     before it calls c.sessionIndex.Stop();
//   - the goroutine BuildInteractiveRuntimeCore starts for the index runs
//     idxMgr.Start() and closes that channel in a defer of the same goroutine,
//     so the close happens after Start spawned the loop and janitor that
//     Stop's Wait covers - never before.
func TestReleaseForRebuildWaitsForSessionIndexStartBeforeStop(t *testing.T) {
	const path = "interactive_core.go"
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	render := func(n ast.Node) string {
		var b strings.Builder
		if err := printer.Fprint(&b, fset, n); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}

	var release, build *ast.FuncDecl
	for _, d := range file.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		switch fd.Name.Name {
		case "ReleaseForRebuild":
			if fd.Recv != nil && len(fd.Recv.List) == 1 && strings.Contains(render(fd.Recv.List[0].Type), "InteractiveRuntimeCore") {
				release = fd
			}
		case "BuildInteractiveRuntimeCore":
			build = fd
		}
	}
	if release == nil || build == nil {
		t.Fatal("ReleaseForRebuild / BuildInteractiveRuntimeCore not found in " + path)
	}

	body := render(release.Body)
	wait := strings.Index(body, "waitForSessionIndexStart(c.sessionIndexStarted")
	stop := strings.Index(body, "c.sessionIndex.Stop()")
	if wait < 0 || stop < 0 || wait > stop {
		t.Fatalf("ReleaseForRebuild must wait on c.sessionIndexStarted (waitForSessionIndexStart) before c.sessionIndex.Stop():\n%s", body)
	}
	// The expiry branch must log (#6251 review item 2): that line is the only
	// trace a Start() stuck on disk work leaves in a release. The branch is the
	// negated wait, so the log must sit right behind it, before the Stop.
	expiry := strings.Index(body, "!waitForSessionIndexStart(c.sessionIndexStarted")
	if expiry < 0 || expiry > stop {
		t.Fatalf("the bounded wait's expiry branch was not found before Stop():\n%s", body)
	}
	if logAt := strings.Index(body[expiry:], `debug.Log("sessionidx", "index Start did not return within`); logAt < 0 || expiry+logAt > stop {
		t.Fatalf("the expiry branch must debug.Log(\"sessionidx\", \"index Start did not return within ...\") before Stop():\n%s", body)
	}

	// The start is a safego.Go("agentruntime.sessionidxStart", func...) call
	// expression, not a go statement.
	var startCall *ast.CallExpr
	ast.Inspect(build.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Go" {
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Value == `"agentruntime.sessionidxStart"` {
				startCall = call
			}
		}
		return true
	})
	if startCall == nil || len(startCall.Args) < 2 {
		t.Fatal("the safego.Go(\"agentruntime.sessionidxStart\", ...) call was not found in BuildInteractiveRuntimeCore")
	}
	fn, ok := startCall.Args[1].(*ast.FuncLit)
	if !ok {
		t.Fatalf("safego.Go(\"agentruntime.sessionidxStart\", ...) must take the function literal that runs idxMgr.Start(): %s", render(startCall))
	}
	var deferredClose, callsStart bool
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch s := n.(type) {
		case *ast.DeferStmt:
			if strings.Contains(render(s), "close(") {
				deferredClose = true
			}
		case *ast.ExprStmt:
			if strings.Contains(render(s), "idxMgr.Start()") {
				callsStart = true
			}
		}
		return true
	})
	if !deferredClose || !callsStart {
		t.Fatalf("the sessionidxStart goroutine must defer close(<started>) around idxMgr.Start():\n%s", render(fn))
	}
}
