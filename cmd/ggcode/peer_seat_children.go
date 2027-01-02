package main

import (
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/swarm"
)

// childActivityOf reports what an agent's children do right now, for the
// fleet's displayed status (peers.ChildActivity, peers.Fleet.SetChildActivity):
// the live runs of its sub-agent manager and the teammates of its swarm teams
// that are working. Named-agent runs (use_namedagent), skill runs and
// delegates all go through the sub-agent manager, so they count as subagents
// and - alone - carry their name ("subagent code-reviewer"). A pending run
// (queued for a slot) and a teammate shutting down are not working. Both
// managers may be nil (a seat without a swarm manager yet, a plain shell).
func childActivityOf(subMgr *subagent.Manager, swarmMgr *swarm.Manager) peers.ChildActivity {
	var act peers.ChildActivity
	if subMgr != nil {
		for _, st := range subMgr.Statuses() {
			if st.Status != subagent.StatusRunning {
				continue
			}
			act.Subagents++
			if act.Subagents == 1 {
				act.SubagentName = st.Name
			} else {
				act.SubagentName = ""
			}
		}
	}
	if swarmMgr != nil {
		for _, ts := range swarmMgr.ListTeamStatuses() {
			for _, tm := range ts.Teammates {
				if tm.Status != swarm.TeammateWorking {
					continue
				}
				act.Teammates++
				if act.Teammates == 1 {
					act.TeammateName = tm.Name
				} else {
					act.TeammateName = ""
				}
			}
		}
	}
	return act
}
