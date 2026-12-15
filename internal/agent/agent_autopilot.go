package agent

import (
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
)

func (a *Agent) currentMode() permission.PermissionMode {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if policy, ok := a.policy.(modeAwarePolicy); ok {
		return policy.Mode()
	}
	return permission.SupervisedMode
}

func (a *Agent) IsAutopilotMode() bool {
	if a == nil {
		return false
	}
	return a.currentMode().IsCruiseMode()
}

func (a *Agent) clearGoalIfNotAutopilot() {
	if !a.currentMode().IsCruiseMode() {
		a.mu.Lock()
		if a.autopilotGoal != "" || a.autopilotGoalSet || a.autopilotGoalAsked {
			a.setAutopilotGoalLocked("")
			a.autopilotGoalSet = false
			a.autopilotGoalAsked = false
			debug.Log("agent", "autopilot goal cleared (mode no longer autopilot)")
		}
		a.mu.Unlock()
	}
}

func (a *Agent) SuppressAutopilotInjection() {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.suppressAutopilotInjection = true
	a.mu.Unlock()
}

func (a *Agent) maybeInjectAutopilotGoalCollection() {
	if a.suppressAutopilotInjection {
		return
	}
	if !a.currentMode().IsCruiseMode() {
		return
	}
	a.mu.Lock()
	if a.autopilotGoalAsked {
		a.mu.Unlock()
		return
	}
	a.autopilotGoalAsked = true
	a.mu.Unlock()

	debug.Log("agent", "autopilot: injecting goal collection instruction")
	a.contextManager.Add(provider.Message{
		Role: "user",
		Content: []provider.ContentBlock{{
			Type: "text",
			Text: "You are entering autopilot mode.\n\n" +
				"Review the user's message above. If it already describes a clear, specific task that you can work on autonomously, adopt it as your goal and start working immediately. Do NOT ask for confirmation — the user chose autopilot mode because they want autonomous execution.\n\n" +
				"Only use `ask_user` if the user's intent is genuinely ambiguous and you cannot reasonably infer what they want. In that case, ask a single concise question to clarify the goal.\n\n" +
				"**Declaring your goal (required):** " + a.autopilotGoalDeclarationInstruction() + "\n\n" +
				"Once the goal is set, work toward it fully autonomously. Do not pause for step-by-step approval.",
		}},
	})
}

// autopilotGoalDeclarationInstruction says how this runtime takes a goal: the
// set_goal tool where it is registered, a GOAL: line where it is not (the
// conversation loop reads that line from a turn without the tool call). An
// instruction that asks for a tool the model does not have gets neither.
func (a *Agent) autopilotGoalDeclarationInstruction() string {
	if registry := a.ToolRegistry(); registry != nil {
		if _, ok := registry.Get("set_goal"); ok {
			return "Before starting work, call the `set_goal` tool with a one-sentence description of what you will achieve. " +
				"The runtime tracks progress against that goal; an independent reviewer checks it. Make that call first, before any other tool."
		}
	}
	return "Before starting work, output a line in this exact format:\n" +
		"```\nGOAL: <one-sentence description of what you will achieve>\n```\n" +
		"This goal line will be parsed by the runtime to track progress. Place it at the top of your response, before any work begins."
}

// SetAutopilotGoalFromTool records a goal the model declared with the set_goal
// tool, the primary way: a call carries the goal as an argument, where a line
// of text had to be found and parsed. Only an autopilot session has a goal to
// track: ok is false and reply says so otherwise. A second call replaces the
// goal - the model asked for that explicitly.
func (a *Agent) SetAutopilotGoalFromTool(goal string) (ok bool, reply string) {
	if !a.currentMode().IsCruiseMode() {
		return false, "no autopilot session is running (the mode is not bypass); nothing was recorded."
	}
	goal = strings.TrimSpace(goal)
	if goal == "" {
		return false, "the goal is empty; pass one sentence saying what you will achieve."
	}
	a.mu.Lock()
	updated := a.autopilotGoalSet && a.autopilotGoal != ""
	a.setAutopilotGoalLocked(goal)
	a.autopilotGoalSet = true
	a.mu.Unlock()
	debug.Log("agent", "autopilot goal set with the set_goal tool (updated=%v): %s", updated, goal)
	if updated {
		return true, "Goal updated: " + goal
	}
	return true, "Goal set: " + goal + "\n" +
		"An independent strategist checks progress against it. Work toward it fully autonomously - " +
		"do not pause for step-by-step approval - and call set_goal again only if the goal itself has to change."
}

// toolCallsNamed reports whether the model asked for the tool name in this turn.
func toolCallsNamed(toolCalls []provider.ToolCallDelta, name string) bool {
	for _, call := range toolCalls {
		if call.Name == name {
			return true
		}
	}
	return false
}

// extractGoalFromText is the fallback that reads a GOAL: line: only a turn
// that did not call set_goal is read, and it stays for a runtime without the
// tool or a model that writes the line instead of calling.
func extractGoalFromText(text string) (string, bool) {
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if len(trimmed) > 5 {
			upper := strings.ToUpper(trimmed[:5])
			if upper == "GOAL:" {
				goal := strings.TrimSpace(trimmed[5:])
				if goal != "" {
					return goal, true
				}
			}
		}
	}
	return "", false
}

func (a *Agent) maybeSetAutopilotGoalFromLLMOutput(text string) {

	if !a.currentMode().IsCruiseMode() {
		return
	}
	a.mu.Lock()
	if a.autopilotGoalSet {
		a.mu.Unlock()
		return
	}
	a.mu.Unlock()

	goal, found := extractGoalFromText(text)
	if !found {
		return
	}

	a.mu.Lock()
	a.setAutopilotGoalLocked(goal)
	a.autopilotGoalSet = true
	a.mu.Unlock()
	debug.Log("agent", "autopilot goal extracted from LLM output: %s", goal)
}

func (a *Agent) SetAutopilotGoal(goal string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.setAutopilotGoalLocked(goal)
	a.autopilotGoalSet = true
	debug.Log("agent", "autopilot goal set: %s", goal)
}

func (a *Agent) getAutopilotGoal() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.autopilotGoal
}

func (a *Agent) GetAutopilotGoal() string {
	return a.getAutopilotGoal()
}

func (a *Agent) hasAutopilotGoal() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.autopilotGoalSet && a.autopilotGoal != ""
}

func (a *Agent) ClearAutopilotGoal() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.setAutopilotGoalLocked("")
	a.autopilotGoalSet = false
	debug.Log("agent", "autopilot goal cleared")
}

// setAutopilotGoalLocked stores the goal and its lock-free snapshot in one
// step. Every writer of autopilotGoal goes through here, so the post-compaction
// note can never restore a goal that was already cleared. Caller holds a.mu.
func (a *Agent) setAutopilotGoalLocked(goal string) {
	a.autopilotGoal = goal
	a.updatePostCompactNoteLocked(func(s *postCompactNoteSources) { s.goal = goal })
}

// autopilotGoalTailHeading heads the goal section wherever the open goal is
// restated: the turn-context tail and the post-compaction note.
const autopilotGoalTailHeading = "## Active autopilot goal"

// autopilotGoalTurnContext renders the open goal for the volatile turn tail
// (#5807). The goal used to be a system-head segment: it appears and
// disappears mid-session, and each change rewrote messages[0] into a full
// prefix-cache miss. Riding the new user turn is an append, so the cached
// prefix survives both the declaration and the clearing.
func (a *Agent) autopilotGoalTurnContext() string {
	if !a.currentMode().IsCruiseMode() {
		return ""
	}
	goal := strings.TrimSpace(a.getAutopilotGoal())
	if goal == "" {
		return ""
	}
	return autopilotGoalTailHeading + "\n\n" + goal + "\n\n" +
		"Keep working toward this goal until the strategist declares it achieved. " +
		"Do not ask the user for confirmation unless genuinely blocked; use best judgment for implementation decisions."
}

// autopilotGuidanceText leads strategist guidance with the open goal, so the
// model re-reads the goal in the most recent message at every iteration
// instead of relying on a segment far back in the prefix.
func (a *Agent) autopilotGuidanceText(guidance string) string {
	goal := strings.TrimSpace(a.getAutopilotGoal())
	if goal == "" {
		return guidance
	}
	return fmt.Sprintf("[Autopilot goal: %s]\n\n%s", goal, guidance)
}
