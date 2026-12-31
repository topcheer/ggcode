package swarm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The session namespace is the teams directory
// (<configDir>/swarm/teams/<sessionID>/<teamID>/manifest.json). The surface
// used to append swarm/teams once more under it and read a directory that
// never exists, so the "## Persistent Teams" prompt section and the
// team_list tool's persisted list stayed empty however many teams a session
// owned (daemon-parity audit, 2026-12-31).
func TestDescribeVisibleTeamsReadsTheSessionNamespace(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GGCODE_CONFIG", "")
	writeTeamManifest(t, filepath.Join(home, ".ggcode", "swarm", "teams", "sess-a", "team-1"), "team-1", "builders")
	writeTeamManifest(t, filepath.Join(home, ".ggcode", "swarm", "teams", "sess-b", "team-2"), "team-2", "foreign")
	// The pre-#5860 shared-root layout must not leak into a session's set.
	writeTeamManifest(t, filepath.Join(home, ".ggcode", "swarm", "teams", "team-old"), "team-old", "legacy")

	if DescribeVisibleTeams("") != nil {
		t.Fatal("no session, no teams")
	}
	got := DescribeVisibleTeams("sess-a")
	if len(got) != 1 || got[0].TeamID != "team-1" || got[0].Name != "builders" {
		t.Fatalf("the session's own team must be visible, got %+v", got)
	}
	if len(got[0].Members) != 1 || got[0].Members[0].Name != "alice" {
		t.Fatalf("the member roster must come from the manifest: %+v", got[0].Members)
	}
	if summaries := SummarizeVisibleTeams("sess-a"); len(summaries) != 1 || summaries[0].TeamID != "team-1" {
		t.Fatalf("SummarizeVisibleTeams: %+v", summaries)
	}
	// A manager with its own board root lists the teams under that root.
	boardRoot := t.TempDir()
	writeTeamManifest(t, filepath.Join(boardRoot, "swarm", "teams", "sess-c", "team-z"), "team-z", "seated")
	if under := DescribeVisibleTeamsUnder(boardRoot, "sess-c"); len(under) != 1 || under[0].Name != "seated" {
		t.Fatalf("DescribeVisibleTeamsUnder: %+v", under)
	}
	if DescribeVisibleTeamsUnder(boardRoot, "") != nil || DescribeVisibleTeamsUnder("", "sess-c") != nil {
		t.Fatal("no session or no board root: nothing to surface")
	}
	// The test entry for arbitrary board roots keeps its contract.
	root := t.TempDir()
	writeTeamManifest(t, filepath.Join(root, "swarm", "teams", "team-x"), "team-x", "scanners")
	if under := describePersistedTeamsUnder(root); len(under) != 1 || under[0].TeamID != "team-x" {
		t.Fatalf("describePersistedTeamsUnder: %+v", under)
	}
}

func writeTeamManifest(t *testing.T, dir, id, name string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mf := TeamManifest{TeamID: id, Name: name, LeaderID: "leader", CreatedAt: time.Now(),
		Teammates: []ManifestTeammate{{ID: "tm-1", Name: "alice", Role: "dev"}}}
	data, err := json.Marshal(mf)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}
