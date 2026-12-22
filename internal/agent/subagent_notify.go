package agent

import (
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
)

// SubagentCompletion is one finished child run as handed to the parent by the
// completion feed. Result carries the run's full result (or error text) so the
// parent can act on it without a harvest turn; Summary is the short preview
// kept for callers that only have one.
type SubagentCompletion struct {
	ID      string
	Name    string
	Failed  bool
	Summary string
	Result  string
}

func (a *Agent) SetSubagentCompletionFeed(fn func() []SubagentCompletion) {
	a.mu.Lock()
	a.subagentCompletionFeed = fn
	a.mu.Unlock()
}

func (a *Agent) injectSubagentCompletions() bool {
	a.mu.RLock()
	feed := a.subagentCompletionFeed
	a.mu.RUnlock()
	if feed == nil {
		return false
	}
	completions := feed()
	if len(completions) == 0 {
		return false
	}

	a.subagentNotifiedMu.Lock()
	defer a.subagentNotifiedMu.Unlock()
	baseline := a.subagentNotified == nil
	if baseline {
		a.subagentNotified = make(map[string]bool)
	}
	var fresh []SubagentCompletion
	for _, c := range completions {
		if a.subagentNotified[c.ID] {
			continue
		}
		a.subagentNotified[c.ID] = true
		fresh = append(fresh, c)
	}
	if baseline {

		return false
	}
	if len(fresh) == 0 {
		return false
	}

	// The full result goes in verbatim: a 200-rune preview used to make the
	// parent call wait_agent for every interesting child, i.e. one extra
	// full-context turn per child. Results are already bounded by the
	// sub-agent manager's cap (with a receipt path inside when longer).
	var b strings.Builder
	if len(fresh) == 1 {
		b.WriteString("A sub-agent run finished while you were working. Its full result is below:\n")
	} else {
		b.WriteString(fmt.Sprintf("%d sub-agent runs finished while you were working. Their full results are below:\n", len(fresh)))
	}
	for _, c := range fresh {
		status := "completed"
		if c.Failed {
			status = "FAILED"
		}
		b.WriteString(fmt.Sprintf("\n=== %s (%s): %s ===\n", c.ID, c.Name, status))
		body := strings.TrimSpace(c.Result)
		if body == "" {
			body = strings.TrimSpace(c.Summary)
		}
		if body == "" {
			body = "(no output was produced; list_agents shows this run's events)"
		}
		b.WriteString(body + "\n")
	}
	b.WriteString("\nThe results above are complete (a [full receipt: ...] line inside a result points at an even longer original). Use them directly; do not re-spawn, and do not call wait_agent for these runs.")

	debug.Log("agent", "injecting sub-agent completion notice (n=%d)", len(fresh))
	a.contextManager.Add(provider.Message{
		Role: "user",
		Content: []provider.ContentBlock{{
			Type: "text",
			Text: b.String(),
		}},
	})
	return true
}
