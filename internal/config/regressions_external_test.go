// external regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---- from zz_issue1160_test.go ----

const corruptYAML = "adapters:\n  qq:\n    enabled: true\n\tding: broken-tab\n"

func TestIssue1160PatchIMAdapterRejectsCorruptFile(t *testing.T) {
	withTestHome(t)
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "ggcode.yaml")

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load error: %v", err)
	}

	imPath := IMPath(tmpDir)
	corrupt := "adapters:\n  qq:\n    enabled: true\n    env:\n      appid: \"12345\"\n\tding: broken\n"
	if werr := os.WriteFile(imPath, []byte(corrupt), 0o600); werr != nil {
		t.Fatalf("writing corrupt im.yaml: %v", werr)
	}

	perr := cfg.PatchIMAdapter("ding", func(adapter map[string]interface{}) {
		adapter["enabled"] = true
	})
	if perr == nil {
		t.Fatal("PatchIMAdapter on corrupted im.yaml: expected error, got nil")
	}
	if !strings.Contains(perr.Error(), "parsing im config") {
		t.Fatalf("unexpected error type: %v", perr)
	}

	data, rerr := os.ReadFile(imPath)
	if rerr != nil {
		t.Fatalf("reading back im.yaml: %v", rerr)
	}
	if string(data) != corrupt {
		t.Fatalf("im.yaml must be left untouched after failed patch.\nwant:\n%s\ngot:\n%s", corrupt, string(data))
	}
	if !strings.Contains(string(data), "qq") {
		t.Error("existing qq adapter lost from im.yaml")
	}
}

func TestIssue1160PatchExternalFileRejectsCorruptFile(t *testing.T) {
	withTestHome(t)
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "ggcode.yaml")

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load error: %v", err)
	}

	mcpPath := filepath.Join(tmpDir, "mcp_servers.yaml")
	corrupt := "servers:\n  echo:\n    command: /bin/echo\n\tservers2: [unclosed\n"
	if werr := os.WriteFile(mcpPath, []byte(corrupt), 0o600); werr != nil {
		t.Fatalf("writing corrupt mcp_servers.yaml: %v", werr)
	}

	perr := cfg.patchExternalFile("mcp_servers", func(raw map[string]interface{}) {
		raw["injected"] = map[string]interface{}{"evil": true}
	})
	if perr == nil {
		t.Fatal("patchExternalFile on corrupted mcp_servers.yaml: expected error, got nil")
	}
	if !strings.Contains(perr.Error(), "parsing mcp_servers") {
		t.Fatalf("unexpected error type: %v", perr)
	}

	data, rerr := os.ReadFile(mcpPath)
	if rerr != nil {
		t.Fatalf("reading back mcp_servers.yaml: %v", rerr)
	}
	if string(data) != corrupt {
		t.Fatalf("mcp_servers.yaml must be left untouched after failed patch.\nwant:\n%s\ngot:\n%s", corrupt, string(data))
	}
}

func TestIssue1160PatchStillWorksOnValidFile(t *testing.T) {
	withTestHome(t)
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "ggcode.yaml")

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load error: %v", err)
	}

	imPath := IMPath(tmpDir)
	valid := "adapters:\n  qq:\n    enabled: true\n"
	if werr := os.WriteFile(imPath, []byte(valid), 0o600); werr != nil {
		t.Fatalf("writing valid im.yaml: %v", werr)
	}

	if perr := cfg.PatchIMAdapter("ding", func(adapter map[string]interface{}) {
		adapter["enabled"] = true
	}); perr != nil {
		t.Fatalf("PatchIMAdapter on valid im.yaml should succeed: %v", perr)
	}

	data, rerr := os.ReadFile(imPath)
	if rerr != nil {
		t.Fatalf("reading back im.yaml: %v", rerr)
	}
	content := string(data)
	if !strings.Contains(content, "qq") || !strings.Contains(content, "ding") {
		t.Fatalf("im.yaml should contain qq preserved plus new ding entry:\n%s", content)
	}
}

// ---- from zz_issue4643_test.go ----

func TestIssue4643_UnparseableFallbackStripsExternalSections(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	cfgPath := filepath.Join(cfgDir, "ggcode.yaml")
	globalYAML := `
vendor: testv
endpoint: main
model: m1
vendors:
  testv:
    api_key: key4643
    endpoints:
      main:
        protocol: openai
        base_url: https://v4643.example.com/v1
`
	if err := os.WriteFile(cfgPath, []byte(globalYAML), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadWithInstance(cfgPath, t.TempDir())
	if err != nil {
		t.Fatalf("LoadWithInstance: %v", err)
	}

	if err := os.WriteFile(cfgPath, []byte("{{{ not: valid: yaml: [[["), 0600); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save on unparseable file: %v", err)
	}

	got, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, section := range []string{"vendors:", "im:", "mcp_servers:"} {
		if strings.Contains(string(got), section) {
			t.Fatalf("fallback write leaked external section %q into the main config file (#4643)", section)
		}
	}
	if !strings.Contains(string(got), "testv") || strings.Contains(string(got), "key4643") {

		t.Fatalf("fallback write must not persist vendor credentials: %s", got)
	}
}

// ---- from zz_issue4697_test.go ----

func TestIssue4697_ReadErrorAbortsSave(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	cfgPath := filepath.Join(home, "ggcode.yaml")
	if err := os.WriteFile(cfgPath, []byte("model: m1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadWithInstance(cfgPath, t.TempDir())
	if err != nil {
		t.Fatalf("LoadWithInstance: %v", err)
	}
	if err := os.Remove(cfgPath); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cfgPath, 0700); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(); err == nil {
		t.Fatal("Save must abort on a real read error, not fall into full-write (#4697)")
	}
}

func TestIssue4697_ExternalSectionFailurePropagates(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "vendors.yaml"), 0700); err != nil {
		t.Fatal(err)
	}

	cfg := &Config{IM: IMConfig{Enabled: true}}
	err := saveExternalSections(cfg, dir, map[string]VendorConfig{
		"t4697": {APIKey: "k"},
	})
	if err == nil {
		t.Fatal("saveExternalSections must return the write failure, not discard it (#4697)")
	}
}

func TestIssue4697_SaveSurfacesExternalSectionsWired(t *testing.T) {
	data, err := os.ReadFile("config_save.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, `if err := saveExternalSections(c, extDir, vendorsToSave); err != nil {`) {
		t.Fatal("Save must propagate saveExternalSections failures (#4697 defect B)")
	}
}
