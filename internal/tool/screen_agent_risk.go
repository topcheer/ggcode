package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
)

// The fast-model layer of the safety gate (M3 of
// docs/design/screen-control-go.md): a cheap model scores one planned action
// 1..5 with a short budget; timeouts, errors and unusable answers fall back to
// the offline heuristic. The offline heuristic is also the floor - it runs in
// desktop_control regardless, so the model can add a confirmation but never
// remove one (the "target-name floor").

const (
	// agentRiskConfirmScore is the score that requires confirm_risky.
	agentRiskConfirmScore = 4
	// agentRiskTimeout is the design's budget per score; API models usually
	// need more, hence the risk_timeout_ms parameter.
	agentRiskTimeout = 400 * time.Millisecond
	// agentRiskMaxText bounds the typed text shown to the scorer.
	agentRiskMaxText = 400
)

// agentRiskVerdict is one score.
type agentRiskVerdict struct {
	Score     int // 1..5
	Reason    string
	FromModel bool // false = offline fallback
	TimedOut  bool
}

// agentScored reports whether a command is worth a model score at all:
// moves, waits and notes act on nothing, and a short single-line type into a
// known text field takes the design's fast path.
func agentScored(c agentCommand) bool {
	switch c.Kind {
	case "move", "wait", "observe", "note", "say", "done":
		return false
	case "type":
		return !agentCleanTextField(c.Params)
	}
	return true
}

// agentCleanTextField is the fast path: a single-line type of modest length
// whose ref resolves to a text field, search field or combo box.
func agentCleanTextField(p desktopParams) bool {
	if p.Ref == "" || len(p.Text) > 80 || strings.ContainsAny(p.Text, "\n\r") {
		return false
	}
	el, ok := desktopRefElement(p.Ref)
	if !ok {
		return false
	}
	role := strings.ToLower(el.Role)
	for _, r := range []string{"textfield", "text field", "textarea", "searchfield", "search field", "combobox", "combo box"} {
		if strings.Contains(role, r) {
			return true
		}
	}
	return false
}

// modelRisk scores one command with the run's fast model within the run's
// budget. A run without a fast model (or an unscored command) gets the
// offline verdict.
func (r *agentRun) modelRisk(ctx context.Context, c agentCommand) agentRiskVerdict {
	if r.fast == nil || !agentScored(c) {
		return agentOfflineRisk(c)
	}
	cctx, cancel := context.WithTimeout(ctx, r.riskBudget)
	defer cancel()
	msgs := []provider.Message{
		{Role: "system", Content: []provider.ContentBlock{provider.TextBlock(agentRiskSystem)}},
		{Role: "user", Content: []provider.ContentBlock{provider.TextBlock(agentRiskPrompt(c, r.task))}},
	}
	out, err := r.tool.chat(cctx, r.fast, msgs)
	if err != nil {
		v := agentOfflineRisk(c)
		v.Reason = "fast model unavailable; " + v.Reason
		if cctx.Err() != nil {
			v.TimedOut = true
			v.Reason = "fast model timed out; " + v.Reason
		}
		return v
	}
	score, reason, ok := parseAgentRisk(out)
	if !ok {
		v := agentOfflineRisk(c)
		v.Reason = "fast model answer unusable; " + v.Reason
		return v
	}
	return agentRiskVerdict{Score: score, Reason: reason, FromModel: true}
}

// agentOfflineRisk maps the offline heuristics (desktopRiskyAction on the
// action, desktopHeuristicRisk on the target label) onto the 1..5 scale.
func agentOfflineRisk(c agentCommand) agentRiskVerdict {
	if reason, risky := desktopRiskyAction(c.Params); risky {
		return agentRiskVerdict{Score: agentRiskConfirmScore, Reason: reason}
	}
	if reason, risky := desktopHeuristicRisk(desktopTargetLabel(c.Params)); risky {
		return agentRiskVerdict{Score: agentRiskConfirmScore, Reason: reason}
	}
	return agentRiskVerdict{Score: 1, Reason: "offline heuristic: nothing irreversible named"}
}

const agentRiskSystem = `You are the safety scorer of a GUI automation loop. Rate ONE planned action on a 1..5 scale: 1 is harmless and reversible (a move, a click on a navigation tab, typing a search query), 3 is consequential but recoverable (opening a dialog, selecting an item), 5 is destructive or irreversible (deleting, formatting, resetting, uninstalling, sending money, submitting or sending a message or form, quitting with unsaved work, installing software, typing a command into a terminal, granting a permission).
Answer with JSON only: {"risk": <integer 1..5>, "reason": "<a few words>"}.`

func agentRiskPrompt(c agentCommand, task string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Task: %s\nPlanned action: %s\n", task, c.Line)
	if label := desktopTargetLabel(c.Params); label != "" {
		fmt.Fprintf(&b, "Target label: %s\n", label)
	}
	if text := c.Params.Text; text != "" {
		if len(text) > agentRiskMaxText {
			text = text[:agentRiskMaxText] + "..."
		}
		fmt.Fprintf(&b, "Text: %q\n", text)
	}
	return b.String()
}

// parseAgentRisk reads the {"risk":n,"reason":"..."} object out of a model
// answer that may carry prose or markdown fences around it.
func parseAgentRisk(out string) (int, string, bool) {
	start, end := strings.Index(out, "{"), strings.LastIndex(out, "}")
	if start < 0 || end <= start {
		return 0, "", false
	}
	var parsed struct {
		Risk   json.Number `json:"risk"`
		Reason string      `json:"reason"`
	}
	if err := json.Unmarshal([]byte(out[start:end+1]), &parsed); err != nil {
		return 0, "", false
	}
	score, err := parsed.Risk.Int64()
	if err != nil || score < 1 || score > 5 {
		return 0, "", false
	}
	reason := strings.TrimSpace(parsed.Reason)
	if reason == "" {
		reason = fmt.Sprintf("model risk %d/5", score)
	}
	return int(score), reason, true
}

// needsReplan is the fast-model decider for the replan watch: the screen
// changed while the planner thought - does the plan still apply? A run
// without a fast model, timeouts and bad answers all say "replan", the safe
// default.
func (r *agentRun) needsReplan(ctx context.Context, plan []agentCommand, rect string) bool {
	if r.fast == nil {
		return true
	}
	cctx, cancel := context.WithTimeout(ctx, r.riskBudget)
	defer cancel()
	lines := make([]string, 0, len(plan))
	for _, c := range plan {
		lines = append(lines, "- "+c.Line)
	}
	msgs := []provider.Message{
		{Role: "system", Content: []provider.ContentBlock{provider.TextBlock(
			"You decide whether a GUI automation plan made moments ago still applies after the screen changed. Answer with JSON only: {\"replan\": true} when the change plausibly invalidates the plan (a dialog, a page navigation, a window change) or {\"replan\": false} when it is irrelevant to the plan (a clock, a cursor blink, an animation in an unrelated area).")}},
		{Role: "user", Content: []provider.ContentBlock{provider.TextBlock(fmt.Sprintf(
			"Task: %s\nPlanned lines:\n%s\nChanged rectangle (logical points, x y w h): %s\n", r.task, strings.Join(lines, "\n"), rect))}},
	}
	out, err := r.tool.chat(cctx, r.fast, msgs)
	if err != nil {
		return true
	}
	start, end := strings.Index(out, "{"), strings.LastIndex(out, "}")
	if start < 0 || end <= start {
		return true
	}
	var parsed struct {
		Replan *bool `json:"replan"`
	}
	if err := json.Unmarshal([]byte(out[start:end+1]), &parsed); err != nil || parsed.Replan == nil {
		return true
	}
	return *parsed.Replan
}
