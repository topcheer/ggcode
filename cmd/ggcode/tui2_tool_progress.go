package main

import (
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/tui2"
)

// toolProgressFlushInterval bounds how often streamed tool output repaints
// the tui2 rows: the legacy TUI coalesced progress messages the same way
// (toolProgressCoalescer), so a command producing output in a tight loop
// costs one row refresh per interval, not one per callback.
const toolProgressFlushInterval = 120 * time.Millisecond

type toolProgressUpdate struct {
	toolID, toolName, output string
	// lines is the producer's cumulative line count (tool.ToolProgressLinesFunc),
	// 0 when the producer reports none - the window is then all there is.
	lines int
}

// toolProgressCoalescer keeps the latest output per running tool and posts
// one batch per flush interval. Staging is goroutine-safe (the agent's
// tool-progress callback runs on the tool's goroutine); the flush hands the
// batch to the shell's UI-thread dispatch, which drops it once the loop has
// stopped, so nothing needs to be torn down at exit.
type toolProgressCoalescer struct {
	mu      sync.Mutex
	pending map[string]toolProgressUpdate
	flush   func([]toolProgressUpdate)
	flushAt *time.Timer
	after   func(d time.Duration, fn func()) *time.Timer
}

func newToolProgressCoalescer(flush func([]toolProgressUpdate)) *toolProgressCoalescer {
	return &toolProgressCoalescer{
		pending: make(map[string]toolProgressUpdate),
		flush:   flush,
		after:   time.AfterFunc,
	}
}

// stage records the latest output of one tool and schedules a flush if none
// is pending. A line count staged for the same tool is kept until the next
// one arrives (the producer sends the window first, the count right after).
func (c *toolProgressCoalescer) stage(toolID, toolName, output string) {
	if c == nil || toolID == "" {
		return
	}
	c.mu.Lock()
	u := c.pending[toolID]
	u.toolID, u.toolName, u.output = toolID, toolName, output
	c.pending[toolID] = u
	c.scheduleLocked()
	c.mu.Unlock()
}

// stageLines records the producer's cumulative line count of one tool and
// schedules a flush if none is pending.
func (c *toolProgressCoalescer) stageLines(toolID string, lines int) {
	if c == nil || toolID == "" {
		return
	}
	c.mu.Lock()
	u := c.pending[toolID]
	u.toolID, u.lines = toolID, lines
	c.pending[toolID] = u
	c.scheduleLocked()
	c.mu.Unlock()
}

// scheduleLocked arms the flush timer if none is pending (mu held).
func (c *toolProgressCoalescer) scheduleLocked() {
	if c.flushAt == nil {
		c.flushAt = c.after(toolProgressFlushInterval, c.drain)
	}
}

// drain hands the pending batch to flush and re-arms itself if staging
// continued meanwhile.
func (c *toolProgressCoalescer) drain() {
	c.mu.Lock()
	batch := make([]toolProgressUpdate, 0, len(c.pending))
	for _, u := range c.pending {
		batch = append(batch, u)
	}
	c.pending = make(map[string]toolProgressUpdate)
	c.flushAt = nil
	c.mu.Unlock()
	if len(batch) > 0 && c.flush != nil {
		c.flush(batch)
	}
}

// wireOpenTUIToolProgress connects the agent's tool-progress and verify
// callbacks to the tui2 shell (tui2-retirement S1#39, S6#46, S1#49, S6#45):
// a running tool row shows its streamed output, and the verification
// pipeline leaves its progress and evidence rows in the transcript.
func wireOpenTUIToolProgress(ag *agent.Agent, sh *tui2.Shell) {
	if ag == nil || sh == nil {
		return
	}
	coalescer := newToolProgressCoalescer(func(batch []toolProgressUpdate) {
		sh.Post(func() {
			for _, u := range batch {
				sh.ApplyToolProgress(u.toolID, u.toolName, u.output, u.lines)
			}
		})
	})
	ag.SetToolProgressCallback(coalescer.stage)
	ag.SetToolProgressLinesCallback(coalescer.stageLines)
	ag.SetVerifyCallbacks(sh.VerifyProgress, sh.VerifyResult)
}
