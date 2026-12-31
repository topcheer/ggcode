// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---- from zz_issue3515_test.go ----

func TestIssue3515_ReplaceVarPreservesUTF8(t *testing.T) {
	in := "修复 $FILE 文件"
	want := "修复 x.go 文件"
	if got := replaceVar(in, "$FILE", "x.go"); got != want {
		t.Fatalf("replaceVar broke UTF-8: got %q want %q", got, want)
	}
	in2 := "先 $A 后 中 $A 尾"
	want2 := "先 1 后 中 1 尾"
	if got := replaceVar(in2, "$A", "1"); got != want2 {
		t.Fatalf("multi-substitution broke UTF-8: got %q want %q", got, want2)
	}
	if got := replaceVar("a $K b", "$K", "中文"); got != "a 中文 b" {
		t.Fatalf("multi-byte value corrupted: got %q", got)
	}
	if got := replaceVar("no vars here", "$X", "v"); got != "no vars here" {
		t.Fatalf("ascii passthrough changed: %q", got)
	}
	if got := replaceVar("$K tail", "$K", "v"); got != "v tail" {
		t.Fatalf("leading key changed: %q", got)
	}
	if got := replaceVar("head $K", "$K", "v"); got != "head v" {
		t.Fatalf("trailing key changed: %q", got)
	}
}

func TestIssue3515_ExpandChineseTemplate(t *testing.T) {
	c := &Command{
		Name:     "fix",
		Template: "修复 $ARG 问题文件",
	}
	got := c.Expand(map[string]string{"ARG": "main.go"})
	want := "修复 main.go 问题文件"
	if got != want {
		t.Fatalf("Expand broke Chinese template: got %q want %q", got, want)
	}
}

// ---- from zz_issue3517_test.go ----

func TestIssue3517_CorruptFileDoesNotEraseHistory(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	dir := filepath.Join(tmpDir, ".ggcode")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "skill_usage.json")
	if err := os.WriteFile(path, []byte(`{"deploy": {"usage_count": 42,`), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := RecordUsage("deploy-corrupt-3517"); err == nil {
		t.Fatal("RecordUsage must fail on a corrupt store, not silently rewrite it")
	}
	entries, _ := os.ReadDir(dir)
	quarantined := ""
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "skill_usage.json.corrupt-") {
			quarantined = filepath.Join(dir, e.Name())
		}
	}
	if quarantined == "" {
		t.Fatal("corrupt store must be quarantined as skill_usage.json.corrupt-*")
	}
	qdata, err := os.ReadFile(quarantined)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(qdata), "usage_count") {
		t.Fatalf("quarantined history must keep its bytes, got %q", string(qdata))
	}
}

func TestIssue3517_SaveIsAtomicNoTmpResidue(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("HOME", tmpDir)

	if err := RecordUsage("deploy"); err != nil {
		t.Fatalf("RecordUsage error = %v", err)
	}
	dir := filepath.Join(tmpDir, ".ggcode")
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("atomic save left tmp residue: %s", e.Name())
		}
	}
	if _, err := loadUsageLocked(); err != nil {
		t.Fatalf("reload after atomic save failed: %v", err)
	}
}
