// survives regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package session

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from zz_issue1628_test.go ----

func TestIssue1628DistantRepeatSurvives(t *testing.T) {
	records := []jsonlRecord{
		{Message: &provider.Message{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("continue")}}},
		{Message: &provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("ok")}}},
		{Message: &provider.Message{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("continue")}}},
	}
	out := dedupMessageRecords(records)
	if len(out) != 3 {
		t.Fatalf("distant repeat must survive, got %d", len(out))
	}
}

func TestIssue1628AdjacentDuplicateCollapses(t *testing.T) {
	records := []jsonlRecord{
		{Message: &provider.Message{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("continue")}}},
		{Message: &provider.Message{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("continue")}}},
	}
	out := dedupMessageRecords(records)
	if len(out) != 1 {
		t.Fatalf("adjacent double-append race must collapse, got %d", len(out))
	}
}

func TestIssue1628IDStillGlobal(t *testing.T) {
	records := []jsonlRecord{
		{Message: &provider.Message{ID: "m1", Role: "user", Content: []provider.ContentBlock{provider.TextBlock("a")}}},
		{Message: &provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("x")}}},
		{Message: &provider.Message{ID: "m1", Role: "user", Content: []provider.ContentBlock{provider.TextBlock("a")}}},
	}
	out := dedupMessageRecords(records)
	if len(out) != 2 {
		t.Fatalf("replayed ID must collapse globally, got %d", len(out))
	}
}

// ---- from zz_issue3351_test.go ----

func imgBlock(mime, data string) provider.ContentBlock {
	return provider.ContentBlock{Type: "image", ImageMIME: mime, ImageData: data}
}

func txtBlock(s string) provider.ContentBlock {
	return provider.ContentBlock{Type: "text", Text: s}
}

func TestIssue3351ImageOnlyUserMsgSurvivesDedupe(t *testing.T) {
	in := []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{imgBlock("image/png", "aGF4eQ==")}},
		{Role: "assistant", Content: []provider.ContentBlock{txtBlock("got it")}},
		{Role: "user", Content: []provider.ContentBlock{imgBlock("image/png", "ZGlmZmVyZW50")}},
	}
	out := dedupeUserMsgs(in)
	if len(out) != 3 {
		t.Fatalf("image-only turns dropped: got %d msgs, want 3", len(out))
	}
	if out[0].Content[0].Type != "image" || out[0].Content[0].ImageData != "aGF4eQ==" {
		t.Fatalf("first image-only turn mutated or missing: %+v", out[0])
	}
}

func TestIssue3351IdenticalImageReFireStillCollapses(t *testing.T) {
	img := imgBlock("image/jpeg", "cmVwZWF0LWRhdGE=")
	turn := provider.Message{Role: "user", Content: []provider.ContentBlock{img}}
	in := []provider.Message{turn, {Role: "assistant", Content: []provider.ContentBlock{txtBlock("a")}}, turn, {Role: "assistant", Content: []provider.ContentBlock{txtBlock("b")}}, turn}
	out := dedupeUserMsgs(in)
	userCount := 0
	for _, m := range out {
		if m.Role == "user" {
			userCount++
		}
	}
	if userCount != 1 {
		t.Fatalf("identical image re-fire not collapsed: got %d user msgs, want 1", userCount)
	}
}

func TestIssue3351SameTextDifferentImageKeptSeparately(t *testing.T) {
	a := provider.Message{Role: "user", Content: []provider.ContentBlock{txtBlock("check this"), imgBlock("image/png", "QUFB")}}
	b := provider.Message{Role: "user", Content: []provider.ContentBlock{txtBlock("check this"), imgBlock("image/png", "QkJC")}}
	in := []provider.Message{a, {Role: "assistant", Content: []provider.ContentBlock{txtBlock("x")}}, b}
	out := dedupeUserMsgs(in)
	userCount := 0
	for _, m := range out {
		if m.Role == "user" {
			userCount++
		}
	}
	if userCount != 2 {
		t.Fatalf("same-text different-image turns collapsed: got %d user msgs, want 2", userCount)
	}
}

func TestIssue3351TextDedupeSemanticsUnchanged(t *testing.T) {
	dup := provider.Message{Role: "user", Content: []provider.ContentBlock{txtBlock("same prompt")}}
	in := []provider.Message{dup, {Role: "assistant", Content: []provider.ContentBlock{txtBlock("r")}}, dup}
	out := dedupeUserMsgs(in)
	userCount := 0
	for _, m := range out {
		if m.Role == "user" {
			userCount++
		}
	}
	if userCount != 1 {
		t.Fatalf("text duplicate dedupe regressed: got %d user msgs, want 1", userCount)
	}

	tr := provider.Message{Role: "user", Content: []provider.ContentBlock{txtBlock("result"), {Type: "tool_result", ToolID: "t1", Output: "o"}}}
	out = dedupeUserMsgs([]provider.Message{tr, tr})
	if len(out) != 2 {
		t.Fatalf("tool_result carrier must never participate in dedupe: got %d, want 2", len(out))
	}

	empty := provider.Message{Role: "user"}
	out = dedupeUserMsgs([]provider.Message{empty, empty})
	if len(out) != 0 {
		t.Fatalf("genuinely empty user write should still be dropped: got %d, want 0", len(out))
	}
}

func TestIssue3351SignaturePrefixDisambiguates(t *testing.T) {
	a := provider.Message{Role: "user", Content: []provider.ContentBlock{imgBlock("image/png", strings.Repeat("A", 64))}}
	b := provider.Message{Role: "user", Content: []provider.ContentBlock{imgBlock("image/png", strings.Repeat("B", 64))}}
	out := dedupeUserMsgs([]provider.Message{a, {Role: "assistant", Content: []provider.ContentBlock{txtBlock("x")}}, b})
	userCount := 0
	for _, m := range out {
		if m.Role == "user" {
			userCount++
		}
	}
	if userCount != 2 {
		t.Fatalf("same-length distinct images merged: got %d user msgs, want 2", userCount)
	}
}

// ---- from zz_issue4537_test.go ----

func zz4537Msg(origin, text string) provider.Message {
	return provider.Message{Role: "user", Origin: origin, Content: []provider.ContentBlock{{Type: "text", Text: text}}}
}

func zz4537Assistant(text string) provider.Message {
	return provider.Message{Role: "assistant", Content: []provider.ContentBlock{{Type: "text", Text: text}}}
}

func TestIssue4537HumanConfirmationSurvivesAcrossTurns(t *testing.T) {
	in := []provider.Message{
		zz4537Msg("human", "yes"),
		zz4537Assistant("proceeding with step 1"),
		zz4537Msg("human", "yes"),
		zz4537Assistant("proceeding with step 2"),
	}
	out := dedupeUserMsgs(in)
	if len(out) != 4 {
		t.Fatalf("human re-typed confirmation must survive: got %d msgs, want 4: %+v", len(out), out)
	}
	yes := 0
	for _, m := range out {
		if m.Role == "user" && len(m.Content) == 1 && m.Content[0].Text == "yes" {
			yes++
		}
	}
	if yes != 2 {
		t.Fatalf("both human 'yes' turns must be kept, got %d", yes)
	}
}

func TestIssue4537MachineReFireStillCollapses(t *testing.T) {
	in := []provider.Message{
		zz4537Msg("", "run the sweep"),
		zz4537Assistant("partial"),
		zz4537Msg("", "run the sweep"),
		zz4537Assistant("partial 2"),
		zz4537Msg("", "run the sweep"),
	}
	out := dedupeUserMsgs(in)
	sweep := 0
	for _, m := range out {
		if m.Role == "user" && len(m.Content) == 1 && m.Content[0].Text == "run the sweep" {
			sweep++
		}
	}
	if sweep != 1 {
		t.Fatalf("machine re-fire must collapse globally to 1, got %d", sweep)
	}
}

func TestIssue4537MixedOriginsIndependent(t *testing.T) {
	in := []provider.Message{
		zz4537Msg("", "continue"),
		zz4537Assistant("ok"),
		zz4537Msg("", "continue"),
		zz4537Assistant("ok2"),
		zz4537Msg("human", "continue"),
	}
	out := dedupeUserMsgs(in)
	total := 0
	human := 0
	for _, m := range out {
		if m.Role == "user" && len(m.Content) == 1 && m.Content[0].Text == "continue" {
			total++
			if m.Origin == "human" {
				human++
			}
		}
	}
	if total != 2 || human != 1 {
		t.Fatalf("mixed origins: want total=2 (1 collapsed machine + 1 human), got total=%d human=%d", total, human)
	}
}
