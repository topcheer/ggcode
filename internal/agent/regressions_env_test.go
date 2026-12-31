// env regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// ---- from zz_issue3860_test.go ----

func TestIssue3860_CompoundAndEnvPreprocessing(t *testing.T) {
	pats := []string{"go test*"}

	cases := []struct {
		cmd  string
		want bool
		why  string
	}{
		{"go test ./...", true, "plain"},
		{"cd internal/agent && go test ./...", true, "cd && compound (#3860 A)"},
		{"GOFLAGS=-p=1 go test ./...", true, "env prefix (#3860 A / #3751)"},
		{"GOFLAGS=-p=1 GOMEMLIMIT=2GiB go test ./...", true, "stacked env prefixes"},
		{"make lint && go test ./...", true, "trailing segment of compound"},
		{"gofmt -l .", false, "unrelated command"},
		{"cd internal/agent", false, "cd segment alone is not the verb"},
	}
	for _, c := range cases {
		if got := commandMatches(pats, c.cmd); got != c.want {
			t.Errorf("commandMatches(%q) = %v, want %v (%s)", c.cmd, got, c.want, c.why)
		}
	}
}

func TestIssue3860_InfixWordAnchored(t *testing.T) {
	pats := []string{"*push*"}

	if !commandMatches(pats, "git push") {
		t.Error("`git push` should match *push* (exact word)")
	}
	if !commandMatches(pats, "git push origin main") {
		t.Error("`git push origin main` is a real push: core is an exact word")
	}
	if commandMatches(pats, "echo push done") {
		t.Error("`echo push done` must NOT complete a *push* step (#3860 A benign verb)")
	}
	if commandMatches(pats, "pushy-comment") {
		t.Error("substring `push` inside `pushy-comment` must not match word-anchored infix glob")
	}

	if !commandMatches([]string{"*test*"}, "go test ./...") {
		t.Error("`go test ./...` must keep matching *test* (word anchor, verb=go)")
	}
}

// ---- from zz_issue3905_3906_test.go ----

func TestIssue3906_EnvPrefixedBareGoTestGetsDotScope(t *testing.T) {
	for _, cmd := range []string{
		`GOFLAGS="-p=1" go test`,
		"CGO_ENABLED=0 go build",
		"GOFLAGS=-p=1 GOMEMLIMIT=2GiB go vet",
	} {
		scopes := coverageExtractVerifyScopes(cmd)
		if len(scopes) != 1 || scopes[0] != "." {
			t.Errorf("%s: scopes=%v want [.] (env prefix must not break the bare-Go cwd fallback)", cmd, scopes)
		}
	}

	scopes := coverageExtractVerifyScopes("GOFLAGS=x go test ./internal/agent/")

	if len(scopes) != 1 || scopes[0] != "internal/agent" {
		t.Errorf("explicit path with env prefix: scopes=%v", scopes)
	}
}

func TestIssue3905_PassOkFilenameWarningsNotSwallowed(t *testing.T) {
	out := "password.go:12: printf ... has arguments but no formatting directives\nokapi.py:3:1: F401 'os' imported but unused\nok\tgithub.com/topcheer/ggcode/internal/agent\t1.2s\nPASS\nrunning golangci-lint...\n"
	warnings := extractLintWarnings(out)
	joined := strings.Join(warnings, "\n")
	if !strings.Contains(joined, "password.go:12:") {
		t.Errorf("password.go warning swallowed: %q", warnings)
	}
	if !strings.Contains(joined, "okapi.py:3:1:") {
		t.Errorf("okapi.py warning swallowed: %q", warnings)
	}
	for _, w := range warnings {
		if w == "ok\tgithub.com/topcheer/ggcode/internal/agent\t1.2s" || w == "PASS" || strings.HasPrefix(w, "running ") {
			t.Errorf("plain status line kept as warning: %q", w)
		}
	}
}

// ---- from zz_ratelimit_retry_test.go ----

// Rate-limit retry policy (user directive 2026-11-05): a rate-limited LLM call
// (transient 429 or a coding-plan window/quota reset) retries in place every
// 5 minutes by default, instead of failing the turn after three short backoffs.
func TestRateLimitRetryPolicyDefaults(t *testing.T) {
	t.Setenv(rateLimitRetryIntervalEnvVar, "")
	t.Setenv(rateLimitRetryMaxEnvVar, "")
	interval, max := rateLimitRetryPolicy()
	if interval != 5*time.Minute {
		t.Errorf("default interval = %v, want 5m", interval)
	}
	if max != 0 {
		t.Errorf("default max = %d, want 0 (unlimited)", max)
	}
}

func TestRateLimitRetryPolicyEnvOverrides(t *testing.T) {
	t.Setenv(rateLimitRetryIntervalEnvVar, "90s")
	t.Setenv(rateLimitRetryMaxEnvVar, "4")
	interval, max := rateLimitRetryPolicy()
	if interval != 90*time.Second {
		t.Errorf("interval = %v, want 90s", interval)
	}
	if max != 4 {
		t.Errorf("max = %d, want 4", max)
	}
	// Bare seconds accepted too.
	t.Setenv(rateLimitRetryIntervalEnvVar, "120")
	if got, _ := rateLimitRetryPolicy(); got != 120*time.Second {
		t.Errorf("bare-seconds interval = %v, want 120s", got)
	}
	// Invalid values fall back to defaults rather than erroring.
	t.Setenv(rateLimitRetryIntervalEnvVar, "bogus")
	if got, _ := rateLimitRetryPolicy(); got != 5*time.Minute {
		t.Errorf("invalid interval = %v, want default 5m", got)
	}
}

func TestIsRateLimitedLLMError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"plain 429", errors.New("429 Too Many Requests"), true},
		{"rate limit phrase", errors.New("rate limit exceeded"), true},
		{"anthropic window limit", errors.New("5-hour window limit will reset at 18:00"), true},
		{"quota exhausted stays fail-fast", errors.New("insufficient_quota: quota exceeded"), false},
		{"auth is not rate limit", errors.New("invalid api key"), false},
	}
	for _, tc := range cases {
		if got := isRateLimitedLLMError(tc.err); got != tc.want {
			t.Errorf("%s: isRateLimitedLLMError(%v) = %v, want %v", tc.name, tc.err, got, tc.want)
		}
	}
}
