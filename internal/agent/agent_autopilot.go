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
			a.autopilotToolEnd = nil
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
	reply = "Goal set: " + goal + "\n" +
		"An independent strategist checks progress against it. Work toward it fully autonomously - " +
		"do not pause for step-by-step approval - and call set_goal again only if the goal itself has to change."
	if a.autopilotEndToolsRegistered() {
		reply += " When the goal is achieved and verified, call complete_goal; when the remaining work depends on an external event, call wait_for_external."
	}
	return true, reply
}

// autopilotToolEndKind is how the model asked to end its run from a tool.
type autopilotToolEndKind int

const (
	autopilotToolEndComplete autopilotToolEndKind = iota + 1
	autopilotToolEndWait
)

// autopilotToolEnd is a run end the model requested with complete_goal or
// wait_for_external. The tool call itself must not stop the loop - its result
// has to reach the model first - so the run ends at the model's next turn
// without tool calls, where handleNoToolResponse checks for it before
// consulting the strategist.
type autopilotToolEnd struct {
	kind autopilotToolEndKind
	text string
	// hadGoal records whether an autopilot goal was open when the model
	// asked to end the run: a scheduled (cron) run often starts without
	// one, and the announcement must not claim a goal was achieved then.
	hadGoal bool
}

// CompleteAutopilotGoalFromTool records that the model declared the goal
// achieved with complete_goal: the goal is cleared here, deterministically,
// and the run ends at the model's next turn without tool calls. A call in
// cruise mode without an open goal ends the run just the same - a scheduled
// (cron) run that never called set_goal, or a second call after the first
// one cleared the goal: nothing is cleared then, and the reply says so
// instead of refusing, because the model asked to end its turn and the
// run has nothing left to complete.
func (a *Agent) CompleteAutopilotGoalFromTool(summary string) (ok bool, reply string) {
	if !a.currentMode().IsCruiseMode() {
		return false, "no autopilot session is running (the mode is not bypass); nothing was completed."
	}
	summary = strings.Join(strings.Fields(summary), " ")
	a.mu.Lock()
	hadGoal := a.hasAutopilotGoalLocked()
	if hadGoal {
		a.setAutopilotGoalLocked("")
		a.autopilotGoalSet = false
	}
	a.autopilotToolEnd = &autopilotToolEnd{kind: autopilotToolEndComplete, text: summary, hadGoal: hadGoal}
	a.mu.Unlock()
	if !hadGoal {
		debug.Log("agent", "run ended with the complete_goal tool, no goal was open: %s", summary)
		return true, "No autopilot goal was open, so nothing was cleared; this run still ends when you finish this turn - " +
			"close with a short final summary of what was done. " + scheduledRunGoalHint
	}
	debug.Log("agent", "autopilot goal completed with the complete_goal tool: %s", summary)
	return true, "Goal achieved - the autopilot goal is cleared. Finish with a short final summary of what was done; this run ends with it."
}

// scheduledRunGoalHint is the one-line advice a goal-less end carries back
// to the model: a scheduled run that declares its goal first gets the
// strategist's progress tracking and a truthful completion next time.
const scheduledRunGoalHint = "In a scheduled run, declare its goal with set_goal before working, so the run is tracked and its completion is recorded."

// WaitForExternalFromTool parks the session on the model's own request: the
// run ends at the model's next turn without tool calls and the goal stays
// open, so the next user message or scheduled cron resumes it. Without an
// open goal there is nothing to park, but the run still ends when the model
// asks - the reply says that no goal is kept open.
func (a *Agent) WaitForExternalFromTool(reason string) (ok bool, reply string) {
	if !a.currentMode().IsCruiseMode() {
		return false, "no autopilot session is running (the mode is not bypass); nothing to park."
	}
	reason = strings.Join(strings.Fields(reason), " ")
	a.mu.Lock()
	hadGoal := a.hasAutopilotGoalLocked()
	a.autopilotToolEnd = &autopilotToolEnd{kind: autopilotToolEndWait, text: reason, hadGoal: hadGoal}
	a.mu.Unlock()
	if !hadGoal {
		debug.Log("agent", "run ended with the wait_for_external tool, no goal was open: %s", reason)
		return true, "No autopilot goal is open, so nothing is parked; this run still ends when you finish this turn, and the next user message or scheduled cron starts a fresh run. " +
			"If a later run should happen by itself, schedule it now with cron_create(one_shot=true, after=\"3m\", prompt=\"...\"). " + scheduledRunGoalHint
	}
	debug.Log("agent", "autopilot session parked with the wait_for_external tool: %s", reason)
	return true, "Recorded - this run ends when you finish this turn, and the goal stays open for the next user message or a scheduled cron. " +
		"If the event has a predictable time and no resume is scheduled yet, schedule it now with cron_create(one_shot=true, after=\"3m\", prompt=\"...\")."
}

// takeAutopilotToolEnd consumes the pending tool-requested run end, if any.
func (a *Agent) takeAutopilotToolEnd() *autopilotToolEnd {
	a.mu.Lock()
	defer a.mu.Unlock()
	end := a.autopilotToolEnd
	a.autopilotToolEnd = nil
	return end
}

// finishAutopilotToolEnd announces the run end the model requested with a
// tool and books the same post-run verification the strategist's completion
// gets when code changed. The caller ends the run after it.
func (a *Agent) finishAutopilotToolEnd(end *autopilotToolEnd, iter int, onEvent func(provider.StreamEvent), runStats *RunStats, st *loopState) {
	switch end.kind {
	case autopilotToolEndComplete:
		debug.Log("agent", "Iteration %d: complete_goal tool ended the run (hadGoal=%v): %s", iter+1, end.hadGoal, end.text)
		msg := "[Goal achieved (declared with complete_goal) - autopilot complete.]"
		if !end.hadGoal {
			// No goal was open (a scheduled run without set_goal, or a second
			// call): the run ends, but nothing was achieved or cleared.
			msg = "[Run ended (declared with complete_goal; no autopilot goal was open).]"
		}
		if end.text != "" {
			msg = fmt.Sprintf("%s %s", strings.TrimSuffix(msg, "]"), end.text+"]")
		}
		onEvent(provider.StreamEvent{Type: provider.StreamEventSystem, Text: msg, SystemRich: true})
		if codeChangedInRun(runStats) {
			st.asyncVerifyStats = runStats
		}
	case autopilotToolEndWait:
		debug.Log("agent", "Iteration %d: wait_for_external tool ended the run (hadGoal=%v): %s", iter+1, end.hadGoal, end.text)
		onEvent(provider.StreamEvent{
			Type:       provider.StreamEventSystem,
			Text:       fmt.Sprintf("[Waiting for external state (declared with wait_for_external) - %s]", end.text),
			SystemRich: true,
		})
		if !end.hadGoal {
			onEvent(provider.StreamEvent{
				Type:       provider.StreamEventSystem,
				Text:       "[No autopilot goal is open - the next user message or scheduled cron starts a fresh run.]",
				SystemRich: true,
			})
			return
		}
		// Say how the parked goal resumes, so a wait without a scheduled
		// resume is not mistaken for a finished session.
		onEvent(provider.StreamEvent{
			Type:       provider.StreamEventSystem,
			Text:       "[Autopilot goal kept open - it resumes on your next message or on a scheduled cron; nothing runs until then.]",
			SystemRich: true,
		})
	}
}

// autopilotEndToolsRegistered reports whether this runtime gave the model the
// complete_goal / wait_for_external tools; the instructions that name them are
// only given where they exist.
func (a *Agent) autopilotEndToolsRegistered() bool {
	registry := a.ToolRegistry()
	if registry == nil {
		return false
	}
	_, complete := registry.Get("complete_goal")
	_, wait := registry.Get("wait_for_external")
	return complete && wait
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
	return a.hasAutopilotGoalLocked()
}

// hasAutopilotGoalLocked is hasAutopilotGoal for a caller holding a.mu.
func (a *Agent) hasAutopilotGoalLocked() bool {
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
		"Keep working toward this goal until " + a.autopilotGoalEndInstruction() + " " +
		"Do not ask the user for confirmation unless genuinely blocked; use best judgment for implementation decisions."
}

// autopilotGoalEndInstruction says who declares the goal finished: the model
// itself with complete_goal where that tool is registered (the strategist
// still checks each turn it is consulted), otherwise only the strategist.
func (a *Agent) autopilotGoalEndInstruction() string {
	if a.autopilotEndToolsRegistered() {
		return "you declare it achieved with the complete_goal tool once it is verified (an independent strategist checks too; when the remaining work depends on an external event, call wait_for_external instead of polling)."
	}
	return "the strategist declares it achieved."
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
