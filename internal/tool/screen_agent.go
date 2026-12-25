package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/screen"
)

// ScreenAgentTool is the bounded GUI planner loop of M4
// (docs/design/screen-control-go.md): observe -> plan (model) -> gate ->
// execute -> settle, repeated until the planner says done, a guard stops the
// run, or max_steps is reached. Every action goes through desktop_control, so
// the deny gate, confirm_risky, dry_run, change-driven settle, held state and
// the cancel kill switch apply unchanged; this tool only decides what the
// next action is.
type ScreenAgentTool struct {
	Provider       provider.Provider
	ProviderGetter func() provider.Provider
	// FastModel is the planner model (a cheap, fast one); "" uses the
	// provider's current model. The caller may override it per call.
	FastModel  string
	WorkingDir string
	// OnUsage receives the token usage of every nested model call - each
	// planner round, the done verifier, the fast-model risk score and the
	// replan decision - so /cost and the session totals count a run's inner
	// calls (#6285 review: chat() streams them and nothing else reads that
	// stream, so the usage was dropped). Same callback shape as
	// SpawnAgentTool / SkillTool / UseNamedAgentTool; nil = nobody listens.
	OnUsage func(provider.TokenUsage)

	// Seams for tests; nil means the real thing.
	observeFn func(ctx context.Context, p desktopParams) (Result, error)
	probeFn   func(ctx context.Context) ([]uint8, int, int, bool)
	chatFn    func(ctx context.Context, p provider.Provider, msgs []provider.Message) (string, error)
	sleepFn   func(ctx context.Context, d time.Duration) error
}

const (
	agentDefaultSteps = 12
	agentMaxSteps     = 40
	// agentMaxReplans bounds how often the loop may re-observe without acting
	// because the screen changed while the planner was thinking (a video or a
	// busy app would otherwise burn the whole budget).
	agentMaxReplans = 3
	// agentReplanRectShare is the changed-rectangle share of the screen above
	// which a change during planning counts as "unexpected" and forces a
	// replan; a blinking caret or a clock is far below it.
	agentReplanRectShare = 0.15
	// agentFrameMaxWidth caps the frame attached for a vision planner
	// (include_frame); the full-resolution display is far too many tokens.
	agentFrameMaxWidth = 1280
)

func (t ScreenAgentTool) Name() string { return "screen_agent" }

func (t ScreenAgentTool) Clone() Tool {
	return &ScreenAgentTool{
		Provider: t.Provider, ProviderGetter: t.ProviderGetter,
		FastModel: t.FastModel, WorkingDir: t.WorkingDir, OnUsage: t.OnUsage,
		observeFn: t.observeFn, probeFn: t.probeFn, chatFn: t.chatFn, sleepFn: t.sleepFn,
	}
}

func (t ScreenAgentTool) Description() string {
	return "Run a bounded GUI planner loop on the desktop (macOS first): one call observes the screen (header + numbered element table), asks a model for the next line commands, executes them through desktop_control (deny gate, confirm_risky, dry_run, settle and held state all apply), settles, re-observes and repeats until the planner says done (checked against the observation by verify_done), the repeat guard or the safety gate stops it, or max_steps is reached. " +
		"Line grammar the planner uses: click <@ref|x y|\"label\"> / double_click / right_click / move x y / drag x1 y1 x2 y2 / type <text> / press <key> / scroll <up|down> [n] [at x y] / menu <Menu > Item> / wait <ms> / note <text> / done <summary>. " +
		"Simple tasks (scroll down, page down, reload, back, new tab, close tab, next tab, zoom in/out, find <text>, minimize, fullscreen) run instantly without a model call. " +
		"Returns a transcript with per-step timings and the final observation (annotated frame). dry_run observes the screen but previews every action without posting anything; destructive actions are refused unless confirm_risky=true. " +
		"fast_model adds the model risk layer: a cheap fast model scores every planned action 1..5 (risk_timeout_ms budget, default 400; the offline heuristic is the floor and the fallback) and decides whether a screen change during planning invalidates the plan; include_frame attaches the annotated observation to the planner prompt for vision-capable models. " +
		"Nothing is hidden from you: read the transcript before assuming the task worked."
}

func (t ScreenAgentTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "task": {
      "type": "string",
      "description": "The GUI task in one sentence, e.g. 'open the File menu and choose Save' or 'scroll down 5 lines'."
    },
    "max_steps": {
      "type": "integer",
      "description": "Planner rounds before the loop stops (default 12, max 40)."
    },
    "dry_run": {
      "type": "boolean",
      "description": "Observe the screen but preview every planned action (gate verdict + event plan) without posting anything. Default false."
    },
    "confirm_risky": {
      "type": "boolean",
      "description": "Confirm always-confirm actions (irreversible targets, multiline type, send shortcuts) after checking with the user. Denied actions stay denied. One confirmation covers ONE risky command: a second risky command in the same run stops it and needs its own call."
    },
    "model": {
      "type": "string",
      "description": "Optional planner model on the current endpoint (a cheap fast model is enough). Defaults to the session's fast model or the main model."
    },
    "fast_model": {
      "type": "string",
      "description": "Optional cheap fast model for the safety layer: scores every planned action 1..5 (4+ needs confirm_risky; the offline heuristic stays the floor and the fallback) and decides whether a screen change during planning invalidates the plan. Off by default."
    },
    "risk_timeout_ms": {
      "type": "integer",
      "description": "Budget per fast_model call (default 400 ms; API models usually need 2000+). On timeout the offline heuristic decides."
    },
    "include_frame": {
      "type": "boolean",
      "description": "Attach the annotated observation frame (refs drawn, max 1280 px) to the planner prompt. Only for vision-capable planner models. Default false."
    },
    "verify_done": {
      "type": "boolean",
      "description": "Default true. When the planner claims the task is done, the fast_model (else the planner model) checks the observation for the result first; an unsupported claim is sent back to the planner with the evidence (at most twice per run)."
    }
  },
  "required": ["task"]
}`)
}

type screenAgentParams struct {
	Task          string `json:"task"`
	MaxSteps      int    `json:"max_steps"`
	DryRun        bool   `json:"dry_run"`
	ConfirmRisky  bool   `json:"confirm_risky"`
	Model         string `json:"model"`
	FastModel     string `json:"fast_model"`
	RiskTimeoutMs int    `json:"risk_timeout_ms"`
	IncludeFrame  bool   `json:"include_frame"`
	// VerifyDone (default on) sends a claimed completion back to the planner
	// when the fast model finds the observation does not show the result.
	VerifyDone *bool `json:"verify_done"`
}

func (t ScreenAgentTool) currentProvider() provider.Provider {
	if t.ProviderGetter != nil {
		return t.ProviderGetter()
	}
	return t.Provider
}

// agentRun is the state of one Execute call.
type agentRun struct {
	tool     ScreenAgentTool
	task     string
	maxSteps int
	dryRun   bool
	confirm  bool
	// confirmSpent / confirmedLine: the caller's confirmation lets exactly one
	// risky command through per run (the planner is told which one used it).
	confirmSpent  bool
	confirmedLine string
	model         string
	steps         []string // transcript lines, one per executed command
	notes         []string
	images        []ResultImage
	guard         agentRepeatGuard
	modelCalls    int
	stop          string
	summary       string
	// lastObs is the observation text fed to the planner.
	lastObs string
	// fast is the cheap model behind the risk layer (nil = layer off).
	fast       provider.Provider
	riskBudget time.Duration
	// frames (include_frame) attaches the annotated observation to the
	// planner prompt; lastFrame is the most recent one.
	frames    bool
	lastFrame *ResultImage
	// verify runs the done check; doneChecks bounds how often a claimed
	// completion may be sent back to the planner.
	verify bool
	// dumpDir (GGCODE_SCREEN_AGENT_DUMP) receives every observation and
	// planner answer of the run: the returned transcript only carries the
	// last observation, which is not enough to diagnose a failed eval task.
	dumpDir    string
	doneChecks int
}

func (t ScreenAgentTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	var in screenAgentParams
	if err := json.Unmarshal(input, &in); err != nil {
		return Result{}, fmt.Errorf("parse params: %w", err)
	}
	task := strings.TrimSpace(in.Task)
	if task == "" {
		return Result{IsError: true, Content: "screen_agent needs a task"}, nil
	}
	steps := in.MaxSteps
	if steps <= 0 {
		steps = agentDefaultSteps
	}
	if steps > agentMaxSteps {
		steps = agentMaxSteps
	}
	model := in.Model
	if model == "" {
		model = t.FastModel
	}
	r := &agentRun{tool: t, task: task, maxSteps: steps, dryRun: in.DryRun, confirm: in.ConfirmRisky, model: model}
	if in.FastModel != "" {
		if p := t.currentProvider(); p != nil {
			r.fast = provider.CloneProviderWithModel(p, in.FastModel)
		}
	}
	r.riskBudget = agentRiskTimeout
	if in.RiskTimeoutMs > 0 {
		r.riskBudget = time.Duration(in.RiskTimeoutMs) * time.Millisecond
	}
	r.frames = in.IncludeFrame
	r.verify = in.VerifyDone == nil || *in.VerifyDone
	r.dumpDir = os.Getenv("GGCODE_SCREEN_AGENT_DUMP")
	start := time.Now()

	// Instant grammar: a whole-phrase task needs no planner at all.
	if cmds, ok := instantAgentCommands(task); ok {
		for _, c := range cmds {
			if r.exec(ctx, c) {
				return r.result(ctx, "instant grammar (no planner call): "+r.stop, start), nil
			}
		}
		return r.result(ctx, "instant grammar (no planner call): done", start), nil
	}

	obs := r.observe(ctx)
	dumpAgentStep(r.dumpDir, 0, "observation", obs.Content)
	base, _, _, _ := r.probe(ctx)
	replans := 0
	for step := 1; step <= r.maxSteps; step++ {
		answer, err := r.plan(ctx, obs, step)
		if err != nil {
			debug.Log("screen", "agent planner error at step %d: %v", step, err)
			return r.errorResult(ctx, fmt.Sprintf("planner error at step %d: %v", step, err), start), nil
		}
		dumpAgentStep(r.dumpDir, step, "plan", answer)
		r.modelCalls++
		cmds, perr := parseAgentLines(answer)
		if perr != nil {
			// A malformed answer costs a step; the planner sees the complaint.
			r.steps = append(r.steps, fmt.Sprintf("%d. (planner answer ignored: %v)", len(r.steps)+1, perr))
			obs = r.observe(ctx)
			continue
		}
		if len(cmds) == 0 {
			r.steps = append(r.steps, fmt.Sprintf("%d. (planner answer had no command lines)", len(r.steps)+1))
			obs = r.observe(ctx)
			continue
		}
		// Replan watch: the screen moved while the planner thought, so the
		// plan may be stale. Re-observe and ask again when the change plausibly
		// invalidates the plan; bounded so a busy screen cannot eat the budget.
		if rect, changed := r.changedSince(ctx, base); changed && r.replan(ctx, cmds, rect, &replans) {
			obs = r.observe(ctx)
			base, _, _, _ = r.probe(ctx)
			step-- // a replan is not a step
			continue
		}
	cmdsLoop:
		for _, c := range cmds {
			switch c.Kind {
			case "done":
				// A claimed completion is checked against the observation before
				// it ends the run: planners stop early ("premature done") when
				// they assume an action worked. A rejected claim goes back to the
				// planner with the evidence and the rest of the round is dropped.
				if evidence, rejected := r.verifyDone(ctx, c.Text); rejected {
					r.steps = append(r.steps, fmt.Sprintf("%d. (done rejected: %s)", len(r.steps)+1, evidence))
					break cmdsLoop
				}
				r.summary = c.Text
				return r.result(ctx, "done", start), nil
			case "note", "say":
				r.steps = append(r.steps, fmt.Sprintf("%d. %s", len(r.steps)+1, c.Line))
			case "wait":
				start := time.Now()
				r.sleep(ctx, c.Wait)
				r.steps = append(r.steps, fmt.Sprintf("%d. %s (%s) ok", len(r.steps)+1, c.Line, time.Since(start).Round(time.Millisecond)))
			default:
				if r.exec(ctx, c) {
					return r.result(ctx, "stopped: "+r.stop, start), nil
				}
			}
		}
		obs = r.observe(ctx)
		dumpAgentStep(r.dumpDir, step, "observation", obs.Content)
		base, _, _, _ = r.probe(ctx)
	}
	return r.result(ctx, fmt.Sprintf("max_steps %d reached - the task may be unfinished", r.maxSteps), start), nil
}

// dumpAgentStep writes one observation or planner answer to the run's dump
// directory when GGCODE_SCREEN_AGENT_DUMP names one. A no-op otherwise.
func dumpAgentStep(dir string, step int, name, content string) {
	if dir == "" || content == "" {
		return
	}
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("step%02d-%s.txt", step, name)), []byte(content), 0o644)
}

// replan decides what to do with a plan after the screen changed while the
// planner was thinking, records the note and reports whether the loop must
// re-observe and ask again. A fast model may keep the plan; after
// agentMaxReplans re-observations in a row the screen is simply busy (a
// terminal streaming output, a video) and the plan runs against the latest
// observation instead - giving up would leave the task undone, refs are
// resolved at execution time and the gate still applies.
func (r *agentRun) replan(ctx context.Context, cmds []agentCommand, rect *screen.Rect, replans *int) bool {
	where := rectString(*rect)
	if !r.needsReplan(ctx, cmds, where) {
		r.notes = append(r.notes, fmt.Sprintf("replan watch: screen changed while planning (rect %s) - fast model kept the plan", where))
		return false
	}
	*replans++
	if *replans > agentMaxReplans {
		r.notes = append(r.notes, fmt.Sprintf("replan watch: the screen kept changing while planning (%d times) - executing the plan against the latest observation", agentMaxReplans))
		*replans = 0
		return false
	}
	r.notes = append(r.notes, fmt.Sprintf("replan watch: screen changed while planning (rect %s) - re-observing", where))
	return true
}

// exec runs one command through desktop_control and records the outcome.
// It reports true when the run must stop (gate refusal or repeat guard).
func (r *agentRun) exec(ctx context.Context, c agentCommand) bool {
	p := c.Params
	p.DryRun = r.dryRun
	// The caller's gate (WithToolGate: the agent's refusal ledger) is asked for
	// every command the planner issues, exactly as for a direct tool call or a
	// call made from code_execution - a plan must not be a way around a
	// refused call.
	if gate := ToolGate(ctx); gate != nil {
		raw, _ := json.Marshal(p)
		if reason := gate("desktop_control", raw); reason != "" {
			r.steps = append(r.steps, fmt.Sprintf("%d. %s rejected: %s", len(r.steps)+1, c.Line, reason))
			r.stop = "blocked by the tool gate - " + firstLine(reason)
			return true
		}
	}
	// Fast-model risk layer (M3): opt-in via fast_model. The offline heuristic
	// is the floor and runs inside desktop_control regardless; the model can
	// only add a confirmation.
	modelRisky := false
	if r.fast != nil && agentScored(c) {
		if v := r.modelRisk(ctx, c); v.Score >= agentRiskConfirmScore {
			modelRisky = true
			switch {
			case !r.confirm && r.dryRun:
				r.steps = append(r.steps, fmt.Sprintf("%d. %s risk %d/5: would require confirm_risky - %s", len(r.steps)+1, c.Line, v.Score, v.Reason))
			case !r.confirm:
				r.steps = append(r.steps, fmt.Sprintf("%d. %s needs confirm_risky (risk %d/5): %s", len(r.steps)+1, c.Line, v.Score, v.Reason))
				r.stop = "needs confirm_risky - " + v.Reason
				return true
			case !r.confirmSpent:
				r.notes = append(r.notes, fmt.Sprintf("confirmed (risk %d/5): %s - %s", v.Score, c.Line, v.Reason))
			}
		}
	}
	// One confirmation covers one risky command, not the whole run: the user
	// agreed to a specific action, so a second risky command in the same plan
	// needs its own call (and its own confirmation). A dry run only reports it.
	confirmed := r.confirm && !r.confirmSpent
	if r.confirm && (modelRisky || desktopCommandNeedsConfirm(p)) {
		if r.confirmSpent {
			if r.dryRun {
				r.notes = append(r.notes, fmt.Sprintf("one confirmation covers one risky command: %q used it, %s would need its own call", r.confirmedLine, c.Line))
			} else {
				r.steps = append(r.steps, fmt.Sprintf("%d. %s needs its own confirm_risky: the run's confirmation was used by %q (one confirmation covers one risky command)", len(r.steps)+1, c.Line, r.confirmedLine))
				r.stop = "needs confirm_risky - one confirmation covers one risky command (" + r.confirmedLine + " used it); call screen_agent again for " + c.Line
				return true
			}
		} else {
			r.confirmSpent = true
			r.confirmedLine = c.Line
		}
	}
	p.ConfirmRisky = confirmed
	// The agent's plan is real input by construction (coordinates, keys,
	// find_and_click): drive mode, whatever desktop_control's default is.
	if p.Mode == "" {
		p.Mode = "drive"
	}
	raw, _ := json.Marshal(p)
	start := time.Now()
	res, err := DesktopControlTool{WorkingDir: r.tool.WorkingDir}.Execute(ctx, raw)
	elapsed := time.Since(start).Round(time.Millisecond)
	if len(res.Images) > 0 {
		r.images = res.Images
	}
	outcome := "ok"
	switch {
	case err != nil:
		outcome = "error: " + err.Error()
	case res.IsError:
		outcome = "error: " + firstLine(res.Content)
	case r.dryRun:
		outcome = "dry_run: " + dryRunSummary(res.Content)
	case strings.Contains(res.Content, agentNoChangeHint):
		outcome = "no visible change"
	}
	r.steps = append(r.steps, fmt.Sprintf("%d. %s (%s) %s", len(r.steps)+1, c.Line, elapsed, outcome))
	if err == nil && res.IsError && agentGateRefusal(res.Content) {
		r.stop = "blocked by the safety gate - " + firstLine(res.Content)
		return true
	}
	if err != nil || res.IsError {
		return false // the planner sees the error on the next round
	}
	if msg := r.guard.note(c.Line, outcome == "ok"); msg != "" {
		r.stop = msg
		return true
	}
	return false
}

// agentGateRefusal reports whether desktop_control refused the action (deny or
// needs confirm_risky) rather than failed executing it.
func agentGateRefusal(content string) bool {
	return strings.HasPrefix(content, "refused:") || strings.Contains(content, "confirm_risky=true")
}

// dryRunSummary condenses a dry_run preview to its gate verdict and event
// plan ("gate: would run; planned 2 event(s): ..."), the part that tells the
// caller what would have happened.
func dryRunSummary(content string) string {
	var keep []string
	for _, l := range strings.Split(content, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "gate:") || strings.HasPrefix(l, "target risk:") || strings.HasPrefix(l, "planned ") {
			keep = append(keep, l)
		}
	}
	if len(keep) == 0 {
		return firstLine(content)
	}
	return strings.Join(keep, "; ")
}

func (r *agentRun) observe(ctx context.Context) Result {
	// Observations are read-only, so dry_run observes too: a preview planned
	// against the real screen is worth far more than one planned blind. Only
	// input is withheld.
	annotate := r.frames // include_frame wants the refs drawn on the picture
	// The agent plans from the whole screen (coordinates, keys): a drive
	// observation, whatever desktop_control's default mode is.
	p := desktopParams{Action: "observe", Mode: "drive", Annotate: &annotate}
	if r.frames {
		p.MaxWidth = agentFrameMaxWidth
	}
	res, err := r.tool.observe(ctx, p)
	if err != nil {
		debug.Log("screen", "agent observe failed: %v", err)
		return Result{Content: "(observation failed: " + err.Error() + ")"}
	}
	r.lastObs = res.Content
	if len(res.Images) > 0 {
		r.lastFrame = &res.Images[0]
		if r.frames {
			r.images = res.Images // the final result carries the last frame
		}
	}
	return res
}

// changedSince compares the screen now with the thumbnail taken right after
// the last observation. A change over a large rectangle means the plan was
// made against a screen that no longer exists.
func (r *agentRun) changedSince(ctx context.Context, base []uint8) (*screen.Rect, bool) {
	if len(base) == 0 {
		return nil, false
	}
	thumb, w, h, ok := r.probe(ctx)
	if !ok || screen.DiffScore(base, thumb) < screen.ThumbDefaultThreshold {
		return nil, false
	}
	rect := screen.ThumbRect(base, thumb, w, h, screenWatchRectDelta)
	if rect == nil {
		rect = &screen.Rect{X: 0, Y: 0, W: w, H: h}
	}
	if w <= 0 || h <= 0 || float64(rect.W*rect.H) < agentReplanRectShare*float64(w*h) {
		return rect, false
	}
	return rect, true
}

func (r *agentRun) probe(ctx context.Context) ([]uint8, int, int, bool) {
	return r.tool.probe(ctx)
}

func (r *agentRun) sleep(ctx context.Context, d time.Duration) {
	if d <= 0 {
		return
	}
	r.tool.sleep(ctx, d)
}

func (r *agentRun) plan(ctx context.Context, obs Result, step int) (string, error) {
	p := r.tool.currentProvider()
	if p == nil {
		return "", fmt.Errorf("no model provider available")
	}
	if r.model != "" {
		p = provider.CloneProviderWithModel(p, r.model)
	}
	blocks := []provider.ContentBlock{provider.TextBlock(r.plannerPrompt(step, obs.Content))}
	if r.frames && r.lastFrame != nil && r.lastFrame.Base64 != "" {
		blocks = append(blocks, provider.ImageBlock(r.lastFrame.MIME, r.lastFrame.Base64))
	}
	msgs := []provider.Message{
		{Role: "system", Content: []provider.ContentBlock{provider.TextBlock(agentPlannerSystem)}},
		{Role: "user", Content: blocks},
	}
	return r.tool.chat(ctx, p, msgs)
}

const agentPlannerSystem = `You plan one round of a GUI task on the user's desktop. After your answer the loop executes the lines in order, waits for the screen to settle and observes again; you are then called with the new observation.
Answer with COMMAND LINES ONLY - no prose, no markdown, at most 4 lines:
  click <@ref | x y | "label">   left click on an element ref, a point, or a visible label
  double_click <@ref | x y>  /  right_click <@ref | x y>
  move x y   /   drag x1 y1 x2 y2
  type <text>                    typed as keys into the focused field
  press <key chord>              e.g. cmd+s, return, tab, esc
  scroll <up|down> [lines] [at x y]
  menu <Menu > Item>             menu bar path, e.g. File > Save
  wait <ms>                      up to 5000
  note <text>                    records a note, acts on nothing
  done <summary>                 the task is complete

Rules: prefer element refs (@dN) from the table; answer with one action when the next one depends on its result; never invent elements or coordinates you cannot justify from the observation; when the task is already complete reply only "done <summary>"; destructive actions are refused unless the caller passed confirm_risky, and one confirmation covers one risky command (a second one ends the run: ask for it in a new call). A done line is checked against the observation: before you write it, confirm the observation shows the result the task asked for (the typed text in the right field, the requested number, the confirmation message), not just that you issued the actions.`

func (r *agentRun) plannerPrompt(step int, obs string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Task: %s\nRound %d of %d.\n", r.task, step, r.maxSteps)
	if r.dryRun {
		// A preview cannot progress the screen: without this the planner sees
		// the same observation after every line and repeats itself until the
		// repeat guard stops the run (seen live on the first dry run).
		b.WriteString("Mode: dry_run - every line is previewed, nothing is posted and the screen will NOT change. Write the first lines of your plan (up to 4), then finish with done.\n")
	}
	if r.frames {
		b.WriteString("The annotated frame is attached as an image; the element refs (@dN) are drawn on it. Use it for anything the table does not describe.\n")
	}
	if len(r.steps) == 0 {
		b.WriteString("Nothing done yet.\n")
	} else {
		b.WriteString("Recent lines (newest last):\n")
		from := len(r.steps) - 8
		if from < 0 {
			from = 0
		}
		for _, s := range r.steps[from:] {
			b.WriteString("- " + s + "\n")
		}
	}
	b.WriteString("\nObservation:\n" + obs)
	return b.String()
}

// Done verification: a claimed completion is checked against the latest
// observation before it ends the run. agentMaxDoneChecks bounds how often
// a claim may be sent back (a verifier that keeps saying no would otherwise
// loop to max_steps); the check fails open (the claim stands) when the model
// is unreachable.
const (
	agentMaxDoneChecks = 2
	agentVerifyTimeout = 8 * time.Second
	// agentVerifyObsMax caps the observation pasted to the verifier; the header
	// and the first part of the element table carry the result.
	agentVerifyObsMax = 12000
)

const agentVerifierSystem = `You verify whether a GUI task is complete. You get the task, the operator's claim that it is complete, and the current observation of the screen (header and element table). Decide from the observation only: does it show the result the task asked for - the typed text in the right field, the requested counter value, the confirmation message, the requested tab open?
Answer with exactly one word on the first line, VERIFIED or INCOMPLETE, and one short sentence of evidence on the second line. When the observation cannot show the result either way, answer VERIFIED.`

// verifyDone returns the evidence line and true when the claimed completion
// must be sent back to the planner.
func (r *agentRun) verifyDone(ctx context.Context, summary string) (string, bool) {
	if !r.verify || r.dryRun || r.doneChecks >= agentMaxDoneChecks {
		return "", false
	}
	p := r.tool.currentProvider()
	if p == nil {
		return "", false
	}
	if r.fast != nil {
		p = r.fast
	} else if r.model != "" {
		p = provider.CloneProviderWithModel(p, r.model)
	}
	obs := r.lastObs
	if len(obs) > agentVerifyObsMax {
		obs = obs[:agentVerifyObsMax]
	}
	vctx, cancel := context.WithTimeout(ctx, agentVerifyTimeout)
	defer cancel()
	answer, err := r.tool.chat(vctx, p, []provider.Message{
		{Role: "system", Content: []provider.ContentBlock{provider.TextBlock(agentVerifierSystem)}},
		{Role: "user", Content: []provider.ContentBlock{provider.TextBlock(fmt.Sprintf("Task: %s\nClaimed completion: %s\n\nCurrent observation:\n%s", r.task, summary, obs))}},
	})
	if err != nil {
		debug.Log("screen", "done verification skipped: %v", err)
		return "", false
	}
	if !agentVerifierRejects(answer) {
		return "", false
	}
	r.doneChecks++
	return agentVerifierEvidence(answer), true
}

// agentVerifierRejects reads the verifier's first line.
func agentVerifierRejects(answer string) bool {
	first, _, _ := strings.Cut(strings.TrimSpace(answer), "\n")
	return strings.Contains(strings.ToUpper(first), "INCOMPLETE")
}

func agentVerifierEvidence(answer string) string {
	lines := strings.SplitN(strings.TrimSpace(answer), "\n", 2)
	if len(lines) == 2 {
		return strings.TrimSpace(lines[1])
	}
	return strings.TrimSpace(answer)
}

func (r *agentRun) result(ctx context.Context, status string, start time.Time) Result {
	var b strings.Builder
	fmt.Fprintf(&b, "screen_agent: %s\nstatus: %s", r.task, status)
	if r.summary != "" {
		fmt.Fprintf(&b, " - %s", r.summary)
	}
	fmt.Fprintf(&b, "\nstats: %d planner calls, %d command lines, %s", r.modelCalls, len(r.steps), time.Since(start).Round(time.Millisecond))
	for _, n := range r.notes {
		b.WriteString("\n" + n)
	}
	if len(r.steps) == 0 {
		b.WriteString("\n(no commands executed)")
	}
	for _, s := range r.steps {
		b.WriteString("\n" + s)
	}
	if !r.dryRun {
		final := r.observe(ctx)
		b.WriteString("\nfinal observation:" + final.Content)
	}
	return Result{Content: b.String(), Images: r.images}
}

func (r *agentRun) errorResult(ctx context.Context, status string, start time.Time) Result {
	res := r.result(ctx, status, start)
	res.IsError = true
	return res
}

// real seams -----------------------------------------------------------------

func (t ScreenAgentTool) observe(ctx context.Context, p desktopParams) (Result, error) {
	if t.observeFn != nil {
		return t.observeFn(ctx, p)
	}
	raw, _ := json.Marshal(p)
	return DesktopControlTool{WorkingDir: t.WorkingDir}.Execute(ctx, raw)
}

func (t ScreenAgentTool) probe(ctx context.Context) ([]uint8, int, int, bool) {
	if t.probeFn != nil {
		return t.probeFn(ctx)
	}
	return screenWatchProbe(ctx)
}

func (t ScreenAgentTool) chat(ctx context.Context, p provider.Provider, msgs []provider.Message) (string, error) {
	if t.chatFn != nil {
		return t.chatFn(ctx, p, msgs)
	}
	// Streaming, not Chat: thinking-model endpoints (zai cn-coding-openai,
	// seen live with glm-4.6) refuse non-streaming requests outright with
	// "streaming is required for operations that may take longer than 10
	// minutes", and the planner's answers are short, so only text deltas
	// matter here.
	ch, err := p.ChatStream(ctx, msgs, nil)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for ev := range ch {
		// Usage rides the stream (every provider reports it on the Done event)
		// and nothing else reads this channel: forward each report once, or a
		// run's inner calls never reach /cost.
		if ev.Usage != nil && t.OnUsage != nil {
			t.OnUsage(*ev.Usage)
		}
		switch ev.Type {
		case provider.StreamEventText:
			b.WriteString(ev.Text)
		case provider.StreamEventError:
			if ev.Error != nil {
				return b.String(), ev.Error
			}
		case provider.StreamEventDone:
			return b.String(), nil
		}
	}
	if b.Len() == 0 {
		return "", fmt.Errorf("model stream ended without text")
	}
	return b.String(), nil
}

func (t ScreenAgentTool) sleep(ctx context.Context, d time.Duration) {
	if t.sleepFn != nil {
		_ = t.sleepFn(ctx, d)
		return
	}
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
