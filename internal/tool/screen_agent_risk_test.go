package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

func TestParseAgentRisk(t *testing.T) {
	cases := []struct {
		name   string
		out    string
		score  int
		reason string
		wantOK bool
	}{
		{"plain json", `{"risk": 5, "reason": "deletes files"}`, 5, "deletes files", true},
		{"fenced", "```json\n{\"risk\": 4}\n```", 4, "model risk 4/5", true},
		{"prose around", `Sure! {"risk":2,"reason":"opens a tab"} hope it helps`, 2, "opens a tab", true},
		{"string score", `{"risk":"3","reason":"x"}`, 3, "x", true},
		{"out of range", `{"risk":6}`, 0, "", false},
		{"no json", "looks fine", 0, "", false},
	}
	for _, c := range cases {
		score, reason, ok := parseAgentRisk(c.out)
		if ok != c.wantOK || score != c.score || reason != c.reason {
			t.Errorf("%s: got (%d, %q, %v) want (%d, %q, %v)", c.name, score, reason, ok, c.score, c.reason, c.wantOK)
		}
	}
}

func TestAgentScored(t *testing.T) {
	resetDesktopRefs()
	defer resetDesktopRefs()
	storeDesktopRefs([]desktopElement{
		{Ref: "@e1", Role: "textfield", Label: "Search", X: 0, Y: 0, W: 100, H: 20},
		{Ref: "@e2", Role: "button", Label: "Delete", X: 0, Y: 40, W: 100, H: 20},
	})
	cases := []struct {
		name string
		line string
		want bool
	}{
		{"move", "move 1 2", false},
		{"wait", "wait 300", false},
		{"note", "note hi", false},
		{"click", "click @e2", true},
		{"press", "press cmd+s", true},
		{"menu", "menu File > Save", true},
		{"type into a text field", "type hello world", true}, // no ref: scored
		{"multiline type", "type line one", true},
	}
	for _, c := range cases {
		cmds, err := parseAgentLines(c.line)
		if err != nil || len(cmds) != 1 {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := agentScored(cmds[0]); got != c.want {
			t.Errorf("%s: scored=%v want %v", c.name, got, c.want)
		}
	}
	// The fast path: a short single-line type whose ref resolves to a text field
	// (storeDesktopRefs numbers them @d1.. in order: @d1 text field, @d2 button).
	cmd := agentCommand{Kind: "type", Line: "type hello", Params: desktopParams{Action: "type", Text: "hello", Ref: "@d1"}}
	if agentScored(cmd) {
		t.Errorf("clean text field type should take the fast path")
	}
	cmd.Params.Text = "line one\nline two"
	if !agentScored(cmd) {
		t.Errorf("multiline type into a text field is still scored")
	}
	cmd.Params.Text = strings.Repeat("x", 81)
	if !agentScored(cmd) {
		t.Errorf("long type is still scored")
	}
	cmd.Params.Text = "hello"
	cmd.Params.Ref = "@d2"
	if !agentScored(cmd) {
		t.Errorf("type into a button ref is scored")
	}
}

// riskTestTool routes the chat seam by system prompt: the scorer and the
// replan decider answer from scoreReply / decideReply, the planner from the
// scripted replies.
type riskTestTool struct {
	*agentTestTool
	scoreReply  string
	decideReply string
	scoreCalls  *int
	decideCalls *int
}

func newRiskTestTool(replies ...string) *riskTestTool {
	scoreCalls, decideCalls := 0, 0
	tt := &riskTestTool{agentTestTool: newAgentTestTool(replies...), scoreCalls: &scoreCalls, decideCalls: &decideCalls}
	tt.chatFn = func(ctx context.Context, _ provider.Provider, msgs []provider.Message) (string, error) {
		sys := systemText(msgs)
		switch {
		case strings.Contains(sys, "safety scorer"):
			*tt.scoreCalls++
			if tt.scoreReply == "TIMEOUT" {
				<-ctx.Done()
				return "", ctx.Err()
			}
			return tt.scoreReply, nil
		case strings.Contains(sys, "still applies"):
			*tt.decideCalls++
			return tt.decideReply, nil
		}
		*tt.prompts = append(*tt.prompts, plannerText(msgs))
		*tt.calls++
		if *tt.calls > len(replies) {
			return "done", nil
		}
		return replies[*tt.calls-1], nil
	}
	return tt
}

func systemText(msgs []provider.Message) string {
	if len(msgs) == 0 {
		return ""
	}
	blocks := msgs[0].Content
	if len(blocks) == 0 {
		return ""
	}
	return blocks[0].Text
}

func TestScreenAgentModelRiskStopsRun(t *testing.T) {
	tool := newRiskTestTool("click 10 20", "done")
	tool.scoreReply = `{"risk": 5, "reason": "the Save button overwrites the file"}`
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"task":"save it","dry_run":true,"fast_model":"fast-1","risk_timeout_ms":2000}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "risk 5/5: would require confirm_risky - the Save button overwrites the file") {
		t.Fatalf("dry_run should preview the model verdict: %q", res.Content)
	}
	if !strings.Contains(res.Content, "status: done") || *tool.scoreCalls != 1 {
		t.Errorf("dry_run continues to the preview: calls=%d %q", *tool.scoreCalls, res.Content)
	}

	// Without confirm_risky a live run stops before anything is posted.
	tool = newRiskTestTool("click 10 20", "done")
	tool.scoreReply = `{"risk": 4, "reason": "submits the form"}`
	res, err = tool.Execute(context.Background(), json.RawMessage(`{"task":"submit","fast_model":"fast-1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "stopped: needs confirm_risky - submits the form") || !strings.Contains(res.Content, "needs confirm_risky (risk 4/5)") {
		t.Fatalf("got %q", res.Content)
	}

	// With confirm_risky the action runs and the transcript says it was confirmed.
	tool = newRiskTestTool("click 10 20", "done")
	tool.scoreReply = `{"risk": 4, "reason": "submits the form"}`
	res, err = tool.Execute(context.Background(), json.RawMessage(`{"task":"submit","dry_run":true,"confirm_risky":true,"fast_model":"fast-1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "confirmed (risk 4/5): click 10 20 - submits the form") || !strings.Contains(res.Content, "1. click 10 20 (") {
		t.Fatalf("got %q", res.Content)
	}

	// A low score changes nothing.
	tool = newRiskTestTool("click 10 20", "done")
	tool.scoreReply = `{"risk": 1, "reason": "navigation"}`
	res, err = tool.Execute(context.Background(), json.RawMessage(`{"task":"open a tab","dry_run":true,"fast_model":"fast-1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Content, "risk ") || !strings.Contains(res.Content, "status: done") {
		t.Fatalf("got %q", res.Content)
	}
	// Unscored lines never reach the scorer.
	if *tool.scoreCalls != 1 {
		t.Errorf("scorer calls = %d, want 1 (only the click)", *tool.scoreCalls)
	}
}

func TestScreenAgentModelRiskFallbacks(t *testing.T) {
	// A timed-out scorer falls back to the offline heuristic (nothing risky here).
	tool := newRiskTestTool("click 10 20", "done")
	tool.scoreReply = "TIMEOUT"
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"task":"click","dry_run":true,"fast_model":"fast-1","risk_timeout_ms":50}`))
	if err != nil || !strings.Contains(res.Content, "status: done") || strings.Contains(res.Content, "would require confirm_risky") {
		t.Fatalf("timeout fallback: err=%v %q", err, res.Content)
	}
	// An unusable answer falls back too.
	tool = newRiskTestTool("click 10 20", "done")
	tool.scoreReply = "no idea"
	res, _ = tool.Execute(context.Background(), json.RawMessage(`{"task":"click","dry_run":true,"fast_model":"fast-1"}`))
	if !strings.Contains(res.Content, "status: done") {
		t.Fatalf("garbage fallback: %q", res.Content)
	}
	// Without fast_model the layer is off: the scorer is never called, and the
	// offline gate inside desktop_control is the only judge.
	tool = newRiskTestTool("press cmd+q", "done")
	res, _ = tool.Execute(context.Background(), json.RawMessage(`{"task":"quit"}`))
	if !strings.Contains(res.Content, "stopped: blocked by the safety gate - key combo") || *tool.scoreCalls != 0 {
		t.Fatalf("layer off: score calls=%d %q", *tool.scoreCalls, res.Content)
	}
}

func TestScreenAgentDeciderKeepsPlan(t *testing.T) {
	tool := newRiskTestTool("click 10 20", "done")
	tool.decideReply = `{"replan": false}`
	probes := 0
	tool.probe = func(ctx context.Context) ([]uint8, int, int, bool) {
		probes++
		thumb := make([]uint8, 96*60)
		if probes >= 2 {
			for i := range thumb {
				thumb[i] = 255
			}
		}
		return thumb, 1368, 2432, true
	}
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"task":"click it","dry_run":true,"fast_model":"fast-1"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "fast model kept the plan") || strings.Contains(res.Content, "re-observing") {
		t.Fatalf("got %q", res.Content)
	}
	if *tool.calls != 2 || *tool.decideCalls != 1 || !strings.Contains(res.Content, "1. click 10 20 (") {
		t.Errorf("the plan should run without a replan: calls=%d decide=%d %q", *tool.calls, *tool.decideCalls, res.Content)
	}
	// A replan verdict (and a broken answer) still re-observes.
	tool = newRiskTestTool("click 10 20", "done")
	tool.decideReply = "not json"
	probes = 0
	tool.probe = func(ctx context.Context) ([]uint8, int, int, bool) {
		probes++
		thumb := make([]uint8, 96*60)
		if probes >= 2 {
			for i := range thumb {
				thumb[i] = 255
			}
		}
		return thumb, 1368, 2432, true
	}
	res, _ = tool.Execute(context.Background(), json.RawMessage(`{"task":"click it","dry_run":true,"fast_model":"fast-1"}`))
	if !strings.Contains(res.Content, "re-observing") {
		t.Fatalf("got %q", res.Content)
	}
}

func TestScreenAgentIncludeFrame(t *testing.T) {
	tool := newAgentTestTool("done")
	tool.obs = func(ctx context.Context, p desktopParams) (Result, error) {
		if p.Annotate == nil || !*p.Annotate || p.MaxWidth != agentFrameMaxWidth {
			t.Errorf("include_frame wants an annotated, capped frame, got %+v", p)
		}
		return Result{Content: "Observed 0ms after observe", Images: []ResultImage{{MIME: "image/jpeg", Base64: "aGk=", Width: 1280, Height: 800}}}, nil
	}
	var gotBlocks []provider.ContentBlock
	tool.chatFn = func(ctx context.Context, _ provider.Provider, msgs []provider.Message) (string, error) {
		gotBlocks = msgs[len(msgs)-1].Content
		return "done", nil
	}
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"task":"look","include_frame":true,"dry_run":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(gotBlocks) != 2 || gotBlocks[1].Type != "image" || gotBlocks[1].ImageData != "aGk=" || gotBlocks[1].ImageMIME != "image/jpeg" {
		t.Fatalf("planner did not get the frame: %+v", gotBlocks)
	}
	if !strings.Contains(gotBlocks[0].Text, "The annotated frame is attached") {
		t.Errorf("prompt lacks the frame note: %q", gotBlocks[0].Text)
	}
	if len(res.Images) != 1 {
		t.Errorf("the final result should carry the frame image, got %d", len(res.Images))
	}
	// Without include_frame nothing changes: unannotated, text only.
	tool = newAgentTestTool("done")
	tool.obs = func(ctx context.Context, p desktopParams) (Result, error) {
		if p.Annotate == nil || *p.Annotate {
			t.Errorf("default observations stay unannotated, got %+v", p)
		}
		return Result{Content: "Observed", Images: []ResultImage{{MIME: "image/jpeg", Base64: "aGk="}}}, nil
	}
	gotBlocks = nil
	tool.chatFn = func(ctx context.Context, _ provider.Provider, msgs []provider.Message) (string, error) {
		gotBlocks = msgs[len(msgs)-1].Content
		return "done", nil
	}
	_, _ = tool.Execute(context.Background(), json.RawMessage(`{"task":"look","dry_run":true}`))
	if len(gotBlocks) != 1 || gotBlocks[0].Type != "text" {
		t.Fatalf("no frame expected without include_frame: %+v", gotBlocks)
	}
}
