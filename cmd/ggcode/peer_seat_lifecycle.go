package main

import (
	"path/filepath"

	"github.com/topcheer/ggcode/internal/config"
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
	s.restoreLANIdentity()
	rebindOpenTUISwarm(s.swarmMgr, ses.ID)
	if s.shell != nil {
		s.shell.ResetAgents()
	}
}

// restoreLANIdentity loads the seat's LAN identity from the session it now
// runs: the lanchat-nick / lanchat-role / lanchat-team files under
// <identityDir>/sessions/<sessionID> - what a standalone instance in that
// session would restore (SetSessionID) - else the default from the seat's
// own workspace. Until this, every seat of a Room got the Room's
// placeholder identity and the process's team whatever directory the seat
// ran in (owner report 2027-01-01: 30 old sessions lost their identities).
// From here on the seat's set_identity persists there too. The home agent
// (the process identity) and the Room host keep theirs.
func (s *peerSeat) restoreLANIdentity() {
	if s == nil || s.host == nil || s.host.deps.lanchat == nil || s.ag == nil || seatLANIdentity(s.spec) == "" {
		return
	}
	baseDir := ""
	if s.identityDir != nil {
		baseDir = s.identityDir()
	} else {
		baseDir = filepath.Join(config.ConfigDir(), "lanchat")
	}
	s.host.deps.lanchat.RestoreSeatIdentity(s.spec.Name, baseDir, s.ag.SessionID(), s.spec.Workspace, s.spec.Role)
}
