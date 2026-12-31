package tui2

import (
	"sort"
	"strings"

	commandspkg "github.com/topcheer/ggcode/internal/commands"
)

// /skills enable <name> | /skills disable <name> | /skills list: the skill
// switch the legacy TUI exposed in its /skills panel (Space toggled the
// highlighted skill, internal/tui/skills_panel.go toggleSelectedSkill,
// deleted in #6205). The legacy call was commandMgr.SetEnabled(name, state)
// followed by a system-prompt rebuild; SetEnabled persists the state to
// ~/.ggcode/disabled_skills.json, which ApplyDisabledState honours on the
// next load - so the switch survives a restart. tui2 had no switch at all:
// the browser only inserts prompts.

// SkillState is one skill's persisted switch.
type SkillState struct {
	Name    string
	Enabled bool
	Builtin bool
}

// SkillSwitch is the host's skill switch. SetSkillEnabled reports false for
// an unknown skill or a bundled one (builtin skills cannot be disabled, the
// legacy rule). nil keeps the subcommands on their "unavailable" reply.
type SkillSwitch interface {
	SetSkillEnabled(name string, enabled bool) bool
	SkillStates() []SkillState
}

// commandManagerSkills adapts the commands manager to SkillSwitch.
type commandManagerSkills struct{ mgr *commandspkg.Manager }

// NewCommandManagerSkills wraps the runtime's commands manager; a nil
// manager yields a nil SkillSwitch.
func NewCommandManagerSkills(mgr *commandspkg.Manager) SkillSwitch {
	if mgr == nil {
		return nil
	}
	return commandManagerSkills{mgr: mgr}
}

func (c commandManagerSkills) SetSkillEnabled(name string, enabled bool) bool {
	cmd, ok := c.mgr.Get(name)
	if !ok || cmd == nil {
		return false
	}
	if cmd.IsBuiltin() {
		return false // bundled skills cannot be switched (the legacy rule)
	}
	// SetEnabled flips the live Command and persists the disabled set
	// (commands.PersistEnabledState); the loader applies it again on restart.
	c.mgr.SetEnabled(cmd.Name, enabled)
	return true
}

func (c commandManagerSkills) SkillStates() []SkillState {
	list := c.mgr.List()
	out := make([]SkillState, 0, len(list))
	for _, cmd := range list {
		if cmd == nil {
			continue
		}
		out = append(out, SkillState{Name: cmd.Name, Enabled: cmd.Enabled, Builtin: cmd.IsBuiltin()})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// handleSkillsSlash runs the /skills enable|disable|list subcommands and
// reports whether arg named one of them; otherwise the skills browser opens.
func (s *Shell) handleSkillsSlash(arg string) bool {
	sub, rest := splitSlashSub(arg)
	switch sub {
	case "enable", "on":
		s.setSkillEnabled(rest, true)
	case "disable", "off":
		s.setSkillEnabled(rest, false)
	case "list":
		s.listSkillStates()
	default:
		return false
	}
	return true
}

func (s *Shell) setSkillEnabled(rest string, enabled bool) {
	skills := s.opts.SkillSwitch
	if skills == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Skill switching is unavailable in this session.")}, true)
		return
	}
	name := strings.TrimSpace(rest)
	if name == "" {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Usage: /skills enable <name> | /skills disable <name> | /skills list")}, true)
		return
	}
	state, ok := lookupSkillState(skills, name)
	if !ok {
		s.appendEntry(&Entry{Kind: EntryError, Text: s.trf("Unknown skill: %s", name)}, true)
		return
	}
	if state.Builtin {
		s.appendEntry(&Entry{Kind: EntryError, Text: s.trf("Bundled skills cannot be disabled: %s", state.Name)}, true)
		return
	}
	skills.SetSkillEnabled(state.Name, enabled)
	// The system prompt's skills section reflects the switch (the legacy
	// rebuildSystemPrompt; the host's OnSkillsChanged is that rebuild).
	if s.opts.OnSkillsChanged != nil {
		s.opts.OnSkillsChanged()
	}
	if enabled {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trf("Skill %s enabled.", state.Name)}, true)
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trf("Skill %s disabled.", state.Name)}, true)
}

// lookupSkillState finds a skill by name, case-insensitively, as the legacy
// /skill command matched.
func lookupSkillState(skills SkillSwitch, name string) (SkillState, bool) {
	for _, st := range skills.SkillStates() {
		if strings.EqualFold(st.Name, name) {
			return st, true
		}
	}
	return SkillState{}, false
}

func (s *Shell) listSkillStates() {
	skills := s.opts.SkillSwitch
	if skills == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Skill switching is unavailable in this session.")}, true)
		return
	}
	states := skills.SkillStates()
	var b strings.Builder
	b.WriteString(s.trf("Skills (%d):", len(states)))
	b.WriteString("\n")
	for _, st := range states {
		state := s.trUI("enabled")
		if !st.Enabled {
			state = s.trUI("disabled")
		}
		b.WriteString("  " + st.Name + "  " + state + "\n")
	}
	b.WriteString(s.trUI("Switch with /skills enable <name> or /skills disable <name>; the choice persists across restarts."))
	s.appendEntry(&Entry{Kind: EntrySystem, Text: b.String()}, true)
}
