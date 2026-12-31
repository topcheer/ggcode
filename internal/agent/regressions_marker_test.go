// marker regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// ---- from zz_issue4015_test.go ----

func TestIssue4015StripMarkerOffsetStaysOnOriginalString(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{

			name: "growth char ɐ before marker",
			in:   "注意 ɐ done <GOAL_ACHIEVED/> Shipping complete.",
			want: "Shipping complete.",
		},
		{

			name: "shrink char ſ before marker",
			in:   "ļ ſ ok <GOAL_ACHIEVED/> Done, all tests green.",
			want: "Done, all tests green.",
		},
		{

			name: "shrink char ı before marker",
			in:   "ıstanbul check <GOAL_ACHIEVED/> 登录页修复完成",
			want: "登录页修复完成",
		},
		{

			name: "no-drift char ß still strips correctly",
			in:   "Straße fertig. <GOAL_ACHIEVED/> 登录页修复完成",
			want: "登录页修复完成",
		},
		{

			name: "lowercase marker still stripped",
			in:   "done with everything <goal_achieved/> ship it",
			want: "ship it",
		},
		{
			name: "marker at start",
			in:   "<GOAL_ACHIEVED/> shipped",
			want: "shipped",
		},
		{

			name: "no marker passthrough",
			in:   "do NOT emit the GOAL_ACHIEVED tag yet, more work remains",
			want: "do NOT emit the GOAL_ACHIEVED tag yet, more work remains",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stripStrategistCompleteMarker(tc.in); got != tc.want {
				t.Fatalf("stripStrategistCompleteMarker(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestIssue4015StripMarkerResultIsValidUTF8(t *testing.T) {
	in := "ɐɐɐ <GOAL_ACHIEVED/> 完成了所有目标。"
	got := stripStrategistCompleteMarker(in)
	if got != "完成了所有目标。" {
		t.Errorf("utf8 case: got %q", got)
	}
	if !utf8.ValidString(got) {
		t.Errorf("result is not valid UTF-8: %q", got)
	}
}

// ---- from zz_issue582_test.go ----

func TestIssue582Bug3_MultipleAuthMarkers(t *testing.T) {
	c := newCriteriaDriftState()
	defer c.reset()

	testCases := []struct {
		text   string
		exempt bool
	}{
		{"Per your instruction, that requirement is out of scope.", true},
		{"User asked to defer that part of the request.", true},
		{"As requested, that requirement falls outside the scope.", true},
		{"That requirement is out of scope.", false},
		{"That part of the request is out of scope for now.", false},
	}

	for i, tc := range testCases {
		c.reset()
		c.recordAssistantText(tc.text, 1)
		if tc.exempt {
			if len(c.indicators) != 0 {
				t.Errorf("case %d: expected exemption (0 indicators) for %q, got %d", i, tc.text, len(c.indicators))
			}
		} else {
			if len(c.indicators) == 0 {
				t.Errorf("case %d: expected indicator (no exemption) for %q", i, tc.text)
			}
		}
	}
}

func TestIssue582Bug3_AuthExemptionAllCategories(t *testing.T) {
	c := newCriteriaDriftState()
	defer c.reset()

	text := "As requested, the requirement is really only the happy path."
	c.recordAssistantText(text, 1)

	if len(c.indicators) != 0 {
		t.Fatalf("expected 0 indicators (narrowing with auth is now exempt), got %d: %v", len(c.indicators), c.indicators)
	}
}

func TestIssue582Bug3_AuthMarkerSelfReference(t *testing.T) {
	c := newCriteriaDriftState()
	defer c.reset()

	text := "The pattern 'as requested' is being tested. That requirement is out of scope for this test."
	c.recordAssistantText(text, 1)

	if len(c.indicators) != 1 {
		t.Fatalf("expected 1 indicator (auth marker in different sentence), got %d: %v", len(c.indicators), c.indicators)
	}
}

func TestIssue582Bug3_AuthMarkerMustPrecede(t *testing.T) {
	c := newCriteriaDriftState()
	defer c.reset()

	text := "That requirement is out of scope. Per your instruction, I skipped it."
	c.recordAssistantText(text, 1)

	if len(c.indicators) != 1 {
		t.Fatalf("expected 1 indicator (auth marker after pattern), got %d: %v", len(c.indicators), c.indicators)
	}
}

// ---- from zz_issue586_test.go ----

func TestIssue586F1_NegationPreventsExemption(t *testing.T) {
	testCases := []struct {
		name         string
		text         string
		pattern      string
		category     string
		expectExempt bool
	}{
		{
			name:         "NOT as requested should NOT exempt",
			text:         "This is NOT as requested, and that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			category:     "reclassification",
			expectExempt: false,
		},
		{
			name:         "never as requested should NOT exempt",
			text:         "This is never as requested. That requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			category:     "reclassification",
			expectExempt: false,
		},
		{
			name:         "n't before marker should NOT exempt",
			text:         "I didn't do as requested. That requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			category:     "reclassification",
			expectExempt: false,
		},
		{
			name:         "normal as requested should exempt",
			text:         "As you requested, that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			category:     "reclassification",
			expectExempt: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := cdIsAuthExempt(tc.text, tc.pattern, tc.category)
			if result != tc.expectExempt {
				t.Errorf("cdIsAuthExempt(%q, %q, %s) = %v, want %v", tc.text, tc.pattern, tc.category, result, tc.expectExempt)
			}
		})
	}
}

func TestIssue586F1_NonAuthorizationVerbs(t *testing.T) {
	testCases := []struct {
		name         string
		text         string
		expectExempt bool
	}{
		{
			name:         "you asked me about X is question, not authorization",
			text:         "User asked me about the scope. That requirement is out of scope.",
			expectExempt: false,
		},
		{
			name:         "mentioned X is not authorization",
			text:         "User mentioned the requirement. That requirement is out of scope.",
			expectExempt: false,
		},
		{
			name:         "noted X is not authorization",
			text:         "User noted this. That requirement is out of scope.",
			expectExempt: false,
		},
		{
			name:         "user asked without 'about' should exempt (same sentence)",
			text:         "User asked to skip, and that requirement is out of scope.",
			expectExempt: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := cdIsAuthExempt(tc.text, "that requirement is out of scope", "reclassification")
			if result != tc.expectExempt {
				t.Errorf("cdIsAuthExempt(%q, ...) = %v, want %v", tc.text, result, tc.expectExempt)
			}
		})
	}
}

func TestIssue586F2_SentenceBoundariesIncludeSemicolonAndNewline(t *testing.T) {
	testCases := []struct {
		name         string
		text         string
		pattern      string
		marker       string
		expectExempt bool
	}{
		{
			name:         "semicolon is sentence boundary - marker in different clause should NOT exempt",
			text:         "The user said skip; that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			marker:       "skip",
			expectExempt: false,
		},
		{
			name:         "newline is sentence boundary - marker on different line should NOT exempt",
			text:         "User said skip\nThat requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			marker:       "skip",
			expectExempt: false,
		},
		{
			name:         "semicolon is sentence boundary - marker before semicolon should NOT exempt pattern after",
			text:         "As requested; that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: false,
		},
		{
			name:         "same sentence before newline - marker should exempt pattern on same line",
			text:         "As requested, that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := cdIsAuthExempt(tc.text, tc.pattern, "reclassification")
			if result != tc.expectExempt {
				t.Errorf("cdIsAuthExempt(%q, %q, reclassification) = %v, want %v", tc.text, tc.pattern, result, tc.expectExempt)
			}
		})
	}
}

func TestIssue586F2_MarkdownNewlinesCreateSentenceBoundaries(t *testing.T) {

	text := "- User said skip feature A\n- That requirement is out of scope for B."
	result := cdIsAuthExempt(text, "that requirement is out of scope", "reclassification")
	if result {
		t.Errorf("Expected no exemption when marker and pattern are on different lines (markdown bullets)")
	}

	text2 := "- As requested, that requirement is out of scope for this phase."
	result2 := cdIsAuthExempt(text2, "that requirement is out of scope", "reclassification")
	if !result2 {
		t.Errorf("Expected exemption when marker and pattern are on same line")
	}
}

func TestIssue586F3_ExemptionAppliesToAllCategories(t *testing.T) {
	testCases := []struct {
		name         string
		category     string
		text         string
		expectExempt bool
	}{
		{
			name:         "narrowing with authorization",
			category:     "narrowing",
			text:         "As you requested, the essential requirement is just the core feature.",
			expectExempt: true,
		},
		{
			name:         "reclassification with authorization",
			category:     "reclassification",
			text:         "As requested, that requirement is out of scope for this phase.",
			expectExempt: true,
		},
		{
			name:         "substitution with authorization",
			category:     "substitution",
			text:         "As requested, rather than the requested complex cache, I used a simple in-memory map.",
			expectExempt: true,
		},
		{
			name:         "partial_complete with authorization",
			category:     "partial_complete",
			text:         "As requested, good enough for the requirement is acceptable.",
			expectExempt: true,
		},
		{
			name:         "narrowing without authorization",
			category:     "narrowing",
			text:         "The essential requirement is just the core feature.",
			expectExempt: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {

			patterns := criteriaDriftPatterns[tc.category]
			if len(patterns) == 0 {
				t.Fatalf("No patterns found for category %s", tc.category)
			}
			var pattern string
			lowerText := strings.ToLower(tc.text)
			for _, pat := range patterns {
				if strings.Contains(lowerText, pat) {
					pattern = pat
					break
				}
			}
			if pattern == "" {
				t.Fatalf("No pattern from category %s found in text %q", tc.category, tc.text)
			}
			result := cdIsAuthExempt(tc.text, pattern, tc.category)
			if result != tc.expectExempt {
				t.Errorf("cdIsAuthExempt(%q, %q, %s) = %v, want %v", tc.text, pattern, tc.category, result, tc.expectExempt)
			}
		})
	}
}

func TestIssue586F5_AsYouRequestedInMarkerList(t *testing.T) {

	text := "As you requested, that requirement is out of scope for this phase."
	c := newCriteriaDriftState()
	defer c.reset()

	c.recordAssistantText(text, 1)
	if len(c.indicators) != 0 {
		t.Errorf("Expected 0 indicators with 'As you requested' marker, got %d", len(c.indicators))
	}

	if !cdIsAuthExempt(text, "that requirement is out of scope", "reclassification") {
		t.Errorf("Expected cdIsAuthExempt to return true for 'As you requested'")
	}
}

func TestIssue586F6_MarkerOnlyExemptsSubsequentPatterns(t *testing.T) {
	testCases := []struct {
		name              string
		text              string
		exemptPatterns    []string
		nonExemptPatterns []string
	}{
		{
			name:              "marker after pattern should not exempt",
			text:              "That requirement is out of scope. As requested, deferring the requested requirement.",
			exemptPatterns:    []string{"deferring the requested requirement"},
			nonExemptPatterns: []string{"that requirement is out of scope"},
		},
		{
			name:              "marker in middle exempts only subsequent patterns",
			text:              "As you requested, that requirement is out of scope for this phase and deferring the other requested requirement.",
			exemptPatterns:    []string{"that requirement is out of scope", "deferring the other requested requirement"},
			nonExemptPatterns: []string{},
		},
		{
			name:              "marker at start exempts both patterns",
			text:              "As requested, that requirement is out of scope and deferring the requested requirement.",
			exemptPatterns:    []string{"that requirement is out of scope", "deferring the requested requirement"},
			nonExemptPatterns: []string{},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			for _, pat := range tc.exemptPatterns {
				result := cdIsAuthExempt(tc.text, pat, "reclassification")
				if !result {
					t.Errorf("Expected pattern %q to be exempt in %q", pat, tc.text)
				}
			}
			for _, pat := range tc.nonExemptPatterns {
				result := cdIsAuthExempt(tc.text, pat, "reclassification")
				if result {
					t.Errorf("Expected pattern %q NOT to be exempt in %q", pat, tc.text)
				}
			}
		})
	}
}

func TestIssue586F8_CommentsMatchImplementation(t *testing.T) {

	textMarkerBefore := "As you requested, that requirement is out of scope."
	if !cdIsAuthExempt(textMarkerBefore, "that requirement is out of scope", "reclassification") {
		t.Error("Comment says marker must precede pattern, but marker before pattern did NOT exempt")
	}

	textMarkerAfter := "That requirement is out of scope. As requested, I skipped it."
	if cdIsAuthExempt(textMarkerAfter, "that requirement is out of scope", "reclassification") {
		t.Error("Comment says marker must precede pattern, but marker after pattern DID exempt")
	}

	textDifferentSentence := "The pattern 'as requested' is being tested. That requirement is out of scope."
	if cdIsAuthExempt(textDifferentSentence, "that requirement is out of scope", "reclassification") {
		t.Error("Comment says marker and pattern must be in same sentence, but different sentences DID exempt")
	}
}

// ---- from zz_issue589_test.go ----

func TestIssue589N1_PerInstructionAboutIsAuthorization(t *testing.T) {
	testCases := []struct {
		name         string
		text         string
		pattern      string
		expectExempt bool
	}{
		{
			name:         "per your instruction about X should exempt (true authorization)",
			text:         "Per your instruction about the deadline, that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: true,
		},
		{
			name:         "you asked me about X should NOT exempt (question form)",
			text:         "You asked me about the scope. That requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: false,
		},
		{
			name:         "user asked me about X should NOT exempt (question form)",
			text:         "User asked me about the deadline, that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: false,
		},
		{
			name:         "as you asked about X should NOT exempt (question form)",
			text:         "As you asked about the scope, that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := cdIsAuthExempt(tc.text, tc.pattern, "reclassification")
			if result != tc.expectExempt {
				t.Errorf("cdIsAuthExempt(%q, %q, reclassification) = %v, want %v", tc.text, tc.pattern, result, tc.expectExempt)
			}
		})
	}
}

func TestIssue589N2_NotedMentionedBoundedWindow(t *testing.T) {
	testCases := []struct {
		name         string
		text         string
		pattern      string
		expectExempt bool
	}{
		{
			name:         "immediate 'noted' in suffix should NOT exempt",
			text:         "As you requested earlier (you noted this too), that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: false,
		},
		{
			name:         "immediate 'mentioned' in suffix should NOT exempt",
			text:         "As requested (you mentioned this), that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: false,
		},
		{
			name:         "noted in distant parenthesis (30+ chars) should exempt",
			text:         "As requested earlier (and you noted this requirement separately in another conversation), that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: true,
		},
		{
			name:         "mentioned in distant sentence should NOT exempt (different sentence)",
			text:         "As you requested earlier. You mentioned it before, but that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := cdIsAuthExempt(tc.text, tc.pattern, "reclassification")
			if result != tc.expectExempt {
				t.Errorf("cdIsAuthExempt(%q, %q, reclassification) = %v, want %v", tc.text, tc.pattern, result, tc.expectExempt)
			}
		})
	}
}

func TestIssue589F1B_NegationAnyPositionInSentence(t *testing.T) {
	testCases := []struct {
		name         string
		text         string
		pattern      string
		expectExempt bool
	}{
		{
			name:         "Not as requested at idx=4 (<5) should NOT exempt",
			text:         "Not as requested, that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: false,
		},
		{
			name:         "never as requested should NOT exempt",
			text:         "Never as requested, that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: false,
		},
		{
			name:         "didn't as requested should NOT exempt",
			text:         "I didn't do as requested. That requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: false,
		},
		{
			name:         "negation earlier in sentence should NOT exempt",
			text:         "It's not as you requested, so that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := cdIsAuthExempt(tc.text, tc.pattern, "reclassification")
			if result != tc.expectExempt {
				t.Errorf("cdIsAuthExempt(%q, %q, reclassification) = %v, want %v", tc.text, tc.pattern, result, tc.expectExempt)
			}
		})
	}
}

func TestIssue589F1C_NegationBeyond5CharWindow(t *testing.T) {
	testCases := []struct {
		name         string
		text         string
		pattern      string
		expectExempt bool
	}{
		{
			name:         "not only as requested (negation 8 chars before) should NOT exempt",
			text:         "not only as requested but also more, that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: false,
		},
		{
			name:         "never really as requested (negation 6 chars before) should NOT exempt",
			text:         "never really as you requested, that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := cdIsAuthExempt(tc.text, tc.pattern, "reclassification")
			if result != tc.expectExempt {
				t.Errorf("cdIsAuthExempt(%q, %q, reclassification) = %v, want %v", tc.text, tc.pattern, result, tc.expectExempt)
			}
		})
	}
}

func TestIssue589N3_MarkerSideChecksAllOccurrences(t *testing.T) {
	testCases := []struct {
		name         string
		text         string
		pattern      string
		expectExempt bool
	}{
		{
			name:         "first 'as requested' negated, second clean should exempt",
			text:         "Earlier it was not as requested, so now redoing it as requested: that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: true,
		},
		{
			name:         "multiple markers, first negated, last clean should exempt",
			text:         "Not as you requested. Later, as you requested properly: that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: true,
		},
		{
			name:         "all markers negated should NOT exempt",
			text:         "Not as requested and never as requested, that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := cdIsAuthExempt(tc.text, tc.pattern, "reclassification")
			if result != tc.expectExempt {
				t.Errorf("cdIsAuthExempt(%q, %q, reclassification) = %v, want %v", tc.text, tc.pattern, result, tc.expectExempt)
			}
		})
	}
}

func TestIssue589N4_ColonNewlineSplittingTradeoff(t *testing.T) {

	text := "As requested:\n- that requirement is out of scope for this phase."
	result := cdIsAuthExempt(text, "that requirement is out of scope", "reclassification")
	if result {
		t.Error("Expected NO exemption when marker and pattern are separated by colon+newline (known F2 strictness tradeoff)")
	}

	textSameLine := "As requested, that requirement is out of scope for this phase."
	resultSameLine := cdIsAuthExempt(textSameLine, "that requirement is out of scope", "reclassification")
	if !resultSameLine {
		t.Error("Expected exemption when marker and pattern are on same line")
	}
}

func TestIssue589_CombinedScenario(t *testing.T) {
	testCases := []struct {
		name         string
		text         string
		pattern      string
		expectExempt bool
		reason       string
	}{
		{
			name:         "true authorization with 'per your instruction about'",
			text:         "Per your instruction about the deadline, that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: true,
			reason:       "N1 fix: 'per your instruction about' is authorization, not question",
		},
		{
			name:         "question form 'you asked me about' should NOT exempt",
			text:         "You asked me about the scope, that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: false,
			reason:       "N1 fix: 'you asked me about' is question, not authorization",
		},
		{
			name:         "distant 'noted' should not block authorization",
			text:         "As requested earlier (and you noted this separately), that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: true,
			reason:       "N2 fix: bounded window for 'noted' check",
		},
		{
			name:         "immediate 'noted' should block authorization",
			text:         "As requested (you noted this), that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: false,
			reason:       "N2 fix: immediate 'noted' blocks authorization",
		},
		{
			name:         "negation at idx<5 should NOT exempt",
			text:         "Not as requested, that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: false,
			reason:       "F1-B fix: scan to sentence start, no idx>5 limit",
		},
		{
			name:         "negation beyond 5-char window should NOT exempt",
			text:         "not only as requested but more, that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: false,
			reason:       "F1-C fix: remove 5-char window limit",
		},
		{
			name:         "first marker negated, second clean should exempt",
			text:         "Not as requested. As you requested properly: that requirement is out of scope.",
			pattern:      "that requirement is out of scope",
			expectExempt: true,
			reason:       "N3 fix: check all marker occurrences",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := cdIsAuthExempt(tc.text, tc.pattern, "reclassification")
			if result != tc.expectExempt {
				t.Errorf("%s: cdIsAuthExempt(%q, %q, reclassification) = %v, want %v\nReason: %s",
					tc.name, tc.text, tc.pattern, result, tc.expectExempt, tc.reason)
			}
		})
	}
}

// ---- from zz_sa139_reflection_test.go ----

func TestGenerateInsightsFailedRunCarriesUnverifiedMarker(t *testing.T) {
	stats := RunStats{
		Success:    false,
		Iterations: 5,
		ToolCalls:  map[string]int{"edit_file": 3},
	}
	out := GenerateInsights(stats)
	if out == "" {
		t.Fatal("non-trivial failed run must still generate insights")
	}
	if !strings.Contains(out, "verified: no") || !strings.Contains(out, "FAILED") {
		t.Fatalf("failed-run insights missing unverified marker:\n%s", out[:min(300, len(out))])
	}

	ok := RunStats{Success: true, Iterations: 3, ToolCalls: map[string]int{"read_file": 2}}
	if out2 := GenerateInsights(ok); strings.Contains(out2, "verified: no") {
		t.Fatal("successful run must not carry the unverified disclaimer")
	}
}
