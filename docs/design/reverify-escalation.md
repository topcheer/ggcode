# Stale-Observation Re-Verify Escalation

## Problem

AI coding agents build conclusions on negative observations - "grep returned no matches", "file not found", "search came back empty" - and keep reasoning from them long after mutations changed the underlying state. The other epistemic detectors (false premise, cross-turn contradiction, belief-defense escalation) stop at a lexical nudge: the agent is told its belief may be wrong but never made to refresh the observation itself. Recovery here means re-executing the stale observation, not stacking reminders.

## Solution

A deterministic, zero-LLM-cost detector (`internal/agent/reverify_escalation.go`) that upgrades recovery from "note this" to "re-run and cite the new output".

### How it works

1. **Recording**: every *successful* tool result containing no-match /
   not-found / empty indicators is stored as a negative observation
   (tool name, arg summary, snippet, iteration). Mutation tool calls
   advance a mutation-recency marker.
2. **Supersede**: a later successful, non-negative result from the same tool
   drops that tool's unconsumed observations (the false-premise detector's
   fail-then-fix supersede semantics).
3. **Detection**: when the assistant makes a positive/success claim that
   does not acknowledge any error, and an observation is aged (>= 6
   iterations) with mutations having happened after it, the observation is
   consumed and a hard instruction is injected: re-run that observation and
   cite the new output before further edits or completion claims.
4. **Uncertainty**: each escalation feeds the compounded-uncertainty
   accumulator (1.5 units — between hedging and false premise).

The tool is never auto-executed (permission/side-effect safety); recovery is
an instruction upgrade, not an action.

### Thresholds

| Parameter | Value | Rationale |
|-----------|-------|-----------|
| `reverifyStaleAgeIters` | 6 iterations | Younger contradictions are the false-premise detector's freshness-window domain; this channel targets delayed traps |
| `reverifyMaxWarnings` | 2 per run | Noise cap, same budget family as the other epistemic detectors |
| `reverifyMaxObservations` | 20 | Bounded memory |
| `weightStaleObs` | 1.5 | Riskier than hedging, less than a proven false premise |

### Distinct from

- `false_premise_check.go`: reacts to tool *errors* within a 2-turn
  freshness window; this reacts to aged negatives from *successful* calls.
- temporal-blindness family: watches verification claims about mutated
  code; this watches negative observations whose staleness is *caused by*
  later mutations.
