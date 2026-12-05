package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDetectGoBuildTags(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "Makefile"), []byte("build:\n\tgo build -tags goolm ./...\n"), 0644)

	tags := detectGoBuildTags(dir)
	if len(tags) != 1 || tags[0] != "goolm" {
		t.Errorf("expected [goolm], got %v", tags)
	}
}

func TestDetectGoBuildTags_None(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "Makefile"), []byte("build:\n\tgo build ./...\n"), 0644)

	tags := detectGoBuildTags(dir)
	if tags != nil {
		t.Errorf("expected nil, got %v", tags)
	}
}

func TestDetectGoBuildTags_EqualsForm(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "Makefile"), []byte("build:\n\tgo build -tags=goolm ./...\n"), 0644)

	tags := detectGoBuildTags(dir)
	if len(tags) != 1 || tags[0] != "goolm" {
		t.Errorf("expected [goolm], got %v", tags)
	}
}
