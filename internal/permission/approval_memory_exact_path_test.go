package permission

import (
	"os"
	"path/filepath"
	"testing"
)

// Approving ~/.ssh/config three times used to key on "~/.ssh" (directory of
// an extensionless path), which silently auto-approved every other
// extensionless file in ~/.ssh - authorized_keys included. Memory must stick
// to the exact normalized path that was approved.
func TestApprovalMemory_ExactPathNoDirectoryGeneralization(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"config", "authorized_keys", "known_hosts"} {
		if err := os.WriteFile(filepath.Join(sshDir, name), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	am := NewApprovalMemory()
	approved := mustJSON(t, map[string]interface{}{"file_path": "~/.ssh/config"})
	for i := 0; i < autoApproveThreshold; i++ {
		am.RecordApproval("edit_file", approved)
	}
	if !am.ShouldAutoApprove("edit_file", approved) {
		t.Fatal("the approved path itself should be auto-approved")
	}
	for _, other := range []string{"~/.ssh/authorized_keys", "~/.ssh/known_hosts", filepath.Join(sshDir, "authorized_keys")} {
		in := mustJSON(t, map[string]interface{}{"file_path": other})
		if am.ShouldAutoApprove("edit_file", in) {
			t.Errorf("%s must not be auto-approved by approving ~/.ssh/config", other)
		}
	}
	if am.ShouldAutoApprove("write_file", approved) {
		t.Error("a different tool on the same path must not be auto-approved")
	}
}

// Approving a file through a symlink spelling remembers the real target (so
// the other spelling of the same file is recognized) and nothing else in the
// directory.
func TestApprovalMemory_SymlinkSpellingResolvesToSamePath(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.go")
	if err := os.WriteFile(real, []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.go")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	other := filepath.Join(dir, "other.go")
	if err := os.WriteFile(other, []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	am := NewApprovalMemory()
	viaLink := mustJSON(t, map[string]interface{}{"file_path": link})
	for i := 0; i < autoApproveThreshold; i++ {
		am.RecordApproval("edit_file", viaLink)
	}
	viaReal := mustJSON(t, map[string]interface{}{"file_path": real})
	if !am.ShouldAutoApprove("edit_file", viaReal) {
		t.Fatal("the real path behind the approved symlink is the same file and should be auto-approved")
	}
	viaOther := mustJSON(t, map[string]interface{}{"file_path": other})
	if am.ShouldAutoApprove("edit_file", viaOther) {
		t.Fatal("a different file in the same directory must not be auto-approved")
	}
}

// A file that does not exist yet is keyed through its nearest existing parent,
// so approving write_file to a new path frees exactly that path.
func TestApprovalMemory_NewFileKeyedOnExactTargetPath(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "new.go")
	am := NewApprovalMemory()
	input := mustJSON(t, map[string]interface{}{"file_path": target})
	for i := 0; i < autoApproveThreshold; i++ {
		am.RecordApproval("write_file", input)
	}
	if !am.ShouldAutoApprove("write_file", input) {
		t.Fatal("the exact new path should be auto-approved")
	}
	sibling := mustJSON(t, map[string]interface{}{"file_path": filepath.Join(dir, "other.go")})
	if am.ShouldAutoApprove("write_file", sibling) {
		t.Fatal("a sibling new file must not be auto-approved")
	}
}
