// env regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ---- from zz_2284a_keysenv_test.go ----

func Test2284A_KeysEnvNotLeakedToProcessEnv(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, ".ggcode"), 0o700); err != nil {
		t.Fatal(err)
	}
	secret := "sk-2284a-leak-canary"
	if err := os.WriteFile(filepath.Join(home, ".ggcode", "keys.env"),
		[]byte("OPENAI_API_KEY_2284A="+secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	lookup := runtimeEnvLookup(nil)
	if v, ok := lookup("OPENAI_API_KEY_2284A"); !ok || v != secret {
		t.Fatalf("lookup must resolve keys.env values, got %q %v", v, ok)
	}

	if v, ok := os.LookupEnv("OPENAI_API_KEY_2284A"); ok {
		t.Fatalf("keys.env value leaked into process env (present, len=%d)", len(v))
	}
}

// ---- from zz_issue2104_test.go ----

func TestParseEnvAssignmentLoneDoubleQuote(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("lone double-quote panicked: %v", r)
		}
	}()
	for _, line := range []string{`export FOO="`, `FOO="`, `FOO=""x`} {
		name, _, ok := parseEnvAssignment(line)
		if !ok && name != "" {
			t.Fatalf("%q: inconsistent result", line)
		}
	}

	_, v, ok := parseEnvAssignment(`FOO="`)
	if !ok || v != `"` {
		t.Fatalf(`FOO=" must return the raw lone quote, got ok=%v v=%q`, ok, v)
	}

	_, v, ok = parseEnvAssignment(`FOO="bar"`)
	if !ok || v != "bar" {
		t.Fatalf("quoted value must unquote, got ok=%v v=%q", ok, v)
	}

	_, v, ok = parseEnvAssignment(`FOO='`)
	if !ok || v != `'` {
		t.Fatalf(`FOO=' must return raw, got ok=%v v=%q`, ok, v)
	}
}

// ---- from zz_issue2293_test.go ----

func TestIssue2293InstanceKeysStayOutOfProcessEnv(t *testing.T) {
	dir := t.TempDir()
	key := "GGCODE_I_2293_PROBE"
	t.Setenv(key, "")
	os.Unsetenv(key)

	if err := os.WriteFile(filepath.Join(dir, "keys.env"), []byte(key+"=supersecret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := LoadInstanceKeysEnv(dir); err != nil {
		t.Fatal(err)
	}
	if _, exists := os.LookupEnv(key); exists {
		t.Fatal("instance key must NOT be written to the process environment")
	}
	if p := instanceKeysEnvPointer.Load(); p == nil || (*p)[key] != "supersecret" {
		t.Fatalf("instance key must land in the resolver map, got %v", p)
	}

	if got, ok := runtimeEnvLookup(nil)(key); !ok || got != "supersecret" {
		t.Fatalf("resolver must serve the instance key, got %q ok=%v", got, ok)
	}
}

func TestIssue2293EmptyDirNoop(t *testing.T) {
	before := 0
	if p := instanceKeysEnvPointer.Load(); p != nil {
		before = len(*p)
	}
	if err := LoadInstanceKeysEnv(""); err != nil {
		t.Fatal(err)
	}
	after := 0
	if p := instanceKeysEnvPointer.Load(); p != nil {
		after = len(*p)
	}
	if after != before {
		t.Fatal("empty dir must be a no-op")
	}
}

func TestIssue2293ExportPrefixTolerated(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "keys.env"), []byte("export GGCODE_I_2293_B=v2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := LoadInstanceKeysEnv(dir); err != nil {
		t.Fatal(err)
	}
	if p := instanceKeysEnvPointer.Load(); p == nil || (*p)["GGCODE_I_2293_B"] != "v2" {
		t.Fatalf("export-prefixed key must parse, got %v", p)
	}
	_ = strings.TrimSpace("")
}

// ---- from zz_issue3519_test.go ----

func TestIssue3519_RemoveKeysEnvPreservesRemainingAtomically(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	path := KeysEnvPath()
	seed := "# Managed by ggcode - DO NOT EDIT manually.\n" +
		"export KEEPA='one'\n" +
		"export DROPB='two'\n" +
		"export KEEPC='three'\n"
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(seed), 0600); err != nil {
		t.Fatal(err)
	}

	if err := removeKeysEnv([]string{"DROPB"}); err != nil {
		t.Fatalf("removeKeysEnv error = %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if strings.Contains(got, "DROPB") {
		t.Fatalf("key DROPB must be removed, got:\n%s", got)
	}
	for _, keep := range []string{"KEEPA='one'", "KEEPC='three'"} {
		if !strings.Contains(got, keep) {
			t.Fatalf("remaining key %s lost (silent history erasure class):\n%s", keep, got)
		}
	}

	entries, _ := os.ReadDir(filepath.Dir(path))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("atomic write left tmp residue: %s", e.Name())
		}
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != secureConfigFileMode {
		t.Fatalf("keys.env mode = %v, want %v", info.Mode().Perm(), secureConfigFileMode)
	}
}

func TestIssue3519_RemoveKeysEnvNoopWhenAbsent(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	path := KeysEnvPath()
	seed := "export ONLY='x'\n"
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(seed), 0600); err != nil {
		t.Fatal(err)
	}

	if err := removeKeysEnv([]string{"GHOST"}); err != nil {
		t.Fatalf("removeKeysEnv(ghost) error = %v", err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != seed {
		t.Fatalf("no-op removal must leave the file byte-identical, got:\n%s", string(data))
	}
}

// ---- from zz_issue3528_test.go ----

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

// ---- from zz_issue559_test.go ----

func TestIssue559F_ExpandEnvDefaultValue(t *testing.T) {
	lookup := func(name string) (string, bool) {
		switch name {
		case "SET_VAR":
			return "value-of-set", true
		case "EMPTY_VAR":
			return "", true
		default:
			return "", false
		}
	}
	cases := []struct {
		in   string
		want string
	}{

		{"${UNSET_VAR:-fallback}", "fallback"},
		{"${EMPTY_VAR:-fallback}", "fallback"},
		{"${SET_VAR:-fallback}", "value-of-set"},

		{"${UNSET_VAR-fallback}", "fallback"},
		{"${EMPTY_VAR-fallback}", ""},
		{"${SET_VAR-fallback}", "value-of-set"},

		{"${SET_VAR}", "value-of-set"},
		{"${UNSET_VAR}", "${UNSET_VAR}"},

		{"key=${UNSET_VAR:-abc}suffix", "key=abcsuffix"},
	}
	for _, c := range cases {
		if got := ExpandEnvWithLookup(c.in, lookup); got != c.want {
			t.Errorf("ExpandEnvWithLookup(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestIssue559E_MergeVendorsPreservesUnmentionedBuiltInEndpoints(t *testing.T) {
	base := map[string]VendorConfig{
		"zai": {
			DisplayName: "Z.ai",
			Endpoints: map[string]EndpointConfig{
				"cn-api":     {BaseURL: "https://cn.example.com/api"},
				"cn-coding":  {BaseURL: "https://cn.example.com/coding"},
				"global-api": {BaseURL: "https://global.example.com/api"},
			},
		},
	}

	external := map[string]VendorConfig{
		"zai": {
			DisplayName: "Z.ai Custom",
			Endpoints: map[string]EndpointConfig{
				"cn-api": {BaseURL: "https://cn.example.com/api", APIKey: "sk-user"},
			},
		},
	}
	merged := mergeVendors(base, external, false)
	vc, ok := merged["zai"]
	if !ok {
		t.Fatal("zai vendor missing after merge")
	}
	for _, ep := range []string{"cn-api", "cn-coding", "global-api"} {
		if _, ok := vc.Endpoints[ep]; !ok {
			t.Errorf("endpoint %q dropped by field-level merge (Bug E regression): have %v", ep, vc.Endpoints)
		}
	}

	if vc.DisplayName != "Z.ai Custom" {
		t.Errorf("DisplayName = %q, want external override %q", vc.DisplayName, "Z.ai Custom")
	}
	if ep := vc.Endpoints["cn-api"]; ep.APIKey != "sk-user" || ep.BaseURL != "https://cn.example.com/api" {
		t.Errorf("cn-api override not applied: %+v", ep)
	}

	if ep := vc.Endpoints["cn-coding"]; ep.BaseURL != "https://cn.example.com/coding" {
		t.Errorf("cn-coding built-in base_url clobbered: %+v", ep)
	}
}

func TestIssue559E_LoadExternalVendorsKeepsBuiltinEndpoints(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "ggcode.yaml")

	mainCfg := "# minimal\n"
	if err := os.WriteFile(mainPath, []byte(mainCfg), 0600); err != nil {
		t.Fatal(err)
	}

	vendorsYAML := "zai:\n  display_name: Z.ai Custom\n  endpoints:\n    cn-api:\n      base_url: https://open.bigmodel.cn/api/paas/v4\n"
	if err := os.WriteFile(filepath.Join(dir, "vendors.yaml"), []byte(vendorsYAML), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(mainPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	vc, ok := cfg.Vendors["zai"]
	if !ok {
		t.Fatal("zai vendor missing")
	}
	if len(vc.Endpoints) < 2 {
		t.Errorf("Bug E regression: built-in zai endpoints collapsed to %d (%v)", len(vc.Endpoints), vc.Endpoints)
	}
	if vc.DisplayName != "Z.ai Custom" {
		t.Errorf("external display_name override not applied: %q", vc.DisplayName)
	}
}

// ---- from zz_issue608_test.go ----

func TestIssue608VendorsEnvRefsPreservedOnSave(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("VER96_FOO_URL", "https://foo.internal.example.com/v1")

	cfgPath := filepath.Join(cfgDir, "ggcode.yaml")
	globalYAML := `
vendor: verfoov
endpoint: main
model: m1
`
	if err := os.WriteFile(cfgPath, []byte(globalYAML), 0600); err != nil {
		t.Fatal(err)
	}

	vendorsPath := filepath.Join(cfgDir, "vendors.yaml")
	vendorsYAML := `
verfoov:
  display_name: Foo Vendor
  endpoints:
    main:
      protocol: openai
      base_url: ${VER96_FOO_URL}
`
	if err := os.WriteFile(vendorsPath, []byte(vendorsYAML), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	ep, ok := cfg.Vendors["verfoov"].Endpoints["main"]
	if !ok {
		t.Fatal("endpoint main missing after load")
	}
	if ep.BaseURL != "https://foo.internal.example.com/v1" {
		t.Fatalf("in-memory base_url should be expanded, got %q", ep.BaseURL)
	}

	if err := cfg.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	out, err := os.ReadFile(vendorsPath)
	if err != nil {
		t.Fatalf("reading vendors.yaml after save: %v", err)
	}
	if !strings.Contains(string(out), "${VER96_FOO_URL}") {
		t.Errorf("vendors.yaml lost ${VER96_FOO_URL} reference — env var materialized into literal value (#608). file:\n%s", out)
	}
	if !strings.Contains(string(out), "verfoov") {
		t.Errorf("vendor verfoov should still be persisted. file:\n%s", out)
	}

	cfg2, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("re-Load: %v", err)
	}
	ep2 := cfg2.Vendors["verfoov"].Endpoints["main"]
	if ep2.BaseURL != "https://foo.internal.example.com/v1" {
		t.Fatalf("re-loaded base_url should still expand, got %q", ep2.BaseURL)
	}
}

func TestIssue608ChangedValueStillOverwritesEnvRef(t *testing.T) {
	home := t.TempDir()
	cfgDir := filepath.Join(home, ".ggcode")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("VER96_FOO_URL", "https://foo.internal.example.com/v1")

	vendorsPath := filepath.Join(cfgDir, "vendors.yaml")
	vendorsYAML := `
verbarv:
  endpoints:
    main:
      protocol: openai
      base_url: ${VER96_FOO_URL}
`
	if err := os.WriteFile(vendorsPath, []byte(vendorsYAML), 0600); err != nil {
		t.Fatal(err)
	}

	changed := map[string]VendorConfig{
		"verbarv": {
			Endpoints: map[string]EndpointConfig{
				"main": {
					Protocol: "openai",
					BaseURL:  "https://changed.example.com/v1",
				},
			},
		},
	}
	if err := SaveVendors(cfgDir, changed); err != nil {
		t.Fatalf("SaveVendors: %v", err)
	}

	out, err := os.ReadFile(vendorsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "https://changed.example.com/v1") {
		t.Errorf("changed base_url must overwrite the stale ${VAR} reference. file:\n%s", out)
	}
	if strings.Contains(string(out), "${VER96_FOO_URL}") {
		t.Errorf("stale ${VER96_FOO_URL} reference must not survive a value change. file:\n%s", out)
	}
}

// ---- from zz_no_coauthor_env_test.go ----

func TestBuildSystemPromptNoCoAuthorEnv(t *testing.T) {
	prompt := BuildSystemPrompt("", "/tmp/w", "en", nil, "", nil, nil)
	if !strings.Contains(prompt, "Co-Authored-By") {
		t.Fatal("baseline system prompt unexpectedly lacks the Co-Authored-By directive; test premise broken")
	}

	t.Setenv("GGCODE_NO_COAUTHOR", "1")
	optedOut := BuildSystemPrompt("", "/tmp/w", "en", nil, "", nil, nil)
	if strings.Contains(optedOut, "Co-Authored-By") {
		t.Error("system prompt still contains Co-Authored-By directive after GGCODE_NO_COAUTHOR=1")
	}
}
