package main

import (
	"sync"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/task"
	"github.com/topcheer/ggcode/internal/tui2"
)

// Task board persistence for tui2 (tui2-retirement audit S2#91 S3#38 S2#90;
// legacy task_board_persistence.go + resume_reconciliation.go). tui2 keeps one
// process-wide task.Manager, so the board used to vanish on every session
// switch and restart. It is now snapshotted into the session being left
// (switch, new session, branch, exit) and restored from the session being
// entered; a resume into a workspace that changed since the snapshot gets a
// note in the transcript and a system-prompt layer for the agent.

// snapshotOpenTUITaskBoard stores the live board on the backend's session.
func snapshotOpenTUITaskBoard(backend *tui2.AgentBackend, mgr *task.Manager, workingDir string) {
	if backend == nil || mgr == nil {
		return
	}
	data, err := mgr.SnapshotJSON()
	if err != nil {
		debug.Log("tui2", "task board snapshot: %v", err)
		return
	}
	backend.SnapshotTaskBoard(data, task.EncodeEnvFingerprint(task.CaptureEnvFingerprint(workingDir)))
}

// restoreOpenTUITaskBoard loads the session's board into the manager (an
// empty snapshot clears it, as a new session should).
func restoreOpenTUITaskBoard(mgr *task.Manager, ses *session.Session) {
	if mgr == nil || ses == nil {
		return
	}
	if err := mgr.RestoreJSON(ses.TasksJSON); err != nil {
		debug.Log("tui2", "task board restore: %v", err)
	}
}

// resumeNoteHolder is the per-session resume reconciliation note read by the
// agent's "resume-reconciliation" system-prompt layer.
type resumeNoteHolder struct {
	mu   sync.Mutex
	note string
}

func (h *resumeNoteHolder) set(note string) {
	h.mu.Lock()
	h.note = note
	h.mu.Unlock()
}

func (h *resumeNoteHolder) get() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.note
}

// reconcileOpenTUIResume computes the note for the session being entered,
// stores it for the prompt layer and returns it for the transcript.
func reconcileOpenTUIResume(hold *resumeNoteHolder, ses *session.Session, workingDir string) string {
	note := ""
	if ses != nil {
		note = task.BoardReconciliationNote(ses.TasksJSON, ses.TasksEnvJSON, workingDir)
	}
	hold.set(note)
	return note
}
