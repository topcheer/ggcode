package wailskit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/commands"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/memory"
	"github.com/topcheer/ggcode/internal/permission"
)

func TestBuildWailsSystemPromptIncludesSkills(t *testing.T) {
	projectDir := t.TempDir()
	skillsDir := filepath.Join(projectDir, ".ggcode", "skills")
	if err := os.MkdirAll(skillsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := `---
name: investigate
description: Investigation workflow
when_to_use: Use when debugging behavior.
---
Skill body`
	if err := os.WriteFile(filepath.Join(skillsDir, "investigate.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	commandMgr := commands.NewManager(projectDir)
	prompt := buildWailsSystemPrompt(config.DefaultConfig(), projectDir, permission.AutoMode, memory.NewAutoMemory(), memory.NewProjectAutoMemory(projectDir), commandMgr)
	if !strings.Contains(prompt, "## Skills") || !strings.Contains(prompt, "Available skills:") {
		t.Fatalf("expected skills section in prompt, got %q", prompt)
	}
}

func TestBuildWailsSystemPromptMatchesSharedSkillsPrompt(t *testing.T) {
	projectDir := t.TempDir()
	commandMgr := commands.NewManager(projectDir)
	skills := commandMgr.List()
	if len(skills) == 0 {
		t.Skip("no visible skills in this environment")
	}
	prompt := buildWailsSystemPrompt(config.DefaultConfig(), projectDir, permission.AutoMode, memory.NewAutoMemory(), memory.NewProjectAutoMemory(projectDir), commandMgr)
	for _, sk := range skills {
		if !strings.Contains(prompt, sk.Name) {
			t.Fatalf("expected prompt to list visible skill %q", sk.Name)
		}
	}
}
