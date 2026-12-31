package hooks

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/util"
)

func Dispatch(cfg HookConfig, env HookEnv) HookResult {
	if len(cfg.PassEnv) > 0 && len(env.PassEnv) == 0 {
		env.PassEnv = cfg.PassEnv
	}
	var hooks []Hook
	switch env.Event {
	case EventOnUserMessage:
		hooks = cfg.OnUserMessage
	case EventPreToolUse:
		hooks = cfg.PreToolUse
	case EventPostToolUse:
		hooks = cfg.PostToolUse
	case EventOnAgentStop:
		hooks = cfg.OnAgentStop
	case EventOnStreamStop:
		hooks = cfg.OnStreamStop
	case EventOnCompaction:
		hooks = cfg.OnCompaction
	case EventPreCompact:
		hooks = cfg.PreCompact
	case EventOnSessionStart:
		hooks = cfg.OnSessionStart
	case EventOnSessionEnd:
		hooks = cfg.OnSessionEnd
	default:
		return HookResult{Allowed: true}
	}
	// A hook the user disabled (/hooks disable) stays in the config and is
	// skipped here - in both the async and the sync path below.
	hooks = activeHooks(hooks)

	if env.Event == EventOnAgentStop || env.Event == EventOnStreamStop || env.Event == EventOnCompaction {
		payload := BuildPayload(env)
		for _, h := range hooks {
			if !matchAny(h.MatchMode, h.Match, env.ToolName, env.RawInput) {
				continue
			}
			h := h

			asyncEnv := env
			asyncEnv.Ctx = nil
			safego.Go("hooks.async."+env.Event, func() {
				_ = executeHook(h, asyncEnv, payload)
			})
		}
		return HookResult{Allowed: true}
	}

	return runSync(hooks, env)
}

// activeHooks drops hooks flagged Disabled; the untouched list is returned
// when nothing is disabled so the common path does not allocate.
func activeHooks(list []Hook) []Hook {
	for i, h := range list {
		if h.Disabled {
			out := make([]Hook, 0, len(list)-1)
			out = append(out, list[:i]...)
			for _, rest := range list[i+1:] {
				if !rest.Disabled {
					out = append(out, rest)
				}
			}
			return out
		}
	}
	return list
}

func runSync(hooksList []Hook, env HookEnv) HookResult {
	payload := BuildPayload(env)
	var injectedOutput strings.Builder
	var errs []error

	for _, h := range hooksList {
		if !matchAny(h.MatchMode, h.Match, env.ToolName, env.RawInput) {
			continue
		}
		result := executeHook(h, env, payload)
		if !result.Allowed && isBlockingEvent(env.Event) {

			return result
		}
		if result.Err != nil {

			errs = append(errs, fmt.Errorf("%s (match=%q): %w", env.Event, h.Match, result.Err))
		}
		if env.Event == EventPostToolUse && h.InjectOutput && result.Output != "" {
			injectedOutput.WriteString(result.Output)
			if !strings.HasSuffix(result.Output, "\n") {
				injectedOutput.WriteString("\n")
			}
		}

		if env.Event == EventPostToolUse && result.PolicyNotice != "" {
			injectedOutput.WriteString(result.PolicyNotice)
			if !strings.HasSuffix(result.PolicyNotice, "\n") {
				injectedOutput.WriteString("\n")
			}
		}

		if env.Event == EventOnSessionStart && result.Output != "" {
			injectedOutput.WriteString(result.Output)
			if !strings.HasSuffix(result.Output, "\n") {
				injectedOutput.WriteString("\n")
			}
		}
	}

	res := HookResult{Allowed: true, Output: injectedOutput.String()}
	if len(errs) > 0 {
		res.Err = errors.Join(errs...)
	}
	return res
}

func isBlockingEvent(event string) bool {
	return event == EventPreToolUse || event == EventOnUserMessage || event == EventOnSessionStart
}

func executeHook(h Hook, env HookEnv, payload HookPayload) HookResult {
	switch h.HasType() {
	case HookTypeHTTP:
		return executeHTTPHook(h, env, payload)
	default:
		return executeCommandHook(h, env, payload)
	}
}

func executeCommandHook(h Hook, env HookEnv, payload HookPayload) HookResult {
	payloadJSON := string(payload.JSON())

	debug.Log("hooks", "%s: type=command tool=%s match=%s", env.Event, env.ToolName, h.Match)

	timeout := 10 * time.Second
	if h.Timeout != "" {
		if d, err := time.ParseDuration(h.Timeout); err == nil && d > 0 {
			timeout = d
		}
	}
	baseCtx := env.Ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(baseCtx, timeout)
	defer cancel()

	// The placeholders are expanded into the command text itself, so their
	// quoting must follow the shell that will run the hook (#566 on Windows:
	// a FILE_PATH with an apostrophe was quoted the POSIX way and PowerShell
	// could not parse the command - every hook using $FILE_PATH failed before
	// it ran). DetectShell is cached; an unknown shell keeps the POSIX form.
	shell := ""
	if spec, err := util.DetectShell(); err == nil {
		shell = spec.Name
	}
	expanded := expandHookTemplateFor(h.Command, env, payloadJSON, shell)

	c, _, err := util.NewShellCommandContext(ctx, expanded)
	if err != nil {
		return HookResult{Allowed: true, Err: fmt.Errorf("resolve hook shell: %w", err)}
	}
	c.Dir = env.WorkingDir

	c.Env = buildHookEnv(env, payloadJSON)

	setProcessGroupKill(c)

	c.Stdin = strings.NewReader(payloadJSON)
	var stdout, stderr bytes.Buffer
	c.Stdout = &stdout
	c.Stderr = &stderr

	err = c.Run()
	if err != nil {

		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 2 && isBlockingEvent(env.Event) {
			blockMsg := strings.TrimSpace(stderr.String())
			if blockMsg == "" {
				blockMsg = strings.TrimSpace(stdout.String())
			}
			debug.Log("hooks", "%s BLOCKED: tool=%s reason=%s", env.Event, env.ToolName, blockMsg)
			return HookResult{
				Allowed: false,
				Output:  fmt.Sprintf("Blocked by %s hook: %s", env.Event, blockMsg),
				Err:     err,
			}
		}

		if exitErr, ok := err.(*exec.ExitError); ok {
			if reason := strings.TrimSpace(stderr.String()); reason != "" {
				if exitErr.ExitCode() == 2 && !isBlockingEvent(env.Event) {
					debug.Log("hooks", "%s POLICY (non-blocking exit 2): tool=%s reason=%s", env.Event, env.ToolName, reason)
					return HookResult{
						Allowed:      true,
						Output:       stdout.String(),
						PolicyNotice: fmt.Sprintf("[%s policy: %s]", env.Event, reason),
						Err:          err,
					}
				}

				return HookResult{Allowed: true, Output: stdout.String(),
					Err: fmt.Errorf("hook command failed: %w%s", err, stderrSuffix(stderr.String()))}
			}
		}
		return HookResult{Allowed: true, Output: stdout.String(), Err: fmt.Errorf("hook command failed: %w", err)}
	}

	return HookResult{Allowed: true, Output: stdout.String()}
}

// expandHookTemplate expands the command with POSIX quoting (the historical
// form; tests use it directly). The runner goes through expandHookTemplateFor
// with the detected shell.
func expandHookTemplate(command string, env HookEnv, payloadJSON string) string {
	return expandHookTemplateFor(command, env, payloadJSON, "")
}

func expandHookTemplateFor(command string, env HookEnv, payloadJSON, shell string) string {
	quote := func(s string) string { return shellQuoteFor(s, shell) }
	return os.Expand(command, func(key string) string {
		switch key {
		case "TOOL_NAME":
			return quote(env.ToolName)
		case "FILE_PATH":
			return quote(env.FilePath)
		case "WORKING_DIR":
			return quote(env.WorkingDir)
		case "RAW_INPUT":

			return quote(truncateHookEnvJSON(env.RawInput))
		case "TOOL_SUCCESS":
			return strconv.FormatBool(env.ToolSuccess)
		case "TOOL_ERROR":
			return quote(env.ToolError)
		case "TOOL_RESULT":
			return quote(env.ToolResult)
		case "TOOL_DURATION":
			return quote(env.ToolDuration)
		case "EVENT":
			return quote(env.Event)
		case "PAYLOAD":
			return quote(truncateHookEnvJSON(payloadJSON))
		default:
			return "${" + key + "}"
		}
	})
}

func executeHTTPHook(h Hook, env HookEnv, payload HookPayload) HookResult {
	payloadJSON := payload.JSON()

	debug.Log("hooks", "%s: type=http tool=%s url=%s", env.Event, env.ToolName, h.URL)

	timeout := 10 * time.Second
	if h.Timeout != "" {
		if d, err := time.ParseDuration(h.Timeout); err == nil && d > 0 {
			timeout = d
		}
	}

	method := h.Method
	if method == "" {
		method = "POST"
	}

	baseCtx := env.Ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(baseCtx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, method, h.URL, bytes.NewReader(payloadJSON))
	if err != nil {
		return HookResult{Allowed: true, Err: fmt.Errorf("create hook request: %w", err)}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-GGCode-Event", env.Event)
	for k, v := range h.Headers {
		req.Header.Set(k, v)
	}

	if h.Secret != "" {
		mac := hmac.New(sha256.New, []byte(h.Secret))
		mac.Write(payloadJSON)
		sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		req.Header.Set("X-GGCode-Signature", sig)
	}

	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		debug.Log("hooks", "%s HTTP ERROR: %v", env.Event, err)
		return HookResult{Allowed: true, Err: fmt.Errorf("hook HTTP request: %w", err)}
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))

	if resp.StatusCode == http.StatusForbidden {
		blockMsg := strings.TrimSpace(string(body))
		if isBlockingEvent(env.Event) {
			debug.Log("hooks", "%s BLOCKED: HTTP %d body=%s", env.Event, resp.StatusCode, blockMsg)
			return HookResult{
				Allowed: false,
				Output:  fmt.Sprintf("Blocked by %s hook: %s", env.Event, blockMsg),
			}
		}

		debug.Log("hooks", "%s POLICY (non-blocking 403): body=%s", env.Event, blockMsg)
		return HookResult{
			Allowed:      true,
			Output:       string(body),
			PolicyNotice: formatPolicyNotice(env.Event, blockMsg),
		}
	}

	if resp.StatusCode >= 400 {
		debug.Log("hooks", "%s HTTP %d (non-blocking)", env.Event, resp.StatusCode)
		return HookResult{Allowed: true, Err: fmt.Errorf("hook HTTP %d", resp.StatusCode)}
	}

	return HookResult{Allowed: true, Output: string(body)}
}

// RunPreHooks / RunPostHooks / RunUserMessageHooks are the agent's sync hook
// paths (agent_tool.go, run_stream_setup.go); they take the raw config list,
// so a hook the user disabled must be dropped here too, not only in Dispatch.
func RunPreHooks(hooks []Hook, env HookEnv) HookResult {
	env.Event = EventPreToolUse
	return runSync(activeHooks(hooks), env)
}

func RunPostHooks(hooks []Hook, env HookEnv) HookResult {
	env.Event = EventPostToolUse
	return runSync(activeHooks(hooks), env)
}

func RunUserMessageHooks(hooks []Hook, env HookEnv) HookResult {
	env.Event = EventOnUserMessage
	return runSync(activeHooks(hooks), env)
}

func RunAgentStopHooks(cfg HookConfig, env HookEnv) {
	env.Event = EventOnAgentStop
	Dispatch(cfg, env)
}

func RunStreamStopHooks(cfg HookConfig, env HookEnv) {
	env.Event = EventOnStreamStop
	Dispatch(cfg, env)
}

func RunCompactionHooks(cfg HookConfig, env HookEnv) {
	env.Event = EventOnCompaction
	Dispatch(cfg, env)
}

func RunPreCompactHooks(cfg HookConfig, env HookEnv) HookResult {
	env.Event = EventPreCompact
	return Dispatch(cfg, env)
}

func RunSessionStartHooks(cfg HookConfig, env HookEnv) HookResult {
	env.Event = EventOnSessionStart
	return Dispatch(cfg, env)
}

func RunSessionEndHooks(cfg HookConfig, env HookEnv) HookResult {
	env.Event = EventOnSessionEnd
	return Dispatch(cfg, env)
}

func matchAny(mode, pattern, toolName, rawInput string) bool {
	if mode == "regex" {
		combined := toolName
		if rawInput != "" {
			combined += " " + rawInput
		}
		matched, err := regexp.MatchString(pattern, combined)
		if err != nil {
			return false
		}
		return matched
	}
	if pattern == "" || pattern == "*" {
		return true
	}
	return matchTool(pattern, toolName, rawInput)
}

func matchTool(pattern, toolName, rawInput string) bool {

	if strings.Contains(pattern, "|") {
		for _, alt := range strings.Split(pattern, "|") {
			alt = strings.TrimSpace(alt)
			if alt == "" {
				continue
			}
			if matchToolSingle(alt, toolName, rawInput) {
				return true
			}
		}
		return false
	}
	return matchToolSingle(pattern, toolName, rawInput)
}

func matchToolSingle(pattern, toolName, rawInput string) bool {

	if parenIdx := strings.Index(pattern, "("); parenIdx > 0 {

		if parenIdx+1 > len(pattern)-1 || !strings.HasSuffix(pattern, ")") {
			return false
		}
		patTool := pattern[:parenIdx]
		patArgs := pattern[parenIdx+1 : len(pattern)-1]

		if patTool != toolName {
			return false
		}

		if patArgs == "*" || patArgs == "" {
			return true
		}

		if strings.HasSuffix(patArgs, "*") {
			prefix := strings.TrimSuffix(patArgs, "*")
			if p := ExtractFilePath(toolName, rawInput); p != "" {
				if strings.HasPrefix(p, prefix) {
					return true
				}
				return strings.Contains(stripContentValues(rawInput), prefix)
			}
			return strings.Contains(rawInput, prefix)
		}

		if p := ExtractFilePath(toolName, rawInput); p != "" {
			return strings.Contains(p, patArgs)
		}
		return strings.Contains(stripContentValues(rawInput), patArgs)
	}

	matched, _ := filepath.Match(pattern, toolName)
	return matched
}

const maxHookEnvValue = 64 * 1024

func truncateHookEnv(v string) (string, bool) {
	if len(v) <= maxHookEnvValue {
		return v, false
	}
	cut := util.SnapToRuneStart(v, maxHookEnvValue)
	return v[:cut], true
}

const hookJSONTruncationMarker = `{"truncated": true, "reason": "payload exceeds argv limit; read full payload from stdin"}`

func truncateHookEnvJSON(v string) string {
	if len(v) <= maxHookEnvValue {
		return v
	}
	if repaired, ok := truncateJSONDocument(v, maxHookEnvValue); ok {
		return repaired
	}
	debug.Log("hooks", "payload %d bytes exceeds %d argv budget; replacing with truncation marker (full payload on stdin)",
		len(v), maxHookEnvValue)
	return hookJSONTruncationMarker
}

type jsonCutCandidate struct {
	pos     int
	closers string
}

func jsonClosersFor(stack []byte) string {
	var b strings.Builder
	for i := len(stack) - 1; i >= 0; i-- {
		if stack[i] == '{' {
			b.WriteByte('}')
		} else {
			b.WriteByte(']')
		}
	}
	return b.String()
}

func truncateJSONDocument(v string, limit int) (string, bool) {

	const (
		inCode = iota
		inString
		inEscape
	)
	state := inCode
	var stack []byte
	var cuts []jsonCutCandidate
	end := len(v)
	if end > limit {
		end = limit
	}
	for i := 0; i < end; i++ {
		c := v[i]
		switch state {
		case inCode:
			switch c {
			case '"':
				state = inString
			case '{', '[':
				stack = append(stack, c)
			case '}', ']':
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
				// Right after a closed container is a safe cut point.
				cuts = append(cuts, jsonCutCandidate{pos: i + 1, closers: jsonClosersFor(stack)})
			case ',':
				// A comma ends a member; cutting right after it leaves a
				// dangling separator — trimmed below.
				if len(stack) > 0 {
					cuts = append(cuts, jsonCutCandidate{pos: i + 1, closers: jsonClosersFor(stack)})
				}
			}
		case inString:
			if c == '\\' {
				state = inEscape
			} else if c == '"' {
				state = inCode

				cuts = append(cuts, jsonCutCandidate{pos: i + 1, closers: jsonClosersFor(stack)})
			}
		case inEscape:
			state = inString
		}
	}

	for i := len(cuts) - 1; i >= 0; i-- {
		cut := cuts[i]
		prefix := strings.TrimRight(v[:cut.pos], " \t\r\n")

		prefix = strings.TrimSuffix(prefix, ",")
		prefix = strings.TrimRight(prefix, " \t\r\n")
		if prefix == "" {
			continue
		}
		repaired := prefix + cut.closers
		if len(repaired) > limit {
			continue
		}
		if !json.Valid([]byte(repaired)) {
			continue
		}
		return repaired, true
	}
	return "", false
}

func formatPolicyNotice(event, reason string) string {
	return fmt.Sprintf("[%s policy: %s]", event, reason)
}

func stderrSuffix(stderr string) string {
	if strings.TrimSpace(stderr) == "" {
		return ""
	}

	line := strings.TrimSpace(stderr)
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	const maxStderrTail = 200
	line = strings.TrimSpace(line)
	if len(line) > maxStderrTail {
		cut := util.SnapToRuneStart(line, maxStderrTail)
		line = line[:cut] + "..."
	}
	return " (stderr: " + line + ")"
}

func shellQuote(s string) string {
	return shellQuoteFor(s, "")
}

// shellQuoteFor quotes s as one word for the shell that runs the hook
// (util.ShellSpec.Name). PowerShell single quotes are literal except that an
// apostrophe is doubled; the POSIX form (close, escaped quote, reopen) is a
// parse error there, so a Windows path like `it's a file.txt` broke every
// hook command that used $FILE_PATH (#566). Any other shell name - sh, bash,
// git-bash, the empty name - gets the POSIX form.
func shellQuoteFor(s, shell string) string {
	if shell == "powershell" {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func buildHookEnv(env HookEnv, payloadJSON string) []string {
	truncPayload, payloadTrunc := truncateHookEnv(payloadJSON)
	truncRaw, rawTrunc := truncateHookEnv(env.RawInput)
	if payloadTrunc || rawTrunc {
		debug.Log("hooks", "%s: env value truncated to %d bytes (payload=%v raw=%v)",
			env.Event, maxHookEnvValue, payloadTrunc, rawTrunc)
	}
	extra := []string{
		"GGCODE_HOOK_PAYLOAD=" + truncPayload,
		"GGCODE_HOOK_EVENT=" + env.Event,
		"GGCODE_RAW_INPUT=" + truncRaw,
		"GGCODE_TOOL_NAME=" + env.ToolName,
		"GGCODE_TOOL_SUCCESS=" + strconv.FormatBool(env.ToolSuccess),
		"GGCODE_TOOL_ERROR=" + env.ToolError,
		"GGCODE_TOOL_RESULT=" + env.ToolResult,
		"GGCODE_TOOL_DURATION=" + env.ToolDuration,
		"GGCODE_SESSION_SOURCE=" + env.SessionSource,
		"GGCODE_SESSION_END_REASON=" + env.SessionEndReason,
	}
	if rawTrunc {
		extra = append(extra, "GGCODE_RAW_INPUT_TRUNCATED=1")
	}
	return append(filterEnviron(selectHookEnv(os.Environ(), env.PassEnv, env.Event),
		"GGCODE_HOOK_PAYLOAD", "GGCODE_HOOK_EVENT", "GGCODE_RAW_INPUT",
		"GGCODE_RAW_INPUT_TRUNCATED",
		"GGCODE_TOOL_NAME", "GGCODE_TOOL_SUCCESS", "GGCODE_TOOL_ERROR",
		"GGCODE_TOOL_RESULT", "GGCODE_TOOL_DURATION",
		"GGCODE_SESSION_SOURCE", "GGCODE_SESSION_END_REASON",
	), extra...)
}

// hookEnvPassExact is the built-in allowlist of environment variables that
// command-hook subprocesses inherit from the ggcode process. Everything not
// listed here (and not matched by hooks.pass_env) is withheld, so API keys,
// tokens and cloud credentials in the parent env never reach hook scripts.
var hookEnvPassExact = map[string]struct{}{
	"PATH": {}, "HOME": {}, "SHELL": {}, "USER": {}, "LOGNAME": {},
	"TERM": {}, "TERM_PROGRAM": {}, "TERM_PROGRAM_VERSION": {}, "COLORTERM": {},
	"LANG": {}, "LANGUAGE": {}, "TZ": {},
	"TMPDIR": {}, "TMP": {}, "TEMP": {}, "PWD": {},
	// Windows: without SYSTEMROOT/WINDIR the child cannot load system DLLs or
	// the certificate store; without PATHEXT/COMSPEC shell resolution breaks.
	"SYSTEMROOT": {}, "WINDIR": {}, "COMSPEC": {}, "PATHEXT": {},
	"APPDATA": {}, "LOCALAPPDATA": {}, "USERPROFILE": {}, "PROGRAMDATA": {},
	"PROGRAMFILES": {}, "PROGRAMFILES(X86)": {}, "PROGRAMW6432": {},
	"COMMONPROGRAMFILES": {}, "COMMONPROGRAMFILES(X86)": {}, "COMMONPROGRAMW6432": {},
	"HOMEDRIVE": {}, "HOMEPATH": {}, "USERNAME": {}, "USERDOMAIN": {},
	"OS": {}, "PROCESSOR_ARCHITECTURE": {}, "PROCESSOR_IDENTIFIER": {},
	"NUMBER_OF_PROCESSORS": {},
	// Non-secret toolchain locations hooks commonly resolve binaries through.
	"GOPATH": {}, "GOROOT": {}, "GOBIN": {}, "GOMODCACHE": {}, "GOCACHE": {}, "GOTOOLCHAIN": {},
	"CARGO_HOME": {}, "RUSTUP_HOME": {}, "JAVA_HOME": {},
	"ANDROID_HOME": {}, "ANDROID_SDK_ROOT": {},
	"PYTHONPATH": {}, "PYTHONUNBUFFERED": {}, "PYENV_ROOT": {},
	"NODE_PATH": {}, "NVM_DIR": {}, "VOLTA_HOME": {}, "PNPM_HOME": {}, "DOTNET_ROOT": {},
	// Standard proxy variables (matched case-insensitively, so a lowercase
	// https_proxy is covered): without them a hook that reaches the network
	// through a corporate or local proxy silently fails. SSH_AUTH_SOCK and
	// DOCKER_HOST are socket/path style, not credentials.
	"HTTP_PROXY": {}, "HTTPS_PROXY": {}, "NO_PROXY": {}, "ALL_PROXY": {}, "FTP_PROXY": {},
	"SSH_AUTH_SOCK": {}, "DOCKER_HOST": {},
}

// hookEnvPassPrefixes are always forwarded as a family (locale, XDG dirs).
var hookEnvPassPrefixes = []string{"LC_", "XDG_"}

// hookEnvSecretMarkers: a GGCODE_* (or other allowlisted-prefix) variable whose
// name looks like a credential is never forwarded implicitly.
var hookEnvSecretMarkers = []string{"KEY", "TOKEN", "SECRET", "PASSWORD", "PASSWD", "CREDENTIAL", "AUTH"}

func hookEnvLooksSecret(name string) bool {
	up := strings.ToUpper(name)
	for _, m := range hookEnvSecretMarkers {
		if strings.Contains(up, m) {
			return true
		}
	}
	return false
}

func hookEnvAllowed(name string) bool {
	up := strings.ToUpper(name)
	if _, ok := hookEnvPassExact[up]; ok {
		return true
	}
	for _, p := range hookEnvPassPrefixes {
		if strings.HasPrefix(up, p) {
			return true
		}
	}
	if strings.HasPrefix(name, "GGCODE_") && !hookEnvLooksSecret(name) {
		return true
	}
	return false
}

// passEnvMatches reports whether an env var name is covered by a hooks.pass_env
// entry: exact name, or a trailing-* prefix glob ("GITHUB_*"). Matching is
// case-insensitive on Windows, where env names are case-insensitive.
func passEnvMatches(pattern, name string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return false
	}
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(strings.ToUpper(name), strings.ToUpper(strings.TrimSuffix(pattern, "*")))
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(pattern, name)
	}
	return pattern == name
}

// selectHookEnv keeps only the allowlisted (+ hooks.pass_env) variables from
// environ, preserving order. Dropped names are logged once per process (names
// only, never values) so users can see what to add to hooks.pass_env.
func selectHookEnv(environ []string, passEnv []string, event string) []string {
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		i := strings.IndexByte(kv, '=')
		if i <= 0 {
			continue
		}
		name := kv[:i]
		if hookEnvAllowed(name) {
			out = append(out, kv)
			continue
		}
		for _, p := range passEnv {
			if passEnvMatches(p, name) {
				out = append(out, kv)
				break
			}
		}
	}
	hookEnvDropLogOnce.Do(func() {
		if len(out) == len(environ) {
			return
		}
		kept := make(map[string]struct{}, len(out))
		for _, kv := range out {
			kept[kv[:strings.IndexByte(kv, '=')]] = struct{}{}
		}
		var dropped []string
		for _, kv := range environ {
			i := strings.IndexByte(kv, '=')
			if i <= 0 {
				continue
			}
			if _, ok := kept[kv[:i]]; !ok {
				dropped = append(dropped, kv[:i])
			}
		}
		debug.Log("hooks", "%s: withheld %d env var(s) from hook subprocess (add to hooks.pass_env to forward): %s",
			event, len(dropped), strings.Join(dropped, ","))
	})
	return out
}

var hookEnvDropLogOnce sync.Once

func filterEnviron(environ []string, keys ...string) []string {
	drop := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		drop[k] = struct{}{}
	}
	out := environ[:0:0]
	for _, kv := range environ {
		i := strings.IndexByte(kv, '=')
		if i > 0 {
			if _, bad := drop[kv[:i]]; bad {
				continue
			}
		}
		out = append(out, kv)
	}
	return out
}

var pathParamFields = []string{
	"file_path", "path", "filename", "file",
	"directory", "source", "destination", "notebook_path",
}

var contentValueFields = []string{"content", "body", "text", "new_text", "old_text"}

func stripContentValues(rawInput string) string {
	trimmed := strings.TrimSpace(rawInput)
	if trimmed == "" {
		return ""
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(trimmed), &args); err != nil {
		return ""
	}
	stripNested(args)
	b, err := json.Marshal(args)
	if err != nil {
		return ""
	}
	return string(b)
}

func stripNested(v any) {
	switch t := v.(type) {
	case map[string]any:
		for _, k := range contentValueFields {
			delete(t, k)
		}
		for _, child := range t {
			stripNested(child)
		}
	case []any:
		for _, child := range t {
			stripNested(child)
		}
	}
}

func ExtractFilePath(toolName string, rawInput string) string {
	trimmed := strings.TrimSpace(rawInput)
	if trimmed == "" {
		return ""
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(trimmed), &args); err != nil {
		return ""
	}
	for _, contentKey := range contentValueFields {
		delete(args, contentKey)
	}
	for _, key := range pathParamFields {
		val, ok := args[key]
		if !ok {
			continue
		}
		s, ok := val.(string)
		if !ok || s == "" {
			continue
		}
		return s
	}
	return ""
}
