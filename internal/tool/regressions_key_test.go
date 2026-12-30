// key regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// ---- from zz_issue4602_test.go ----

func TestIssue4602_EXDEVSuccessDropsRestoredSourceKey(t *testing.T) {
	b, err := os.ReadFile("file_ops.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	removeAllAt := strings.Index(src, "if err := os.RemoveAll(source); err != nil {")
	if removeAllAt < 0 {
		t.Fatal("EXDEV RemoveAll branch not found - file_ops.go drifted")
	}

	carryAt := strings.Index(src, "defaultFileTracker.RecordRead(destination)")
	if carryAt < 0 {
		t.Fatal("carry-over to destination not found - file_ops.go drifted")
	}
	between := src[removeAllAt:carryAt]
	if !strings.Contains(between, "RemoveTracking(source)") {
		t.Fatal("EXDEV success path must RemoveTracking(source) to drop the restored stale key (#4602)")
	}
	if !strings.Contains(between, "if srcSeen {") {
		t.Fatal("stale-key cleanup must be gated on srcSeen (only the restored key is dropped, #4445 semantics preserved)")
	}
}

// ---- from zz_issue4710_test.go ----

func TestIssue4710AsOfReadsDeletedKeyArchive(t *testing.T) {
	global, project := mkMemStores(t)
	_ = global
	tol := NewListMemoryTool(global, project)

	if err := project.SaveMemory("gone-key", "v1 content that must survive deletion"); err != nil {
		t.Fatal(err)
	}

	held := time.Now().UTC()
	time.Sleep(10 * time.Millisecond)
	if err := project.DeleteMemory("gone-key"); err != nil {
		t.Fatal(err)
	}

	out, err := tol.Execute(context.Background(), json.RawMessage(
		`{"scope":"project","key":"gone-key","as_of":"`+held.Format(time.RFC3339Nano)+`"}`))
	if err != nil || out.IsError {
		t.Fatalf("as_of read of deleted key failed: %v / %s", err, out.Content)
	}
	for _, want := range []string{"as_of", "v1 content that must survive deletion"} {
		if !strings.Contains(out.Content, want) {
			t.Fatalf("temporal output missing %q:\n%s", want, out.Content)
		}
	}

	out2, err2 := tol.Execute(context.Background(), json.RawMessage(`{"scope":"project","key":"gone-key"}`))
	if err2 != nil {
		t.Fatal(err2)
	}
	if !out2.IsError || !strings.Contains(out2.Content, "not found") {
		t.Fatalf("current view of a deleted key must stay a not-found error, got: %s", out2.Content)
	}

	never := time.Now().UTC().Add(-time.Hour)
	out3, err3 := tol.Execute(context.Background(), json.RawMessage(
		`{"scope":"project","key":"never-saved","as_of":"`+never.Format(time.RFC3339Nano)+`"}`))
	if err3 != nil {
		t.Fatal(err3)
	}
	if out3.IsError || !strings.Contains(out3.Content, "did not exist at") {
		t.Fatalf("never-held key must report did-not-exist-at, got: %s", out3.Content)
	}
}
