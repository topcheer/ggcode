package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An Authorization header added to an MCP server after the mcp_servers section
// moved into its own file must land in keys.env with a ${VAR} reference in
// mcp_servers.yaml - exactly what happened to the same value while it lived in
// the main yaml. SaveMCPServers used to persist it in plaintext forever.
func TestSaveMCPServers_MigratesPlaintextHeadersToKeysEnv(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	isolateEnvVar(t, "GGCODE_MCP_SVC_HEADER_AUTHORIZATION")
	isolateEnvVar(t, "GGCODE_MCP_SVC_API_TOKEN")
	dir := filepath.Join(home, ".ggcode")

	servers := []MCPServerConfig{{
		Name:    "svc",
		Type:    "http",
		URL:     "https://mcp.example.com",
		Headers: map[string]string{"Authorization": "Bearer plaintext-x"},
		Env:     map[string]string{"API_TOKEN": "plaintext-token"},
	}}
	if err := SaveMCPServers(dir, servers); err != nil {
		t.Fatalf("SaveMCPServers() error = %v", err)
	}

	mcpPath := MCPServersPath(dir)
	data, err := os.ReadFile(mcpPath)
	if err != nil {
		t.Fatal(err)
	}
	saved := string(data)
	if strings.Contains(saved, "plaintext-x") || strings.Contains(saved, "plaintext-token") {
		t.Errorf("plaintext secrets still in mcp_servers.yaml:\n%s", saved)
	}
	for _, ref := range []string{"${GGCODE_MCP_SVC_HEADER_AUTHORIZATION}", "${GGCODE_MCP_SVC_API_TOKEN}"} {
		if !strings.Contains(saved, ref) {
			t.Errorf("mcp_servers.yaml missing env reference %s:\n%s", ref, saved)
		}
	}

	keysData, err := os.ReadFile(KeysEnvPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"GGCODE_MCP_SVC_HEADER_AUTHORIZATION='Bearer plaintext-x'",
		"GGCODE_MCP_SVC_API_TOKEN='plaintext-token'",
	} {
		if !strings.Contains(string(keysData), want) {
			t.Errorf("keys.env missing %q:\n%s", want, keysData)
		}
	}

	// The saved definition still loads with its secrets expanded, and a
	// second save keeps the ${VAR} references instead of writing the
	// expanded values back out in plaintext.
	loaded := loadMCPServersFile(mcpPath)
	if len(loaded) != 1 {
		t.Fatalf("loadMCPServersFile() returned %d servers, want 1", len(loaded))
	}
	if got := loaded[0].Headers["Authorization"]; got != "Bearer plaintext-x" {
		t.Errorf("Authorization after reload = %q, want the migrated value", got)
	}
	if got := loaded[0].Env["API_TOKEN"]; got != "plaintext-token" {
		t.Errorf("API_TOKEN after reload = %q, want the migrated value", got)
	}
	if err := SaveMCPServers(dir, loaded); err != nil {
		t.Fatalf("second SaveMCPServers() error = %v", err)
	}
	again, _ := os.ReadFile(mcpPath)
	if strings.Contains(string(again), "plaintext-x") || strings.Contains(string(again), "plaintext-token") {
		t.Errorf("second save leaked expanded secrets into mcp_servers.yaml:\n%s", again)
	}
	if !strings.Contains(string(again), "${GGCODE_MCP_SVC_HEADER_AUTHORIZATION}") {
		t.Errorf("second save dropped the env reference:\n%s", again)
	}
}

// A user-authored embedded reference ("Bearer ${TOKEN}") is not a plaintext
// secret: migrating it would only move the unexpanded reference text into
// keys.env and break its expansion, so the file must stay exactly as written.
func TestMigrateMCPServersFile_LeavesEmbeddedEnvReferencesAlone(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := MCPServersPath(dir)
	yaml := "- name: github\n  headers:\n    Authorization: Bearer ${USER_AUTHORED_TOKEN}\n"
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}

	findings, err := MigrateMCPServersFilePlaintextAPIKeys(path, "")
	if err != nil {
		t.Fatalf("MigrateMCPServersFilePlaintextAPIKeys() error = %v", err)
	}
	if len(findings) != 0 {
		t.Errorf("embedded reference reported as plaintext: %+v", findings)
	}
	data, _ := os.ReadFile(path)
	if string(data) != yaml {
		t.Errorf("file with an embedded reference was rewritten:\n%s", data)
	}
	if _, err := os.Stat(KeysEnvPath()); !os.IsNotExist(err) {
		t.Errorf("keys.env was written for a reference-only value")
	}
}

// Same contract for im.yaml: an adapter secret added after the split (e.g.
// appsecret under extra) is migrated into keys.env on save.
func TestSaveIMConfig_MigratesPlaintextAdapterSecretsToKeysEnv(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	isolateEnvVar(t, "GGCODE_IM_QQ_BOT_APPSECRET")
	dir := filepath.Join(home, ".ggcode")

	im := &IMConfig{Adapters: map[string]IMAdapterConfig{
		"qq-bot": {Enabled: true, Platform: "qq", Extra: map[string]interface{}{
			"appid":     "123456",
			"appsecret": "plaintext-qq",
		}},
	}}
	if err := SaveIMConfig(dir, im); err != nil {
		t.Fatalf("SaveIMConfig() error = %v", err)
	}

	imPath := IMPath(dir)
	data, err := os.ReadFile(imPath)
	if err != nil {
		t.Fatal(err)
	}
	saved := string(data)
	if strings.Contains(saved, "plaintext-qq") {
		t.Errorf("plaintext secret still in im.yaml:\n%s", saved)
	}
	if !strings.Contains(saved, "${GGCODE_IM_QQ_BOT_APPSECRET}") {
		t.Errorf("im.yaml missing env reference:\n%s", saved)
	}
	if !strings.Contains(saved, "123456") {
		t.Errorf("non-secret extra field dropped from im.yaml:\n%s", saved)
	}

	keysData, err := os.ReadFile(KeysEnvPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(keysData), "GGCODE_IM_QQ_BOT_APPSECRET='plaintext-qq'") {
		t.Errorf("keys.env missing the adapter secret:\n%s", keysData)
	}

	loaded := loadIMFile(imPath)
	if loaded == nil {
		t.Fatal("loadIMFile() returned nil")
	}
	if got, _ := loaded.Adapters["qq-bot"].Extra["appsecret"].(string); got != "plaintext-qq" {
		t.Errorf("appsecret after reload = %q, want the migrated value", got)
	}
}
