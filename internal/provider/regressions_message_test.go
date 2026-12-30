// message regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package provider

import (
	"errors"
	"strings"
	"testing"
)

// ---- from zz_issue2129_test.go ----

func TestZZIssue2129_TrailingZeroMessageDeltaKeepsOutputTokens(t *testing.T) {
	sse := "" +
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"m\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":100,\"output_tokens\":1,\"cache_creation_input_tokens\":0,\"cache_read_input_tokens\":0}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +

		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":42}}\n\n" +

		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{},\"usage\":{\"output_tokens\":0}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

	_, output, _, _ := zz1168RunStream(t, sse)
	if output != 42 {
		t.Fatalf("OutputTokens = %d, want 42 (trailing zero-usage message_delta must not clobber the accumulated count)", output)
	}
}

func TestZZIssue2129_LegitimateFinalDeltaStillWins(t *testing.T) {
	sse := "" +
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"m\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":10,\"output_tokens\":1,\"cache_creation_input_tokens\":0,\"cache_read_input_tokens\":0}}}\n\n" +
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n" +
		"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
		"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":7}}\n\n" +
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

	_, output, _, _ := zz1168RunStream(t, sse)
	if output != 7 {
		t.Fatalf("OutputTokens = %d, want 7 (a genuine non-zero final delta is the protocol's cumulative count)", output)
	}
}

// ---- from zz_issue3077_test.go ----

func TestIssue3077_PrefixStripBranchSanitizes(t *testing.T) {
	raw := "gemini chat: 403 forbidden: https://proxy.example/v1?api_key=AIzaSyA1234567890abcdefghj"
	got := UserFacingErrorLang(errors.New(raw), "en")
	if !strings.Contains(got, "Request failed") {
		t.Fatalf("expected prefix-strip fallback wording, got: %q", got)
	}
	if strings.Contains(got, "AIzaSyA1234567890abcdefghj") {
		t.Fatalf("credential leaked through prefix-strip branch (V1): %q", got)
	}
	if !strings.Contains(got, "[REDACTED]") {
		t.Fatalf("expected redaction marker, got: %q", got)
	}

	if !strings.Contains(got, "403 forbidden") {
		t.Fatalf("diagnostic text lost by sanitization: %q", got)
	}
}

func TestIssue3077_PrefixStripCleanMessageUnchanged(t *testing.T) {
	got := UserFacingErrorLang(errors.New("openai chat: model overloaded"), "en")
	if got != "Request failed: model overloaded" {
		t.Fatalf("clean message altered: %q", got)
	}
}

func TestIssue3077_ConnectionRefusedCaseInsensitive(t *testing.T) {
	got := UserFacingErrorLang(errors.New("relay upstream: Connection refused"), "en")
	if !strings.Contains(got, "Cannot connect to the API server") {
		t.Fatalf("capitalized Connection refused fell to blind spot (V2): %q", got)
	}

	got = UserFacingErrorLang(errors.New("dial tcp: connection refused"), "en")
	if !strings.Contains(got, "Cannot connect to the API server") {
		t.Fatalf("lowercase connection refused regressed (V2): %q", got)
	}

	got = UserFacingErrorLang(errors.New("lookup api.example.com: No Such Host"), "en")
	if !strings.Contains(got, "Cannot connect to the API server") {
		t.Fatalf("mixed-case no such host missed (V2): %q", got)
	}
}
