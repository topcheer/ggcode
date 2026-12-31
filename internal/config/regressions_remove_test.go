// remove regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---- from zz_issue3533_test.go ----

const shiftYAML = "" +
	"- name: search\n" +
	"  env:\n" +
	"    K: v\n" +
	"- name: github\n" +
	"  headers:\n" +
	"    Authorization: Bearer ${TESTVAR_3533}\n"

func TestIssue3533_RemoveLeadingServerKeepsTrailingRef(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TESTVAR_3533", "shifted-secret")
	path := MCPServersPath(dir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(shiftYAML), 0600); err != nil {
		t.Fatal(err)
	}

	servers := []MCPServerConfig{{
		Name: "github",
		Headers: map[string]string{
			"Authorization": "Bearer shifted-secret",
		},
	}}
	if err := SaveMCPServers(dir, servers); err != nil {
		t.Fatalf("SaveMCPServers: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "${TESTVAR_3533}") {
		t.Fatalf("index shift destroyed env ref (plaintext persisted):\n%s", string(data))
	}
	if strings.Contains(string(data), "shifted-secret") {
		t.Fatalf("materialized secret written to disk:\n%s", string(data))
	}
}

func TestIssue3533_ReorderKeepsRefsOnOwnServers(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TESTVAR_3533", "reordered-secret")
	t.Setenv("TESTVAR_3533B", "other-secret")
	path := MCPServersPath(dir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	twoRefs := "" +
		"- name: first\n" +
		"  env:\n" +
		"    A: ${TESTVAR_3533}\n" +
		"- name: second\n" +
		"  env:\n" +
		"    B: ${TESTVAR_3533B}\n"
	if err := os.WriteFile(path, []byte(twoRefs), 0600); err != nil {
		t.Fatal(err)
	}

	servers := []MCPServerConfig{
		{Name: "second", Env: map[string]string{"B": "other-secret"}},
		{Name: "first", Env: map[string]string{"A": "reordered-secret"}},
	}
	if err := SaveMCPServers(dir, servers); err != nil {
		t.Fatalf("SaveMCPServers: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "${TESTVAR_3533}") || !strings.Contains(string(data), "${TESTVAR_3533B}") {
		t.Fatalf("reorder destroyed env refs (plaintext persisted):\n%s", string(data))
	}
	if strings.Contains(string(data), "reordered-secret") || strings.Contains(string(data), "other-secret") {
		t.Fatalf("materialized secrets written to disk:\n%s", string(data))
	}
}

func TestIssue3533_AlignByName(t *testing.T) {
	existing := []interface{}{
		map[string]interface{}{"name": "a", "v": "1"},
		map[string]interface{}{"v": "anon"},
		map[string]interface{}{"name": "b", "v": "2"},
	}
	out := []interface{}{
		map[string]interface{}{"name": "b", "v": "2"},
		map[string]interface{}{"name": "a", "v": "1"},
	}
	aligned := alignByName(existing, out)
	if len(aligned) != 2 {
		t.Fatalf("aligned length: %d", len(aligned))
	}
	first, ok0 := aligned[0].(map[string]interface{})
	if !ok0 || first["name"] != "b" {
		t.Fatalf("first aligned element must be named b, got %v", aligned[0])
	}
	second, ok1 := aligned[1].(map[string]interface{})
	if !ok1 || second["name"] != "a" {
		t.Fatalf("second aligned element must be named a, got %v", aligned[1])
	}
}

// ---- from zz_issue4913_test.go ----

func TestIssue4913_AddIMAdapterPersistsGlobalEnable(t *testing.T) {
	withTestHome(t)
	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	cfg := DefaultConfig()
	cfg.FilePath = path
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save returned error: %v", err)
	}
	if cfg.IM.Enabled {
		t.Fatal("precondition: fresh config must have IM disabled")
	}
	if err := cfg.AddIMAdapter("qq-main", IMAdapterConfig{
		Enabled:  true,
		Platform: "qq",
	}); err != nil {
		t.Fatalf("AddIMAdapter returned error: %v", err)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if !reloaded.IM.Enabled {
		t.Fatal("#4913: after bot creation, reloaded config must have im.enabled=true - the restart gate reads the disk")
	}
	if _, ok := reloaded.IM.Adapters["qq-main"]; !ok {
		t.Fatalf("adapter must also persist, got %#v", reloaded.IM.Adapters)
	}
}

func TestIssue4913_RemoveIMAdapterKeepsGlobalEnable(t *testing.T) {
	withTestHome(t)
	path := filepath.Join(t.TempDir(), "ggcode.yaml")
	cfg := DefaultConfig()
	cfg.FilePath = path
	if err := cfg.Save(); err != nil {
		t.Fatalf("Save returned error: %v", err)
	}
	if err := cfg.AddIMAdapter("qq-main", IMAdapterConfig{Enabled: true, Platform: "qq"}); err != nil {
		t.Fatalf("AddIMAdapter returned error: %v", err)
	}
	if err := cfg.RemoveIMAdapter("qq-main"); err != nil {
		t.Fatalf("RemoveIMAdapter returned error: %v", err)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if !reloaded.IM.Enabled {
		t.Fatal("removing one adapter must keep the global switch on (other adapters may be live)")
	}
}
