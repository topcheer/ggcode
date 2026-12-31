package main

import (
	"github.com/topcheer/ggcode/internal/a2a"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/tui2"
)

// wireOpenTUIA2ATaskEvents surfaces the A2A task lifecycle in the TUI the way
// the daemon does (daemon.go SetOnTaskEvent): every remote task start /
// complete / cancel / input-wait (internal/a2a/handler.go) becomes a system
// note in the home shell plus the same message on the IM channels. The TUI
// redirects stderr into the crash ring, so the shell note is what the user
// sees; the daemon's stderr line is kept as a debug log entry. emit is the
// IM emitter's EmitText (nil without IM). A nil handler (A2A disabled or its
// start failed) is a no-op.
func wireOpenTUIA2ATaskEvents(handler *a2a.TaskHandler, shell func() *tui2.Shell, emit func(string) error) {
	if handler == nil {
		return
	}
	handler.SetOnTaskEvent(func(msg a2a.TaskEventMessage) {
		debug.Log("a2a", "task event: %s", msg.Message)
		if sh := shell(); sh != nil {
			sh.AppendSystemNote(msg.Message)
		}
		if emit != nil {
			_ = emit(msg.Message)
		}
	})
}
