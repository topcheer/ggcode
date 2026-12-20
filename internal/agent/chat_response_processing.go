package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
)

// loopState carries cross-section loop locals through the #5543 extractions.
type loopState struct {
	asyncVerifyStats          *RunStats
	consecutiveEmptyResponses int
	truncationContinues       int
	todoCheckCount            int
	detectorContinueBudget    int
	inlineToolCallNudges      int
	guidanceAtBudget          bool
	syncVerifyRetries         int
	deferredMemoryContent     string
	deferredMemoryFiles       []string
	deferredMemoryTarget      string
	msgs                      []provider.Message
	followUpMessages          []provider.Message
	progressCheckInjected     bool
	sessionBudgetStop         bool
	sessionTimedOut           bool
	transientCompactWarned    bool
}

// handleNoToolResponse processes the no-tool-calls path of one assistant
// turn: empty/blocked-response handling, the full text-only response
// inform family, and autopilot strategist turns. Verbatim body from
// RunStreamWithContent (#5543 knife-2); continue/return map to returned
// chatTurnAction signals, runStats capture goes through st.
func (a *Agent) handleNoToolResponse(ctx context.Context, resp *provider.ChatResponse, textBuf string, toolCalls []provider.ToolCallDelta, truncated bool, policyBlocked bool, reasoningChars int, onEvent func(provider.StreamEvent), iter int, runStats *RunStats, userPromptForStats string, st *loopState) (chatTurnAction, error) {
	// "Empty" means the model produced nothing the user can see or act on:
	// no text, no tool calls, no non-thinking blocks. It must NOT be tied to
	// OutputTokens == 0. Reasoning models bill their thinking as output
	// tokens, so a reasoning-only turn (thought for 1,124 chars, then stopped
	// with an empty content array) carried a non-zero OutputTokens, slipped
	// past the old guard, fell through every gate below and ended the run
	// silently right after a tool result - the user saw the tool output and
	// then "Finished", and had to type "继续" (GGAiAce session 2026-11-30
	// 17:48:05). A truncated reasoning-only turn keeps the truncation
	// continuation path below (it re-feeds the thinking and continues); a
	// policy-blocked one still takes the fatal safety-filter branch inside.
	nothingVisible := len(toolCalls) == 0 && strings.TrimSpace(textBuf) == "" &&
		!hasNonThinkingContent(resp.Message.Content)
	if nothingVisible && (!truncated || policyBlocked) {
		reasoningOnly := resp.Usage.OutputTokens > 0 || reasoningChars > 0

		if policyBlocked {
			debug.Log("agent", "Iteration %d: response fully blocked by provider policy, not retrying", iter+1)
			onEvent(provider.StreamEvent{
				Type: provider.StreamEventSystem,
				Text: "[Response blocked by provider safety policy - not retrying. Try rephrasing the request.] ",
			})
			if len(resp.Message.Content) > 0 {
				a.contextManager.Add(resp.Message)
			}

			return chatTurnFatal, ErrPolicyBlocked
		}
		st.consecutiveEmptyResponses++
		debug.Log("agent", "Iteration %d: empty response detected (consecutive=%d, input_tokens=%d, output_tokens=%d, reasoning_chars=%d, reasoning_only=%v)",
			iter+1, st.consecutiveEmptyResponses, resp.Usage.InputTokens, resp.Usage.OutputTokens, reasoningChars, reasoningOnly)
		if st.consecutiveEmptyResponses < 3 {
			n := st.consecutiveEmptyResponses
			note := fmt.Sprintf("[The model returned no visible answer or tool call - retrying (%d/3)] ", n)
			if reasoningOnly {
				note = fmt.Sprintf("[The model produced only internal reasoning and no answer or tool call - retrying (%d/3)] ", n)
			}
			onEvent(provider.StreamEvent{Type: provider.StreamEventSystem, Text: note})
		}
		if st.consecutiveEmptyResponses >= 3 {
			debug.Log("agent", "too many consecutive empty responses (%d), aborting", st.consecutiveEmptyResponses)

			onEvent(provider.StreamEvent{
				Type: provider.StreamEventText,
				Text: "[run aborted - the model returned 3 consecutive empty responses; the task did not complete]\n",
			})
			return chatTurnFatal, fmt.Errorf("agent: aborted after %d consecutive empty responses", st.consecutiveEmptyResponses)
		}

		nudge := "The previous response was empty. Please try again."
		if reasoningOnly {
			nudge = "The previous response was empty: it contained only internal reasoning and no answer text or tool call. " +
				"Continue the task - either call a tool or write your response text."
		}
		a.contextManager.Add(provider.Message{
			Role: "user",
			Content: []provider.ContentBlock{{
				Type: "text",
				Text: nudge,
			}},
		})
		return chatTurnContinue, nil
	}
	st.consecutiveEmptyResponses = 0

	if a.trajectoryHealth != nil {
		eCnt, rCnt := countToolTypes(toolCalls)
		assCnt := 0
		a.trajectoryHealth.recordIteration(eCnt, 0, len(toolCalls), rCnt, assCnt)
	}

	if len(toolCalls) == 0 {

		if truncated && !policyBlocked && st.truncationContinues < 3 {
			st.truncationContinues++
			debug.Log("agent", "Iteration %d: response truncated by output limit, auto-continuing (attempt %d/3)", iter+1, st.truncationContinues)
			a.contextManager.Add(resp.Message)
			onEvent(provider.StreamEvent{
				Type: provider.StreamEventSystem,
				Text: "[Response was truncated by output length limit - continuing...] ",
			})

			a.contextManager.Add(provider.Message{
				Role: "user",
				Content: []provider.ContentBlock{{
					Type: "text",
					Text: "Your previous response was cut off by the output token limit. Continue from where you left off - do not repeat what you already wrote.",
				}},
			})
			return chatTurnContinue, nil
		}
		if truncated && policyBlocked {

			debug.Log("agent", "Iteration %d: response blocked by provider policy, skipping auto-continuation", iter+1)
			onEvent(provider.StreamEvent{
				Type: provider.StreamEventSystem,
				Text: "[Response blocked by provider safety policy - partial output kept, not retrying.] ",
			})
		} else if truncated && !policyBlocked && st.truncationContinues >= 3 {

			debug.Log("agent", "Iteration %d: response truncated, continuation budget exhausted (3/3), keeping partial output", iter+1)
			onEvent(provider.StreamEvent{
				Type: provider.StreamEventSystem,
				Text: "[Output truncated - auto-continuation budget exhausted (3/3); response may be incomplete.] ",
			})
		}

		assistantText := textBuf
		a.reasoningRedund.recordReasoning(assistantText, false)
		a.recordGiveupText(assistantText)

		if hasInlineToolCall(assistantText) && st.inlineToolCallNudges < 2 {
			st.inlineToolCallNudges++
			debug.Log("agent", "Iteration %d: inline tool call detected in text, nudging model (attempt %d/2)", iter+1, st.inlineToolCallNudges)
			a.contextManager.Add(resp.Message)

			a.contextManager.Add(provider.Message{
				Role: "user",
				Content: []provider.ContentBlock{{
					Type: "text",
					Text: "Use structured tool_use format, not inline text syntax for tool calls.",
				}},
			})
			return chatTurnContinue, nil
		}

		a.contextManager.Add(resp.Message)

		if fpMsg := a.falsePremise.checkFalsePremise(assistantText); fpMsg != "" {
			debug.Log("agent", "Iteration %d: false premise detected (ungrounded success claim)", iter+1)
			a.recordUncertainty("false_premise", weightFalsePremise)
			a.injectGuidance(fpMsg)
		}

		if rvMsg := a.reverify.checkStaleTrap(assistantText, iter+1); rvMsg != "" {
			debug.Log("agent", "Iteration %d: stale-observation reverify escalation triggered", iter+1)
			a.recordUncertainty("stale_obs_trapped", weightStaleObs)
			a.injectGuidance(rvMsg)
		}

		a.integrationCheckAndWarn(assistantText)

		if a.claimsSupervision {
		}

		if a.claimsSupervision {
			if pvHint := a.maybeWarnPhantomVerify(assistantText); pvHint != "" {
				debug.Log("agent", "Iteration %d: phantom verification detector found unverified category claims", iter+1)
				a.injectGuidance(pvHint)
			}
		}

		a.successDeclare.recordAssistantText(assistantText, iter)
		a.criteriaDrift.recordAssistantText(assistantText, iter)

		runStats.recordAssistantText(assistantText)

		detectorMsgsBefore := len(a.contextManager.Messages())

		reproToolNames, reproToolInputs := extractToolNamesAndInputs(toolCalls)

		reproRan := false
		reproRunInput := ""
		for ti, tn := range reproToolNames {
			if reproducerRunToolNames[tn] {
				reproRan = true
				if ti < len(reproToolInputs) {
					reproRunInput = reproToolInputs[ti]
				}
				break
			}
		}
		a.reproducerLifecycle.observeText(iter+1, assistantText, reproRan, reproRunInput)
		a.reproducerLifecycle.observeToolCalls(iter+1, reproToolNames, reproToolInputs)

		if raHint := a.maybeWarnReasonAction(assistantText, toolCalls); raHint != "" {
			debug.Log("agent", "Iteration %d: reasoning-action alignment verifier triggered", iter+1)
			a.injectGuidance(raHint)
		}

		a.mindlessAction.recordStep(len(assistantText), false)

		if healthHint := a.maybeWarnTrajectoryHealth(); healthHint != "" {
			debug.Log("agent", "Iteration %d: trajectory health synthesizer detected composite degradation", iter+1)
			a.injectGuidance(healthHint)
		}

		if len(a.contextManager.Messages()) > detectorMsgsBefore && st.detectorContinueBudget > 0 {
			st.detectorContinueBudget--
			debug.Log("agent", "Iteration %d: detector guidance injected; continuing run to consume it (#4650)", iter+1)
			return chatTurnContinue, nil
		}
		if injected, kind := a.injectPendingInterruptions(iter + 1); injected {

			if a.maxIter > 0 && iter == a.maxIter-1 {
				st.guidanceAtBudget = true
			}

			if kind == InterruptionRetractStop {
				debug.Log("agent", "retraction-stop: aborting run after user withdrew the task")
				return chatTurnFatal, context.Canceled
			}
			return chatTurnContinue, nil
		}

		// A run end the model requested with complete_goal / wait_for_external
		// is deterministic: it is honoured here, before the strategist is
		// consulted. complete_goal already cleared the goal (so the strategist
		// branch below would not run anyway); wait_for_external keeps it.
		if end := a.takeAutopilotToolEnd(); end != nil && !a.suppressAutopilotInjection && a.currentMode().IsCruiseMode() {
			a.finishAutopilotToolEnd(end, iter, onEvent, runStats, st)
			return chatTurnFatal, nil
		}

		if !a.suppressAutopilotInjection && a.currentMode().IsCruiseMode() && a.hasAutopilotGoal() && a.autopilotStrategistCount < maxAutopilotStrategistCalls {
			a.strategistNoProgressCount++
			a.autopilotStrategistCount++

			// No deterministic deadlock breaker: the former "3 consecutive
			// no-progress rounds -> terminate" gate is gone. The AI decides when
			// to stop - the strategist declares the goal achieved, the model ends
			// its turn without autopilot re-prompting, or the user cancels. The
			// streak is still tracked, but only as a status statistic.
			debug.Log("agent", "Iteration %d: autopilot calling strategist (call #%d/%d, no-progress streak=%d)", iter+1, a.autopilotStrategistCount, maxAutopilotStrategistCalls, a.strategistNoProgressCount)
			onEvent(provider.StreamEvent{Type: provider.StreamEventSystem, Text: fmt.Sprintf("[Strategist #%d/%d: analyzing conversation and deciding next steps...] ", a.autopilotStrategistCount, maxAutopilotStrategistCalls)})
			result, sErr := a.runAutopilotStrategist(ctx, textBuf)
			if sErr != nil {
				debug.Log("agent", "autopilot strategist failed: %v", sErr)
				onEvent(provider.StreamEvent{Type: provider.StreamEventSystem, Text: fmt.Sprintf("[Strategist unavailable (%v) - autopilot stopping]", sErr)})

			} else if result.Complete {
				debug.Log("agent", "Iteration %d: strategist declared goal achieved", iter+1)
				summary := result.Guidance

				summary = stripStrategistCompleteMarker(summary)
				msg := "[Strategist: goal achieved - autopilot complete.]"
				if summary != "" {
					msg = fmt.Sprintf("[Strategist: goal achieved - autopilot complete. %s]", summary)
				}
				onEvent(provider.StreamEvent{Type: provider.StreamEventSystem, Text: msg, SystemRich: true})
				a.ClearAutopilotGoal()

				if codeChangedInRun(runStats) {
					st.asyncVerifyStats = runStats
				}
				return chatTurnFatal, nil
			} else if result.Waiting {
				// External wait: end the current run cleanly but keep the goal
				// open so a later cron/user-triggered run can resume it. No
				// guidance is injected - repeating the full goal/strategy in
				// context is exactly the churn this signal replaces.
				reason := result.Guidance
				if reason == "" {
					reason = "no actionable work remains until the external state changes"
				}
				debug.Log("agent", "Iteration %d: strategist declared external wait: %s", iter+1, reason)
				onEvent(provider.StreamEvent{
					Type:       provider.StreamEventSystem,
					Text:       fmt.Sprintf("[Strategist: waiting for external state - %s]", reason),
					SystemRich: true,
				})
				// Say how the parked goal resumes, so a wait without a
				// scheduled resume is not mistaken for a finished session.
				onEvent(provider.StreamEvent{
					Type:       provider.StreamEventSystem,
					Text:       "[Autopilot goal kept open - it resumes on your next message or on a scheduled cron; nothing runs until then.]",
					SystemRich: true,
				})
				return chatTurnFatal, nil
			} else if result.Guidance != "" {
				debug.Log("agent", "Iteration %d: strategist injecting guidance (%d chars)", iter+1, len(result.Guidance))
				a.contextManager.Add(provider.Message{
					Role: "user",
					Content: []provider.ContentBlock{{
						Type: "text",
						Text: a.autopilotGuidanceText(result.Guidance),
					}},
				})
				return chatTurnContinue, nil
			} else {

				debug.Log("agent", "Iteration %d: strategist returned empty guidance; continuing autonomously", iter+1)
				onEvent(provider.StreamEvent{Type: provider.StreamEventSystem, Text: "[Strategist returned no guidance - continuing autonomously]"})
				a.contextManager.Add(provider.Message{
					Role: "user",
					Content: []provider.ContentBlock{{
						Type: "text",
						Text: a.autopilotGuidanceText("Continue the task autonomously: check the remaining work and run build/tests to verify it."),
					}},
				})
				return chatTurnContinue, nil
			}
		} else if a.currentMode().IsCruiseMode() && a.hasAutopilotGoal() && !a.strategistBudgetAnnounced {

			a.strategistBudgetAnnounced = true
			debug.Log("agent", "Iteration %d: strategist budget exhausted (%d/%d), injecting one-time continuation guidance", iter+1, a.autopilotStrategistCount, maxAutopilotStrategistCalls)
			onEvent(provider.StreamEvent{Type: provider.StreamEventSystem, Text: fmt.Sprintf("[Strategist budget at limit (%d/%d) - continuing autonomously]", a.autopilotStrategistCount, maxAutopilotStrategistCalls)})
			a.contextManager.Add(provider.Message{
				Role: "user",
				Content: []provider.ContentBlock{{
					Type: "text",
					Text: a.autopilotGuidanceText("Strategist budget exhausted. Continue remaining tasks autonomously - build, test, verify, then summarize."),
				}},
			})
			return chatTurnContinue, nil
		}

		if st.todoCheckCount < 2 {
			if reminder := a.checkIncompleteTodos(); reminder != "" {
				st.todoCheckCount++
				debug.Log("agent", "Iteration %d: incomplete todos detected, injecting reminder (%d/2)", iter+1, st.todoCheckCount)
				a.contextManager.Add(provider.Message{
					Role: "user",
					Content: []provider.ContentBlock{{
						Type: "text",
						Text: reminder,
					}},
				})
				return chatTurnContinue, nil
			}
		}

		if fulfillmentMsg := a.checkFulfillmentGate(userPromptForStats, runStats, textBuf); fulfillmentMsg != "" {
			debug.Log("agent", "Iteration %d: fulfillment gate detected gap, injecting reminder", iter+1)
			a.contextManager.Add(provider.Message{
				Role: "user",
				Content: []provider.ContentBlock{{
					Type: "text",
					Text: fulfillmentMsg,
				}},
			})
			return chatTurnContinue, nil
		}

		if wf := a.workflowEngineLazy(); wf != nil {
			if wfMsg := wf.outstandingMessageOnce(); wfMsg != "" {
				debug.Log("agent", "Iteration %d: workflow-spec audit injected", iter+1)
				a.contextManager.Add(provider.Message{
					Role: "user",
					Content: []provider.ContentBlock{{
						Type: "text",
						Text: wfMsg,
					}},
				})

				return chatTurnContinue, nil
			}
		}

		a.mu.Lock()
		gateMsg := finalTurnEvidenceGate(
			a.postEditVerify.sourceEditsThisRun,
			a.postEditVerify.lastSourceFileThisRun,
			a.postEditVerify.realBuildOrTestRunThisRun,
			a.postEditVerify.finalGateFiredThisRun,
			a.workingDir)
		if gateMsg != "" {
			a.postEditVerify.finalGateFiredThisRun = true
		}
		a.mu.Unlock()
		if gateMsg != "" {
			debug.Log("agent", "Iteration %d: final-turn evidence gate fired, demanding verification before stop", iter+1)
			a.contextManager.Add(provider.Message{
				Role: "user",
				Content: []provider.ContentBlock{{
					Type: "text",
					Text: gateMsg,
				}},
			})
			return chatTurnContinue, nil
		}

		if retraceShouldCheck(a.postEditVerify, a.overseer.researchMode, a.retraceGate.firedThisRun) {
			a.retraceGate.firedThisRun = true
			if diff := uncommittedDiff(a.workingDir); strings.TrimSpace(diff) != "" {
				if msg := a.runRetraceVerification(ctx, userPromptForStats, diff); msg != "" {
					debug.Log("agent", "Iteration %d: retrace gate verdict non-aligned, injecting revision guidance", iter+1)
					a.contextManager.Add(provider.Message{
						Role: "user",
						Content: []provider.ContentBlock{{
							Type: "text",
							Text: msg,
						}},
					})
					return chatTurnContinue, nil
				}
			}
		}

		a.mu.Lock()
		researchMsg := researchReportGate(
			a.overseer.researchMode,
			a.overseer.retrievalCalls(),
			researchReportGateMinCalls,
			a.overseer.reportGateFired)
		if researchMsg != "" {
			a.overseer.reportGateFired = true
		}
		a.mu.Unlock()
		if researchMsg != "" {

			debug.Log("agent", "Iteration %d: research-report gate fired, demanding structured synthesis before stop", iter+1)
			a.contextManager.Add(provider.Message{
				Role: "user",
				Content: []provider.ContentBlock{{
					Type: "text",
					Text: researchMsg,
				}},
			})
			return chatTurnContinue, nil
		}

		if a.claimsSupervision {
		}

		syncPassed := false
		if codeChangedInRun(runStats) && a.currentMode() != permission.PlanMode && ctx.Err() == nil {

			if shouldContinue, passed := a.syncVerifyAndGate(ctx, runStats, st.syncVerifyRetries); shouldContinue {
				st.syncVerifyRetries++
				debug.Log("agent", "Iteration %d: sync verify failed, auto-repairing (retry %d/%d)", iter+1, st.syncVerifyRetries, maxSyncVerifyRetries)
				return chatTurnContinue, nil
			} else if passed {
				syncPassed = true
			}
		}
		if syncPassed {
			debug.Log("agent", "sync verify passed, skipping async verify")
		} else {

			st.asyncVerifyStats = runStats
		}

		if reconcileMsg := a.checkChangeReconcile(runStats); reconcileMsg != "" {
			debug.Log("agent", "Iteration %d: change reconciliation detected unexpected files", iter+1)
			a.contextManager.Add(provider.Message{
				Role: "user",
				Content: []provider.ContentBlock{{
					Type: "text",
					Text: reconcileMsg,
				}},
			})
			return chatTurnContinue, nil
		}

		if evalMsg := a.checkAdversarialReviewGate(ctx, runStats, userPromptForStats); evalMsg != "" {
			debug.Log("agent", "Iteration %d: adversarial evaluator returned findings", iter+1)
			a.contextManager.Add(provider.Message{
				Role: "user",
				Content: []provider.ContentBlock{{
					Type: "text",
					Text: evalMsg,
				}},
			})
			return chatTurnContinue, nil
		}

		if diffSummaryMsg := a.checkDiffSummaryGate(runStats); diffSummaryMsg != "" {
			debug.Log("agent", "Iteration %d: diff summary gate injected self-review", iter+1)
			a.contextManager.Add(provider.Message{
				Role: "user",
				Content: []provider.ContentBlock{{
					Type: "text",
					Text: diffSummaryMsg,
				}},
			})
			return chatTurnContinue, nil
		}

		if goalMsg := a.checkGoalFinishGate(); goalMsg != "" {
			debug.Log("agent", "Iteration %d: goal finish gate found dangling in_progress leaves", iter+1)
			a.contextManager.Add(provider.Message{
				Role: "user",
				Content: []provider.ContentBlock{{
					Type: "text",
					Text: goalMsg,
				}},
			})
			return chatTurnContinue, nil
		}

		if d := a.oversightTriage.digest(); d != "" {
			onEvent(provider.StreamEvent{Type: provider.StreamEventSystem, Text: d})
		}

		if d := a.autonomyDial.suggest(); d != "" {
			onEvent(provider.StreamEvent{Type: provider.StreamEventSystem, Text: d})
		}
		debug.Log("agent", "Iteration %d: no tool calls, returning", iter+1)
		return chatTurnFatal, nil
	}
	// unreachable by construction: the caller gates on len(toolCalls)==0,
	// which always enters the no-tool block above (whose last path returns).
	return chatTurnFatal, nil
}
