package main

import (
	"github.com/topcheer/ggcode/internal/session"
)

// Seat lifecycle parity (closure audit of tui2 Room seats, 2026-12-31, G1).
//
// The home shell ends every session activation - the sidebar switch, /new, the
// delete-active replacement, /branch - in afterActivateSession
// (tui2_session_continuity.go): the entered session's task board is restored,
// its resume-reconciliation note is recomputed for the prompt layer and shown,
// the swarm namespace follows it and the agents panel is rebuilt for it. A
// seat only snapshotted the board of the session it LEFT. So after /new or a
// switch in a seat, /tasks and the task_* tools kept acting on the previous
// session's board, the next switch wrote that stale board INTO the new
// session, /agents kept the previous session's sub-agents, the
// "resume-reconciliation" prompt layer kept the previous note, and
// team_create / team_restore after a switch persisted under the OLD session's
// namespace (the seat's swarm manager is built once with the seat's first
// session by wireOpenTUIRuntime and was never rebound: s.swarmMgr had no
// reader).
//
// afterSeatActivate is the seat's counterpart, called from every seat
// activation path. It deliberately leaves out the two home steps that have no
// seat equivalent: the mobile/tunnel rebind (a seat has no share of its own -
// the process shares the home session) and ProjectSwitchedTo (no phone
// projection of a seat panel).
//
// The startup path keeps its own order like the home shell's: the initial
// activation in buildPeerSeat restores the board and reconciles the note
// itself, and shows the note in the initial transcript (it used to compute it
// and discard it).

// afterSeatActivate runs the post-activation chain for the session a seat now
// runs (ses). Nil-safe on every step, so a path may run before the swarm
// manager or the shell exists.
func (s *peerSeat) afterSeatActivate(ses *session.Session) {
	if s == nil || ses == nil {
		return
	}
	restoreOpenTUITaskBoard(s.taskMgr, ses)
	if s.resumeNotes != nil {
		if note := reconcileOpenTUIResume(s.resumeNotes, ses, s.spec.Workspace); note != "" && s.shell != nil {
			s.shell.AppendSystemNote(note)
		}
	}
	rebindOpenTUISwarm(s.swarmMgr, ses.ID)
	if s.shell != nil {
		s.shell.ResetAgents()
	}
}
