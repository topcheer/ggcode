package config

import (
	"os"
	"strings"
	"testing"
)

const refYAML = "- name: srv\n  env:\n    TOKEN: ${TESTVAR_3528}\n"

func TestIssue3528_MCPSavePreservesEnvRef(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // keys.env migration below must not leak into the shared test HOME
	isolateEnvVar(t, "GGCODE_MCP_SRV_TOKEN")
	dir := t.TempDir()
	t.Setenv("TESTVAR_3528", "expanded-secret")
	path := MCPServersPath(dir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(refYAML), 0600); err != nil {
		t.Fatal(err)
	}

	servers := []MCPServerConfig{{
		Name: "srv",
		Env:  map[string]string{"TOKEN": "expanded-secret"},
	}}
	if err := SaveMCPServers(dir, servers); err != nil {
		t.Fatalf("SaveMCPServers: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "${TESTVAR_3528}") {
		t.Fatalf("env ref destroyed by save (plaintext persisted):\n%s", string(data))
	}
	if strings.Contains(string(data), "expanded-secret") {
		t.Fatalf("materialized secret written to disk:\n%s", string(data))
	}

	changed := []MCPServerConfig{{
		Name: "srv",
		Env:  map[string]string{"TOKEN": "user-typed-new"},
	}}
	if err := SaveMCPServers(dir, changed); err != nil {
		t.Fatalf("SaveMCPServers(changed): %v", err)
	}
	data2, _ := os.ReadFile(path)
	// The user's change wins over the old reference. Being a plaintext secret it
	// is no longer written to the file verbatim: it is migrated into keys.env and
	// referenced from there, and must still reload as exactly what was typed.
	if strings.Contains(string(data2), "${TESTVAR_3528}") {
		t.Fatalf("user-changed value was reverted to the stale env ref:\n%s", string(data2))
	}
	if strings.Contains(string(data2), "user-typed-new") {
		t.Fatalf("plaintext user-changed secret persisted in mcp_servers.yaml:\n%s", string(data2))
	}
	if !strings.Contains(string(data2), "${GGCODE_MCP_SRV_TOKEN}") {
		t.Fatalf("user-changed value must be kept as a managed env ref:\n%s", string(data2))
	}
	keys, err := os.ReadFile(KeysEnvPath())
	if err != nil || !strings.Contains(string(keys), "GGCODE_MCP_SRV_TOKEN='user-typed-new'") {
		t.Fatalf("user-changed value not migrated into keys.env: %v\n%s", err, keys)
	}
	reloaded := loadMCPServersFile(path)
	if len(reloaded) != 1 || reloaded[0].Env["TOKEN"] != "user-typed-new" {
		t.Fatalf("reloaded value = %+v, want the user's change", reloaded)
	}
}

func TestIssue3528_IMSavePreservesEnvRef(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TESTVAR_3528B", "im-secret")
	path := IMPath(dir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	seed := "adapters:\n  qq:\n    env:\n      TOKEN: ${TESTVAR_3528B}\n"
	if err := os.WriteFile(path, []byte(seed), 0600); err != nil {
		t.Fatal(err)
	}

	im := &IMConfig{
		Adapters: map[string]IMAdapterConfig{
			"qq": {Env: map[string]string{"TOKEN": "im-secret"}},
		},
	}
	if err := SaveIMConfig(dir, im); err != nil {
		t.Fatalf("SaveIMConfig: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "${TESTVAR_3528B}") {
		t.Fatalf("im env ref destroyed by save:\n%s", string(data))
	}
	if strings.Contains(string(data), "im-secret") {
		t.Fatalf("materialized im secret written to disk:\n%s", string(data))
	}
}
