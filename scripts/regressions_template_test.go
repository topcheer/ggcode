// template regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// ---- from zz_issue2857_test.go ----

// #2857 guarded the GLM vision heuristic: bare Contains(m,"v") misreports
// plain-text GLM bases (novita/glm-4.6, glm-4.6-preview, glm-4.6-voice) as
// vision-capable, so the generator used a strict version-suffix regex
// (glm-[0-9.]+v). #5190 removed the heuristic entirely: inferVisionSupport
// is now table-only (caps-table hit is authoritative incl. false; unknown
// models fall back to the gemini protocol default), so a false positive on
// non-vision GLM bases is impossible BY CONSTRUCTION - the template can no
// longer carry any keyword heuristics at all.
//
// This pin now guards the NEW shape: the emitted inferVisionSupport must be
// table-only, with no keyword-switch remnants. The behavioral side (v rows
// vision-capable, bases not) lives in internal/config's
// TestInferVisionSupportCapabilityTableOnly, which fires if any future
// template/commit diverges (#5190 Face-A drift guard).
func TestIssue2857GLMVisionTableOnlyTemplate(t *testing.T) {
	src, err := os.ReadFile("sync-model-caps.go")
	if err != nil {
		t.Fatalf("read generator: %v", err)
	}
	code := string(src)

	// Unchanged from the original pin: the bare-suffix bug must never return.
	if strings.Contains(code, `strings.Contains(m, "v")`) {
		t.Errorf("#2857 bare Contains(m,\"v\") still present in generator")
	}

	// #5190: no stale heuristic remnants may survive anywhere in the
	// generator (old regex var or old keyword switch cases).
	for _, remnant := range []string{"glmVisionSuffixRe", "kimi-vl", "kimi-2.5"} {
		if strings.Contains(code, remnant) {
			t.Errorf("#2857/#5190 stale vision-keyword remnant %q present in generator", remnant)
		}
	}

	// The emitted inferVisionSupport must be the table-only shape:
	// authoritative caps-table hit, then gemini protocol fallback.
	if !strings.Contains(code, "return cap.SupportsVision") {
		t.Errorf("#5190 table-only vision shape missing from generator (return cap.SupportsVision)")
	}
	if !strings.Contains(code, "strings.EqualFold(strings.TrimSpace(protocol), \"gemini\")") {
		t.Errorf("#5190 gemini protocol fallback missing from generator vision path")
	}

	// The vision function must not contain ANY keyword Contains heuristics:
	// scope the emitted function text and reject Contains(m, ...) entirely.
	start := strings.Index(code, "func inferVisionSupport")
	if start < 0 {
		t.Fatalf("#5190 inferVisionSupport not found in generator template")
	}
	end := strings.Index(code[start:], "\nfunc ")
	if end < 0 {
		end = len(code) - start
	}
	fnBody := code[start : start+end]
	if strings.Contains(fnBody, "strings.Contains(m,") {
		t.Errorf("#2857/#5190 vision template still carries keyword heuristics - table-only shape violated")
	}
}

// ---- from zz_issue5050_sync_test.go ----

// #5050: the generator template in sync-model-caps.go previously embedded the
// pre-fix parseContextWindowHint (non-overlapping FindAllStringSubmatch), so
// regenerating internal/config/context_window.go would silently revert the
// #5052 boundary fix. Pin the template to the fixed scan shape (source-text
// assertions - the script is //go:build ignore, per the #2857 precedent).
func TestIssue5050GeneratorTemplateCarriesBoundaryFix(t *testing.T) {
	src, err := os.ReadFile("sync-model-caps.go")
	if err != nil {
		t.Fatalf("read generator: %v", err)
	}
	code := string(src)

	if !strings.Contains(code, "FindStringSubmatchIndex(s[i:])") {
		t.Errorf("generator template lost the #5050 boundary fix: manual FindStringSubmatchIndex scan missing")
	}
	if !strings.Contains(code, "i += loc[7]") {
		t.Errorf("generator template lost the #5050 advance-past-suffix step: 'i += loc[7]' missing")
	}
	if strings.Contains(code, "FindAllStringSubmatch(strings.ToLower(model), -1)") {
		t.Errorf("generator template still carries the pre-#5050 non-overlapping FindAllStringSubmatch scan (boundary double-consumption regression)")
	}
}

// ---- from zz_issue5141_test.go ----

// zz_issue5141: static-half drift guard.
//
// Face B of #5141: #5127 hand-added LookupSyncedContextWindow inside the
// GENERATED internal/config/context_window.go. The sync workflow regenerates
// the file every run (make sync-model-caps first), which silently wiped the
// hand-added function and broke the companion test's build — locally green
// (no regen ran), CI red (regen every run).
//
// This guard pins the issue's acceptance item: "assert committed static
// half == template output". The generator is //go:build ignore (cannot be
// imported per the #2857 precedent), so we evaluate the staticCode()
// concatenated raw-string expression FROM SOURCE TEXT and require the
// committed generated file to END WITH that evaluated template output,
// byte-for-byte. generateGoCode emits header + dynamic table + staticCode()
// as the tail. Directionality:
//   - hand-editing the generated file (Face B shape: appending a function
//     after the static half, or editing inside it) breaks the suffix match
//     -> red immediately, forcing hand code into context_window_lookup.go;
//   - editing the template without re-running sync leaves the committed
//     tail at the OLD static half -> red until regen is committed.
func TestGeneratedContextWindowStaticHalfMatchesTemplate(t *testing.T) {
	tmplSrc, err := os.ReadFile("sync-model-caps.go")
	if err != nil {
		t.Fatalf("read generator source: %v", err)
	}
	want, err := evalStaticCodeFromSource(string(tmplSrc))
	if err != nil {
		t.Fatalf("extract template staticCode(): %v", err)
	}
	if strings.TrimSpace(want) == "" {
		t.Fatal("template staticCode() evaluated to empty - guard cannot pin an empty tail")
	}
	committed, err := os.ReadFile("../internal/config/context_window.go")
	if err != nil {
		t.Fatalf("read committed generated file: %v", err)
	}
	got := string(committed)
	if !strings.HasSuffix(got, want) {
		overlap := 0
		maxCmp := len(got)
		if len(want) < maxCmp {
			maxCmp = len(want)
		}
		for overlap < maxCmp && got[len(got)-1-overlap] == want[len(want)-1-overlap] {
			overlap++
		}
		t.Errorf("committed context_window.go static half drifted from template staticCode(): last %d bytes match then diverge (committed len=%d, template len=%d). Either the generated file was hand-edited (move hand code to context_window_lookup.go) or the template changed without re-running `make sync-model-caps` (regen and commit).",
			overlap, len(got), len(want))
	}

	// Face B replay (in-memory): hand-adding a function after the static
	// half is exactly the #5127 shape that regen silently wiped - this
	// guard must break on it, proving the suffix pin actually bites.
	if strings.HasSuffix(got+"\nfunc handAddedFn() {}\n", want) {
		t.Error("guard invariant too weak: appending hand code after the static half would still satisfy the suffix match")
	}
}

// evalStaticCodeFromSource evaluates the single return expression of
// staticCode() in the generator source. The expression is a concatenation
// of raw string literals and "`"-only interpreted literals (the escaping
// trick for embedding backticks); anything else is a guard-breaking shape
// and fails loudly.
func evalStaticCodeFromSource(src string) (string, error) {
	const marker = "func staticCode() string {"
	idx := strings.Index(src, marker)
	if idx < 0 {
		return "", errOf("staticCode() declaration not found in generator source")
	}
	rest := src[idx+len(marker):]
	ret := strings.Index(rest, "return ")
	if ret < 0 {
		return "", errOf("staticCode() has no return expression")
	}
	expr := rest[ret+len("return "):]

	var sb strings.Builder
	i := 0
	for i < len(expr) {
		c := expr[i]
		switch {
		case c == '`':
			j := strings.IndexByte(expr[i+1:], '`')
			if j < 0 {
				return "", errOf("unterminated raw string literal in staticCode()")
			}
			sb.WriteString(expr[i+1 : i+1+j])
			i += j + 2
		case c == '"':
			j := strings.IndexByte(expr[i+1:], '"')
			if j < 0 {
				return "", errOf("unterminated interpreted literal in staticCode()")
			}
			lit := expr[i+1 : i+1+j]
			if lit != "`" {
				return "", errOf("staticCode() template shape changed: interpreted literal %q is not the backtick-escape form - update the guard's evaluator", lit)
			}
			sb.WriteString("`")
			i += j + 2
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '+':
			i++
		case c == '}':
			// Function closing brace terminates the return expression. Raw
			// literals inside the template contain top-level '}' bytes of their
			// own, but those are consumed by the backquote scan above - an
			// unquoted '}' can only be the function boundary.
			return sb.String(), nil
		default:
			return "", errOf("staticCode() template shape changed: unexpected character %q at offset %d - update the guard's evaluator", string(c), i)
		}
	}
	return sb.String(), nil
}

func errOf(format string, args ...any) error {
	return fmt.Errorf(format, args...)
}
