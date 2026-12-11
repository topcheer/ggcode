package config

import (
	"os"
	"path/filepath"
	"testing"
)

// a2a.introspect_same_workspace_only is opt-in: the zero config leaves
// cross-workspace peer introspection open (the default reach).
func TestLoad_A2AIntrospectSameWorkspaceOnlyDefaultOpen(t *testing.T) {
	withTestHome(t)
	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	if err := os.WriteFile(path, []byte("a2a: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.A2A.IntrospectSameWorkspaceOnly {
		t.Error("zero config must leave cross-workspace introspection open")
	}
}

func TestLoad_A2AIntrospectSameWorkspaceOnlyOptIn(t *testing.T) {
	withTestHome(t)
	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	yaml := `a2a:
  introspect_same_workspace_only: true
`
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.A2A.IntrospectSameWorkspaceOnly {
		t.Error("introspect_same_workspace_only: true not parsed")
	}
}
