package agentruntime

import (
	"path/filepath"
	"testing"
)

func TestDetectToolchain_NoMarkers(t *testing.T) {
	root := t.TempDir()

	versions := detectToolchain(root)
	if len(versions) != 0 {
		t.Errorf("expected no toolchain detection for empty dir, got %v", versions)
	}
}

func TestDetectToolchain_NonExistentDir(t *testing.T) {
	versions := detectToolchain("/nonexistent/path/that/does/not/exist")
	if len(versions) != 0 {
		t.Errorf("expected no results for non-existent dir, got %v", versions)
	}
}

func TestDetectToolchain_EmptyDir(t *testing.T) {
	versions := detectToolchain("")
	if len(versions) != 0 {
		t.Errorf("expected no results for empty workingDir, got %v", versions)
	}
}

func TestToolchainSection_Empty(t *testing.T) {
	root := t.TempDir()
	section := toolchainSection(root)
	if section != "" {
		t.Errorf("expected empty section for project with no markers, got %q", section)
	}
}

func TestToolchainHasMarker(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "go.mod"), "module x\n")

	if !toolchainHasMarker(root, []string{"go.mod", "Cargo.toml"}) {
		t.Error("expected go.mod marker to be found")
	}
	if toolchainHasMarker(root, []string{"Cargo.toml", "package.json"}) {
		t.Error("expected no match for absent markers")
	}
}
