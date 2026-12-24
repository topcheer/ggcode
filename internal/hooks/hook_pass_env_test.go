package hooks

import (
	"runtime"
	"sort"
	"strings"
	"testing"
)

func hookEnvOutput(t *testing.T, env HookEnv, hooksList []Hook) string {
	t.Helper()
	hooksList[0].InjectOutput = true
	res := RunPostHooks(hooksList, env)
	if res.Err != nil {
		t.Fatalf("hook failed: %v", res.Err)
	}
	return res.Output
}

// Hook subprocesses used to inherit os.Environ() verbatim, so any API key in
// the ggcode process (GITHUB_TOKEN, *_API_KEY, ...) was readable by every hook
// script, including project-level hooks that arrive with a cloned repo.
func TestHookSubprocess_WithholdsSecretsFromParentEnv(t *testing.T) {
	// Obviously fake, low-entropy fixtures (secret scanners run on this repo).
	t.Setenv("GITHUB_TOKEN", "ghp_withheld-fixture")
	t.Setenv("OPENAI_API_KEY", "sk_withheld-fixture")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "aws_withheld-fixture")
	t.Setenv("MY_CUSTOM_CREDENTIAL", "cred_withheld-fixture")

	out := hookEnvOutput(t, HookEnv{ToolName: "run_command", RawInput: `{}`},
		[]Hook{{Match: "run_command", Command: hookCmd(t, "printenv-all")}})

	for _, leak := range []string{"ghp_withheld-fixture", "sk_withheld-fixture", "aws_withheld-fixture", "cred_withheld-fixture"} {
		if strings.Contains(out, leak) {
			t.Fatalf("hook subprocess saw parent secret %q:\n%s", leak, out)
		}
	}
	if strings.Contains(out, "GITHUB_TOKEN=") || strings.Contains(out, "OPENAI_API_KEY=") {
		t.Fatalf("secret-bearing variable names were forwarded:\n%s", out)
	}
	for _, want := range []string{"PATH=", "HOME=", "GGCODE_TOOL_NAME=run_command", "GGCODE_HOOK_EVENT="} {
		if !strings.Contains(out, want) {
			t.Errorf("hook subprocess is missing expected var %q:\n%s", want, out)
		}
	}
	if runtime.GOOS == "windows" && !strings.Contains(strings.ToUpper(out), "SYSTEMROOT=") {
		t.Errorf("Windows hook subprocess is missing SYSTEMROOT:\n%s", out)
	}
}

func TestHookSubprocess_PassEnvForwardsExplicitVars(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "ghp_explicitly-shared")
	t.Setenv("MY_TOOL_API_KEY", "mytool-shared")
	t.Setenv("OTHER_API_KEY", "other-withheld")

	env := HookEnv{ToolName: "run_command", RawInput: `{}`, PassEnv: []string{"GITHUB_TOKEN", "MY_TOOL_*"}}
	out := hookEnvOutput(t, env, []Hook{{Match: "run_command", Command: hookCmd(t, "printenv-all")}})

	for _, want := range []string{"GITHUB_TOKEN=ghp_explicitly-shared", "MY_TOOL_API_KEY=mytool-shared"} {
		if !strings.Contains(out, want) {
			t.Errorf("hooks.pass_env did not forward %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "other-withheld") {
		t.Fatalf("variable outside hooks.pass_env leaked:\n%s", out)
	}
}

func TestDispatch_AppliesHookConfigPassEnv(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "ghp_via-config")
	cfg := HookConfig{
		PassEnv:     []string{"GITHUB_TOKEN"},
		PostToolUse: []Hook{{Match: "run_command", Command: hookCmd(t, "printenv-all"), InjectOutput: true}},
	}
	res := Dispatch(cfg, HookEnv{Event: EventPostToolUse, ToolName: "run_command", RawInput: `{}`})
	if res.Err != nil {
		t.Fatalf("hook failed: %v", res.Err)
	}
	if !strings.Contains(res.Output, "GITHUB_TOKEN=ghp_via-config") {
		t.Fatalf("HookConfig.PassEnv was not applied via Dispatch:\n%s", res.Output)
	}
}

func TestSelectHookEnv_Allowlist(t *testing.T) {
	// The proxy entries are opaque fixture strings (never fetched), hence the
	// plain http:// scheme.
	environ := []string{
		"PATH=/usr/bin", "HOME=/Users/u", "LC_ALL=en_US.UTF-8", "XDG_CONFIG_HOME=/xdg",
		"PYTHONPATH=/py", "GGCODE_PROJECT_DIR=/proj", "GGCODE_HOOK_PAYLOAD=stale",
		"GGCODE_API_KEY=gg-key", "GGCODE_LLM_MAX_TOKENS=4096", "GITHUB_TOKEN=gh", "NO_EQUALS_SIGN",
		"https_proxy=http://proxy.corp:3128", "NO_PROXY=localhost,.internal",
		"SSH_AUTH_SOCK=/tmp/ssh-auth.sock", "DOCKER_HOST=unix:///var/run/docker.sock",
	}
	got := selectHookEnv(environ, nil, "post_tool_use")
	names := envNames(got)
	// GGCODE_* is allowlisted as a family; the hook-specific GGCODE_HOOK_* keys
	// are still dropped afterwards by filterEnviron in buildHookEnv.
	want := []string{"PATH", "HOME", "LC_ALL", "XDG_CONFIG_HOME", "PYTHONPATH", "GGCODE_PROJECT_DIR", "GGCODE_HOOK_PAYLOAD",
		"https_proxy", "NO_PROXY", "SSH_AUTH_SOCK", "DOCKER_HOST"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("selectHookEnv kept %v, want %v", names, want)
	}

	got = selectHookEnv(environ, []string{"GITHUB_TOKEN", "GGCODE_LLM_*"}, "post_tool_use")
	names = envNames(got)
	want = append(want, "GITHUB_TOKEN", "GGCODE_LLM_MAX_TOKENS")
	sort.Strings(names)
	sort.Strings(want)
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("selectHookEnv(pass_env) kept %v, want %v", names, want)
	}
}

func TestHookEnvAllowed_GGCODESecretLookingNamesDropped(t *testing.T) {
	for _, name := range []string{"GGCODE_API_KEY", "GGCODE_IM_MATRIX_ACCESS_TOKEN", "GGCODE_TURN_CREDENTIAL", "GGCODE_QQ_CLIENT_SECRET", "GGCODE_MCP_SVC_HEADER_AUTHORIZATION"} {
		if hookEnvAllowed(name) {
			t.Errorf("secret-looking %s must not be forwarded by default", name)
		}
	}
	for _, name := range []string{"GGCODE_PROJECT_DIR", "GGCODE_SESSION_ID", "PATH", "LC_CTYPE", "XDG_RUNTIME_DIR"} {
		if !hookEnvAllowed(name) {
			t.Errorf("non-secret %s should be forwarded by default", name)
		}
	}
}

// Hooks that reach the network through a proxy (curl, git, package managers)
// or talk to the agent / docker daemon need the standard proxy and socket
// variables; the allowlist matches them case-insensitively because the
// lowercase spellings are the common convention (https_proxy, no_proxy).
func TestHookEnvAllowed_ProxyAndSocketVarsForwarded(t *testing.T) {
	for _, name := range []string{
		"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy",
		"ALL_PROXY", "FTP_PROXY", "SSH_AUTH_SOCK", "DOCKER_HOST",
	} {
		if !hookEnvAllowed(name) {
			t.Errorf("%s must be forwarded to hook subprocesses by default", name)
		}
	}
	// A proxy-looking name that is not one of the standard variables is still
	// withheld, and nothing secret-looking slipped into the allowlist.
	for _, name := range []string{"PROXY_PASSWORD", "MY_PROXY_URL", "DOCKER_AUTH"} {
		if hookEnvAllowed(name) {
			t.Errorf("%s must not be forwarded by default", name)
		}
	}

	// End to end through the real selectHookEnv with a lowercase spelling
	// (opaque fixture value under the reserved .invalid TLD, never fetched).
	got := envNames(selectHookEnv([]string{
		"https_proxy=http://proxy.invalid:3128", "no_proxy=localhost", "ssh_auth_sock=/run/user/1000/gnupg/S.gpg-agent.ssh",
	}, nil, "pre_tool_use"))
	if strings.Join(got, ",") != "https_proxy,no_proxy,ssh_auth_sock" {
		t.Fatalf("selectHookEnv kept %v, want the proxy and socket vars", got)
	}
}

func TestValidateHooks_PassEnvPatterns(t *testing.T) {
	errs := ValidateHooks(HookConfig{PassEnv: []string{"GITHUB_TOKEN", "MY_*", "PATH"}})
	if len(errs) != 0 {
		t.Fatalf("valid pass_env entries rejected: %v", errs)
	}
	errs = ValidateHooks(HookConfig{PassEnv: []string{"", "A=B", "with space", "1BAD"}})
	if len(errs) != 4 {
		t.Fatalf("expected 4 pass_env validation errors, got %v", errs)
	}
}

func TestHookSubprocess_ParentGGCODEHookPayloadNotInherited(t *testing.T) {
	t.Setenv("GGCODE_HOOK_PAYLOAD", `{"stale":true}`)
	env := HookEnv{ToolName: "run_command", RawInput: `{"command":"ls"}`}
	out := hookEnvOutput(t, env, []Hook{{Match: "run_command", Command: hookCmd(t, "printenv", "GGCODE_HOOK_PAYLOAD")}})
	if strings.Contains(out, "stale") || !strings.Contains(out, `"name":"run_command"`) {
		t.Fatalf("stale parent GGCODE_HOOK_PAYLOAD won over the hook payload: %q", out)
	}
}

func envNames(kvs []string) []string {
	names := make([]string, 0, len(kvs))
	for _, kv := range kvs {
		if i := strings.IndexByte(kv, '='); i > 0 {
			names = append(names, kv[:i])
		}
	}
	return names
}
