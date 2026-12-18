package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
)

func TestParseAgentLines(t *testing.T) {
	cases := []struct {
		line string
		want desktopParams
		kind string
	}{
		{"click @e3", desktopParams{Action: "click", Ref: "@e3"}, "click"},
		{"click 412 88", desktopParams{Action: "click", X: 412, Y: 88}, "click"},
		{`click "Save As"`, desktopParams{Action: "find_and_click", Text: "Save As"}, "click"},
		{"click Save", desktopParams{Action: "find_and_click", Text: "Save"}, "click"},
		{"double_click @e1", desktopParams{Action: "double_click", Ref: "@e1"}, "double_click"},
		{"right_click 10 20", desktopParams{Action: "right_click", X: 10, Y: 20}, "right_click"},
		{"move 1 2", desktopParams{Action: "move", X: 1, Y: 2}, "move"},
		{"drag 1 2 3 4", desktopParams{Action: "drag", X: 1, Y: 2, ToX: 3, ToY: 4}, "drag"},
		{"type hello world", desktopParams{Action: "type", Text: "hello world"}, "type"},
		{`type "quoted text"`, desktopParams{Action: "type", Text: "quoted text"}, "type"},
		{"press cmd+s", desktopParams{Action: "key_press", Text: "cmd+s"}, "press"},
		{"scroll up 5 at 30 40", desktopParams{Action: "scroll", Direction: "up", Amount: 5, X: 30, Y: 40}, "scroll"},
		{"scroll down", desktopParams{Action: "scroll", Direction: "down", Amount: 3}, "scroll"},
		{"scroll 2", desktopParams{Action: "scroll", Direction: "down", Amount: 2}, "scroll"},
		{"menu File > Save", desktopParams{Action: "menu_select", Text: "File > Save"}, "menu"},
	}
	for _, c := range cases {
		cmds, err := parseAgentLines(c.line)
		if err != nil || len(cmds) != 1 {
			t.Fatalf("%q: err=%v cmds=%d", c.line, err, len(cmds))
		}
		if got := cmds[0].Params; !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: got %+v want %+v", c.line, got, c.want)
		}
		if cmds[0].Kind != c.kind {
			t.Errorf("%q: kind %q want %q", c.line, cmds[0].Kind, c.kind)
		}
	}

	cmds, err := parseAgentLines("# comment\n\n```\nwait 9000\ndone saved the file\nnote hi\n```\n")
	if err != nil || len(cmds) != 3 {
		t.Fatalf("mixed answer: err=%v cmds=%d", err, len(cmds))
	}
	if cmds[0].Wait != 5*time.Second {
		t.Errorf("wait 9000 should clamp to 5s, got %s", cmds[0].Wait)
	}
	if cmds[1].Kind != "done" || cmds[1].Text != "saved the file" {
		t.Errorf("done line parsed wrong: %+v", cmds[1])
	}
	if cmds[2].Kind != "note" || cmds[2].Text != "hi" {
		t.Errorf("note line parsed wrong: %+v", cmds[2])
	}

	for _, bad := range []string{"click", "right_click Save", "move x", "drag 1 2 3", "type", "press", "wait slow", "fly away", "scroll at 1"} {
		if _, err := parseAgentLines(bad); err == nil {
			t.Errorf("%q should not parse", bad)
		}
	}

	many, err := parseAgentLines("note 1\nnote 2\nnote 3\nnote 4\nnote 5\nnote 6")
	if err != nil || len(many) != agentMaxPlanLines {
		t.Errorf("long answers are cut to %d lines, got %d (err %v)", agentMaxPlanLines, len(many), err)
	}
}

func TestInstantAgentCommands(t *testing.T) {
	cases := []struct {
		task string
		want []string
	}{
		{"scroll down", []string{"scroll down"}},
		{"Scroll Down 5", []string{"scroll down 5"}},
		{"scroll up 2", []string{"scroll up 2"}},
		{"reload", []string{"press cmd+r"}},
		{"Refresh the page please", nil},
		{"go back", []string{"press cmd+["}},
		{"close tab", []string{"press cmd+w"}},
		{"zoom in", []string{"press cmd+="}},
		{"page down", []string{"press pagedown"}},
		{"minimize", []string{"press cmd+m"}},
		{"find invoice", []string{"press cmd+f", "type invoice"}},
		{"find the file named report.txt and delete it", nil},
		{"find report.txt, then save it", nil},
		{"find the 删除 button", nil},
		{"find the quarterly invoice summary for the board meeting that was rescheduled", nil},
		{"scroll down and open the menu", nil},
		{"click Save", nil},
		{"", nil},
	}
	for _, c := range cases {
		cmds, ok := instantAgentCommands(c.task)
		if c.want == nil {
			if ok {
				t.Errorf("%q should go to the planner, got %v", c.task, cmds)
			}
			continue
		}
		if !ok || len(cmds) != len(c.want) {
			t.Errorf("%q: got ok=%v %d cmds, want %v", c.task, ok, len(cmds), c.want)
			continue
		}
		for i := range c.want {
			if cmds[i].Line != c.want[i] {
				t.Errorf("%q: line %d got %q want %q", c.task, i, cmds[i].Line, c.want[i])
			}
		}
	}
}

func repeatLines(line string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = line
	}
	return out
}

func repeatBools(v bool, n int) []bool {
	out := make([]bool, n)
	for i := range out {
		out[i] = v
	}
	return out
}

func TestAgentRepeatGuard(t *testing.T) {
	cases := []struct {
		name    string
		notes   []string
		changed []bool
		want    string
	}{
		{"fresh lines keep going", []string{"click @e1", "type hi", "press return"}, []bool{true, true, true}, ""},
		{"same line with change is fine once", []string{"click @e1", "click @e1"}, []bool{true, true}, ""},
		{"same line twice without change stops", []string{"click @e1", "click @e1"}, []bool{true, false}, `repeat guard: "click @e1" repeated with no screen change - stopping`},
		{"three identical lines with change keep going", []string{"press tab", "press tab", "press tab"}, []bool{true, true, true}, ""},
		{"eight identical lines with change stop", repeatLines("press tab", agentRepeatGuardProgressCap), repeatBools(true, agentRepeatGuardProgressCap), fmt.Sprintf(`repeat guard: "press tab" issued %d times in a row - stopping`, agentRepeatGuardProgressCap)},
		{"an intervening line resets", []string{"click @e1", "type a", "click @e1"}, []bool{false, true, false}, ""},
	}
	for _, c := range cases {
		var g agentRepeatGuard
		got := ""
		for i, line := range c.notes {
			if msg := g.note(line, c.changed[i]); msg != "" {
				got = msg
			}
		}
		if got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
		if c.want != "" && !g.stopped {
			t.Errorf("%s: guard should be marked stopped", c.name)
		}
	}
}

// plannerText returns the user prompt of a planner call.
func plannerText(msgs []provider.Message) string {
	if len(msgs) == 0 {
		return ""
	}
	blocks := msgs[len(msgs)-1].Content
	if len(blocks) == 0 {
		return ""
	}
	return blocks[len(blocks)-1].Text
}

// agentTestTool builds a screen_agent whose desktop and model are fakes:
// observations come from obs, probes from probe, the planner answers with
// replies in order (then "done"). The counters let tests assert what ran.
type agentTestTool struct {
	ScreenAgentTool
	calls    *int
	prompts  *[]string
	obsCalls *int
	obs      func(context.Context, desktopParams) (Result, error)
	probe    func(context.Context) ([]uint8, int, int, bool)
	sleeps   *int
	// verifyReplies scripts the done verifier's answers (default VERIFIED);
	// verifyCalls counts verifier chats, which never consume planner replies.
	verifyReplies []string
	verifyCalls   *int
}

func newAgentTestTool(replies ...string) *agentTestTool {
	calls, obsCalls, sleeps, verifyCalls := 0, 0, 0, 0
	prompts := []string{}
	tt := &agentTestTool{
		calls: &calls, prompts: &prompts, obsCalls: &obsCalls, sleeps: &sleeps, verifyCalls: &verifyCalls,
		obs: func(context.Context, desktopParams) (Result, error) {
			return Result{Content: "Observed 120ms after observe\n@e1 button Save\n@e2 field"}, nil
		},
		probe: func(context.Context) ([]uint8, int, int, bool) {
			return make([]uint8, 96*60), 1368, 2432, true
		},
	}
	tt.Provider = &fakeLLMProvider{name: "f"}
	tt.observeFn = func(ctx context.Context, p desktopParams) (Result, error) {
		*tt.obsCalls++
		return tt.obs(ctx, p)
	}
	tt.probeFn = func(ctx context.Context) ([]uint8, int, int, bool) { return tt.probe(ctx) }
	tt.chatFn = func(ctx context.Context, _ provider.Provider, msgs []provider.Message) (string, error) {
		if isVerifierChat(msgs) {
			*tt.verifyCalls++
			if len(tt.verifyReplies) > 0 {
				answer := tt.verifyReplies[0]
				tt.verifyReplies = tt.verifyReplies[1:]
				return answer, nil
			}
			return "VERIFIED\nthe observation shows the result", nil
		}
		*tt.prompts = append(*tt.prompts, plannerText(msgs))
		*tt.calls++
		if *tt.calls > len(replies) {
			return "done", nil
		}
		return replies[*tt.calls-1], nil
	}
	tt.sleepFn = func(ctx context.Context, d time.Duration) error {
		*tt.sleeps++
		return nil
	}
	return tt
}

// isVerifierChat recognises the done verifier's request by its system prompt.
func isVerifierChat(msgs []provider.Message) bool {
	for _, m := range msgs {
		if m.Role != "system" {
			continue
		}
		for _, b := range m.Content {
			if b.Text == agentVerifierSystem {
				return true
			}
		}
	}
	return false
}

// TestScreenAgentDoneVerification: a claimed completion that the observation
// does not support goes back to the planner with the evidence; a verified one
// ends the run.
func TestScreenAgentDoneVerification(t *testing.T) {
	tool := newAgentTestTool("click @e1", "done clicked three times", "click @e1", "done clicked three times")
	tool.verifyReplies = []string{"INCOMPLETE\nthe counter reads 2, not 3"}
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"task":"click + three times","dry_run":true,"max_steps":10}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Content, "done rejected") || *tool.verifyCalls != 0 {
		t.Fatalf("dry_run must not verify: verifyCalls=%d %q", *tool.verifyCalls, res.Content)
	}

	tool = newAgentTestTool("click @e1", "done clicked three times", "click @e1", "done clicked three times")
	tool.verifyReplies = []string{"INCOMPLETE\nthe counter reads 2, not 3"}
	tool.obs = func(context.Context, desktopParams) (Result, error) {
		return Result{Content: "Observed\n@e1 button +\nstatictext 2"}, nil
	}
	res, err = tool.Execute(context.Background(), json.RawMessage(`{"task":"click + three times","max_steps":10}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "(done rejected: the counter reads 2, not 3)") {
		t.Fatalf("the rejected claim must be in the transcript: %q", res.Content)
	}
	if !strings.Contains(res.Content, "status: done") || *tool.calls != 4 || *tool.verifyCalls != 2 {
		t.Fatalf("want reject, replan, then a verified done: calls=%d verifyCalls=%d %q", *tool.calls, *tool.verifyCalls, res.Content)
	}
}

// TestScreenAgentDoneVerificationBounded: after agentMaxDoneChecks rejections
// the next claim ends the run without another verifier call.
func TestScreenAgentDoneVerificationBounded(t *testing.T) {
	tool := newAgentTestTool("done", "done", "done")
	tool.verifyReplies = []string{"INCOMPLETE\nno", "INCOMPLETE\nstill no"}
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"task":"x","max_steps":10}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "status: done") || *tool.verifyCalls != agentMaxDoneChecks {
		t.Fatalf("want %d verifier calls then acceptance: calls=%d %q", agentMaxDoneChecks, *tool.verifyCalls, res.Content)
	}
}

func TestScreenAgentPlannerDone(t *testing.T) {
	tool := newAgentTestTool("done nothing to do")
	tool.obs = func(ctx context.Context, p desktopParams) (Result, error) {
		if p.Action != "observe" || p.Annotate == nil || *p.Annotate {
			t.Errorf("planner observations must be unannotated observe calls, got %+v", p)
		}
		return Result{Content: "Observed 120ms after observe\n@e1 button Save\n@e2 field"}, nil
	}
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"task":"check the dialog"}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || !strings.Contains(res.Content, "status: done - nothing to do") {
		t.Fatalf("got %+v", res)
	}
	if !strings.Contains(res.Content, "stats: 1 planner calls, 0 command lines") {
		t.Errorf("stats line wrong: %q", res.Content)
	}
	if !strings.Contains(res.Content, "final observation:") {
		t.Errorf("final observation missing: %q", res.Content)
	}
	if *tool.obsCalls != 2 {
		t.Errorf("observe calls = %d, want 2 (planning + final)", *tool.obsCalls)
	}
	if len(*tool.prompts) != 1 || !strings.Contains((*tool.prompts)[0], "Task: check the dialog") {
		t.Errorf("planner prompt wrong: %v", *tool.prompts)
	}
}

func TestScreenAgentDryRunPlan(t *testing.T) {
	tool := newAgentTestTool("click 10 20\ntype hello\nwait 300", "done")
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"task":"fill the field","dry_run":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "status: done") {
		t.Fatalf("got %q", res.Content)
	}
	for _, want := range []string{"1. click 10 20 (", "dry_run: ", "2. type hello (", "3. wait 300 ("} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("transcript lacks %q: %q", want, res.Content)
		}
	}
	if strings.Contains(res.Content, "final observation:") {
		t.Errorf("dry_run must not capture a final frame: %q", res.Content)
	}
	if *tool.obsCalls != 2 {
		t.Errorf("dry_run observes too (start + after the batch; no final frame), observe calls = %d, want 2", *tool.obsCalls)
	}
	for _, want := range []string{"gate: would run (no confirmation needed)", "planned "} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("dry_run transcript lacks %q: %q", want, res.Content)
		}
	}
	if *tool.sleeps != 1 {
		t.Errorf("wait line slept %d times, want 1", *tool.sleeps)
	}
	if len(*tool.prompts) != 2 || !strings.Contains((*tool.prompts)[1], "- 1. click 10 20") {
		t.Errorf("planner prompts wrong: %v", *tool.prompts)
	}
}

func TestScreenAgentGateBlocks(t *testing.T) {
	tool := newAgentTestTool("press cmd+q")
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"task":"close everything"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "stopped: blocked by the safety gate - key combo \"cmd+q\" quits") {
		t.Fatalf("got %q", res.Content)
	}
	if *tool.calls != 1 {
		t.Errorf("a gate refusal must end the run, planner was called %d times", *tool.calls)
	}
}

// TestScreenAgentHonorsToolGate: every command the planner issues is asked
// through the caller's gate (WithToolGate - the agent's refusal ledger), as a
// direct desktop_control call would be; a refused command ends the run before
// desktop_control runs it, and the rest of the plan never reaches the gate.
func TestScreenAgentHonorsToolGate(t *testing.T) {
	tool := newAgentTestTool("type rm -rf ~/Documents\npress return", "done")
	var asked []string
	ctx := WithToolGate(context.Background(), func(name string, args json.RawMessage) string {
		asked = append(asked, name)
		if strings.Contains(string(args), "rm -rf") {
			return "blocked by a refusal rule the user set in this session (rule 1): \"never delete Documents\".\nThe user refused this and it holds until they lift it."
		}
		return ""
	})
	res, err := tool.Execute(ctx, json.RawMessage(`{"task":"clean the Documents folder","dry_run":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "stopped: blocked by the tool gate - blocked by a refusal rule the user set in this session") {
		t.Fatalf("gate refusal not reported as the stop reason: %q", res.Content)
	}
	if !strings.Contains(res.Content, "1. type rm -rf ~/Documents rejected: blocked by a refusal rule") {
		t.Errorf("transcript lacks the rejected command: %q", res.Content)
	}
	if len(asked) != 1 || asked[0] != "desktop_control" {
		t.Errorf("gate asked %v, want exactly [desktop_control] (the plan stops at the refusal)", asked)
	}
	if strings.Contains(res.Content, "2. press return") {
		t.Errorf("the command after the refusal ran: %q", res.Content)
	}
}

// TestScreenAgentConfirmCoversOneRiskyCommand: confirm_risky lets exactly one
// risky command through per run. A second risky command in the same plan is
// flagged in a dry run and stops a real run instead of inheriting the
// confirmation.
func TestScreenAgentConfirmCoversOneRiskyCommand(t *testing.T) {
	tool := newAgentTestTool("press cmd+q\nmenu File > Move to Trash", "done")
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"task":"clean up and close","confirm_risky":true,"dry_run":true}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"status: done",
		"1. press cmd+q (",
		"2. menu File > Move to Trash (",
		`one confirmation covers one risky command: "press cmd+q" used it, menu File > Move to Trash would need its own call`,
	} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("dry_run transcript lacks %q: %q", want, res.Content)
		}
	}

	// Real run: the second risky command stops before desktop_control sees it.
	// The cancelled ctx is a guard for a regression of the narrowing: every
	// platform handler then fails on it before posting anything.
	r := &agentRun{tool: ScreenAgentTool{}, confirm: true, confirmSpent: true, confirmedLine: "close_window"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cmd := agentCommand{Kind: "action", Line: "quit_app Notes", Params: desktopParams{Action: "quit_app", Text: "Notes"}}
	if !r.exec(ctx, cmd) {
		t.Fatal("a second risky command must stop the run")
	}
	if !strings.Contains(r.stop, "needs confirm_risky - one confirmation covers one risky command (close_window used it)") {
		t.Errorf("stop reason %q does not say the confirmation was spent", r.stop)
	}
	// The first risky command of a run is the one the confirmation covers.
	first := &agentRun{tool: ScreenAgentTool{}, confirm: true, dryRun: true}
	if first.exec(context.Background(), agentCommand{Kind: "action", Line: "close_window", Params: desktopParams{Action: "close_window"}}) {
		t.Fatalf("the first risky command stopped the run: %q", first.stop)
	}
	if !first.confirmSpent || first.confirmedLine != "close_window" {
		t.Errorf("confirmation not recorded as spent by close_window: spent=%v line=%q", first.confirmSpent, first.confirmedLine)
	}
	// Without confirm_risky nothing changes: the gate inside desktop_control refuses.
	unconfirmed := &agentRun{tool: ScreenAgentTool{}}
	if !unconfirmed.exec(context.Background(), agentCommand{Kind: "action", Line: "close_window", Params: desktopParams{Action: "close_window"}}) {
		t.Fatal("close_window without confirm_risky must be refused")
	}
	if !strings.Contains(unconfirmed.stop, "blocked by the safety gate") {
		t.Errorf("stop reason %q", unconfirmed.stop)
	}
}

func TestScreenAgentRepeatGuardStops(t *testing.T) {
	tool := newAgentTestTool("click 10 20", "click 10 20", "click 10 20")
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"task":"keep clicking","dry_run":true,"max_steps":10}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, `repeat guard: "click 10 20" repeated with no screen change - stopping`) {
		t.Fatalf("got %q", res.Content)
	}
	if *tool.calls != 2 {
		t.Errorf("guard should stop on the second identical line, planner called %d times", *tool.calls)
	}
}

func TestScreenAgentReplanWatch(t *testing.T) {
	tool := newAgentTestTool("click 10 20", "click 10 20", "done")
	probes := 0
	tool.probe = func(ctx context.Context) ([]uint8, int, int, bool) {
		probes++
		// The first probe is the baseline; the second one sees a very
		// different screen (the planner was slow), afterwards it is stable.
		thumb := make([]uint8, 96*60)
		if probes >= 2 {
			for i := range thumb {
				thumb[i] = 255
			}
		}
		return thumb, 1368, 2432, true
	}
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"task":"click it","dry_run":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "replan watch: screen changed while planning") {
		t.Fatalf("got %q", res.Content)
	}
	if !strings.Contains(res.Content, "status: done") || *tool.calls != 3 {
		t.Errorf("want a replan, the fresh plan, then done; got calls=%d: %q", *tool.calls, res.Content)
	}
	if !strings.Contains(res.Content, "1. click 10 20 (") {
		t.Errorf("the fresh plan must run after the replan: %q", res.Content)
	}
	if strings.Index(res.Content, "1. click 10 20") < strings.Index(res.Content, "replan watch") {
		t.Errorf("the stale plan ran before the replan: %q", res.Content)
	}
}

func TestScreenAgentMaxStepsAndBadAnswers(t *testing.T) {
	tool := newAgentTestTool("this is prose", "still prose", "done")
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"task":"do it","dry_run":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "status: done") || *tool.calls != 3 {
		t.Fatalf("malformed answers should cost a round, not the run: calls=%d %q", *tool.calls, res.Content)
	}
	for _, want := range []string{"planner answer ignored: line \"this is prose\": unknown verb \"this\""} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("transcript lacks %q: %q", want, res.Content)
		}
	}

	tool = newAgentTestTool("note working", "note working", "note working")
	res, err = tool.Execute(context.Background(), json.RawMessage(`{"task":"never ends","dry_run":true,"max_steps":2}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "status: max_steps 2 reached") || *tool.calls != 2 {
		t.Errorf("max_steps must bound the loop: calls=%d %q", *tool.calls, res.Content)
	}
}

func TestScreenAgentBusyScreenExecutesAnyway(t *testing.T) {
	// A screen that never settles (streaming terminal, video) must not leave
	// the task undone: after agentMaxReplans re-observations the plan runs
	// against the latest observation.
	tool := newAgentTestTool("click 10 20", "click 10 20", "click 10 20", "click 10 20", "done")
	probes := 0
	tool.probe = func(ctx context.Context) ([]uint8, int, int, bool) {
		probes++
		thumb := make([]uint8, 96*60)
		if probes%2 == 0 { // a big swing every other probe: the screen never settles
			for i := range thumb {
				thumb[i] = 255
			}
		}
		return thumb, 1368, 2432, true
	}
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"task":"click it","dry_run":true,"max_steps":3}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "the screen kept changing while planning (3 times) - executing the plan against the latest observation") {
		t.Fatalf("got %q", res.Content)
	}
	if !strings.Contains(res.Content, "1. click 10 20 (") || !strings.Contains(res.Content, "status: done") {
		t.Errorf("the plan should run after the budget is spent: %q", res.Content)
	}
	// The budget resets after each executed round, so the next round (which
	// only says done) spends it once more before finishing.
	if n := strings.Count(res.Content, "- re-observing"); n != 2*agentMaxReplans {
		t.Errorf("re-observations = %d, want %d", n, 2*agentMaxReplans)
	}
	if n := strings.Count(res.Content, "executing the plan against the latest observation"); n != 2 {
		t.Errorf("budget-spent notes = %d, want 2", n)
	}
}

func TestScreenAgentInstant(t *testing.T) {
	tool := newAgentTestTool()
	tool.chatFn = func(ctx context.Context, _ provider.Provider, msgs []provider.Message) (string, error) {
		t.Fatalf("instant grammar must not call the planner")
		return "", nil
	}
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"task":"scroll down 5","dry_run":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Content, "instant grammar (no planner call): done") || !strings.Contains(res.Content, "1. scroll down 5 (") {
		t.Fatalf("got %q", res.Content)
	}
	if !strings.Contains(res.Content, "stats: 0 planner calls") {
		t.Errorf("instant run reported planner calls: %q", res.Content)
	}
	if res, _ = tool.Execute(context.Background(), json.RawMessage(`{"task":"  "}`)); !res.IsError {
		t.Errorf("empty task should be an error, got %+v", res)
	}
}
