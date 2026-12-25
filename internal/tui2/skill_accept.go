package tui2

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/memory"
)

// /skill suggest and /skill accept <n> [confirm|draft] [name] - list the skill
// suggestions the skill_suggest gate records in the project auto-memory and
// materialize one as a project skill. Ported from the legacy TUI
// (internal/tui/skill_accept.go) so suggestions recorded before the migration
// stay actionable (tui2-retirement audit S1#85, S5#30).

const skillSuggestMemoryKey = "skill-suggestions"

// handleSkillSuggestionCommand receives the fields after "/skill".
func (s *Shell) handleSkillSuggestionCommand(parts []string) {
	switch {
	case parts[0] == "suggest" || parts[0] == "suggestions":
		s.listSkillSuggestions()
	case parts[0] == "accept" && len(parts) >= 2:
		if len(parts) >= 3 && parts[2] == "draft" {
			s.draftSkillSuggestion(parts[1], skillNameArgs(parts))
			return
		}
		s.acceptSkillSuggestion(parts[1], len(parts) >= 3 && parts[2] == "confirm", skillNameArgs(parts))
	default:
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Usage: /skill suggest | /skill accept <idx> [confirm|draft] [name]")}, true)
		s.SetStatus(s.trUI("Skill suggestions"))
	}
}

func (s *Shell) skillWorkingDir() string {
	if wd := strings.TrimSpace(s.info().WorkingDir); wd != "" {
		return wd
	}
	wd, _ := os.Getwd()
	return wd
}

// loadSkillSuggestions returns the recorded suggestion lines (comments and
// blank lines dropped).
func loadSkillSuggestions(workingDir string) []string {
	autoMem := memory.NewProjectAutoMemory(workingDir)
	if autoMem == nil {
		return nil
	}
	existing, err := autoMem.LoadKey(skillSuggestMemoryKey)
	if err != nil {
		return nil
	}
	var lines []string
	for _, l := range strings.Split(existing, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			lines = append(lines, l)
		}
	}
	return lines
}

func (s *Shell) listSkillSuggestions() {
	lines := loadSkillSuggestions(s.skillWorkingDir())
	if len(lines) == 0 {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("No skill suggestions recorded. Suggestions appear after a workflow succeeds twice (skill_suggest gate).")}, true)
		s.SetStatus(s.trUI("No skill suggestions"))
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Recorded skill suggestions (%d) - /skill accept <idx> to preview:\n", len(lines))
	for i, l := range lines {
		fmt.Fprintf(&b, "  [%d] %s\n", i+1, l)
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: strings.TrimRight(b.String(), "\n")}, true)
	s.SetStatus(fmt.Sprintf("Skill suggestions: %d", len(lines)))
}

func (s *Shell) acceptSkillSuggestion(idxArg string, confirmed bool, nameArgs []string) {
	idx, err := strconv.Atoi(idxArg)
	if err != nil || idx < 1 {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Invalid index: " + idxArg}, true)
		return
	}
	workDir := s.skillWorkingDir()
	lines := loadSkillSuggestions(workDir)
	if idx > len(lines) {
		s.appendEntry(&Entry{Kind: EntryError, Text: fmt.Sprintf("Index out of range: %d (have %d suggestions)", idx, len(lines))}, true)
		return
	}
	line := lines[idx-1]
	name := skillNameFromArgs(nameArgs)
	if name == "" {
		name = slugifySkillName(suggestionTaskKey(line))
	}
	if name == "" {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Could not derive a skill name; pass one: /skill accept <idx> confirm <name>"}, true)
		return
	}

	task := strings.TrimSpace(line)
	if i := strings.Index(task, "] "); i >= 0 {
		task = task[i+2:]
	}
	task = truncateSuggestion(task, 80)

	skillDir := filepath.Join(workDir, ".ggcode", "skills", name)
	skillPath := filepath.Join(skillDir, "SKILL.md")
	if _, statErr := os.Stat(skillPath); statErr == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: fmt.Sprintf("Skill %q already exists at %s - remove it first if you want to overwrite.", name, skillPath)}, true)
		return
	}

	body := skillSuggestionBody(name, task, line)
	if !confirmed {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf("Preview of %s:\n\n%s\n\nTo write it: /skill accept %d confirm%s", skillPath, body, idx, skillNameSuffix(nameArgs))}, true)
		s.SetStatus("Skill preview: " + name)
		return
	}
	if mkErr := os.MkdirAll(skillDir, 0o755); mkErr != nil {
		debug.Log("tui2", "skill-accept: mkdir failed: %v", mkErr)
		s.appendEntry(&Entry{Kind: EntryError, Text: "Failed to create skill dir: " + mkErr.Error()}, true)
		return
	}
	if wErr := os.WriteFile(skillPath, []byte(body), 0o644); wErr != nil {
		debug.Log("tui2", "skill-accept: write failed: %v", wErr)
		s.appendEntry(&Entry{Kind: EntryError, Text: "Failed to write skill: " + wErr.Error()}, true)
		return
	}

	remaining := make([]string, 0, len(lines)-1)
	for i, l := range lines {
		if i != idx-1 {
			remaining = append(remaining, l)
		}
	}
	if autoMem := memory.NewProjectAutoMemory(workDir); autoMem != nil {
		if sErr := autoMem.SaveMemoryWithSource(skillSuggestMemoryKey, strings.Join(remaining, "\n"), "skill-accept"); sErr != nil {
			debug.Log("tui2", "skill-accept: consume-line save failed (skill written anyway): %v", sErr)
		}
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf("Skill %q written to %s. It loads on next session (or the /skills panel).", name, skillPath)}, true)
	s.SetStatus("Skill written: " + name)
}

// skillSuggestionBody renders the SKILL.md scaffold for a suggestion line.
func skillSuggestionBody(name, task, line string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "---\nname: %s\ndescription: %s\nscope: project\ncreated_by: skill-accept\n---\n", name, task)
	fmt.Fprintf(&b, "# %s\n\n", name)
	fmt.Fprintf(&b, "## When to Use\n%s\n\n", task)
	b.WriteString("## Steps\n(Scaffold from a recurring workflow - refine with the exact steps you follow.\n")
	if i := strings.Index(line, "(tools: "); i >= 0 {
		tools := line[i+len("(tools: "):]
		if j := strings.Index(tools, ")"); j >= 0 {
			tools = tools[:j]
		}
		fmt.Fprintf(&b, "Observed tools: %s.)\n\n", tools)
	} else {
		b.WriteString(")\n\n")
	}
	b.WriteString("## When Not to Use\nAdjust for tasks that only superficially resemble the above.\n")
	return b.String()
}

func (s *Shell) draftSkillSuggestion(idxArg string, nameArgs []string) {
	idx, err := strconv.Atoi(idxArg)
	if err != nil || idx < 1 {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Invalid index: " + idxArg}, true)
		return
	}
	if s.running {
		s.toast(s.trUI("Run in progress \u00b7 esc to cancel"), s.theme.Warning)
		return
	}
	lines := loadSkillSuggestions(s.skillWorkingDir())
	if idx > len(lines) {
		s.appendEntry(&Entry{Kind: EntryError, Text: fmt.Sprintf("Index out of range: %d (have %d suggestions)", idx, len(lines))}, true)
		return
	}
	name := skillNameFromArgs(nameArgs)
	if name == "" {
		name = slugifySkillName(suggestionTaskKey(lines[idx-1]))
	}
	if name == "" {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Could not derive a skill name; pass one: /skill accept <idx> draft <name>"}, true)
		return
	}
	// The draft's prompt text, not the user's own words: show the slash
	// command in the transcript and keep the prompt out of the refusal
	// ledger (same as /init).
	s.appendEntry(&Entry{Kind: EntryUser, Text: fmt.Sprintf("/skill accept %d draft %s", idx, name)}, true)
	if inhibitor, ok := s.backend.(RefusalInhibitor); ok {
		inhibitor.InhibitNextRefusalRuleWrite()
	}
	s.startTurn(skillDraftPrompt(lines[idx-1], idx, name), nil)
}

// skillDraftPrompt is the agent prompt that distills a suggestion into a
// SKILL.md draft and consumes the suggestion line.
func skillDraftPrompt(line string, idx int, name string) string {
	var b strings.Builder
	b.WriteString("Distill the following recurring workflow into a reusable skill draft.\n\n")
	fmt.Fprintf(&b, "Evidence (from the skill-suggestions memory, entry #%d):\n%s\n\n", idx, line)
	if strings.Contains(line, "recovered from") {
		b.WriteString("This workflow recovered from errors: include a pitfall-avoidance step in Steps derived from the recovery.\n\n")
	}
	fmt.Fprintf(&b, "Steps:\n"+
		"1. If the evidence line is thin, ask me for the fuller session context before drafting.\n"+
		"2. Draft a SKILL.md with YAML frontmatter (name: %s, description:, scope: project) and sections: When to Use, Steps (numbered, concrete), When Not to Use.\n"+
		"3. Write it to .ggcode/skills/%s/SKILL.md (create_skill tool or write_file).\n"+
		"4. Consume the suggestion: rewrite the 'skill-suggestions' project memory (save_memory, project scope) without entry #%d.\n", name, name, idx)
	b.WriteString("Keep it concise and grounded in the evidence - do not invent steps that are not supported by it.")
	return b.String()
}

// skillNameArgs returns the optional name after "/skill accept <idx> <mode>".
func skillNameArgs(parts []string) []string {
	if len(parts) > 3 {
		return parts[3:]
	}
	return nil
}

func skillNameFromArgs(nameArgs []string) string {
	if len(nameArgs) == 0 {
		return ""
	}
	return slugifySkillName(strings.Join(nameArgs, "-"))
}

func skillNameSuffix(nameArgs []string) string {
	if n := skillNameFromArgs(nameArgs); n != "" {
		return " " + n
	}
	return ""
}

// suggestionTaskKey is the task part of a recorded suggestion line (before
// the " (tools: ..." or " - recurring" suffix, after a leading list bullet).
func suggestionTaskKey(line string) string {
	s := line
	if i := strings.Index(s, " (tools:"); i >= 0 {
		s = s[:i]
	} else if i := strings.Index(s, " \u2014 recurring"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "- [") {
		if j := strings.Index(s, "] "); j >= 0 {
			s = strings.TrimSpace(s[j+2:])
		}
	}
	return s
}

func truncateSuggestion(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

var skillSlugRe = regexp.MustCompile(`[^a-z0-9-]+`)

func slugifySkillName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, " ", "-")
	s = skillSlugRe.ReplaceAllString(s, "")
	s = strings.Trim(s, "-")
	for len(s) > 40 {
		if i := strings.LastIndex(s, "-"); i > 8 {
			s = s[:i]
		} else {
			s = s[:40]
		}
		s = strings.Trim(s, "-")
	}
	return s
}
