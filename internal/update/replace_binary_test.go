package update

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The in-process /update runs on Windows with the live .exe mapped, which
// os.Rename cannot overwrite. The replacement moves the old image to .old and
// renames the staged one into the vacated path instead.
func TestReplaceBinaryWindowsMovesOldImageAside(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "ggcode.exe")
	writeFile(t, target, "OLD-IMAGE")

	if err := replaceBinaryFor("windows", target, []byte("NEW-IMAGE")); err != nil {
		t.Fatalf("replaceBinaryFor: %v", err)
	}
	if got := readFile(t, target); got != "NEW-IMAGE" {
		t.Fatalf("target = %q, want the new image", got)
	}
	if _, err := os.Stat(target + ".old"); !os.IsNotExist(err) {
		t.Fatalf("the .old copy must be removed once it is no longer mapped (stat err=%v)", err)
	}
}

// A stale .old from an earlier update must not block the next one.
func TestReplaceBinaryWindowsClearsStaleOldCopy(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "ggcode.exe")
	writeFile(t, target, "OLD-IMAGE")
	writeFile(t, target+".old", "OLDER-IMAGE")

	if err := replaceBinaryFor("windows", target, []byte("NEW-IMAGE")); err != nil {
		t.Fatalf("replaceBinaryFor: %v", err)
	}
	if got := readFile(t, target); got != "NEW-IMAGE" {
		t.Fatalf("target = %q, want the new image", got)
	}
}

// When staging the new image fails after the old one was moved aside, the old
// image goes back and the error is reported.
func TestReplaceBinaryWindowsRestoresOldImageWhenStagingFails(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "ggcode.exe")
	writeFile(t, target, "OLD-IMAGE")
	// A directory at the staging path makes install.WriteExecutable fail.
	if err := os.MkdirAll(target+".tmp", 0o755); err != nil {
		t.Fatal(err)
	}

	err := replaceBinaryFor("windows", target, []byte("NEW-IMAGE"))
	if err == nil {
		t.Fatal("expected the staging failure to be reported")
	}
	if got := readFile(t, target); got != "OLD-IMAGE" {
		t.Fatalf("the old image was not restored: %q", got)
	}
	if _, statErr := os.Stat(target + ".old"); !os.IsNotExist(statErr) {
		t.Fatalf("the restored image must be back at target, not left as .old (stat err=%v)", statErr)
	}
}

func TestReplaceBinaryWindowsFreshTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "ggcode.exe")

	if err := replaceBinaryFor("windows", target, []byte("NEW-IMAGE")); err != nil {
		t.Fatalf("replaceBinaryFor: %v", err)
	}
	if got := readFile(t, target); got != "NEW-IMAGE" {
		t.Fatalf("target = %q, want the new image", got)
	}
}

// Everywhere else the replacement stays a plain atomic replace.
func TestReplaceBinaryOtherPlatformsIsPlainReplace(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "ggcode")
	writeFile(t, target, "OLD-IMAGE")

	if err := replaceBinaryFor("linux", target, []byte("NEW-IMAGE")); err != nil {
		t.Fatalf("replaceBinaryFor: %v", err)
	}
	if got := readFile(t, target); got != "NEW-IMAGE" {
		t.Fatalf("target = %q, want the new image", got)
	}
	if _, err := os.Stat(target + ".old"); !os.IsNotExist(err) {
		t.Fatalf("no .old copy outside Windows (stat err=%v)", err)
	}
}

func writeApplyManifest(t *testing.T, dir, source string, targets ...string) PreparedUpdate {
	t.Helper()
	manifest := filepath.Join(dir, "manifest.json")
	payload, err := json.Marshal(HelperManifest{SourceBinary: source, TargetPaths: targets})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	return PreparedUpdate{Version: "v1.1.0", ManifestPath: manifest}
}

// ApplyBinary is what /update runs in-process; it must swap every target and
// clean up the staged files.
func TestApplyBinaryReplacesTargets(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "staged.download")
	writeFile(t, source, "NEW-IMAGE")
	t1 := filepath.Join(dir, "t1")
	writeFile(t, t1, "OLD-IMAGE")
	t2 := filepath.Join(dir, "t2")
	writeFile(t, t2, "OLD-IMAGE")

	prepared := writeApplyManifest(t, dir, source, t1, t2)
	if err := (&Service{}).ApplyBinary(prepared); err != nil {
		t.Fatalf("ApplyBinary: %v", err)
	}
	for _, target := range []string{t1, t2} {
		if got := readFile(t, target); got != "NEW-IMAGE" {
			t.Fatalf("%s = %q, want the new image", target, got)
		}
	}
	for _, gone := range []string{source, prepared.ManifestPath} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("%s must be removed after a successful apply (stat err=%v)", gone, err)
		}
	}
}

// A target that cannot be replaced rolls back the ones written before it.
func TestApplyBinaryRollsBackEarlierTargets(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "staged.download")
	writeFile(t, source, "NEW-IMAGE")
	t1 := filepath.Join(dir, "t1")
	writeFile(t, t1, "OLD-IMAGE")
	t2 := filepath.Join(dir, "t2")
	writeFile(t, t2, "OLD-IMAGE")
	// Block t2's staging path with a directory.
	if err := os.MkdirAll(t2+".tmp", 0o755); err != nil {
		t.Fatal(err)
	}

	prepared := writeApplyManifest(t, dir, source, t1, t2)
	err := (&Service{}).ApplyBinary(prepared)
	if err == nil || !strings.Contains(err.Error(), "rolled back") {
		t.Fatalf("expected a rolled-back failure, got %v", err)
	}
	if got := readFile(t, t1); got != "OLD-IMAGE" {
		t.Fatalf("t1 not rolled back: %q", got)
	}
}
