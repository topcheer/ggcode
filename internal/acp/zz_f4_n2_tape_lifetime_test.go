package acp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// F4 #6286 note (2): the record tapes an ACP process opens
// (GGCODE_LLM_TAPE=record:<path>) are not reached by
// InteractiveRuntimeCore.Close. The front-end builds its core without
// SetConfigAgent (cmd/ggcode/acp.go), and a single configAgent slot could not
// own its agents anyway: one AgentLoop per session (Handler.agentLoops) plus
// the sub-agents a session spawns (session_runtime.go's agent factory). The
// decision for this note is to document that lifetime (docs/guide/acp.md
// "Record Tapes" and the GGCODE_LLM_TAPE rows) rather than bind. This pin keeps
// the two halves together: the docs must carry the statement, and as long as
// they do, nothing on the ACP path may start binding an agent to the core - a
// SetConfigAgent call under cmd/ggcode/acp*.go or in this package's non-test
// sources goes RED here, and the docs (and this test) must move with it.
// Mutations: delete the guide's tape paragraph -> RED; add any
// SetConfigAgent( call to acp.go -> RED.
func TestACPLLMTapeLifetimeIsDocumentedWhileTheCoreBindsNoAgent(t *testing.T) {
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "guide", "acp.md"))
	if err != nil {
		t.Fatalf("reading the ACP guide: %v", err)
	}
	for _, want := range []string{
		"### Record Tapes (`GGCODE_LLM_TAPE=record:`)",
		"one agent per session",
		"live for the process lifetime",
		"released at exit",
	} {
		if !strings.Contains(string(guide), want) {
			t.Errorf("docs/guide/acp.md lacks %q: the ACP record-tape lifetime stays documented while the core binds no agent", want)
		}
	}
	for _, doc := range []string{"environment-variables.md", "configuration.md"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "docs", "guide", doc))
		if err != nil {
			t.Fatalf("reading %s: %v", doc, err)
		}
		row := ""
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "| `GGCODE_LLM_TAPE` |") {
				row = line
				break
			}
		}
		if row == "" {
			t.Fatalf("%s: no GGCODE_LLM_TAPE row", doc)
		}
		if !strings.Contains(row, "process lifetime") || !strings.Contains(row, "acp") {
			t.Errorf("%s: the GGCODE_LLM_TAPE row must state the ACP process-lifetime release, got %q", doc, row)
		}
	}

	// The code half: nothing on the ACP path binds an agent to the core.
	var bound []string
	scan := func(dir string, keep func(name string) bool) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || !keep(name) {
				continue
			}
			b, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				return err
			}
			if strings.Contains(string(b), "SetConfigAgent(") {
				bound = append(bound, filepath.Join(dir, name))
			}
		}
		return nil
	}
	if err := scan(filepath.Join("..", "..", "cmd", "ggcode"), func(name string) bool { return strings.HasPrefix(name, "acp") }); err != nil {
		t.Fatal(err)
	}
	if err := scan(".", func(string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if len(bound) > 0 {
		t.Fatalf("the ACP path binds an agent to its runtime core (%s): the core's Close now reaches that agent's record tape, so update docs/guide/acp.md \"Record Tapes\", the GGCODE_LLM_TAPE rows and the CloseLLMTape/releaseConfigAgentLLMTape docs with it", strings.Join(bound, ", "))
	}
}
