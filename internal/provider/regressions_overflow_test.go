// overflow regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package provider

import (
	"errors"
	"testing"
	"time"
)

// ---- from zz_issue664_test.go ----

func TestParseDurationSafeNegativeRejected(t *testing.T) {
	for _, s := range []string{"-5000", "-1", "0"} {
		if got := parseDurationSafe(s); got != 0 {
			t.Errorf("parseDurationSafe(%q): got %v, want 0 (non-positive rejected)", s, got)
		}
	}
}

func TestParseDurationSafeOverflowClamped(t *testing.T) {
	tests := []struct {
		input string
		want  time.Duration
	}{
		{"9300000000000", 24 * time.Hour},
		{"9999999999999999", 24 * time.Hour},
		{"86400001", 24 * time.Hour},
		{"86400000", 24 * time.Hour},
		{"86399999", 86399999 * time.Millisecond},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := parseDurationSafe(tt.input)
			if got != tt.want {
				t.Errorf("parseDurationSafe(%q): got %v, want %v", tt.input, got, tt.want)
			}
			if got < 0 {
				t.Errorf("parseDurationSafe(%q) must never return negative, got %v", tt.input, got)
			}
		})
	}
}

// ---- from zz_issue_subagent400_test.go ----

// zz_issue4999b_test.go: GLM (zai) reports context overflow on chat
// completions as a generic 400 "messages 参数非法" instead of an explicit
// prompt-too-long message. Reactive compaction (tryReactiveCompact ->
// IsContextOverflowError) must recognize it or long sub-agent sessions die
// instead of self-healing (observed 2026-11-04, sub-agent 400 incident).
func TestIsContextOverflowGLMParamIllegal(t *testing.T) {
	cases := []string{
		"chat error: status code: 400, message: messages 参数非法。请检查文档。",
		`400 Bad Request: {"error":{"message":"messages 参数非法"}}`,
		"openai chat: invalid messages payload",
		"stream: error, status code: 400, status: 400 Bad Request, message: messages 参数非法. Please check docs.",
	}
	for _, msg := range cases {
		if !IsContextOverflowError(errors.New(msg)) {
			t.Errorf("expected overflow match for: %s", msg)
		}
	}
	// sanity: non-overflow 400s must not match
	negatives := []string{
		"400 Bad Request: invalid model name",
		"400 Bad Request: missing api key",
	}
	for _, msg := range negatives {
		if IsContextOverflowError(errors.New(msg)) {
			t.Errorf("unexpected overflow match for: %s", msg)
		}
	}
}
