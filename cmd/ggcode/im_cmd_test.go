package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
)

func TestIMConfigAdd(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")

	writeTestConfig(t, cfgPath, nil)

	buf := &bytes.Buffer{}
	cmd := newIMConfigCmd(ptr(cfgPath))
	cmd.SetOut(buf)
	cmd.SetArgs([]string{"add", "my-qq", "--platform", "qq", "--extra", "app_id=cli_123", "--extra", "app_secret=sss"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("add: %v", err)
	}
	if !strings.Contains(buf.String(), "Added IM adapter") {
		t.Errorf("unexpected output: %s", buf.String())
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if cfg.IM.Adapters == nil {
		t.Fatal("adapters is nil")
	}
	a, ok := cfg.IM.Adapters["my-qq"]
	if !ok {
		t.Fatal("my-qq not found")
	}
	if a.Platform != "qq" {
		t.Errorf("platform = %q", a.Platform)
	}
	if !a.Enabled {
		t.Error("should be enabled by default")
	}
	if v, _ := a.Extra["app_id"].(string); v != "cli_123" {
		t.Errorf("extra.app_id = %q", v)
	}
}

func TestIMConfigAddDuplicateFails(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeTestConfig(t, cfgPath, map[string]config.IMAdapterConfig{
		"my-qq": {Enabled: true, Platform: "qq"},
	})

	cmd := newIMConfigCmd(ptr(cfgPath))
	cmd.SetArgs([]string{"add", "my-qq", "--platform", "qq"})
	if err := cmd.Execute(); err == nil {
		t.Error("expected error for duplicate adapter")
	}
}

func TestIMConfigAddMissingPlatformFails(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeTestConfig(t, cfgPath, nil)

	cmd := newIMConfigCmd(ptr(cfgPath))
	cmd.SetArgs([]string{"add", "my-tg"})
	if err := cmd.Execute(); err == nil {
		t.Error("expected error for missing platform")
	}
}

func TestIMConfigRemove(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeTestConfig(t, cfgPath, map[string]config.IMAdapterConfig{
		"my-qq": {Enabled: true, Platform: "qq"},
		"my-tg": {Enabled: true, Platform: "telegram"},
	})

	buf := &bytes.Buffer{}
	cmd := newIMConfigCmd(ptr(cfgPath))
	cmd.SetOut(buf)
	cmd.SetArgs([]string{"remove", "my-qq"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if !strings.Contains(buf.String(), "Removed") {
		t.Errorf("unexpected output: %s", buf.String())
	}

	cfg, _ := config.Load(cfgPath)
	if _, ok := cfg.IM.Adapters["my-qq"]; ok {
		t.Error("my-qq should be removed")
	}
	if _, ok := cfg.IM.Adapters["my-tg"]; !ok {
		t.Error("my-tg should still exist")
	}
}

func TestIMConfigRemoveNotFound(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeTestConfig(t, cfgPath, nil)

	cmd := newIMConfigCmd(ptr(cfgPath))
	cmd.SetArgs([]string{"remove", "nonexistent"})
	if err := cmd.Execute(); err == nil {
		t.Error("expected error for nonexistent adapter")
	}
}

func TestIMConfigShow(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeTestConfig(t, cfgPath, map[string]config.IMAdapterConfig{
		"my-feishu": {
			Enabled:  true,
			Platform: "feishu",
			Extra: map[string]interface{}{
				"app_id":     "cli_abc",
				"app_secret": "secret123",
			},
		},
	})

	buf := &bytes.Buffer{}
	cmd := newIMConfigCmd(ptr(cfgPath))
	cmd.SetOut(buf)
	cmd.SetArgs([]string{"show", "my-feishu"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("show: %v", err)
	}
	output := buf.String()
	if !strings.Contains(output, "feishu") {
		t.Errorf("missing platform in output: %s", output)
	}
	if !strings.Contains(output, "cli_abc") {
		t.Errorf("missing app_id in output: %s", output)
	}

	if strings.Contains(output, "secret123") {
		t.Errorf("secret should be masked in output: %s", output)
	}
}

func TestIMConfigShowJSON(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeTestConfig(t, cfgPath, map[string]config.IMAdapterConfig{
		"my-qq": {Enabled: true, Platform: "qq"},
	})

	buf := &bytes.Buffer{}
	cmd := newIMConfigCmd(ptr(cfgPath))
	cmd.SetOut(buf)
	cmd.SetArgs([]string{"show", "my-qq", "--json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("show --json: %v", err)
	}

	var result map[string]interface{}
	if err := json.Unmarshal(buf.Bytes(), &result); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}

	if fmt.Sprintf("%v", result["platform"]) != "qq" {
		t.Errorf("platform = %v, want qq (full result: %v)", result["platform"], result)
	}
}

func TestIMConfigSetEnabled(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeTestConfig(t, cfgPath, map[string]config.IMAdapterConfig{
		"my-qq": {Enabled: true, Platform: "qq"},
	})

	buf := &bytes.Buffer{}
	cmd := newIMConfigCmd(ptr(cfgPath))
	cmd.SetOut(buf)
	cmd.SetArgs([]string{"set", "my-qq", "enabled", "false"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("set: %v", err)
	}

	cfg, _ := config.Load(cfgPath)
	if cfg.IM.Adapters["my-qq"].Enabled {
		t.Error("expected enabled=false")
	}
}

func TestIMConfigSetExtra(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeTestConfig(t, cfgPath, map[string]config.IMAdapterConfig{
		"my-qq": {
			Enabled:  true,
			Platform: "qq",
			Extra:    map[string]interface{}{"token": "old_token"},
		},
	})

	buf := &bytes.Buffer{}
	cmd := newIMConfigCmd(ptr(cfgPath))
	cmd.SetOut(buf)
	cmd.SetArgs([]string{"set", "my-qq", "extra.token", "new_token"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("set extra: %v", err)
	}

	cfg, _ := config.Load(cfgPath)
	v, _ := cfg.IM.Adapters["my-qq"].Extra["token"].(string)
	if v != "new_token" {
		t.Errorf("token = %q, want new_token", v)
	}
}

func TestIMConfigAddAutoUsesInstanceScope(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeTestConfig(t, cfgPath, nil)

	workspace := filepath.Join(dir, "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	writeInstanceConfig(t, workspace, "im:\n  adapters: {}\n")

	wd, _ := os.Getwd()
	if err := os.Chdir(workspace); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(wd) }()

	buf := &bytes.Buffer{}
	cmd := newIMConfigCmd(ptr(cfgPath))
	cmd.SetOut(buf)
	cmd.SetArgs([]string{"add", "my-qq", "--platform", "qq"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("add: %v", err)
	}

	globalCfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload global: %v", err)
	}
	if _, ok := globalCfg.IM.Adapters["my-qq"]; ok {
		t.Fatal("global config should not contain instance-scoped adapter")
	}

	instanceCfg := config.LoadInstanceConfig(workspace)
	if instanceCfg == nil {
		t.Fatal("instance config should exist")
	}
	if _, ok := instanceCfg.IM.Adapters["my-qq"]; !ok {
		t.Fatal("instance config should contain my-qq")
	}
}

func TestIMConfigSetAutoUsesInstanceScope(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeTestConfig(t, cfgPath, nil)

	workspace := filepath.Join(dir, "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	writeInstanceConfig(t, workspace, "im:\n  adapters:\n    my-tg:\n      platform: telegram\n      enabled: true\n")

	wd, _ := os.Getwd()
	if err := os.Chdir(workspace); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(wd) }()

	cmd := newIMConfigCmd(ptr(cfgPath))
	cmd.SetArgs([]string{"set", "my-tg", "enabled", "false"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("set: %v", err)
	}

	globalCfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload global: %v", err)
	}
	if _, ok := globalCfg.IM.Adapters["my-tg"]; ok {
		t.Fatal("global config should not gain instance adapter")
	}

	instanceCfg := config.LoadInstanceConfig(workspace)
	if instanceCfg == nil {
		t.Fatal("instance config should exist")
	}
	if instanceCfg.IM.Adapters["my-tg"].Enabled {
		t.Fatal("instance adapter should be disabled")
	}
}

func TestIMListEmpty(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeTestConfig(t, cfgPath, nil)

	buf := &bytes.Buffer{}
	cmd := newIMListCmd(ptr(cfgPath))
	cmd.SetOut(buf)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("list: %v", err)
	}
	if !strings.Contains(buf.String(), "No IM adapters") {
		t.Errorf("unexpected output: %s", buf.String())
	}
}

func TestIMListWithAdapters(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeTestConfig(t, cfgPath, map[string]config.IMAdapterConfig{
		"my-qq":     {Enabled: true, Platform: "qq"},
		"my-feishu": {Enabled: false, Platform: "feishu"},
	})

	buf := &bytes.Buffer{}
	cmd := newIMListCmd(ptr(cfgPath))
	cmd.SetOut(buf)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("list: %v", err)
	}
	output := buf.String()
	if !strings.Contains(output, "my-qq") || !strings.Contains(output, "my-feishu") {
		t.Errorf("missing adapters in output: %s", output)
	}
}

func TestIMListJSON(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeTestConfig(t, cfgPath, map[string]config.IMAdapterConfig{
		"my-qq": {Enabled: true, Platform: "qq"},
	})

	buf := &bytes.Buffer{}
	cmd := newIMListCmd(ptr(cfgPath))
	cmd.SetOut(buf)
	cmd.SetArgs([]string{"--json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("list --json: %v", err)
	}

	var result []map[string]interface{}
	if err := json.Unmarshal(buf.Bytes(), &result); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if len(result) != 1 || result[0]["name"] != "my-qq" {
		t.Errorf("unexpected result: %v", result)
	}
}

func TestIMBindAndUnbind(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeTestConfig(t, cfgPath, map[string]config.IMAdapterConfig{
		"my-qq": {Enabled: true, Platform: "qq"},
	})

	bindingsDir := t.TempDir()
	origPath := resolveBindingsPath
	t.Cleanup(func() { resolveBindingsPath = origPath })
	resolveBindingsPath = func() (string, error) { return filepath.Join(bindingsDir, "bindings.json"), nil }

	workspace := t.TempDir()

	buf := &bytes.Buffer{}
	cmd := newIMBindCmd(ptr(cfgPath))
	cmd.SetOut(buf)
	cmd.SetArgs([]string{"my-qq", "--channel", "123456", "--workspace", workspace})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if !strings.Contains(buf.String(), "Bound") {
		t.Errorf("unexpected output: %s", buf.String())
	}

	store, err := im.NewJSONFileBindingStore(filepath.Join(bindingsDir, "bindings.json"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	bindings, err := store.ListByAdapter("my-qq")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(bindings) != 1 {
		t.Fatalf("expected 1 binding, got %d", len(bindings))
	}
	if bindings[0].ChannelID != "123456" {
		t.Errorf("channel = %q", bindings[0].ChannelID)
	}

	buf.Reset()
	cmd2 := newIMUnbindCmd(ptr(cfgPath))
	cmd2.SetOut(buf)
	cmd2.SetArgs([]string{"my-qq"})
	if err := cmd2.Execute(); err != nil {
		t.Fatalf("unbind: %v", err)
	}
	if !strings.Contains(buf.String(), "Unbound") {
		t.Errorf("unexpected output: %s", buf.String())
	}

	bindings, _ = store.ListByAdapter("my-qq")
	if len(bindings) != 0 {
		t.Errorf("expected 0 bindings after unbind, got %d", len(bindings))
	}
}

func TestIMBindUsesInstanceAdapterConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeTestConfig(t, cfgPath, nil)

	workspace := filepath.Join(dir, "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	writeInstanceConfig(t, workspace, "im:\n  adapters:\n    my-qq:\n      platform: qq\n      enabled: true\n")

	bindingsDir := t.TempDir()
	origPath := resolveBindingsPath
	t.Cleanup(func() { resolveBindingsPath = origPath })
	resolveBindingsPath = func() (string, error) { return filepath.Join(bindingsDir, "bindings.json"), nil }

	wd, _ := os.Getwd()
	if err := os.Chdir(workspace); err != nil {
		t.Fatalf("chdir: %v", err)
	}
	defer func() { _ = os.Chdir(wd) }()

	cmd := newIMBindCmd(ptr(cfgPath))
	cmd.SetArgs([]string{"my-qq", "--channel", "123456"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("bind: %v", err)
	}

	store, err := im.NewJSONFileBindingStore(filepath.Join(bindingsDir, "bindings.json"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	bindings, err := store.ListByAdapter("my-qq")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(bindings) != 1 {
		t.Fatalf("expected 1 binding, got %d", len(bindings))
	}
}

func TestIMBindMissingChannelFails(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeTestConfig(t, cfgPath, map[string]config.IMAdapterConfig{
		"my-qq": {Enabled: true, Platform: "qq"},
	})

	cmd := newIMBindCmd(ptr(cfgPath))
	cmd.SetArgs([]string{"my-qq"})
	if err := cmd.Execute(); err == nil {
		t.Error("expected error for missing --channel")
	}
}

func TestIMBindUnknownAdapterFails(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeTestConfig(t, cfgPath, nil)

	cmd := newIMBindCmd(ptr(cfgPath))
	cmd.SetArgs([]string{"nonexistent", "--channel", "123"})
	if err := cmd.Execute(); err == nil {
		t.Error("expected error for unknown adapter")
	}
}

func TestIMUnbindAll(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeTestConfig(t, cfgPath, map[string]config.IMAdapterConfig{
		"my-qq":     {Enabled: true, Platform: "qq"},
		"my-feishu": {Enabled: true, Platform: "feishu"},
	})

	bindingsDir := t.TempDir()
	origPath := resolveBindingsPath
	t.Cleanup(func() { resolveBindingsPath = origPath })
	resolveBindingsPath = func() (string, error) { return filepath.Join(bindingsDir, "bindings.json"), nil }

	store, _ := im.NewJSONFileBindingStore(filepath.Join(bindingsDir, "bindings.json"))
	_ = store.Save(im.ChannelBinding{Workspace: "/tmp/w1", Adapter: "my-qq", ChannelID: "c1", Platform: im.PlatformQQ})
	_ = store.Save(im.ChannelBinding{Workspace: "/tmp/w1", Adapter: "my-feishu", ChannelID: "c2", Platform: im.PlatformFeishu})

	buf := &bytes.Buffer{}
	cmd := newIMUnbindCmd(ptr(cfgPath))
	cmd.SetOut(buf)
	cmd.SetArgs([]string{"--all"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("unbind --all: %v", err)
	}
	if !strings.Contains(buf.String(), "Unbound all") {
		t.Errorf("unexpected output: %s", buf.String())
	}

	bindings, _ := store.List()
	if len(bindings) != 0 {
		t.Errorf("expected 0 bindings, got %d", len(bindings))
	}
}

func TestIMBindingsEmpty(t *testing.T) {
	bindingsDir := t.TempDir()
	origPath := resolveBindingsPath
	t.Cleanup(func() { resolveBindingsPath = origPath })
	resolveBindingsPath = func() (string, error) { return filepath.Join(bindingsDir, "bindings.json"), nil }

	cfgPath := filepath.Join(t.TempDir(), "ggcode.yaml")
	writeTestConfig(t, cfgPath, nil)

	buf := &bytes.Buffer{}
	cmd := newIMBindingsCmd(ptr(cfgPath))
	cmd.SetOut(buf)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("bindings: %v", err)
	}
	if !strings.Contains(buf.String(), "No bindings") {
		t.Errorf("unexpected output: %s", buf.String())
	}
}

func ptr(s string) *string { return &s }

func writeTestConfig(t *testing.T, path string, adapters map[string]config.IMAdapterConfig) {
	t.Helper()

	var yamlParts []string
	yamlParts = append(yamlParts, "vendor: zai")
	yamlParts = append(yamlParts, "endpoint: test")
	yamlParts = append(yamlParts, "model: test-model")
	if len(adapters) > 0 {
		yamlParts = append(yamlParts, "im:")
		yamlParts = append(yamlParts, "  adapters:")
		for name, a := range adapters {
			yamlParts = append(yamlParts, fmt.Sprintf("    %s:", name))
			yamlParts = append(yamlParts, fmt.Sprintf("      platform: %s", a.Platform))
			yamlParts = append(yamlParts, fmt.Sprintf("      enabled: %v", a.Enabled))
			if len(a.Extra) > 0 {
				yamlParts = append(yamlParts, "      extra:")
				for k, v := range a.Extra {
					yamlParts = append(yamlParts, fmt.Sprintf("        %s: %v", k, v))
				}
			}
		}
	}

	yamlParts = append(yamlParts, "vendors:")
	yamlParts = append(yamlParts, "  zai:")
	yamlParts = append(yamlParts, "    endpoints:")
	yamlParts = append(yamlParts, "      test:")
	yamlParts = append(yamlParts, "        protocol: openai")
	yamlParts = append(yamlParts, "        base_url: http://localhost:0")
	yamlParts = append(yamlParts, "        models:")
	yamlParts = append(yamlParts, "          - test-model")

	content := strings.Join(yamlParts, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write config: %v", err)
	}
}

func writeInstanceConfig(t *testing.T, workspace string, content string) {
	t.Helper()
	instPath := config.InstanceConfigPath(workspace)
	if err := os.MkdirAll(filepath.Dir(instPath), 0o755); err != nil {
		t.Fatalf("mkdir instance dir: %v", err)
	}
	if err := os.WriteFile(instPath, []byte(content), 0o644); err != nil {
		t.Fatalf("write instance config: %v", err)
	}
}

func TestMaskedAdapterExtra(t *testing.T) {
	in := map[string]interface{}{
		"bot_token":  "xoxb-verylongsecrettoken",
		"app_secret": "supersecretvalue123",
		"relays":     "wss://relay.example",
	}
	out := maskedAdapterExtra(in)
	if got, ok := out["bot_token"].(string); !ok || got == "xoxb-verylongsecrettoken" || !strings.Contains(got, "*") {
		t.Fatalf("bot_token not masked: %v", out["bot_token"])
	}
	if got, _ := out["app_secret"].(string); got == "supersecretvalue123" || !strings.Contains(got, "*") {
		t.Fatalf("app_secret not masked: %v", out["app_secret"])
	}
	if out["relays"] != "wss://relay.example" {
		t.Fatalf("non-secret value altered: %v", out["relays"])
	}

	if in["bot_token"] != "xoxb-verylongsecrettoken" {
		t.Fatal("input map mutated")
	}
}

// Regression: `im config set <name> extra.token <value>` printed the new
// secret in plaintext. Secret-bearing keys (classified via secretfield) are
// now masked in the output while the real value is still persisted.
func TestIMConfigSetExtraDoesNotEchoSecret(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeTestConfig(t, cfgPath, map[string]config.IMAdapterConfig{
		"my-qq": {Enabled: true, Platform: "qq"},
	})
	for _, tc := range []struct{ key, value string }{
		{"extra.token", "new_token_value"},
		{"extra.app_secret", "new_app_secret_value"},
		{"extra.appToken", "new_camel_token_value"},
	} {
		buf := &bytes.Buffer{}
		cmd := newIMConfigCmd(ptr(cfgPath))
		cmd.SetOut(buf)
		cmd.SetArgs([]string{"set", "my-qq", tc.key, tc.value})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("set %s: %v", tc.key, err)
		}
		out := buf.String()
		if strings.Contains(out, tc.value) {
			t.Errorf("set %s echoed the secret: %q", tc.key, out)
		}
		if !strings.Contains(out, "Set my-qq."+tc.key+" = ") || !strings.Contains(out, "*") {
			t.Errorf("set %s: expected masked confirmation, got %q", tc.key, out)
		}
		cfg, _ := config.Load(cfgPath)
		extraKey := strings.TrimPrefix(tc.key, "extra.")
		if v, _ := cfg.IM.Adapters["my-qq"].Extra[extraKey].(string); v != tc.value {
			t.Errorf("set %s: persisted value = %q, want %q", tc.key, v, tc.value)
		}
	}

	// non-secret extras are still echoed verbatim
	buf := &bytes.Buffer{}
	cmd := newIMConfigCmd(ptr(cfgPath))
	cmd.SetOut(buf)
	cmd.SetArgs([]string{"set", "my-qq", "extra.app_id", "123456"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("set app_id: %v", err)
	}
	if !strings.Contains(buf.String(), "Set my-qq.extra.app_id = 123456") {
		t.Errorf("non-secret extra should be echoed verbatim, got %q", buf.String())
	}
}
