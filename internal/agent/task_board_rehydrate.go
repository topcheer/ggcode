package agent

import (
	"strings"

	"github.com/topcheer/ggcode/internal/debug"
)

type postCompactNoteSetter interface {
	SetPostCompactNoteProvider(fn func() string)
}

// postCompactNoteSources carries what the post-compaction note renders: the
// task-board digest and the open autopilot goal. It is swapped as one value
// so the note renderer stays lock-free with respect to a.mu - the context
// manager invokes the renderer while holding its own lock, and
// SetContextManager takes that lock under a.mu, so a renderer that needed
// a.mu would invert the order.
type postCompactNoteSources struct {
	taskBoard func() string
	goal      string
}

// SetTaskBoardSnapshotter registers the task-board digest rendered into the
// post-compaction note. The agent owns the note: it composes the digest with
// the open autopilot goal (see renderPostCompactNote).
func (a *Agent) SetTaskBoardSnapshotter(fn func() string) {
	if a == nil || fn == nil {
		return
	}
	a.mu.Lock()
	a.updatePostCompactNoteLocked(func(s *postCompactNoteSources) { s.taskBoard = fn })
	a.mu.Unlock()
	a.registerPostCompactNote()
}

// registerPostCompactNote points the context manager's post-compaction note
// at the agent's composer. Caller must not hold a.mu.
func (a *Agent) registerPostCompactNote() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.syncContextManagerPostCompactNoteLocked()
}

// syncContextManagerPostCompactNoteLocked points the current context manager
// at the agent's note composer. For callers that already hold a.mu
// (SetContextManager); NewAgent holds no lock at its tail and goes through
// registerPostCompactNote instead.
func (a *Agent) syncContextManagerPostCompactNoteLocked() {
	setter, ok := a.contextManager.(postCompactNoteSetter)
	if !ok {
		debug.Log("agent", "post-compact note: context manager lacks the capability; the autopilot goal will not be restored after compaction")
		return
	}
	setter.SetPostCompactNoteProvider(a.renderPostCompactNote)
}

// updatePostCompactNoteLocked applies mutate to the note sources and
// publishes the result. Caller holds a.mu.
func (a *Agent) updatePostCompactNoteLocked(mutate func(s *postCompactNoteSources)) {
	next := postCompactNoteSources{}
	if cur := a.postCompactNote.Load(); cur != nil {
		next = *cur
	}
	mutate(&next)
	a.postCompactNote.Store(&next)
}

// renderPostCompactNote is the context manager's post-compaction note
// provider. Compaction drops the conversation that carried the autopilot
// goal, so the runtime restores it here deterministically instead of hoping
// the summarizer keeps it. It runs under the context manager's lock and must
// not take a.mu (see postCompactNoteSources).
func (a *Agent) renderPostCompactNote() string {
	var sections []string
	if src := a.postCompactNote.Load(); src != nil {
		if goal := strings.TrimSpace(src.goal); goal != "" {
			sections = append(sections, autopilotGoalTailHeading+"\n\n"+goal+
				"\n\nThis goal is still open - keep working toward it until the strategist declares it achieved.")
		}
		if src.taskBoard != nil {
			if digest := strings.TrimSpace(src.taskBoard()); digest != "" {
				sections = append(sections, digest)
			}
		}
	}
	// compaction also drops the turn that carried the session's refusal rules
	if block := a.refusalRules.renderBlock(); block != "" {
		sections = append(sections, block)
	}
	return strings.Join(sections, "\n\n")
}
