// file regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/checkpoint"
	ctxpkg "github.com/topcheer/ggcode/internal/context"
	"github.com/topcheer/ggcode/internal/hooks"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_issue1082_1084_test.go ----

func TestIssue1084_FileOpsRecursiveDeleteWarned(t *testing.T) {
	a := &Agent{destructiveGuard: newGitDestructiveState()}
	args, _ := json.Marshal(map[string]any{
		"operations": []any{map[string]any{"action": "delete", "source": "/tmp/x", "recursive": true}},
	})
	w := a.checkGitDestructive("file_ops", args)
	if !strings.Contains(w, "recursive delete") && !strings.Contains(w, "CRITICAL") {
		t.Fatalf("expected critical warning for recursive file_ops delete, got %q", w)
	}

	argsNR, _ := json.Marshal(map[string]any{
		"operations": []any{map[string]any{"action": "delete", "source": "/tmp/x"}},
	})
	if w := a.checkGitDestructive("file_ops", argsNR); w != "" {
		t.Fatalf("expected no warning for non-recursive delete, got %q", w)
	}

	argsMk, _ := json.Marshal(map[string]any{
		"operations": []any{map[string]any{"action": "mkdir", "source": "/tmp/y"}},
	})
	if w := a.checkGitDestructive("file_ops", argsMk); w != "" {
		t.Fatalf("expected no warning for mkdir, got %q", w)
	}
}

// ---- from zz_issue1104_test.go ----

func issue1104Result(content string) tool.Result {
	return tool.Result{Content: content}
}

func TestIssue1104_SizeChangeInvalidatesWithinSameMTIMETick(t *testing.T) {
	tmpFile := filepath.Join(t.TempDir(), "coarse.go")
	if err := os.WriteFile(tmpFile, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newToolMemo()
	args := []byte(`{"path":"` + tmpFile + `"}`)
	m.put("read_file", args, issue1104Result("v1"))

	if err := os.WriteFile(tmpFile, []byte("much longer v2"), 0o644); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(tmpFile)
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	entry := m.entries[m.key("read_file", args)]
	entry.mtime = info.ModTime()
	m.mu.Unlock()

	if _, hit := m.get("read_file", args); hit {
		t.Fatal("#1104: same-mtime entry with changed file size must be invalidated")
	}
}

func TestIssue1104_UnchangedFileStillCached(t *testing.T) {
	tmpFile := filepath.Join(t.TempDir(), "fine.go")
	if err := os.WriteFile(tmpFile, []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newToolMemo()
	args := []byte(`{"path":"` + tmpFile + `"}`)
	m.put("read_file", args, issue1104Result("content"))

	got, hit := m.get("read_file", args)
	if !hit || got.Content != "content" {
		t.Fatalf("unchanged file must be served from cache, got hit=%v content=%q", hit, got.Content)
	}

	m.invalidateTTLBased()
	if _, hit := m.get("read_file", args); !hit {
		t.Fatal("#1104: invalidateTTLBased must keep valid mtime+size read_file entries")
	}
}

func TestIssue1104_WindowDoesNotAffectTTLEntries(t *testing.T) {
	m := newToolMemo()
	args := []byte(`{"pattern":"x"}`)
	m.put("grep", args, issue1104Result("matches"))

	if _, hit := m.get("grep", args); !hit {
		t.Fatal("TTL entry put just now must be served regardless of file-size checks")
	}
}

func TestIssue1104_UndoEditClassifiedAsTreeMutation(t *testing.T) {
	for _, name := range []string{
		"undo_edit",
		"edit_file", "write_file", "multi_edit_file", "multi_file_edit",
		"multi_file_write", "batch_replace", "lsp_rename", "file_ops",
		"notebook_edit",
		"git_stash", "enter_worktree",
		"git_checkout", "git_reset", "git_revert",
	} {
		if !mutatesSourceTree(name) {
			t.Errorf("mutatesSourceTree(%q) = false, want true", name)
		}
	}

	for _, name := range []string{"read_file", "grep", "lsp_diagnostics", "git_status"} {
		if mutatesSourceTree(name) {
			t.Errorf("mutatesSourceTree(%q) = true, want false", name)
		}
	}
}

func TestIssue1104_CanonicalSupersetNotEnlarged(t *testing.T) {
	if len(sourceMutatingTools) != 9 {
		t.Fatalf("sourceMutatingTools grew to %d members; #737 sync assertions pin it at 9 - extending mutation semantics belongs in mutatesSourceTree instead", len(sourceMutatingTools))
	}
	if sourceMutatingTools["undo_edit"] {
		t.Error("undo_edit must not become a canonical superset member; #737 length-pins the set")
	}
}

func TestIssue1104_EditedEntryInvalidatedAcrossTick(t *testing.T) {
	tmpFile := filepath.Join(t.TempDir(), "edited.go")
	if err := os.WriteFile(tmpFile, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newToolMemo()
	args := []byte(`{"path":"` + tmpFile + `"}`)
	m.put("read_file", args, issue1104Result("v1"))

	time.Sleep(10 * time.Millisecond)
	if err := os.WriteFile(tmpFile, []byte("v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, hit := m.get("read_file", args); hit {
		t.Fatal("#1104: entry whose file changed must be invalidated")
	}
}

// ---- from zz_issue1125_test.go ----

func TestIssue1125_DirListEntryExpiredByMaxAgeBackstop(t *testing.T) {
	tmpDir := t.TempDir()
	child := filepath.Join(tmpDir, "main.go")
	if err := os.WriteFile(child, []byte("package main\n"), 0644); err != nil {
		t.Fatal(err)
	}

	m := newToolMemo()
	args := []byte(`{"path":"` + tmpDir + `"}`)
	m.put("list_directory", args, tool.Result{Content: "main.go\n"})

	if _, hit := m.get("list_directory", args); !hit {
		t.Fatal("expected hit for fresh directory listing")
	}

	m.mu.Lock()
	entry, ok := m.entries[m.key("list_directory", args)]
	if !ok {
		m.mu.Unlock()
		t.Fatal("entry missing after put")
	}
	entry.createdAt = time.Now().Add(-2 * memoizeDirListTTL)
	m.mu.Unlock()

	if _, hit := m.get("list_directory", args); hit {
		t.Fatal("#1125: expected miss after directory-listing TTL backstop expiry even though dir mtime/size unchanged")
	}
}

func TestIssue1125_InPlaceChildEditDoesNotExtendFreshness(t *testing.T) {
	tmpDir := t.TempDir()
	child := filepath.Join(tmpDir, "a.txt")
	if err := os.WriteFile(child, []byte("aaaaaaaa"), 0644); err != nil {
		t.Fatal(err)
	}

	m := newToolMemo()
	args := []byte(`{"path":"` + tmpDir + `"}`)
	m.put("list_directory", args, tool.Result{Content: "a.txt\n"})

	m.mu.Lock()
	entry, ok := m.entries[m.key("list_directory", args)]
	if !ok {
		m.mu.Unlock()
		t.Fatal("entry missing after put")
	}
	entry.maxAge = 20 * time.Millisecond
	m.mu.Unlock()

	time.Sleep(60 * time.Millisecond)
	if err := os.WriteFile(child, []byte("bbbbbbbb"), 0644); err != nil {
		t.Fatal(err)
	}

	if _, hit := m.get("list_directory", args); hit {
		t.Fatal("#1125: expected stale listing to be refused once the age backstop lapses")
	}
}

func TestIssue1125_ReadFileKeepsUnboundedMtimeFreshness(t *testing.T) {
	testFile := filepath.Join(t.TempDir(), "x.go")
	if err := os.WriteFile(testFile, []byte("package x\n"), 0644); err != nil {
		t.Fatal(err)
	}

	m := newToolMemo()
	args := []byte(`{"path":"` + testFile + `"}`)
	m.put("read_file", args, tool.Result{Content: "package x\n"})

	m.mu.Lock()
	entry, ok := m.entries[m.key("read_file", args)]
	var maxAge time.Duration
	if ok {
		maxAge = entry.maxAge
	}
	m.mu.Unlock()
	if !ok {
		t.Fatal("entry missing after put")
	}
	if maxAge != 0 {
		t.Fatalf("#1125 scope guard: read_file must stay on pure mtime+size invalidation, got maxAge=%v", maxAge)
	}

	m.mu.Lock()
	m.entries[m.key("read_file", args)].createdAt = time.Now().Add(-memoizeDirListTTL)
	m.mu.Unlock()
	if _, hit := m.get("read_file", args); !hit {
		t.Fatal("#1125 must not add an age limit to read_file entries")
	}
}

func TestIssue1125_InvalidateTTLBasedStillCoversListingsLifecycle(t *testing.T) {
	tmpDir := t.TempDir()
	child := filepath.Join(tmpDir, "f.go")
	if err := os.WriteFile(child, []byte("package f\n"), 0644); err != nil {
		t.Fatal(err)
	}

	m := newToolMemo()
	dirArgs := []byte(`{"path":"` + tmpDir + `"}`)
	grepArgs := []byte(`{"pattern":"func","path":"` + tmpDir + `"}`)

	m.put("list_directory", dirArgs, tool.Result{Content: "f.go\n"})
	m.put("grep", grepArgs, tool.Result{Content: "match\n"})

	m.invalidateTTLBased()

	if _, hit := m.get("grep", grepArgs); hit {
		t.Fatal("invalidateTTLBased must keep clearing grep-style TTL entries")
	}
	if _, hit := m.get("list_directory", dirArgs); !hit {
		t.Fatal("fresh listing anchored to its path should survive invalidateTTLBased, matching pre-#1125 behavior")
	}

	m.mu.Lock()
	m.entries[m.key("list_directory", dirArgs)].createdAt = time.Now().Add(-2 * memoizeDirListTTL)
	m.mu.Unlock()
	if _, hit := m.get("list_directory", dirArgs); hit {
		t.Fatal("#1125: expired listing must not be served after surviving invalidateTTLBased")
	}
}

func TestIssue1125_ConstantScopedToDirectoryListingsOnly(t *testing.T) {
	tmpDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(tmpDir, "sub"), 0755); err != nil {
		t.Fatal(err)
	}

	m := newToolMemo()
	dirArgs := []byte(`{"path":"` + filepath.Join(tmpDir, "sub") + `"}`)
	m.put("list_directory", dirArgs, tool.Result{Content: ""})
	readArgs := []byte(`{"path":"` + filepath.Join(tmpDir, "sub", "f.go") + `"}`)
	m.put("read_file", readArgs, tool.Result{Content: "x"})

	m.mu.Lock()
	listingEntry, ok := m.entries[m.key("list_directory", dirArgs)]
	var listingMaxAge time.Duration
	if ok {
		listingMaxAge = listingEntry.maxAge
	}
	readEntry, ok2 := m.entries[m.key("read_file", readArgs)]
	var readFileMaxAge time.Duration
	if ok2 {
		readFileMaxAge = readEntry.maxAge
	}
	m.mu.Unlock()
	if !ok || !ok2 {
		t.Fatal("entries missing after puts")
	}
	if listingMaxAge != memoizeDirListTTL {
		t.Fatalf("#1125: list_directory maxAge=%v, want %v; put() backstop not wired", listingMaxAge, memoizeDirListTTL)
	}
	if readFileMaxAge != 0 {
		t.Fatalf("#1125: read_file must not gain an age bound, got %v", readFileMaxAge)
	}
}

// ---- from zz_issue1187_test.go ----

const pcProdSrc = `package p

func ProbeConnection(host, port, scheme, user, pass, extra string) error { return nil }

func TestConnection(host, port, scheme, user, pass, extra string) error { return nil }
`

func TestParamCountProdTestPrefixFuncFlagged(t *testing.T) {
	warns := checkExcessiveParams("healthcheck.go", "", pcProdSrc)
	if len(warns) == 0 {
		t.Fatal("Test-prefixed function in production code must be flagged (6 params)")
	}
	found := false
	for _, w := range warns {
		if strings.Contains(w, "TestConnection") {
			found = true
		}
	}
	if !found {
		t.Fatalf("warnings must name TestConnection, got: %v", warns)
	}
}

func TestParamCountTestFileExemptionKept(t *testing.T) {
	src := `package p

import "testing"

func TestFoo(a, b, c, d, e, f string) {
	_ = a
}
`
	if warns := checkExcessiveParams("p_test.go", "", src); len(warns) != 0 {
		t.Fatalf("test-file Test function must stay exempt, got: %v", warns)
	}
}

func TestParamCountBenchProdFlagged(t *testing.T) {
	src := `package p

func BenchmarkLoad(a, b, c, d, e, f string) {
	_ = a
}
`
	if warns := checkExcessiveParams("load.go", "", src); len(warns) == 0 {
		t.Fatal("Benchmark-prefixed production function must be flagged")
	}
	if warns := checkExcessiveParams("load_test.go", "", src); len(warns) != 0 {
		t.Fatal("Benchmark-prefixed function in _test.go must stay exempt")
	}
}

func TestParamCountProdStillChecked(t *testing.T) {
	if warns := checkExcessiveParams("p.go", "", pcProdSrc); len(warns) < 2 {
		t.Fatalf("both 6-param production functions must be flagged, got %d warnings", len(warns))
	}
}

// ---- from zz_issue1193_test.go ----

const issue1193SixReturnsTail = `	if x == 1 { return 1 }
	if x == 2 { return 2 }
	if x == 3 { return 3 }
	if x == 4 { return 4 }
	if x == 5 { return 5 }
	return 0
`

func TestIssue1193_SameNameDifferentReceiver_NewMethodReported(t *testing.T) {
	old := `package main
type Server struct{}
type Client struct{}

func (s *Server) handle(x int) int {
` + issue1193SixReturnsTail + `}
`
	newContent := old + `
func (c *Client) handle(x int) int {
` + issue1193SixReturnsTail + `}
`
	warnings := checkExcessiveReturns("server.go", old, newContent)
	if len(warnings) == 0 {
		t.Fatal("newly added (c *Client) handle must be reported despite same-name (s *Server) handle existing (#1193A)")
	}
	if !strings.Contains(warnings[0], "handle") {
		t.Errorf("warning should mention the method name, got: %s", warnings[0])
	}
}

func TestIssue1193_SameReceiverSameName_StillSuppressed(t *testing.T) {
	src := `package main
type Server struct{}

func (s *Server) handle(x int) int {
` + issue1193SixReturnsTail + `}
`
	warnings := checkExcessiveReturns("server.go", src, src)
	if len(warnings) != 0 {
		t.Errorf("unchanged same-receiver method must be delta-suppressed, got: %v", warnings)
	}
}

func TestIssue1193_ProductionTestPrefixedFunction_Checked(t *testing.T) {
	src := `package conn

func TestConnection(x int) int {
` + issue1193SixReturnsTail + `}
`
	warnings := checkExcessiveReturns("conn.go", "", src)
	if len(warnings) == 0 {
		t.Fatal("production TestConnection must be checked - exemption must not apply outside _test.go (#1193B)")
	}
	if !strings.Contains(warnings[0], "TestConnection") {
		t.Errorf("warning should mention TestConnection, got: %s", warnings[0])
	}
}

func TestIssue1193_TestFileTestFunction_StillExempt(t *testing.T) {
	src := `package conn

func TestConnectionFlow(t *testing.T) int {
` + issue1193SixReturnsTail + `}
`
	warnings := checkExcessiveReturns("conn_test.go", "", src)
	if len(warnings) != 0 {
		t.Errorf("Test function inside _test.go must stay exempt, got: %v", warnings)
	}
}

func TestIssue1193_RcFingerprint_DistinctPerReceiver(t *testing.T) {
	a := returnCountInstance{funcName: "handle", recvType: "*Server"}
	b := returnCountInstance{funcName: "handle", recvType: "*Client"}
	if a.rcFingerprint() == b.rcFingerprint() {
		t.Errorf("different receivers must have distinct fingerprints: %q vs %q", a.rcFingerprint(), b.rcFingerprint())
	}
	c := returnCountInstance{funcName: "handle"}
	if c.rcFingerprint() == a.rcFingerprint() {
		t.Errorf("plain function must not collide with method fingerprint: %q", c.rcFingerprint())
	}
}

// ---- from zz_issue2138_test.go ----

func TestSimulateEditFileCRLFConversion(t *testing.T) {
	content := "line1\r\nalpha\r\nline3\r\n"

	got, err := simulateEditFile(content, "alpha\r\n", "beta\n", false)
	if err != nil {
		t.Fatalf("simulateEditFile: %v", err)
	}
	if strings.Contains(got, "beta\n") && !strings.Contains(got, "beta\r\n") {
		t.Fatalf("simulation kept LF new_text on a CRLF file (real tool converts): %q", got)
	}
	want := "line1\r\nbeta\r\nline3\r\n"
	if got != want {
		t.Fatalf("simulated content = %q, want %q", got, want)
	}

	got2, err := simulateEditFile("a\nalpha\nb\n", "alpha\n", "beta\n", false)
	if err != nil {
		t.Fatal(err)
	}
	if got2 != "a\nbeta\nb\n" {
		t.Fatalf("LF-file simulation changed: %q", got2)
	}
}

func TestMirrorCoversMultiFileLeg(t *testing.T) {
	raw := "package main\nfunc  main(){println(1)}\n"
	if mirrorWriteTimeGoFormat("batch/x.go", raw) == raw {
		t.Fatal("gofmt-touched .go batch write must be mirrored (raw content would fake-mismatch)")
	}
}

// ---- from zz_issue2143_test.go ----

func TestIntegrityLoopSkipsDryRun(t *testing.T) {
	var dryProbe struct {
		DryRun bool `json:"dry_run"`
	}
	if err := json.Unmarshal([]byte(`{"summary":"preview","dry_run":true,"planned_files":2}`), &dryProbe); err != nil || !dryProbe.DryRun {
		t.Fatalf("dry_run probe failed: err=%v dry=%v", err, dryProbe.DryRun)
	}

	if err := json.Unmarshal([]byte(`{"summary":"applied","dry_run":false}`), &dryProbe); err != nil || dryProbe.DryRun {
		t.Fatalf("applied result misdetected as dry: err=%v dry=%v", err, dryProbe.DryRun)
	}
}

func TestWrittenPathsProbeSemantics(t *testing.T) {
	var absent struct {
		WrittenPaths *[]string `json:"written_paths"`
	}
	if err := json.Unmarshal([]byte(`{"summary":"x"}`), &absent); err != nil || absent.WrittenPaths != nil {
		t.Fatalf("absent field must leave nil pointer: err=%v p=%v", err, absent.WrittenPaths)
	}
	var empty struct {
		WrittenPaths *[]string `json:"written_paths"`
	}
	if err := json.Unmarshal([]byte(`{"written_paths":[]}`), &empty); err != nil || empty.WrittenPaths == nil || len(*empty.WrittenPaths) != 0 {
		t.Fatalf("present-but-empty must give non-nil empty: err=%v p=%v", err, empty.WrittenPaths)
	}
}

func TestMismatchOnlyForActuallyWrittenFile(t *testing.T) {
	dir := t.TempDir()
	written := filepath.Join(dir, "w.txt")
	if err := os.WriteFile(written, []byte("new content"), 0o644); err != nil {
		t.Fatal(err)
	}

	if w := checkWriteIntegrity(written, "old", "new content"); w != "" {
		t.Fatalf("written file must be clean, got: %s", w)
	}

	failed := filepath.Join(dir, "denied.txt")
	if err := os.WriteFile(failed, []byte("old content"), 0o644); err != nil {
		t.Fatal(err)
	}
	if w := checkWriteIntegrity(failed, "old content", "planned new"); !strings.Contains(w, "post-write mismatch") {
		t.Fatalf("unwritten failed file would warn without the skip: %q", w)
	}
}

// ---- from zz_issue2964_test.go ----

func TestIssue2964FilePayloadToolsExemptFromMarkers(t *testing.T) {

	payloads := []string{

		"\ttrimmed = truncateUTF8Safe(trimmed, maxOutputSize) + \"\\n... [output truncated]\"",

		"\treturn head + fmt.Sprintf(\"\\n... [%d lines omitted - %s truncated, showing tail] ...\\n\", omittedLines, label) + tail",

		"[result too large]",
		"[max results reached]",
		"... [LSP output truncated]",
		"\n\n[... MCP result truncated: 9000 bytes total, showing first 4000 ...]",
		"\n\n[... MCP resource truncated: 9000 bytes total, showing first 4000 ...]",
		"[... truncated: 200 lines]",
	}
	for _, tool := range []string{"read_file", "multi_file_read"} {
		for _, content := range payloads {
			if isPoorResult(tool, content) {
				t.Errorf("isPoorResult(%q, %q) = true, want false (#2964: marker literal in file payload)", tool, content)
			}
		}
	}
}

func TestIssue2964MarkerToolsStillDetected(t *testing.T) {
	if !isPoorResult("lsp_hover", "hover info\n... [LSP output truncated]") {
		t.Error("isPoorResult(lsp_hover, truncated suffix) = false, want true")
	}
	if !isPoorResult("run_command", "head\n... [42 lines omitted - output truncated, showing tail] ...\ntail") {
		t.Error("isPoorResult(run_command, showing-tail marker) = false, want true")
	}
	if !isPoorResult("mcp__probe__tool", "\n\n[... MCP result truncated: 9000 bytes total, showing first 4000 ...]") {
		t.Error("isPoorResult(mcp__probe__tool, MCP marker) = false, want true")
	}
}

// ---- from zz_issue2991_test.go ----

func TestIssue2991PartialSuccessWroteDespiteError(t *testing.T) {

	content := `{"written_files":1,"written_paths":["/a.go"],"failed_files":1,"failed_paths":["/b.go"]}` + "\npartial_success: 1 succeeded, 1 failed."
	if !partialEditWroteDespiteError("multi_file_edit", content, true) {
		t.Fatalf("#2991: partial_success with written_paths must count as wrote-despite-error (invalidation must run)")
	}
}

func TestIssue2991AtomicAllFailedNoInvalidation(t *testing.T) {

	content := `multi_file_edit failed: no files were written (atomic mode).`
	if partialEditWroteDespiteError("multi_file_edit", content, true) {
		t.Fatalf("#2991: all-failed atomic result must NOT trigger invalidation")
	}
}

func TestIssue2991OnlyMultiFileEditShape(t *testing.T) {

	content := `{"written_paths": ["a.go"]}`
	if partialEditWroteDespiteError("run_command", content, true) {
		t.Fatalf("#2991: exemption is multi_file_edit-specific")
	}
	if partialEditWroteDespiteError("multi_file_edit", content, false) {
		t.Fatalf("#2991: non-error results take the normal !IsError path, helper must stay false")
	}
}

// ---- from zz_issue3214_test.go ----

func TestIssue3214_FileOpsMoveDestinationsTracked(t *testing.T) {
	args, _ := json.Marshal(map[string]any{
		"operations": []map[string]any{
			{"action": "move", "source": "/tmp/a.go", "destination": "/tmp/b.go"},
			{"action": "move", "source": "/tmp/c.go", "destination": "/tmp/d.go"},
			{"action": "mkdir", "source": "/tmp/newdir"},
			{"action": "delete", "source": "/tmp/gone.go"},
		},
	})
	got := extractUserEditPaths("file_ops", args)
	if len(got) != 2 || got[0] != "/tmp/b.go" || got[1] != "/tmp/d.go" {
		t.Fatalf("file_ops move destinations: got %v, want [/tmp/b.go /tmp/d.go] (mkdir/delete excluded)", got)
	}
}

func TestIssue3214_FileOpsInUserWriteTools(t *testing.T) {
	if !userWriteTools["file_ops"] {
		t.Fatal("file_ops missing from userWriteTools - move destinations stay agent-authored-invisible (#3214)")
	}
}

func TestIssue3214_MultiFileEditAllFilesTracked(t *testing.T) {
	args, _ := json.Marshal(map[string]any{
		"files": []map[string]any{
			{"path": "/tmp/one.go", "content": "x"},
			{"path": "/tmp/two.go", "content": "y"},
		},
	})
	got := extractUserEditPaths("multi_file_edit", args)
	if len(got) != 2 || got[0] != "/tmp/one.go" || got[1] != "/tmp/two.go" {
		t.Fatalf("multi_file_edit must surface ALL files (was first-only): got %v", got)
	}
}

func TestIssue3214_SingleFileToolsUnchanged(t *testing.T) {
	args, _ := json.Marshal(map[string]any{"file_path": "/tmp/solo.go", "content": "z"})
	if got := extractUserEditPaths("write_file", args); len(got) != 1 || got[0] != "/tmp/solo.go" {
		t.Fatalf("write_file single-path semantics changed: got %v", got)
	}

	if got := extractUserEditPaths("file_ops", []byte("{torn")); got != nil {
		t.Fatalf("torn json must yield nil, got %v", got)
	}
}

// ---- from zz_issue3512_test.go ----

func newIssue3512Agent(t *testing.T) (*Agent, *checkpoint.Manager) {
	t.Helper()
	cpMgr := checkpoint.NewManager(50)
	a := &Agent{
		contextManager: ctxpkg.NewManager(200000),
		tools:          tool.NewRegistry(),
	}
	a.SetCheckpointManager(cpMgr)
	return a, cpMgr
}

func TestIssue3512_PreviewChangesFlagsExistence(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "exists.txt")
	if err := os.WriteFile(existing, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	mfw := tool.MultiFileWrite{}
	input, _ := json.Marshal(map[string]any{
		"files": []map[string]string{
			{"path": existing, "content": "new"},
			{"path": filepath.Join(dir, "fresh.txt"), "content": "created"},
		},
	})
	plans, err := mfw.PreviewChanges(json.RawMessage(input))
	if err != nil {
		t.Fatal(err)
	}
	if len(plans) != 2 {
		t.Fatalf("expected 2 plans, got %d", len(plans))
	}
	for _, p := range plans {
		if filepath.Base(p.Path) == "exists.txt" && !p.Existed {
			t.Error("pre-existing file must plan Existed=true")
		}
		if filepath.Base(p.Path) == "fresh.txt" && p.Existed {
			t.Error("missing file must plan Existed=false (create)")
		}
	}
}

func TestIssue3512_UndoRemovesCreatedFile(t *testing.T) {
	dir := t.TempDir()
	created := filepath.Join(dir, "created.txt")
	a, cpMgr := newIssue3512Agent(t)

	input, _ := json.Marshal(map[string]any{
		"files": []map[string]string{{"path": created, "content": "hello world"}},
	})
	mfw := tool.MultiFileWrite{}
	res := a.executeMultiFileTool(context.Background(), mfw, mfw,
		provider.ToolCallDelta{Name: "multi_file_write", Arguments: json.RawMessage(input)},
		hooks.HookEnv{})
	if res.IsError {
		t.Fatalf("multi_file_write failed: %s", res.Content)
	}
	if _, err := os.Stat(created); err != nil {
		t.Fatalf("file should exist after write: %v", err)
	}

	cp, err := cpMgr.Undo("agent")
	if err != nil {
		t.Fatalf("Undo failed: %v", err)
	}
	if cp.FilePath != created {
		t.Fatalf("undo reverted wrong file: %s", cp.FilePath)
	}
	if cp.Existed {
		t.Fatal("checkpoint for a created file must record Existed=false (#554 B multi-file leg)")
	}
	if _, err := os.Stat(created); !os.IsNotExist(err) {
		data, _ := os.ReadFile(created)
		t.Fatalf("undo must REMOVE the created file; stat err=%v, content=%q", err, string(data))
	}
}

func TestIssue3512_UndoRestoresOverwrittenFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "existing.txt")
	if err := os.WriteFile(target, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	a, cpMgr := newIssue3512Agent(t)

	input, _ := json.Marshal(map[string]any{
		"files": []map[string]string{{"path": target, "content": "replaced"}},
	})
	mfw := tool.MultiFileWrite{}
	res := a.executeMultiFileTool(context.Background(), mfw, mfw,
		provider.ToolCallDelta{Name: "multi_file_write", Arguments: json.RawMessage(input)},
		hooks.HookEnv{})
	if res.IsError {
		t.Fatalf("multi_file_write failed: %s", res.Content)
	}

	cp, err := cpMgr.Undo("agent")
	if err != nil {
		t.Fatalf("Undo failed: %v", err)
	}
	if !cp.Existed {
		t.Fatal("checkpoint for a pre-existing file must record Existed=true")
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "original" {
		t.Fatalf("undo must restore original content, got %q", string(data))
	}
}

// Checkpoint recording is scoped to the acting agent. The saver used to be a
// process-global pre-write hook closed over ONE manager yet fired for every
// agent's write, so with a home agent and N seats in one process each write
// was recorded in all 1+N managers and undo_edit on a seat listed and undid
// the home's (or another seat's) edits, even across workspaces. Two agents,
// each with its own manager, drive the real edit_file dispatch: the seat's
// edit lands in the seat's manager alone and the home has nothing of it.
func TestCheckpointRecordingScopedToActingAgent(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "scoped.txt")
	if err := os.WriteFile(fp, []byte("home edits\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	home, homeMgr := newIssue3512Agent(t)
	seat, seatMgr := newIssue3512Agent(t)

	input, _ := json.Marshal(map[string]string{"file_path": fp, "old_text": "home edits", "new_text": "seat edits"})
	res := seat.executeFileTool(context.Background(), tool.EditFile{},
		provider.ToolCallDelta{Name: "edit_file", Arguments: json.RawMessage(input)},
		hooks.HookEnv{})
	if res.IsError {
		t.Fatalf("seat edit_file failed: %s", res.Content)
	}
	if n := len(seatMgr.List()); n == 0 {
		t.Fatal("the seat's own manager must record its edit")
	}
	if n := len(homeMgr.List()); n != 0 {
		t.Fatalf("the home's manager must not record the seat's edit, got %d checkpoints: %+v", n, homeMgr.List())
	}

	undo := func(a *Agent, args map[string]string) tool.Result {
		raw, _ := json.Marshal(args)
		return a.executeUndoEditInner(context.Background(),
			provider.ToolCallDelta{Name: "undo_edit", Arguments: json.RawMessage(raw)})
	}

	// The seat lists its own edit; the home's undo_edit has nothing of it.
	if got := undo(seat, map[string]string{"action": "list"}).Content; !strings.Contains(got, fp) {
		t.Fatalf("undo_edit list on the seat must show its edit, got: %s", got)
	}
	if got := undo(home, map[string]string{"action": "list"}).Content; strings.Contains(got, fp) || !strings.Contains(got, "No checkpoints available") {
		t.Fatalf("undo_edit list on the home must not show the seat's edit, got: %s", got)
	}
	if got := undo(home, map[string]string{"action": "undo"}); !got.IsError || !strings.Contains(got.Content, "Nothing to undo") {
		t.Fatalf("undo_edit undo on the home must find nothing to revert, got: %s", got.Content)
	}
	if data, _ := os.ReadFile(fp); string(data) != "seat edits\n" {
		t.Fatalf("the home's undo must not revert the seat's edit, file=%q", data)
	}
}

// A child agent (spawn_agent, a skill fork, a named agent, an A2A task child, a
// swarm teammate) owns no checkpoint manager, so once the global saver went
// away its edits recorded nowhere - a regression against main, where they
// reached the parent's stack through that global. The record sink restores the
// capability without the bleed (#6377 follow-up): the parent's factory hands
// the child its manager as a record destination only. The child's real
// edit_file lands on the parent's stack and the parent's undo_edit reverts it;
// the child gains no undo rights (its undo_edit still reads its own, absent,
// manager); a child without a sink records nowhere; and a child that owns a
// manager (a teammate with its own) records - and lists - there, not on the
// parent.
func TestCheckpointRecordSinkRecordsChildEditsOnParentStack(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "child.txt")
	if err := os.WriteFile(fp, []byte("parent edits\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	newChild := func() *Agent {
		return &Agent{
			contextManager: ctxpkg.NewManager(200000),
			tools:          tool.NewRegistry(),
		}
	}
	parent, parentMgr := newIssue3512Agent(t)
	child := newChild()
	child.InheritCheckpointRecordSink(parent)
	orphan := newChild()

	editUnder := func(ctx context.Context, a *Agent, oldText, newText string) {
		t.Helper()
		input, _ := json.Marshal(map[string]string{"file_path": fp, "old_text": oldText, "new_text": newText})
		res := a.executeFileTool(ctx, tool.EditFile{},
			provider.ToolCallDelta{Name: "edit_file", Arguments: json.RawMessage(input)},
			hooks.HookEnv{})
		if res.IsError {
			t.Fatalf("edit_file failed: %s", res.Content)
		}
	}
	edit := func(a *Agent, oldText, newText string) {
		t.Helper()
		editUnder(context.Background(), a, oldText, newText)
	}
	undo := func(a *Agent, args map[string]string) tool.Result {
		t.Helper()
		raw, _ := json.Marshal(args)
		return a.executeUndoEditInner(context.Background(),
			provider.ToolCallDelta{Name: "undo_edit", Arguments: json.RawMessage(raw)})
	}
	recorded := func(m *checkpoint.Manager) int {
		n := 0
		for _, cp := range m.List() {
			if cp.FilePath == fp {
				n++
			}
		}
		return n
	}

	// The child's edit lands on the parent's stack ...
	edit(child, "parent edits", "child edits")
	if recorded(parentMgr) == 0 {
		t.Fatal("a child with a record sink must record its edit on the parent's stack")
	}
	// ... and the child gained no undo rights over it.
	if got := undo(child, map[string]string{"action": "list"}); !got.IsError || !strings.Contains(got.Content, "not initialized") {
		t.Fatalf("the child's undo_edit list must stay empty (no manager of its own), got: %s", got.Content)
	}
	if got := undo(child, map[string]string{"action": "undo"}); !got.IsError {
		t.Fatalf("the child's undo_edit undo must find nothing to revert, got: %s", got.Content)
	}
	if data, _ := os.ReadFile(fp); string(data) != "child edits\n" {
		t.Fatalf("the child's undo must not touch the parent's stack, file=%q", data)
	}
	// The parent lists the child's edit and reverts it.
	if got := undo(parent, map[string]string{"action": "list"}).Content; !strings.Contains(got, fp) {
		t.Fatalf("undo_edit list on the parent must show the child's edit, got: %s", got)
	}
	if got := undo(parent, map[string]string{"action": "undo"}); got.IsError {
		t.Fatalf("undo_edit undo on the parent must revert the child's edit, got: %s", got.Content)
	}
	if data, _ := os.ReadFile(fp); string(data) != "parent edits\n" {
		t.Fatalf("the parent's undo must revert the child's edit, file=%q", data)
	}

	// A child without a record sink records nowhere - and its write still
	// lands: the sink only decides where the change is recorded.
	before := recorded(parentMgr)
	edit(orphan, "parent edits", "orphan edits")
	if after := recorded(parentMgr); after != before {
		t.Fatalf("a child without a record sink must record nowhere, parent stack grew %d -> %d", before, after)
	}
	if data, _ := os.ReadFile(fp); string(data) != "orphan edits\n" {
		t.Fatalf("file=%q, want the orphan's edit on disk", data)
	}
	// Nor does a ctx inherited from the parent's tool call (it carries the
	// parent's manager) leak the child's write onto the parent's stack: the
	// acting agent is the child, and it has no manager to record in.
	editUnder(checkpoint.WithManager(context.Background(), parentMgr), orphan, "orphan edits", "orphan edits again")
	if after := recorded(parentMgr); after != before {
		t.Fatalf("an inherited parent manager must be masked for a child without a sink, parent stack grew %d -> %d", before, after)
	}
	if data, _ := os.ReadFile(fp); string(data) != "orphan edits again\n" {
		t.Fatalf("file=%q, want the orphan's second edit on disk", data)
	}

	// A child that owns a manager (a teammate with its own) records - and
	// lists - there: the sink never replaces a manager the agent owns.
	peer, peerMgr := newIssue3512Agent(t)
	peer.InheritCheckpointRecordSink(parent)
	before = recorded(parentMgr)
	edit(peer, "orphan edits", "peer edits")
	if recorded(peerMgr) == 0 {
		t.Fatal("a child with its own manager must record in it")
	}
	if after := recorded(parentMgr); after != before {
		t.Fatalf("a child with its own manager must not record on the parent's stack, grew %d -> %d", before, after)
	}
	if got := undo(peer, map[string]string{"action": "list"}).Content; !strings.Contains(got, fp) {
		t.Fatalf("a child with its own manager must list its own edit, got: %s", got)
	}
}

// ---- from zz_issue3547_test.go ----

func TestIssue3547_MultiFileWriteTargetExtracted(t *testing.T) {
	args := []byte(`{"mode":"atomic","files":[{"path":"/repo/a.go","content":"x"},{"path":"/repo/b.go","content":"y"}]}`)
	if got := invariantOpOf("multi_file_write", args); got != "write" {
		t.Fatalf("multi_file_write op = %q, want write", got)
	}
	if got := invariantTargetPath("multi_file_write", args); got != "/repo/a.go" {
		t.Fatalf("multi_file_write target = %q, want /repo/a.go (first file)", got)
	}

	if got := invariantTargetPath("multi_file_write", []byte(`{"files":[]}`)); got != "" {
		t.Fatalf("empty files list should yield empty target, got %q", got)
	}
	if got := invariantTargetPath("multi_file_write", []byte(`not json`)); got != "" {
		t.Fatalf("garbage args should yield empty target, got %q", got)
	}
}

func TestIssue3547_NotebookEditClassifiedAndExtracted(t *testing.T) {
	args := []byte(`{"notebook_path":"/nb/analysis.ipynb","operation":"replace"}`)
	if got := invariantOpOf("notebook_edit", args); got != "write" {
		t.Fatalf("notebook_edit op = %q, want write", got)
	}
	if got := invariantTargetPath("notebook_edit", args); got != "/nb/analysis.ipynb" {
		t.Fatalf("notebook_edit target = %q, want /nb/analysis.ipynb", got)
	}
}

func TestIssue3547_ExistingTargetsUnchanged(t *testing.T) {

	if got := invariantTargetPath("write_file", []byte(`{"file_path":"/w/f.go"}`)); got != "/w/f.go" {
		t.Fatalf("write_file target regressed: %q", got)
	}
	if got := invariantTargetPath("batch_replace", []byte(`{"files":["/r/1.go","/r/2.go"]}`)); got != "/r/1.go" {
		t.Fatalf("batch_replace target regressed: %q", got)
	}
}

// ---- from zz_issue3547b_test.go ----

func TestIssue3547B_MultiFileWriteExpandsPerFile(t *testing.T) {
	args := json.RawMessage(`{"files":[{"path":"/repo/a.py","content":"x"},{"path":"/repo/.env","content":"y"}]}`)
	got := invariantOpTargets("multi_file_write", args)
	if len(got) != 2 {
		t.Fatalf("mfw must expand to 2 targets, got %d: %+v", len(got), got)
	}
	if got[0].Op != "write" || got[0].Target != "/repo/a.py" {
		t.Fatalf("target[0] = %+v", got[0])
	}
	if got[1].Op != "write" || got[1].Target != "/repo/.env" {
		t.Fatalf("target[1] = %+v - the non-first .env entry must be present", got[1])
	}
}

func TestIssue3547B_NonFirstProtectedPathBlocks(t *testing.T) {

	e := newTestEngine(t, `{"invariants":[`+
		`{"id":"env","op":"write","path_glob":"**/.env","mode":"block","message":"env is protected"}`+
		`]}`)
	v := e.check("multi_file_write", json.RawMessage(`{"files":[{"path":"/repo/a.py","content":"x"},{"path":"/repo/.env","content":"SECRET=1"}]}`))
	if v == nil {
		t.Fatal("block rule on .env must fire even when .env is not the first file")
	}
	if v.Target != "/repo/.env" {
		t.Fatalf("violation target = %q, want /repo/.env", v.Target)
	}
}

func TestIssue3547B_BatchReplaceAlsoExpands(t *testing.T) {
	args := json.RawMessage(`{"files":["/r/ok.go","/r/.env"],"pattern":"a","replacement":"b"}`)
	got := invariantOpTargets("batch_replace", args)
	if len(got) != 2 || got[1].Target != "/r/.env" {
		t.Fatalf("batch_replace must expand per file (same hide-behind risk): %+v", got)
	}
}

func TestIssue3547B_DegradedShapesKeepLegacyPair(t *testing.T) {
	for _, args := range []json.RawMessage{[]byte(`not json`), []byte(`{"files":[]}`)} {
		got := invariantOpTargets("multi_file_write", args)
		if len(got) != 1 {
			t.Fatalf("degraded input must fall back to one legacy pair, got %+v", got)
		}
	}
}

// ---- from zz_issue3969_test.go ----

func filesEditedBy(t *testing.T, toolName string, raw string) map[string]bool {
	t.Helper()
	s := &RunStats{}
	extractPathsFromToolCall(toolName, json.RawMessage(raw), s)
	got := map[string]bool{}
	for _, p := range s.FilesEdited {
		got[p] = true
	}
	return got
}

func TestIssue3969FileOpsMoveRecordsBothHalves(t *testing.T) {
	got := filesEditedBy(t, "file_ops",
		`{"operations":[{"action":"move","source":"a/utils.go","destination":"b/helpers.go"}]}`)
	for _, want := range []string{"a/utils.go", "b/helpers.go"} {
		if !got[want] {
			t.Fatalf("file_ops move: %s missing from FilesEdited (got %v) - plan-drift corpus blind to the rename", want, got)
		}
	}
}

func TestIssue3969FileOpsMkdirRecordsSource(t *testing.T) {
	got := filesEditedBy(t, "file_ops",
		`{"operations":[{"action":"mkdir","source":"pkg/newdir"}]}`)
	if !got["pkg/newdir"] {
		t.Fatalf("file_ops mkdir: pkg/newdir missing from FilesEdited (got %v)", got)
	}
}

func TestIssue3969BatchReplaceRecordsFiles(t *testing.T) {
	got := filesEditedBy(t, "batch_replace",
		`{"pattern":"OldName","replacement":"NewName","files":["internal/a.go","cmd/b.go"]}`)
	for _, want := range []string{"internal/a.go", "cmd/b.go"} {
		if !got[want] {
			t.Fatalf("batch_replace: %s missing from FilesEdited (got %v)", want, got)
		}
	}
}

func TestIssue3969FileOpsMalformedNoPanic(t *testing.T) {
	for _, tc := range []struct{ name, raw string }{
		{"bad json", `{"operations":[`},
		{"operations not array", `{"operations":"x"}`},
		{"op not object", `{"operations":["x"]}`},
		{"empty source", `{"operations":[{"action":"mkdir","source":""}]}`},
	} {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("%s: panicked: %v", tc.name, r)
				}
			}()
			s := &RunStats{}
			extractPathsFromToolCall("file_ops", json.RawMessage(tc.raw), s)
			if tc.name == "empty source" && len(s.FilesEdited) != 0 {
				t.Fatalf("empty source recorded into FilesEdited: %v", s.FilesEdited)
			}
		}()
	}
}

// ---- from zz_issue4786_test.go ----

// Issue #4786 (S-15): the agent-side edit_file simulation gate shadowed the
// real tool's richer errors. Non-unique anchors must report match line
// numbers, loose matches must report their line numbers, and not-found errors
// must carry the neighbor hint — matching the real edit_file tool's messages.

func TestIssue4786_SimulateEditFileNonUniqueReportsLineNumbers(t *testing.T) {
	content := "header\nswitch x {\ncase \"save\":\n\tlabel = \"OK\"\n}\nswitch y {\ncase \"save\":\n\tlabel = \"YES\"\n}\nfooter\n"
	_, err := simulateEditFile(content, "case \"save\":", "case \"saveAs\":", false)
	if err == nil {
		t.Fatal("expected uniqueness error from simulation gate")
	}
	msg := err.Error()
	if !strings.Contains(msg, "found 2 times") {
		t.Errorf("expected match count, got: %s", msg)
	}
	if !strings.Contains(msg, "Matches start at line(s): 3, 7.") {
		t.Errorf("expected match line numbers 3, 7 from sim gate, got: %s", msg)
	}
}

func TestIssue4786_SimulateEditFileLooseMatchReportsLineNumbers(t *testing.T) {
	// Whitespace-tolerant matching sees both blocks as loose matches while
	// no byte-exact occurrence exists (mixed indent widths).
	content := "alpha\n\t\tif x {\n\t\t\tdo()\n\t\t}\nbeta\n\tif x {\n\t\tdo()\n\t}\ngamma\n"
	_, err := simulateEditFile(content, "\t if x {\n\t\t do()\n\t }", "REPLACED", false)
	if err == nil {
		t.Fatal("expected loose-match uniqueness error from simulation gate")
	}
	msg := err.Error()
	if !strings.Contains(msg, "whitespace-tolerant matching") {
		t.Errorf("expected whitespace-tolerant error, got: %s", msg)
	}
	if !strings.Contains(msg, "Loose matches start at line(s): 2, 6.") {
		t.Errorf("expected loose match line numbers in sim gate error, got: %s", msg)
	}
}

func TestIssue4786_SimulateEditFileNotFoundCarriesNeighborHint(t *testing.T) {
	content := "func alpha() {}\nfunc zeta() {extra}\nfunc gamma() {}\n"
	_, err := simulateEditFile(content, "func zeta() {}", "X", false)
	if err == nil {
		t.Fatal("expected not-found error from simulation gate")
	}
	msg := err.Error()
	if !strings.Contains(msg, "old_text not found in file") {
		t.Errorf("expected not-found prefix, got: %s", msg)
	}
	// The real tool appends neighbor guidance (nearest matching lines); the
	// sim gate must no longer shadow it.
	if !strings.Contains(msg, "nearest matching lines in file:") {
		t.Errorf("expected neighbor hint in sim gate error, got: %s", msg)
	}
}

// ---- from zz_issue5034_test.go ----

// #5034: the adversarial-review untracked filter compared path forms that
// never match - RunStats.FilesEdited scopes are verbatim tool-arg paths
// (typically absolute), while `git status --porcelain` emits repo-relative
// paths. Agent-created files silently escaped the review gate. Both sides
// are now normalized to repo-root-relative form, and directory entries
// ("?? dir/") match file-level scopes inside them (reverse containment).

func TestIssue5034AbsoluteScopeMatchesRelativePorcelain(t *testing.T) {
	wd := t.TempDir()
	absFile := filepath.Join(wd, "brandnew.go")
	if got := untrackedLineInPaths(wd, "?? brandnew.go", []string{absFile}); !got {
		t.Errorf("absolute scope %q must match repo-relative untracked line \"?? brandnew.go\" (#5034)", absFile)
	}
	// Nested: absolute file scope under an untracked directory entry.
	if got := untrackedLineInPaths(wd, "?? pkg/", []string{filepath.Join(wd, "pkg", "new.go")}); !got {
		t.Errorf("directory entry \"?? pkg/\" must match file scope inside it (reverse containment, #5034)")
	}
	// Absolute scope outside the repo must not match unrelated relative paths.
	if got := untrackedLineInPaths(wd, "?? other.go", []string{filepath.Join(wd, "brandnew.go")}); got {
		t.Errorf("unrelated untracked path must still be filtered out")
	}
}

func TestIssue5034CollectDiffSeesAgentCreatedFileWithAbsoluteScope(t *testing.T) {
	dir := t.TempDir()
	gitCmd5018(t, dir, "init", "-q")
	os.WriteFile(filepath.Join(dir, "base.txt"), []byte("base\n"), 0o644)
	gitCmd5018(t, dir, "add", ".")
	gitCmd5018(t, dir, "commit", "-q", "-m", "base")

	// Agent creates a brand-new file; write_file records the ABSOLUTE path.
	newFile := filepath.Join(dir, "agentnew.go")
	if err := os.WriteFile(newFile, []byte("package p\n"), 0o644); err != nil {
		t.Fatalf("write new file: %v", err)
	}

	a := &Agent{}
	a.SetWorkingDir(dir)
	diff := a.collectAdversarialDiff([]string{newFile})
	if !strings.Contains(diff, "agentnew.go") {
		t.Fatalf("absolute-scope diff must list this run's agent-created agentnew.go (#5034):\n%s", diff)
	}
}

// ---- from zz_issue5136_test.go ----

// #5136: #5118 fixed only the write side. Pre-fix trajectory lines and
// project auto-memory insight entries still carry the raw user prompt at
// rest (and the global store even propagates it across projects via merge).
// The load path must redact in-memory AND cure the at-rest file.

const rawPrompt = "fix the deploy script, token sk-abc123secretkeydoNotLeak please"

func seedPreFixTraj(t *testing.T, path string) {
	t.Helper()
	l := trajectoryLearning{
		Task:    rawPrompt,
		Insight: "deploy scripts need token rotation checks",
	}
	data, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestIssue5136LoadTrajRedactsAndCuresFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "trajectory-learnings.jsonl")
	seedPreFixTraj(t, path)

	entries, err := loadTrajFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(entries))
	}
	if strings.Contains(entries[0].Task, "sk-abc123") {
		t.Errorf("loaded entry still carries raw prompt: %q", entries[0].Task)
	}
	if !strings.Contains(entries[0].Task, "[REDACTED") {
		t.Errorf("loaded entry Task should be redacted, got %q", entries[0].Task)
	}

	// At-rest cure: the file itself must no longer contain the raw key.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "sk-abc123") {
		t.Errorf("#5136: at-rest file not cured, raw key still present")
	}
	// Insight content must be untouched by the Task-only redaction.
	if !strings.Contains(entries[0].Insight, "token rotation") {
		t.Errorf("insight must be preserved, got %q", entries[0].Insight)
	}
}

func TestIssue5136MergeIntakeRedacts(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	seedPreFixTraj(t, filepath.Join(srcDir, "trajectory-learnings.jsonl"))

	n, err := TrajMergeInto(dstDir, filepath.Join(srcDir, "trajectory-learnings.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expected 1 merged entry, got %d", n)
	}
	data, err := os.ReadFile(filepath.Join(dstDir, ".ggcode", "trajectory-learnings.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "sk-abc123") {
		t.Errorf("#5136: merge propagated raw prompt into destination store")
	}
}

func TestIssue5136MemoryScrub(t *testing.T) {
	dir := t.TempDir()
	memDir := filepath.Join(dir, ".ggcode", "memory")
	if err := os.MkdirAll(memDir, 0o755); err != nil {
		t.Fatal(err)
	}
	insight := "## Run Insights\n\nTask: " + rawPrompt + "\n\n[verified: yes]\n"
	if err := os.WriteFile(filepath.Join(memDir, "insights-entry.md"), []byte(insight), 0o644); err != nil {
		t.Fatal(err)
	}
	clean := "prefer table-driven tests\n"
	if err := os.WriteFile(filepath.Join(memDir, "clean-entry.md"), []byte(clean), 0o644); err != nil {
		t.Fatal(err)
	}

	ScrubPromptLeakedMemoryEntries(dir)

	scrubbed, err := os.ReadFile(filepath.Join(memDir, "insights-entry.md"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(scrubbed), "sk-abc123") {
		t.Errorf("#5136: memory entry still carries raw prompt")
	}
	if !strings.Contains(string(scrubbed), "[REDACTED") {
		t.Errorf("memory entry should be redacted, got %q", string(scrubbed))
	}

	// Clean entry must be byte-identical (read-only check, no churn).
	after, err := os.ReadFile(filepath.Join(memDir, "clean-entry.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != clean {
		t.Errorf("clean entry must not be touched, got %q", string(after))
	}
}

// ---- from zz_issue5242_test.go ----

// #5242: #5240 removed the file_ops case from the SHARED
// extractEditFilePaths helper to stop the unread-edit guard misfiring on
// batch deletes - correct for the guard, but it silently starved the
// three tracker call sites (success-path recorders, failure counter).
// A move's destination must be registered as freshly written and a
// successful file_ops must reset the consecutive-edit-failure counter.

func TestIssue5242_TrackerViewIncludesFileOps(t *testing.T) {
	args := json.RawMessage(`{"operations":[
		{"action":"move","source":"old/name.go","destination":"new/name.go"},
		{"action":"delete","source":"tmp/junk.go"},
		{"action":"mkdir","source":"tmp/newdir"}
	]}`)
	got := extractTrackedEditPaths("file_ops", args)
	want := []string{"new/name.go", "old/name.go", "tmp/junk.go"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tracker view: want %v, got %v", want, got)
	}
}

func TestIssue5242_MalformedOpsSafe(t *testing.T) {
	if got := extractTrackedEditPaths("file_ops", json.RawMessage(`{"operations":"oops"}`)); got != nil {
		t.Errorf("non-array operations must yield nil, got %v", got)
	}
	if got := extractTrackedEditPaths("file_ops", json.RawMessage(`{"operations":[42,null]}`)); got != nil {
		t.Errorf("non-object ops must be skipped, got %v", got)
	}
}

// ---- from zz_issue5249_test.go ----

// #5249 residuals (not covered by the #5250 five-gate replay, verified via
// pr-diff grep): (1) agent.go's error-path gate `result.IsError &&
// fileEditingTools[...]` never fed editFailRecovery for native apply_patch
// failures; (2) extractCreateFilePaths had no apply_patch case, so
// apply_patch create_file on a brand-new file fired the unread-edit nag
// while write_file on the same new file was exempt (recordCreated parity).
func TestIssue5249CreateFileExemptFromUnreadNag(t *testing.T) {
	created := extractCreateFilePaths("apply_patch", json.RawMessage(`{"type":"create_file","path":"internal/new.go","diff":"..."}`))
	if len(created) != 1 || created[0] != "internal/new.go" {
		t.Fatalf("apply_patch create_file must register as created: got %v", created)
	}
	// update_file / delete_file variants must NOT register (they target
	// existing content; the unread-edit guard still applies to them).
	for _, variant := range []string{"update_file", "delete_file"} {
		if got := extractCreateFilePaths("apply_patch", json.RawMessage(`{"type":"`+variant+`","path":"internal/old.go"}`)); got != nil {
			t.Errorf("apply_patch %s must not register as created: got %v", variant, got)
		}
	}
	// write_file parity anchor.
	if got := extractCreateFilePaths("write_file", json.RawMessage(`{"path":"w.go"}`)); len(got) != 1 || got[0] != "w.go" {
		t.Fatalf("write_file parity broken: got %v", got)
	}
}

// TestIssue5249ErrorPathGateUsesPredicate pins the agent.go error-path gate:
// native apply_patch failures must reach editFailRecovery via the same
// mutatingSourceEdit predicate the success-path gates use (#5250), not the
// bare canonical map. Source-level pin (grep precedent: no-bare-gofmt test).
func TestIssue5249ErrorPathGateUsesPredicate(t *testing.T) {
	root, err := os.Executable()
	if err != nil {
		t.Skip("no executable path")
	}
	_ = root
	body, err := readAgentAndProcessingSources()
	if err != nil {
		t.Fatalf("agent.go unreadable: %v", err)
	}
	src := string(body)
	if !strings.Contains(src, "result.IsError && mutatingSourceEdit(") {
		t.Error("agent.go error-path gate must use mutatingSourceEdit (apply_patch failures feed editFailRecovery)")
	}
	if strings.Contains(src, "result.IsError && fileEditingTools[") {
		t.Error("agent.go still contains a bare error-path fileEditingTools gate")
	}
}

// ---- from zz_issue5254_test.go ----

// #5254: the four cross-file tracker gates (batch_conflict /
// edit_propagation / repetition_tracker / todo_check) still consumed the
// raw #3006-pinned map after #5250 unified the agent.go gates, so
// Responses-native apply_patch edits were invisible to them. Each gate now
// routes through mutatingSourceEdit, and batch_conflict's extractor grew
// the apply_patch case (gate conversion alone would be a silent no-op
// there - its switch is name-keyed).

func TestIssue5254_BatchConflictDetectsApplyPatchSameFile(t *testing.T) {
	calls := []provider.ToolCallDelta{
		{ID: "1", Name: "apply_patch", Arguments: json.RawMessage(`{"path":"internal/a.go","diff":"x"}`)},
		{ID: "2", Name: "apply_patch", Arguments: json.RawMessage(`{"path":"internal/a.go","diff":"y"}`)},
	}
	warns := detectBatchEditConflicts(calls)
	if len(warns) != 2 {
		t.Fatalf("two same-file apply_patch calls must both warn, got %v", warns)
	}
	// mixed: apply_patch vs edit_file on the same file also conflicts
	calls[1] = provider.ToolCallDelta{ID: "2", Name: "edit_file", Arguments: json.RawMessage(`{"path":"internal/a.go","old_text":"x","new_text":"y"}`)}
	warns = detectBatchEditConflicts(calls)
	if len(warns) != 2 {
		t.Fatalf("apply_patch vs edit_file same-file must warn, got %v", warns)
	}
}

func TestIssue5254_BatchConflictExtractorPullsApplyPatchPath(t *testing.T) {
	got := extractFilePathsForConflict(provider.ToolCallDelta{
		Name:      "apply_patch",
		Arguments: json.RawMessage(`{"path":"internal/b.go"}`),
	})
	if len(got) != 1 || got[0] != "internal/b.go" {
		t.Fatalf("want [internal/b.go], got %v", got)
	}
}

// failures on the same apply_patch target accumulate through the gate

func TestIssue5254_TodoCheckCountsApplyPatchAsCodeChange(t *testing.T) {
	rs := &RunStats{ToolCalls: map[string]int{"apply_patch": 1}}
	if !codeChangedInRun(rs) {
		t.Fatal("an apply_patch-only run counts as a code change for todo discipline (#5254)")
	}
	if codeChangedInRun(&RunStats{ToolCalls: map[string]int{"grep": 2}}) {
		t.Fatal("read-only runs must not count as code changes")
	}
}

func TestIssue5254_CanonicalMapRatchetIntact(t *testing.T) {
	if len(sourceMutatingTools) != 9 {
		t.Fatalf("#3006: canonical map must stay at 9, got %d", len(sourceMutatingTools))
	}
	if !mutatingSourceEdit("apply_patch") {
		t.Fatal("helper must keep unioning apply_patch")
	}
	if mutatingSourceEdit("read_file") {
		t.Fatal("helper must not admit read-only tools")
	}
}

// ---- from zz_issue5268_truncation_test.go ----

// #5268 item 3: when the context byte cap (not the tool's own line
// window) truncates a read_file result, the advisory must say so instead
// of telling the model to retry the same offset/limit call.

func TestGuardToolOutputReport_LimitsAndFill(t *testing.T) {
	content := strings.Repeat("x", 50*1024)

	if out, rep := guardToolOutputReport(content, 0.30); rep.Truncated || len(out) != len(content) {
		t.Errorf("low fill should not truncate: truncated=%v", rep.Truncated)
	}
	if _, rep := guardToolOutputReport(content, 0.55); !rep.Truncated || rep.Limit != outputLimitModerate {
		t.Errorf("moderate fill: want truncated at %d, got %+v", outputLimitModerate, rep)
	}
	if _, rep := guardToolOutputReport(content, 0.70); !rep.Truncated || rep.Limit != outputLimitHigh {
		t.Errorf("high fill: want truncated at %d, got %+v", outputLimitHigh, rep)
	}
	if _, rep := guardToolOutputReport(content, 0.85); !rep.Truncated || rep.Limit != outputLimitCritical {
		t.Errorf("critical fill: want truncated at %d, got %+v", outputLimitCritical, rep)
	}
}

func TestTruncationAdvisory_ReadFileNamesByteCapConstraint(t *testing.T) {
	advisory := truncationAdvisoryWithGuard("read_file", 70*1024, outputLimitModerate)
	for _, want := range []string{"byte cap", "not by your line window", "same window returns the same bytes"} {
		if !strings.Contains(advisory, want) {
			t.Errorf("advisory missing %q: %s", want, advisory)
		}
	}
}

func TestTruncationAdvisory_ReadFileWithoutGuardLimitUnchanged(t *testing.T) {
	// Legacy path (guard limit unknown) keeps the offset/limit hint the
	// existing test pins (TestTruncationAdvisory_ReadFile).
	advisory := truncationAdvisoryWithGuard("read_file", 30*1024, 0)
	if !strings.Contains(advisory, "offset and limit") {
		t.Errorf("legacy advisory lost offset/limit hint: %s", advisory)
	}
}

func TestTruncationAdvisory_GuardLimitOtherToolKeepsGenericAdvice(t *testing.T) {
	advisory := truncationAdvisoryWithGuard("run_command", 50*1024, outputLimitHigh)
	if !strings.Contains(advisory, "offset/limit") && !strings.Contains(advisory, "grep/head/tail") {
		t.Errorf("run_command advice should keep its retry guidance: %s", advisory)
	}
}

func TestWithTruncationAdvisoryGuard_AppendsAndIsIdempotent(t *testing.T) {
	truncated := "[... head ...] tail"
	result := withTruncationAdvisoryGuard(truncated, "read_file", 70*1024, outputLimitModerate)
	if !strings.HasSuffix(result, "[Truncation advisory:") && !strings.Contains(result, "byte cap") {
		t.Errorf("expected guard-aware advisory appended, got: %s", result)
	}
	again := withTruncationAdvisoryGuard(result, "read_file", 70*1024, outputLimitModerate)
	if len(again) != len(result) {
		t.Errorf("advisory should be idempotent: %d vs %d", len(result), len(again))
	}
}

// ---- from zz_issue5321_test.go ----

func issue5321ToolCall(name, args string) provider.ToolCallDelta {
	return provider.ToolCallDelta{Name: name, Arguments: json.RawMessage(args)}
}

// #5321: internal/tool apply_patch.go Execute accepts two argument
// shapes - the schema-advertised top-level {type,path,diff} and a nested
// gateway/replay fallback {"operation":{type,path,diff}} (Execute lifts
// the nested form when the top-level path is empty). Every agent-side
// extractor parsed top-level only, so a nested-form call executed a real
// file edit while all edit-tracking guards silently no-op'd. The shared
// normalizeApplyPatchArgs helper now runs at every extractor entry
// point, mirroring Execute's parsing exactly.

const issue5321Nested = `{"operation":{"type":"update_file","path":"internal/foo.go","diff":"*** Begin Patch\n*** Update File: internal/foo.go\n"}}`
const issue5321NestedCreate = `{"operation":{"type":"create_file","path":"internal/new.go","diff":"*** Begin Patch\n*** Add File: internal/new.go\n"}}`

func TestIssue5321_NormalizeLiftsNestedOperation(t *testing.T) {
	var m map[string]any
	if err := json.Unmarshal([]byte(issue5321Nested), &m); err != nil {
		t.Fatal(err)
	}
	norm := normalizeApplyPatchArgs("apply_patch", m)
	if p, _ := norm["path"].(string); p != "internal/foo.go" {
		t.Fatalf("nested path not lifted, got %q", p)
	}
	if ty, _ := norm["type"].(string); ty != "update_file" {
		t.Fatalf("nested type not lifted, got %q", ty)
	}
	// original map untouched (callers may hold their own view)
	if _, ok := m["path"]; ok {
		t.Fatal("normalize must not mutate the input map")
	}
}

func TestIssue5321_NormalizePassthroughShapes(t *testing.T) {
	// top-level path present -> untouched (same map identity)
	top := map[string]any{"type": "update_file", "path": "a.go", "diff": "x"}
	if got := normalizeApplyPatchArgs("apply_patch", top); got == nil || len(got) != len(top) {
		t.Fatal("top-level form must pass through unchanged")
	}
	// other tools untouched
	other := map[string]any{"operation": map[string]any{"path": "a.go"}}
	if got := normalizeApplyPatchArgs("edit_file", other); !reflect.DeepEqual(got, other) {
		t.Fatal("non-apply_patch tools must pass through unchanged")
	}
	// nested form without usable nested path -> untouched
	empty := map[string]any{"operation": map[string]any{"type": "update_file"}}
	if got := normalizeApplyPatchArgs("apply_patch", empty); !reflect.DeepEqual(got, empty) {
		t.Fatal("nested form without path must pass through unchanged")
	}
	// nil-safe
	if got := normalizeApplyPatchArgs("apply_patch", nil); got != nil {
		t.Fatal("nil map must pass through")
	}
	// raw entry point round-trips passthrough bytes
	raw := json.RawMessage(issue5321Nested)
	if got := normalizeApplyPatchRawArgs("edit_file", raw); string(got) != string(raw) {
		t.Fatal("raw passthrough must be byte-identical for other tools")
	}
}

func TestIssue5321_CreateFileExtractionNested(t *testing.T) {
	got := extractCreateFilePaths("apply_patch", json.RawMessage(issue5321NestedCreate))
	if len(got) != 1 || got[0] != "internal/new.go" {
		t.Fatalf("nested create_file not registered, got %v", got)
	}
	// update_file nested keeps returning nothing (guard still applies)
	if got := extractCreateFilePaths("apply_patch", json.RawMessage(issue5321Nested)); got != nil {
		t.Fatalf("nested update_file must not register as created, got %v", got)
	}
}

func TestIssue5321_BatchConflictDetectsNestedPath(t *testing.T) {
	tc := issue5321ToolCall("apply_patch", issue5321Nested)
	paths := extractFilePathsForConflict(tc)
	if len(paths) != 1 || paths[0] != "internal/foo.go" {
		t.Fatalf("batch conflict blind to nested form, got %v", paths)
	}
	// same-file conflict must actually fire between nested apply_patch and edit_file
	calls := []provider.ToolCallDelta{
		tc,
		issue5321ToolCall("edit_file", `{"file_path":"internal/foo.go","old_text":"a","new_text":"b"}`),
	}
	warnings := detectBatchEditConflicts(calls)
	if len(warnings) == 0 {
		t.Fatal("nested apply_patch must participate in same-file batch conflicts")
	}
}

func TestIssue5321_FilePathFromArgsSeesNestedPath(t *testing.T) {
	// feeds repetition_tracker, verify_hint postEditVerifyHint, search
	// invalidation, fixAmnesia, undo_blind, speculate via the shared helper
	if got := extractFilePathFromArgs("apply_patch", json.RawMessage(issue5321Nested)); got != "internal/foo.go" {
		t.Fatalf("extractFilePathFromArgs blind to nested form, got %q", got)
	}
}

func TestIssue5321_ExtractEditedPathsAndRunStatsSeeNestedPath(t *testing.T) {
	tc := issue5321ToolCall("apply_patch", issue5321Nested)
	if got := extractEditedPaths(tc); len(got) != 1 || got[0] != "internal/foo.go" {
		t.Fatalf("extractEditedPaths blind to nested form, got %v", got)
	}
	var s RunStats
	extractPathsFromToolCall("apply_patch", json.RawMessage(issue5321Nested), &s)
	if len(s.FilesEdited) == 0 {
		t.Fatal("RunStats.FilesEdited blind to nested form")
	}
	s.ToolCalls = map[string]int{"apply_patch": 1}
	if !codeChangedInRun(&s) {
		t.Fatal("todo discipline blind to nested-form edit")
	}
}

// ---- from zz_issue_r11_speculate_test.go ----

func TestPredictArgs_EditFileToLspDiagnostics(t *testing.T) {
	prevArgs := json.RawMessage(`{"file_path":"/src/app.go"}`)
	result := predictArgs("lsp_diagnostics", "edit_file", prevArgs)
	if result == nil {
		t.Fatal("expected predicted args for lsp_diagnostics after edit_file")
	}
	var fields map[string]string
	if err := json.Unmarshal(result, &fields); err != nil {
		t.Fatalf("failed to unmarshal predicted args: %v", err)
	}
	if fields["path"] != "/src/app.go" {
		t.Errorf("expected path=/src/app.go, got %s", fields["path"])
	}
}

func TestPredictArgs_WriteFileToLspSymbols(t *testing.T) {
	prevArgs := json.RawMessage(`{"path":"/src/sym.go"}`)
	result := predictArgs("lsp_symbols", "write_file", prevArgs)
	if result == nil {
		t.Fatal("expected predicted args for lsp_symbols after write_file")
	}
	var fields map[string]string
	if err := json.Unmarshal(result, &fields); err != nil {
		t.Fatalf("failed to unmarshal predicted args: %v", err)
	}
	if fields["path"] != "/src/sym.go" {
		t.Errorf("expected path=/src/sym.go, got %s", fields["path"])
	}
}

func TestPredictArgs_NoArgTemplateServesAnyPrev(t *testing.T) {

	for _, prev := range []string{"edit_file", "run_command", "read_file"} {
		result := predictArgs("git_status", prev, json.RawMessage(`{"irrelevant":true}`))
		if result == nil {
			t.Fatalf("expected template args for git_status after %s", prev)
		}
		if strings.TrimSpace(string(result)) != "{}" {
			t.Errorf("expected {} template for git_status after %s, got %s", prev, result)
		}
	}

	for _, tool := range []string{"git_branch_list", "git_log"} {
		if got := predictArgs(tool, "edit_file", nil); got == nil {
			t.Errorf("expected template args for %s with nil prevArgs", tool)
		}
	}
}

func TestPredictArgs_LspUnlinkedPrevStillNil(t *testing.T) {

	result := predictArgs("lsp_diagnostics", "run_command", json.RawMessage(`{"file_path":"/x.go"}`))
	if result != nil {
		t.Fatalf("expected nil for unlinked run_command→lsp_diagnostics, got %s", result)
	}
}

// ---- from zz_pr6195_edit_alias_admission_test.go ----

const pr6195Fixture = "alpha\nbeta\ngamma\n"

// newEditAliasGateAgent returns an agent with the edit tools registered
// against a temp tree, built the way the production loop builds one.
func newEditAliasGateAgent(t *testing.T) (*Agent, string) {
	t.Helper()
	dir := t.TempDir()
	reg := tool.NewRegistry()
	reg.Register(tool.EditFile{WorkingDir: dir})
	reg.Register(tool.MultiEditFile{WorkingDir: dir})
	reg.Register(tool.MultiFileEdit{WorkingDir: dir})
	a := NewAgent(&mockProvider{}, reg, "", 1)
	a.SetWorkingDir(dir)
	return a, dir
}

func writePR6195Fixture(t *testing.T, dir string) string {
	t.Helper()
	fp := filepath.Join(dir, "fixture.txt")
	if err := os.WriteFile(fp, []byte(pr6195Fixture), 0o644); err != nil {
		t.Fatal(err)
	}
	return fp
}

func noopEvents6195(provider.StreamEvent) {}

func runGate6195(t *testing.T, a *Agent, name, args string) tool.Result {
	t.Helper()
	tc := provider.ToolCallDelta{ID: "call-6195", Name: name, Arguments: json.RawMessage(args)}
	return a.executeToolWithPermissionGate(context.Background(), tc, noopEvents6195)
}

func resetPR6195Fixture(t *testing.T, fp string) {
	t.Helper()
	if err := os.WriteFile(fp, []byte(pr6195Fixture), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPR6195_EditFileTopLevelAliasesThroughTheGate(t *testing.T) {
	a, dir := newEditAliasGateAgent(t)
	fp := writePR6195Fixture(t, dir)

	cases := []struct {
		name string
		args string
		want string
	}{
		{name: "camelCase top level", args: `{"file_path":` + jsonString(fp) + `,"oldText":"alpha","newText":"ALPHA"}`,
			want: "ALPHA\nbeta\ngamma\n"},
		{name: "anthropic names top level", args: `{"file_path":` + jsonString(fp) + `,"old_string":"beta","new_string":"BETA"}`,
			want: "alpha\nBETA\ngamma\n"},
		{name: "mixed aliases top level", args: `{"file_path":` + jsonString(fp) + `,"oldText":"gamma","new_string":"GAMMA"}`,
			want: "alpha\nbeta\nGAMMA\n"},
	}
	for _, tc := range cases {
		resetPR6195Fixture(t, fp)
		res := runGate6195(t, a, "edit_file", tc.args)
		if res.IsError {
			t.Errorf("%s: gate rejected aliased edit_file payload: %s", tc.name, res.Content)
			continue
		}
		if strings.Contains(res.Content, "missing required parameters") {
			t.Errorf("%s: payload still hit the required-param rejection: %s", tc.name, res.Content)
		}
		got, _ := os.ReadFile(fp)
		if string(got) != tc.want {
			t.Errorf("%s: edit_file through the gate wrote %q, want %q", tc.name, got, tc.want)
		}
	}
}

// jsonString quotes s as a JSON string literal.
func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// The admission step is what closes the gap the reviewer probed: the raw
// camelCase payload still fails ValidateRequiredParams (the function is
// unchanged and schema-driven), the admitted bytes pass it.
func TestPR6195_AdmissionMakesRequiredParamsPass(t *testing.T) {
	a, dir := newEditAliasGateAgent(t)
	fp := writePR6195Fixture(t, dir)
	camel := json.RawMessage(`{"file_path":` + jsonString(fp) + `,"oldText":"alpha","newText":"ALPHA"}`)
	schema := tool.EditFile{}.Parameters()

	if msg := tool.ValidateRequiredParams(schema, camel, "edit_file"); !strings.Contains(msg, "old_text") {
		t.Fatalf("pre-admission probe changed; the raw camelCase payload is expected to be rejected, got %q", msg)
	}
	admitted := a.normalizeToolArguments("edit_file", camel)
	if msg := tool.ValidateRequiredParams(schema, admitted, "edit_file"); msg != "" {
		t.Fatalf("admitted camelCase payload still fails ValidateRequiredParams: %q (%s)", msg, admitted)
	}

	// computeFileChange (executeFileTool's simulation) decodes the admitted bytes too.
	tc := provider.ToolCallDelta{Name: "edit_file", Arguments: admitted}
	_, oldContent, newContent, existed, err := a.computeFileChange(tc)
	if err != nil || !existed {
		t.Fatalf("computeFileChange on admitted payload: err=%v existed=%v", err, existed)
	}
	if oldContent != pr6195Fixture || newContent != "ALPHA\nbeta\ngamma\n" {
		t.Fatalf("computeFileChange = %q -> %q", oldContent, newContent)
	}
}

// The approval handler is handed the admitted bytes: the approval dialog's
// diff preview (tui2 approvalPreview) reads old_text / new_text, so with the
// raw camelCase payload the user approved blind.
func TestPR6195_ApprovalHandlerSeesCanonicalKeys(t *testing.T) {
	a, dir := newEditAliasGateAgent(t)
	fp := writePR6195Fixture(t, dir)
	a.policy = &stubAskPolicy{mode: permission.AutoMode}
	a.askThrottle = permission.NewAskThrottle()
	a.approvalMemory = permission.NewApprovalMemory()
	var seenName, seenInput string
	a.onApproval = func(_ context.Context, name, input string) permission.Decision {
		seenName, seenInput = name, input
		return permission.Allow
	}

	args := `{"file_path":` + jsonString(fp) + `,"oldText":"alpha","newText":"ALPHA"}`
	res := runGate6195(t, a, "edit_file", args)
	if res.IsError {
		t.Fatalf("approved aliased edit_file failed: %s", res.Content)
	}
	if seenName != "edit_file" {
		t.Fatalf("approval handler was not asked for edit_file (name %q)", seenName)
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(seenInput), &m); err != nil {
		t.Fatalf("approval input is not JSON: %v (%s)", err, seenInput)
	}
	if m["old_text"] != "alpha" || m["new_text"] != "ALPHA" {
		t.Fatalf("approval handler did not see canonical keys: %s", seenInput)
	}
	if m["oldText"] != "alpha" {
		t.Fatalf("admission must keep the alias keys in place: %s", seenInput)
	}
	got, _ := os.ReadFile(fp)
	if string(got) != "ALPHA\nbeta\ngamma\n" {
		t.Fatalf("edit not applied after approval: %q", got)
	}
}

func TestPR6195_MultiFileEditNestedAliasesThroughTheGate(t *testing.T) {
	a, dir := newEditAliasGateAgent(t)
	fp := writePR6195Fixture(t, dir)
	args := `{"files":[{"path":` + jsonString(fp) + `,"edits":[{"oldText":"alpha","newText":"ALPHA"},{"new_string":"GAMMA","old_string":"gamma"}]}]}`
	res := runGate6195(t, a, "multi_file_edit", args)
	if res.IsError {
		t.Fatalf("gate rejected aliased multi_file_edit payload: %s", res.Content)
	}
	got, _ := os.ReadFile(fp)
	if string(got) != "ALPHA\nbeta\nGAMMA\n" {
		t.Fatalf("multi_file_edit through the gate wrote %q", got)
	}
}

// An aliased key with an EMPTY value is admitted (old_text: "") and then
// stopped by the required-param validation - one step before the decoder's
// key-listing hint, with the schema's own description of the parameter. The
// alias for new_text is understood, so only old_text is reported.
func TestPR6195_EmptyAliasedOldTextReportedByRequiredParams(t *testing.T) {
	a, dir := newEditAliasGateAgent(t)
	fp := writePR6195Fixture(t, dir)
	res := runGate6195(t, a, "edit_file", `{"file_path":`+jsonString(fp)+`,"oldText":"","newText":"x"}`)
	if !res.IsError {
		t.Fatalf("an empty old_text must be rejected, got %q", res.Content)
	}
	if !strings.Contains(res.Content, "missing required parameter: old_text") || strings.Contains(res.Content, "new_text,") || strings.Contains(res.Content, ", new_text") {
		t.Fatalf("empty aliased old_text must be reported as the only missing parameter: %q", res.Content)
	}
	got, _ := os.ReadFile(fp)
	if string(got) != pr6195Fixture {
		t.Fatalf("a rejected edit changed the file: %q", got)
	}
}

// aliasProbe6195 is a tool whose REAL parameters are the camelCase names and
// that does not opt in: admission must leave its bytes alone (an MCP server's
// tool named this way must not gain an old_text key it never asked for).
type aliasProbe6195 struct {
	got json.RawMessage
}

func (p *aliasProbe6195) Name() string        { return "alias_probe_6195" }
func (p *aliasProbe6195) Description() string { return "records its arguments" }
func (p *aliasProbe6195) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"oldText":{"type":"string"},"newText":{"type":"string"},"old_string":{"type":"string"}}}`)
}
func (p *aliasProbe6195) Execute(_ context.Context, input json.RawMessage) (tool.Result, error) {
	p.got = append(p.got, input...)
	return tool.Result{Content: "ok"}, nil
}

func TestPR6195_NonOptInToolArgumentsUntouched(t *testing.T) {
	a, _ := newEditAliasGateAgent(t)
	probe := &aliasProbe6195{}
	a.ToolRegistry().Register(probe)

	const args = `{"newText":"y","oldText":"x","old_string":"z"}`
	res := runGate6195(t, a, probe.Name(), args)
	if res.IsError {
		t.Fatalf("probe failed: %s", res.Content)
	}
	var m map[string]string
	if err := json.Unmarshal(probe.got, &m); err != nil {
		t.Fatalf("probe input not JSON: %v (%s)", err, probe.got)
	}
	if _, has := m["old_text"]; has {
		t.Fatalf("non-opt-in tool gained a canonical key: %s", probe.got)
	}
	if _, has := m["new_text"]; has {
		t.Fatalf("non-opt-in tool gained a canonical key: %s", probe.got)
	}
	if m["oldText"] != "x" || m["newText"] != "y" || m["old_string"] != "z" {
		t.Fatalf("non-opt-in tool lost its own parameters: %s", probe.got)
	}
	// The probe's view alone cannot prove the gate leaves the arguments alone:
	// StripUnknownParams removes injected keys before Execute, so a
	// normalizeToolArguments that rewrites EVERY tool would still pass the
	// assertions above. The rewrite must be byte-identical for this tool.
	if got := a.normalizeToolArguments(probe.Name(), json.RawMessage(args)); string(got) != args {
		t.Fatalf("non-opt-in tool arguments rewritten:\n got %s\nwant %s", got, args)
	}
}

func TestPR6195_NormalizeToolArgumentsEdges(t *testing.T) {
	a, _ := newEditAliasGateAgent(t)
	unknown := json.RawMessage(`{"oldText":"a"}`)
	if got := a.normalizeToolArguments("not_registered_6195", unknown); string(got) != string(unknown) {
		t.Fatalf("unregistered name rewritten: %s", got)
	}
	if got := a.normalizeToolArguments("edit_file", nil); len(got) != 0 {
		t.Fatalf("empty payload rewritten: %s", got)
	}
	canonical := json.RawMessage("{\n  \"old_text\": \"a\",\n  \"new_text\": \"b\"\n}")
	if got := a.normalizeToolArguments("edit_file", canonical); string(got) != string(canonical) {
		t.Fatalf("canonical-only payload rewritten:\n got %s\nwant %s", got, canonical)
	}
	malformed := json.RawMessage(`{"oldText":`)
	if got := a.normalizeToolArguments("edit_file", malformed); string(got) != string(malformed) {
		t.Fatalf("malformed payload rewritten: %s", got)
	}
}

// ---- from zz_self_model_test.go ----

// TestSelfModelPersistReloadMerge pins the durable self-card lifecycle
// (#feat-self-model P1): record -> save -> reload in a "new session"
// -> merged accumulation (SEAA: no static reset).
func TestSelfModelPersistReloadMerge(t *testing.T) {
	dir := t.TempDir()
	path := SelfModelPath(dir)

	m := LoadSelfModel(path)
	m.Record(path, "grep", false, "invalid pattern")
	m.Record(path, "grep", true, "")
	m.Record(path, "edit_file", true, "")

	// Reload as a fresh session would.
	m2 := LoadSelfModel(path)
	st := m2.Skills["grep"]
	if st == nil || st.Success != 1 || st.Fail != 1 {
		t.Fatalf("reload must keep grep stats, got %+v", st)
	}
	if st.LastFail != "invalid pattern" {
		t.Fatalf("last-fail excerpt must persist, got %q", st.LastFail)
	}
	// Merge semantics: further records accumulate.
	m2.Record(path, "grep", true, "")
	m3 := LoadSelfModel(path)
	if m3.Skills["grep"].Success != 2 {
		t.Fatalf("merge must accumulate across sessions, got %+v", m3.Skills["grep"])
	}
}

// TestSelfModelLimitCap pins the declared-limits ring (20 cap, oldest
// evicted) fed from capability-boundary escalations.
func TestSelfModelLimitCap(t *testing.T) {
	dir := t.TempDir()
	path := SelfModelPath(dir)
	m := LoadSelfModel(path)
	for i := 0; i < 25; i++ {
		m.AddLimit(path, "pivot limit "+string(rune('a'+i%26)))
	}
	if len(m.DeclaredLimits) != 20 {
		t.Fatalf("limits must cap at 20, got %d", len(m.DeclaredLimits))
	}
	if m.DeclaredLimits[len(m.DeclaredLimits)-1] == "pivot limit a" {
		t.Fatal("oldest limit must be evicted")
	}
}

// TestSelfModelDelegationContext pins the delegation card: top strengths
// only after >=3 tries, limits included, empty when no signal.
func TestSelfModelDelegationContext(t *testing.T) {
	dir := t.TempDir()
	path := SelfModelPath(dir)
	m := LoadSelfModel(path)
	if got := m.DelegationContext(); got != "" {
		t.Fatalf("empty model must render empty card, got %q", got)
	}
	for i := 0; i < 9; i++ {
		m.Record(path, "grep", true, "")
	}
	for i := 0; i < 4; i++ {
		m.Record(path, "browser", false, "js wall")
	}
	m.AddLimit(path, "approach-pivot x3 on frontend work")
	card := m.DelegationContext()
	if !strings.Contains(card, "grep 100%") {
		t.Fatalf("card must rank strengths, got %q", card)
	}
	if !strings.Contains(card, "known limits") || !strings.Contains(card, "approach-pivot") {
		t.Fatalf("card must carry declared limits, got %q", card)
	}
	if !strings.Contains(card, "browser") {
		t.Fatalf("weak skill must still surface, got %q", card)
	}
}

// TestSelfModelFileContract pins path + permissions contract.
func TestSelfModelFileContract(t *testing.T) {
	dir := t.TempDir()
	path := SelfModelPath(dir)
	m := LoadSelfModel(path)
	m.Record(path, "run_command", false, "boom")
	if _, err := os.Stat(filepath.Join(dir, ".ggcode", "self_model.json")); err != nil {
		t.Fatalf("self_model.json must exist under .ggcode: %v", err)
	}
}
