package tool

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/commands"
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

// readSkillBundle returns the manifest and file contents of a .ggskill bundle.
func readSkillBundle(t *testing.T, path string) (*SkillManifest, map[string]string) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open bundle: %v", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip: %v", err)
	}
	tr := tar.NewReader(gz)
	files := map[string]string{}
	var manifest *SkillManifest
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar: %v", err)
		}
		buf, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("read %s: %v", h.Name, err)
		}
		if h.Name == manifestFileName {
			if err := json.Unmarshal(buf, &manifest); err != nil {
				t.Fatalf("manifest: %v", err)
			}
			continue
		}
		files[h.Name] = string(buf)
	}
	return manifest, files
}

// Regression: #export followed symlinks while packing, so a skill directory
// containing a link to a file outside of it shipped that file's content in
// the .ggskill bundle. Only in-tree link targets are packed now; outside,
// broken and non-regular targets are skipped and reported in the manifest.
func TestExportSkillDoesNotFollowSymlinksOutsideSkillDir(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside.txt")
	if err := os.WriteFile(outside, []byte("TOPSECRET-CREDENTIAL"), 0o644); err != nil {
		t.Fatal(err)
	}
	skillDir := filepath.Join(base, "skill")
	if err := os.MkdirAll(filepath.Join(skillDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: s\n---\nbody"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "sub", "real.txt"), []byte("in-tree target"), 0o644); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{
		"leak.txt":         outside,                                    // outside the skill dir: must be skipped
		"in-tree.txt":      filepath.Join(skillDir, "sub", "real.txt"), // inside: packed via the link
		"broken.txt":       filepath.Join(base, "missing", "x.txt"),    // broken: skipped
		"sub/dir-link.txt": skillDir,                                   // resolves to a directory: skipped
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(skillDir, name)); err != nil {
			t.Skipf("symlink: %v", err)
		}
	}

	out := filepath.Join(base, "s.ggskill")
	manifest, _, err := exportSkill(&commands.Command{Name: "s", Path: filepath.Join(skillDir, "SKILL.md")}, out)
	if err != nil {
		t.Fatalf("exportSkill: %v", err)
	}
	_, files := readSkillBundle(t, out)

	if files["SKILL.md"] == "" || files["sub/real.txt"] != "in-tree target" {
		t.Errorf("regular files missing from bundle: %v", files)
	}
	if c, ok := files["in-tree.txt"]; !ok || c != "in-tree target" {
		t.Errorf("in-tree symlink should be packed with its target content, got %q (present=%v)", c, ok)
	}
	for _, leaked := range []string{"TOPSECRET", "outside.txt"} {
		for name, content := range files {
			if strings.Contains(content, leaked) {
				t.Errorf("entry %s leaked symlink target content %q", name, leaked)
			}
		}
	}
	for _, name := range []string{"leak.txt", "broken.txt", "sub/dir-link.txt"} {
		if _, ok := files[name]; ok {
			t.Errorf("skipped entry %s was packed", name)
		}
	}
	if manifest == nil || len(manifest.Skipped) != 3 {
		t.Fatalf("manifest.Skipped = %v, want 3 entries", manifest)
	}
	if s := strings.Join(manifest.Skipped, "\n"); !strings.Contains(s, "leak.txt") || !strings.Contains(s, "outside the skill directory") {
		t.Errorf("skipped list should name the link and the reason: %q", s)
	}
}
