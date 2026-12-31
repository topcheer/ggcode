package swarm

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/util"
)

// Prompt-facing discoverability for persistent teams (#5829 follow-up).
//
// Design intent: a persistent team should be "user mentions it, the agent
// pulls it up". That requires the agent to KNOW the team exists after a
// restart — before the user mentions it. Without this surface, a fresh
// instance starts with an empty teammate_list and nothing in its prompt
// points at the on-disk teams, so the feature is effectively invisible
// until someone already knows the tool name.
// PersistedTeamInfo is a prompt-facing summary of one persisted team.
type PersistedTeamInfo struct {
	TeamID     string
	Name       string
	LeaderID   string
	Members    int
	LastActive time.Time
}

// SummarizePersistedTeams scans <configDir>/swarm/teams/*/manifest.json
// and returns one summary per persisted team, newest activity first.
// Uses util.ConfigDir() (the default Manager boardRoot) so the scan lands
// on the same directory the Manager persists to. Note: an explicit
// Manager.BoardRoot override is not visible here (prompt building has no
// Manager); default-layout deployments are fully covered.
// Pure disk read — no Manager instance required.
func SummarizePersistedTeams() []PersistedTeamInfo {
	return SummarizeVisibleTeams(processOwnerSession())
}

// SummarizeVisibleTeams scans <configDir>/swarm/teams and keeps only the
// teams the given session may see: its own teams plus adoptable legacy
// (unclaimed) ones. Foreign-session teams are invisible (#5837). An empty
// session ID keeps the unfiltered legacy behavior.
func SummarizeVisibleTeams(sessionID string) []PersistedTeamInfo {
	details := DescribeVisibleTeams(sessionID)
	infos := make([]PersistedTeamInfo, 0, len(details))
	for _, d := range details {
		infos = append(infos, d.PersistedTeamInfo)
	}
	return infos
}

// PersistedMemberInfo is one member of a persisted team, from the manifest.
// Only what a leader needs to decide whether to restore: who is in it.
type PersistedMemberInfo struct {
	ID   string
	Name string
	Role string
}

// PersistedTeamDetail is PersistedTeamInfo plus the member roster.
type PersistedTeamDetail struct {
	PersistedTeamInfo
	Members []PersistedMemberInfo
}

// DescribeVisibleTeams is SummarizeVisibleTeams with the member roster.
// Used by the team_list tool so the leader can see a persisted (not yet
// restored) team's members without restoring it first.
func DescribeVisibleTeams(sessionID string) []PersistedTeamDetail {
	return DescribeVisibleTeamsUnder(util.ConfigDir(), sessionID)
}

// DescribeVisibleTeamsUnder is DescribeVisibleTeams for a manager with its
// own board root (Manager.BoardRoot: tests, seats): the visible set is
// everything under <boardRoot>/swarm/teams/<sessionID>/ (#5860 rewrite:
// the session namespace on disk is the teams directory). Scanning the
// session namespace through describePersistedTeamsUnder used to append
// swarm/teams once more and read a directory that never exists, so the
// surface stayed empty however many teams the session owned (found by the
// daemon-parity audit, 2026-12-31).
func DescribeVisibleTeamsUnder(boardRoot, sessionID string) []PersistedTeamDetail {
	if sessionID == "" || boardRoot == "" {
		return nil // no teams dir yet — nothing to surface
	}
	return listPersistedTeamsIn(filepath.Join(boardRoot, "swarm", "teams", sessionID))
}

// describePersistedTeamsUnder scans <root>/swarm/teams (test entry for
// arbitrary board roots).
func describePersistedTeamsUnder(root string) []PersistedTeamDetail {
	return listPersistedTeamsIn(filepath.Join(root, "swarm", "teams"))
}

// listPersistedTeamsIn scans a teams directory: every child directory holds
// one team's manifest.json.
func listPersistedTeamsIn(teamsDir string) []PersistedTeamDetail {
	entries, err := os.ReadDir(teamsDir)
	if err != nil {
		return nil
	}
	var infos []PersistedTeamDetail
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		mf, err := readManifestFile(filepath.Join(teamsDir, e.Name(), "manifest.json"))
		if err != nil {
			debug.Log("swarm", "prompt surface: manifest of %s unreadable: %v", e.Name(), err)
			continue
		}
		info := PersistedTeamDetail{
			PersistedTeamInfo: PersistedTeamInfo{
				TeamID:   mf.TeamID,
				Name:     mf.Name,
				LeaderID: mf.LeaderID,
				Members:  len(mf.Teammates),
			},
		}
		for _, mt := range mf.Teammates {
			info.Members = append(info.Members, PersistedMemberInfo{ID: mt.ID, Name: mt.Name, Role: mt.Role})
			if mt.LastActiveAt.After(info.LastActive) {
				info.LastActive = mt.LastActiveAt
			}
		}
		if info.LastActive.IsZero() {
			info.LastActive = mf.CreatedAt
		}
		infos = append(infos, info)
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].LastActive.After(infos[j].LastActive) })
	return infos
}

// readManifestFile parses one manifest.json (same semantics as
// Manager.loadManifest, but usable without a Manager instance).
func readManifestFile(path string) (*TeamManifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var mf TeamManifest
	if err := json.Unmarshal(data, &mf); err != nil {
		return nil, fmt.Errorf("manifest %s corrupt: %w", path, err)
	}
	return &mf, nil
}
