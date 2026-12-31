// multi regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_issue3780_test.go ----

func TestIssue3780_AbsoluteGlobProbe(t *testing.T) {
	e := newWFEngineWithSpec(t, `{"steps":[{"id":"gen","artifact_glob":"**/cov.out"}]}`)
	dir := filepath.Dir(e.loadDir)
	out := filepath.Join(dir, "out")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	e.startedAt = time.Now().Add(-2 * time.Second)
	fresh := filepath.Join(out, "cov.out")
	if err := os.WriteFile(fresh, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(fresh, time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}

	if !e.globFreshOnDisk("**/cov.out") {
		t.Error("relative ** glob must still probe fresh artifact")
	}

	if !e.globFreshOnDisk(filepath.ToSlash(fresh)) {
		t.Error("absolute pattern must match the absolute walked path")
	}
	absSuper := filepath.ToSlash(filepath.Join(dir, "**", "cov.out"))
	if !e.globFreshOnDisk(absSuper) {
		t.Error("absolute superglob pattern must probe fresh artifact")
	}

	if e.globFreshOnDisk(filepath.ToSlash(filepath.Join(dir, "nope.out"))) {
		t.Error("non-existent absolute path must not ground")
	}
}

func TestIssue3780_RecentAttemptsReturnsNewest(t *testing.T) {
	e := &workflowEngine{}
	base := time.Now()
	e.traceMu.Lock()
	for i := 1; i <= 5; i++ {
		e.trace = append(e.trace, StepAttempt{
			StepID:  "s",
			Command: "cmd-" + string(rune('0'+i)),
			At:      base.Add(time.Duration(i) * time.Second),
		})

		e.trace = append(e.trace, StepAttempt{StepID: "other", Command: "x", At: base})
	}
	e.traceMu.Unlock()
	att := e.recentAttempts("s", 3)
	if len(att) != 3 {
		t.Fatalf("want 3 attempts, got %d", len(att))
	}

	for i := 1; i < len(att); i++ {
		if att[i].At.Before(att[i-1].At) {
			t.Fatal("recentAttempts must return oldest-first")
		}
	}

	if want := "cmd-5"; att[len(att)-1].Command != want {
		t.Errorf("LastAttempt candidate = %q, want %q", att[len(att)-1].Command, want)
	}
	if att[0].Command != "cmd-3" {
		t.Errorf("window start = %q, want cmd-3 (newest-3 window)", att[0].Command)
	}
}

const spec3780overlap = `{
  "steps": [
    {"id":"all-tests","artifact_glob":"","on_commands":["go test*"]},
    {"id":"build-tests","artifact_glob":"","requires":[],"mode":"warn","on_commands":["go test -run Build*"]}
  ]
}`

func TestIssue3780_OverlappingOnCommandsMultiAttribute(t *testing.T) {
	e := newWFEngineWithSpec(t, spec3780overlap)
	args := json.RawMessage(`{"command":"go test -run Build ./..."}`)
	e.recordAttempt("run_command", args, tool.Result{Content: "ok"})

	for _, id := range []string{"all-tests", "build-tests"} {
		att := e.recentAttempts(id, 5)
		if len(att) != 1 {
			t.Errorf("step %s: want 1 attempt, got %d", id, len(att))
			continue
		}
		if att[0].Command != "go test -run Build ./..." {
			t.Errorf("step %s: command = %q", id, att[0].Command)
		}
	}

	e.recordAttempt("run_command", json.RawMessage(`{"command":"ls"}`), tool.Result{Content: ""})
	if got := len(e.recentAttempts("all-tests", 5)); got != 1 {
		t.Errorf("unrelated command must not add attempts, got %d", got)
	}
}

// ---- from zz_issue576_test.go ----

func TestIssue576_BugC_EmbeddedPromotion(t *testing.T) {
	const oldContent = `package test

type base struct{}

func (b base) Read() error {
	return nil
}

type Wrapper struct {
	base
}

func (w Wrapper) Close() error {
	return nil
}
`

	const newContent = `package test

type Closer interface {
	Read() error
	Close() error
}

type base struct{}

func (b base) Read() error {
	return nil
}

type Wrapper struct {
	base
}

func (w Wrapper) Close() error {
	return nil
}
`

	typeMethods := checkEmbeddedPromotionOnly(newContent)

	if methods, ok := typeMethods["Wrapper"]; !ok {
		t.Error("Bug C not fixed: Wrapper should have methods")
	} else if !methods["Read"] || !methods["Close"] {
		t.Errorf("Bug C not fixed: Wrapper should have Read and Close, got: %v", methods)
	}

	if methods, ok := typeMethods["base"]; !ok {
		t.Error("base should have methods")
	} else if !methods["Read"] {
		t.Errorf("base should have Read, got: %v", methods)
	}

	const missingContent = `package test

type Closer interface {
	Read() error
	Close() error
}

type base struct{}

func (b base) Read() error {
	return nil
}

type NotEnough struct {
	// Has neither Read nor Close
}
`
	_ = checkInterfaceCompliance("test.go", oldContent, missingContent)
	const partialContent = `package test

type Closer interface {
	Read() error
	Close() error
}

type base struct{}

func (b base) Read() error {
	return nil
}

type Partial struct{}

func (p Partial) Read() error {
	return nil
	// Missing Close()
}
`
	warning3 := checkInterfaceCompliance("test.go", oldContent, partialContent)
	if !strings.Contains(warning3, "Partial is missing method") || !strings.Contains(warning3, "Close") {
		t.Errorf("Genuine missing method should still be detected\nGot: %s", warning3)
	}
}

func checkEmbeddedPromotionOnly(content string) map[string]map[string]bool {

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "", content, 0)
	if err != nil {
		return nil
	}

	typeDecls := make(map[string][]string)
	for _, decl := range file.Decls {
		genDecl, ok := decl.(*ast.GenDecl)
		if !ok || genDecl.Tok != token.TYPE {
			continue
		}
		for _, spec := range genDecl.Specs {
			typeSpec, ok := spec.(*ast.TypeSpec)
			if !ok || typeSpec.Name == nil {
				continue
			}
			structType, ok := typeSpec.Type.(*ast.StructType)
			if !ok {
				continue
			}
			var embedded []string
			if structType.Fields != nil {
				for _, field := range structType.Fields.List {
					if len(field.Names) == 0 {
						embeddedName := receiverTypeName(field.Type)
						if embeddedName != "" {
							embedded = append(embedded, embeddedName)
						}
					}
				}
			}
			typeDecls[typeSpec.Name.Name] = embedded
		}
	}

	methods := make(map[string]map[string]bool)
	for _, decl := range file.Decls {
		funcDecl, ok := decl.(*ast.FuncDecl)
		if !ok || funcDecl.Name == nil || funcDecl.Recv == nil || len(funcDecl.Recv.List) == 0 {
			continue
		}
		recvType := receiverTypeName(funcDecl.Recv.List[0].Type)
		if recvType == "" {
			continue
		}
		if _, ok := methods[recvType]; !ok {
			methods[recvType] = make(map[string]bool)
		}
		methods[recvType][funcDecl.Name.Name] = true
	}

	result := make(map[string]map[string]bool)
	for typeName, ownMethods := range methods {
		completeMethods := make(map[string]bool)
		for m := range ownMethods {
			completeMethods[m] = true
		}
		promoteEmbeddedMethods(typeName, typeDecls, methods, completeMethods, make(map[string]bool))
		result[typeName] = completeMethods
	}

	return result
}

func TestIssue576_BugC_MultiLevelEmbedding(t *testing.T) {
	const oldContent = `package test

type Level1 struct{}

func (l Level1) A() error {
	return nil
}

type Level2 struct {
	Level1
}

func (l Level2) B() error {
	return nil
}

type Level3 struct {
	Level2
}

func (l Level3) C() error {
	return nil
}
`

	const newContent = `package test

type ABC interface {
	A() error
	B() error
	C() error
}

type Level1 struct{}

func (l Level1) A() error {
	return nil
}

type Level2 struct {
	Level1
}

func (l Level2) B() error {
	return nil
}

type Level3 struct {
	Level2
}

func (l Level3) C() error {
	return nil
}
`

	warning := checkInterfaceCompliance("test.go", oldContent, newContent)

	if strings.Contains(warning, "Level3 is missing method") {
		t.Errorf("Multi-level promotion not working: Level3 should have A and B via promotion\nGot: %s", warning)
	}
}
