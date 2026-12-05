package tool

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestImportSkill_PathTraversalBlocked(t *testing.T) {
	tmp := t.TempDir()

	outPath := filepath.Join(tmp, "malicious.ggskill")
	f, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)

	manifestJSON := []byte(`{"name":"evil","files":["../../etc/passwd"]}`)
	writeTarEntry(tw, "manifest.json", manifestJSON)

	writeTarEntry(tw, "../../etc/passwd", []byte("hacked"))

	tw.Close()
	gw.Close()
	f.Close()

	destDir := filepath.Join(tmp, "dest")
	_, _, err = importSkill(outPath, destDir)
	if err == nil {
		t.Error("expected error for path traversal, got nil")
	}
}

func TestImportSkill_InvalidBundle(t *testing.T) {
	tmp := t.TempDir()

	badPath := filepath.Join(tmp, "bad.ggskill")
	if err := os.WriteFile(badPath, []byte("not a gzip file"), 0644); err != nil {
		t.Fatal(err)
	}
	_, _, err := importSkill(badPath, tmp)
	if err == nil {
		t.Error("expected error for invalid bundle, got nil")
	}
}

func TestImportSkill_MissingManifest(t *testing.T) {
	tmp := t.TempDir()
	outPath := filepath.Join(tmp, "nomanifest.ggskill")
	f, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	writeTarEntry(tw, "SKILL.md", []byte("# some skill"))
	tw.Close()
	gw.Close()
	f.Close()

	_, _, err = importSkill(outPath, tmp)
	if err == nil {
		t.Error("expected error for missing manifest, got nil")
	}
}

func TestSanitizeSkillName(t *testing.T) {
	tests := []struct {
		input, expected string
	}{
		{"My Skill Name", "my-skill-name"},
		{"already-ok", "already-ok"},
		{"UPPER", "upper"},
		{"café résumé", "caf-rsum"},
		{"  spaces  ", "spaces"},
		{"name@v1.0!", "namev10"},
		{"", ""},
	}
	for _, tt := range tests {
		got := sanitizeSkillName(tt.input)
		if got != tt.expected {
			t.Errorf("sanitizeSkillName(%q) = %q, want %q", tt.input, got, tt.expected)
		}
	}
}

func TestSkillDirFromPath(t *testing.T) {

	got := skillDirFromPath("/home/user/.ggcode/skills/my-skill/SKILL.md")
	if got != "/home/user/.ggcode/skills/my-skill" {
		t.Errorf("expected skill dir, got %q", got)
	}

	got = skillDirFromPath("/home/user/.ggcode/commands/standalone.md")
	if got != "" {
		t.Errorf("expected empty for standalone file, got %q", got)
	}

	got = skillDirFromPath("")
	if got != "" {
		t.Errorf("expected empty for empty input, got %q", got)
	}
}
