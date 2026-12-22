package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/topcheer/ggcode/internal/memory"
)

// handleReflectCommand shows the project's auto-memory; the run-reflection
// pipeline itself lives in internal/agentruntime (SetupReflection).
func (m *Model) handleReflectCommand() tea.Cmd {
	if m.agent == nil {
		m.chatWriteSystem(nextSystemID(), m.t("reflect.no_agent"))
		return nil
	}

	workingDir := m.agent.WorkingDir()
	if workingDir == "" {
		m.chatWriteSystem(nextSystemID(), m.t("reflect.no_workdir"))
		return nil
	}

	autoMem := memory.NewProjectAutoMemory(workingDir)
	if autoMem == nil {
		m.chatWriteSystem(nextSystemID(), m.t("reflect.no_memory"))
		return nil
	}

	content, _, err := autoMem.LoadAll()
	if err != nil {
		m.chatWriteSystem(nextSystemID(), fmt.Sprintf(m.t("reflect.load_failed"), err))
		return nil
	}

	if content == "" {
		m.chatWriteSystem(nextSystemID(), m.t("reflect.empty"))
		return nil
	}

	var b strings.Builder
	b.WriteString(m.t("reflect.title"))
	b.WriteString(content)
	b.WriteString("\n\n---\n")
	b.WriteString(fmt.Sprintf(m.t("reflect.memory_location"), autoMem.Dir()))
	m.chatWriteSystem(nextSystemID(), b.String())
	return nil
}
