// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package security

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// ---- from zz_issue3081_test.go ----

func TestIssue3081_C1ScannerPreservesUTF8(t *testing.T) {
	cases := []string{
		"Лa",
		"Л",
		"привет мир",
		"Δx ≥ 0",
		"emoji: 😀 ok",
		"日本語テキスト",
	}
	for _, in := range cases {
		got := SanitizeTerminalForDisplay(in)
		if got != in {
			t.Errorf("SanitizeTerminalForDisplay(%q) = %q, want unchanged (V1)", in, got)
		}
		if !utf8.ValidString(got) {
			t.Errorf("output invalid UTF-8 for input %q: %q", in, got)
		}
	}
}

func TestIssue3081_RawC1StillStripped(t *testing.T) {

	raw := "before\x9b2Jafter"
	got := SanitizeTerminalForDisplay(raw)
	if strings.Contains(got, "\x9b") || strings.Contains(got, "2J") {
		t.Fatalf("raw C1 CSI survived: %q", got)
	}
	if !strings.Contains(got, "before") || !strings.Contains(got, "after") {
		t.Fatalf("surrounding text damaged: %q", got)
	}

	raw2 := "x\x9dpayload\x9cy"
	got2 := SanitizeTerminalForDisplay(raw2)
	if strings.Contains(got2, "payload") {
		t.Fatalf("C1 string-sequence payload survived: %q", got2)
	}
}

func TestIssue3081_ContinuationByteNotSequenceStart(t *testing.T) {

	in := "Л2J"
	if got := SanitizeTerminalForDisplay(in); got != in {
		t.Fatalf("rune + ASCII misclassified as C1 sequence: %q -> %q", in, got)
	}
}

func TestIssue3081_BarePemHeaderMasked(t *testing.T) {
	in := "log line\n-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCB\n(truncated"
	got := RedactForDisplay(in)
	if strings.Contains(got, "MIIEvQIBADANBgkqhkiG9w0BAQEFAASCB") {
		t.Fatalf("truncated key body leaked past bare header (V2): %q", got)
	}
	if strings.Contains(got, "-----BEGIN PRIVATE KEY-----") {
		t.Fatalf("bare PEM header not masked (V2): %q", got)
	}
}

func TestIssue3081_CompleteBlockStillMasked(t *testing.T) {
	in := "-----BEGIN RSA PRIVATE KEY-----\nMIIB\n-----END RSA PRIVATE KEY-----"
	got := RedactForDisplay(in)
	if strings.Contains(got, "MIIB") {
		t.Fatalf("complete block body leaked: %q", got)
	}
	if RedactForDisplay("plain text, nothing secret") != "plain text, nothing secret" {
		t.Fatal("plain text mutated")
	}
}

func TestIssue3081_TestInfixConfigsScanned(t *testing.T) {
	secret := "api_key = \"sk-ant-abcdefghijklmnopqrstuvwxyz0123456789012345678901234567890123456\""
	for _, path := range []string{"api.test.env", "prod.test.conf", "config/test.yaml"} {
		if got := ScanForSecrets(path, secret); len(got) == 0 {
			t.Errorf("%s skipped by allowlist but must be scanned (V3)", path)
		}
	}

	for _, path := range []string{"handler_test.go", "fixtures/handler.test.json", "testdata/seed.yaml"} {
		if got := ScanForSecrets(path, secret); len(got) != 0 {
			t.Errorf("%s should stay allowlisted, got %d findings (V3)", path, len(got))
		}
	}
}

// ---- from zz_issue3084_test.go ----

func TestIssue3084EncryptedPEMDetected(t *testing.T) {
	const body = "-----BEGIN ENCRYPTED PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKYwgg\n-----END ENCRYPTED PRIVATE KEY-----"
	findings := ScanForSecrets("config/prod.key", body)
	found := false
	for _, f := range findings {
		if f.PatternID == "private_key_block" {
			found = true
		}
	}
	if !found {
		t.Errorf("ENCRYPTED PRIVATE KEY not flagged by private_key_block; findings=%v", findings)
	}

	if ScanForSecrets("config/k.key", "-----BEGIN RSA PRIVATE KEY-----\nMIIB\n-----END RSA PRIVATE KEY-----") == nil {
		t.Error("RSA PRIVATE KEY regression")
	}
}

func TestIssue3084TruncatedPEMGate(t *testing.T) {

	prose := "-----BEGIN PRIVATE KEY-----\nThe PEM format wraps a base64 body between header and footer lines, as documented here."
	if out := RedactForDisplay(prose); out != prose {
		t.Errorf("prose mention masked: %q", out)
	}

	truncated := "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASC"
	out := RedactForDisplay(truncated)
	if strings.Contains(out, "MIIEvQIBADANBgkqhkiG9w0BAQEFAASC") {
		t.Errorf("truncated key body leaked: %q", out)
	}

	complete := "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASC\n-----END PRIVATE KEY-----"
	if out2 := RedactForDisplay(complete); strings.Contains(out2, "MIIEvQIBADANBgkqhkiG9w0BAQEFAASC") {
		t.Errorf("complete block body leaked: %q", out2)
	}
}
