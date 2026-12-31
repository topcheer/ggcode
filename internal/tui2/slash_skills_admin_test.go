package tui2

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	commandspkg "github.com/topcheer/ggcode/internal/commands"
)

// writeProjectSkill drops a SKILL.md into <project>/.ggcode/skills/<name>.
func writeProjectSkill(t *testing.T, project, name, description string) {
	t.Helper()
	dir := filepath.Join(project, ".ggcode", "skills", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "---\nname: " + name + "\ndescription: " + description + "\n---\n\nDo the thing.\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// /skills disable persists through the commands manager exactly as the
// legacy /skills panel's Space toggle did: SetEnabled writes
// ~/.ggcode/disabled_skills.json and the loader applies that set again on
// the next start, so a fresh manager sees the skill disabled.
func TestSkillsSlashDisablePersistsAcrossRestart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	project := t.TempDir()
	writeProjectSkill(t, project, "deploy-app", "Deploy the app")
	writeProjectSkill(t, project, "review-pr", "Review a pull request")
	mgr := commandspkg.NewManager(project)
	if cmd, ok := mgr.Get("deploy-app"); !ok || !cmd.Enabled {
		t.Fatalf("precondition: deploy-app should load enabled (ok=%v)", ok)
	}

	var refreshed int
	sh, app := newAdminShell(t, func(o *Options) {
		o.SkillSwitch = NewCommandManagerSkills(mgr)
		o.OnSkillsChanged = func() { refreshed++ }
	})

	if got := slashReply(t, app, sh, "/skills list"); !strings.Contains(got, "Skills (") || !strings.Contains(got, "deploy-app  enabled") || !strings.Contains(got, "review-pr  enabled") {
		t.Fatalf("/skills list = %q", got)
	}
	if got := slashReply(t, app, sh, "/skills disable deploy-app"); !strings.Contains(got, "Skill deploy-app disabled.") {
		t.Fatalf("disable reply = %q", got)
	}
	if refreshed != 1 {
		t.Fatalf("OnSkillsChanged calls = %d, want 1 (the legacy rebuildSystemPrompt)", refreshed)
	}
	// Live state flipped and the disabled set landed on disk.
	if cmd, _ := mgr.Get("deploy-app"); cmd.Enabled {
		t.Fatal("manager still reports deploy-app enabled")
	}
	statePath := filepath.Join(home, ".ggcode", "disabled_skills.json")
	raw, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("disabled_skills.json not written: %v", err)
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil {
		t.Fatalf("disabled_skills.json = %s: %v", raw, err)
	}
	if len(names) != 1 || names[0] != "deploy-app" {
		t.Fatalf("disabled set = %v, want [deploy-app]", names)
	}
	// The restart: a manager built from scratch honours the persisted set.
	if cmd, ok := commandspkg.NewManager(project).Get("deploy-app"); !ok || cmd.Enabled {
		t.Fatalf("a fresh manager should load deploy-app disabled (ok=%v, enabled=%v)", ok, cmd.Enabled)
	}
	if got := slashReply(t, app, sh, "/skills list"); !strings.Contains(got, "deploy-app  disabled") || !strings.Contains(got, "review-pr  enabled") {
		t.Fatalf("/skills list after disable = %q", got)
	}

	// Case-insensitive match, and enable removes it from the set again.
	if got := slashReply(t, app, sh, "/skills enable Deploy-App"); !strings.Contains(got, "Skill deploy-app enabled.") {
		t.Fatalf("enable reply = %q", got)
	}
	if raw, _ := os.ReadFile(statePath); strings.Contains(string(raw), "deploy-app") {
		t.Fatalf("disabled_skills.json still lists deploy-app: %s", raw)
	}
	if cmd, _ := mgr.Get("deploy-app"); !cmd.Enabled {
		t.Fatal("manager reports deploy-app disabled after enable")
	}
	if refreshed != 2 {
		t.Fatalf("OnSkillsChanged calls = %d, want 2", refreshed)
	}
}

func TestSkillsSlashRejections(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	project := t.TempDir()
	writeProjectSkill(t, project, "deploy-app", "Deploy the app")
	mgr := commandspkg.NewManager(project)
	sh, app := newAdminShell(t, func(o *Options) { o.SkillSwitch = NewCommandManagerSkills(mgr) })

	if got := slashReply(t, app, sh, "/skills disable"); !strings.Contains(got, "Usage: /skills enable <name> | /skills disable <name> | /skills list") {
		t.Fatalf("usage = %q", got)
	}
	if got := slashReply(t, app, sh, "/skills disable nope"); !strings.Contains(got, "Unknown skill: nope") {
		t.Fatalf("unknown skill = %q", got)
	}
	if got := slashReply(t, app, sh, "/skills off deploy-app"); !strings.Contains(got, "Skill deploy-app disabled.") {
		t.Fatalf("off alias = %q", got)
	}
	// A bare /skills and an unknown argument still open the browser.
	for _, arg := range []string{"", "bogus-argument"} {
		if handled := uiEval(t, app, func() bool { return sh.handleSkillsSlash(arg) }); handled {
			t.Fatalf("/skills %q must fall through to the browser", arg)
		}
	}
	if cmd, _ := mgr.Get("deploy-app"); cmd.Enabled {
		t.Fatal("off alias did not persist")
	}
	// Bundled skills cannot be switched (the legacy rule).
	var bundled string
	for _, st := range NewCommandManagerSkills(mgr).SkillStates() {
		if st.Builtin {
			bundled = st.Name
			break
		}
	}
	if bundled != "" {
		if got := slashReply(t, app, sh, "/skills disable "+bundled); !strings.Contains(got, "Bundled skills cannot be disabled: "+bundled) {
			t.Fatalf("builtin reply = %q", got)
		}
	}
	sh2, app2 := newAdminShell(t, nil)
	for _, cmd := range []string{"/skills list", "/skills disable deploy-app"} {
		if got := slashReply(t, app2, sh2, cmd); !strings.Contains(got, "Skill switching is unavailable in this session.") {
			t.Fatalf("%s without a switch = %q", cmd, got)
		}
	}
	if NewCommandManagerSkills(nil) != nil {
		t.Fatal("a nil manager must yield a nil SkillSwitch")
	}
}
